package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// ideaNumbers keeps the numbers the seeded ideas take apart.
var ideaNumbers atomic.Int64

func idea(id, project string, created int) store.InsertIdeaParams {
	return store.InsertIdeaParams{ID: id, ProjectID: project, Number: ideaNumbers.Add(1), Title: "idea " + id,
		Status: "PLANNED", CreatedAt: at(created)}
}

// An idea's number counts up per project from 1 and is never handed out
// twice, also after the idea it named is deleted; two ideas of a project
// never share one (qits-3611).
func TestIdeaNumbers(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	next := func(project string) int64 {
		t.Helper()
		n, err := q.NextIdeaNumber(bg, project)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if a, b, c := next("p"), next("p"), next("o"); a != 1 || b != 2 || c != 1 {
		t.Fatal(a, b, c)
	}
	one := idea("one", "p", 0)
	one.Number = next("p")
	if err := q.InsertIdea(bg, one); err != nil {
		t.Fatal(err)
	}
	if id, err := q.GetIdeaIDByNumber(bg, store.GetIdeaIDByNumberParams{ProjectID: "p", Number: 3}); err != nil || id != "one" {
		t.Fatal(id, err)
	}
	if _, err := q.GetIdeaIDByNumber(bg, store.GetIdeaIDByNumberParams{ProjectID: "o", Number: 3}); err == nil {
		t.Fatal("another project's number names the idea")
	}
	twin := idea("twin", "p", 0)
	twin.Number = 3
	if err := q.InsertIdea(bg, twin); code(err) != uniqueViolation {
		t.Fatal(err)
	}
	elsewhere := idea("elsewhere", "o", 0)
	elsewhere.Number = 3
	if err := q.InsertIdea(bg, elsewhere); err != nil {
		t.Fatal(err)
	}
	if got, err := q.ListIdeaNumbers(bg, []string{"one", "elsewhere", "none"}); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	if got, _ := q.GetIdea(bg, "one"); got.Number != 3 {
		t.Fatal(got)
	}
	if _, err := pool.Exec(bg, "delete from idea where id = 'one'"); err != nil {
		t.Fatal(err)
	}
	if n := next("p"); n != 4 {
		t.Fatalf("after the delete the next number is %d, not 4: a number is never reused", n)
	}
}

// fresh is a pool on an empty schema of the package's Postgres.
func fresh(t *testing.T) *db.Pool {
	t.Helper()
	url := pgtest.DSN(t)
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "m_" + hex.EncodeToString(b)
	admin, err := pgxpool.New(bg, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(bg, "create schema "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "drop schema "+schema+" cascade")
		admin.Close()
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := db.Open(bg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// before is the migrations older than version.
func before(t *testing.T, version string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.Compare(n, version) >= 0 {
			continue
		}
		b, err := fs.ReadFile(migrations.FS, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

// V0010 numbers the ideas already there per project in creation order, the
// id breaking ties, and the next number of each project follows its highest
// (qits-3611).
func TestTheIdeasAlreadyThereAreNumberedInCreationOrder(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0010"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, project string
		created     int
	}{{"late", "p", 5}, {"b-tie", "p", 1}, {"a-tie", "p", 1}, {"first", "p", 0}, {"other", "o", 3}} {
		if _, err := pool.Exec(bg, `insert into idea (id, project_id, title, status, created_at, updated_at)
			values ($1, $2, 't', 'PLANNED', $3, $3)`, r.id, r.project, at(r.created)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	q := store.New(pool)
	all, err := q.ListIdeaNumbers(bg, []string{"late", "b-tie", "a-tie", "first", "other"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range all {
		got[r.ID] = r.Number
	}
	want := map[string]int64{"first": 1, "a-tie": 2, "b-tie": 3, "late": 4, "other": 1}
	for id, n := range want {
		if got[id] != n {
			t.Fatalf("numbers %v, want %v", got, want)
		}
	}
	if n, err := q.NextIdeaNumber(bg, "p"); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if n, err := q.NextIdeaNumber(bg, "o"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := q.NextIdeaNumber(bg, "new"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestIdeas(t *testing.T) {
	q := store.New(testkit.Database(t))
	for _, i := range []store.InsertIdeaParams{idea("b", "p", 1), idea("a", "p", 1), idea("c", "p", 0), idea("x", "o", 0)} {
		if err := q.InsertIdea(bg, i); err != nil {
			t.Fatal(err)
		}
	}
	e := idea("e", "p", 2)
	e.EnabledBy = ptr("c")
	if err := q.InsertIdea(bg, e); err != nil {
		t.Fatal(err)
	}
	self := idea("s", "p", 2)
	self.EnabledBy = ptr("s")
	if err := q.InsertIdea(bg, self); code(err) != checkViolation {
		t.Fatal(err)
	}
	ghost := idea("g", "p", 2)
	ghost.EnabledBy = ptr("nope")
	if err := q.InsertIdea(bg, ghost); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
	if all, err := q.ListIdeaIDs(bg); err != nil || len(all) != 5 || all[0] != "a" || all[4] != "x" {
		t.Fatal(all, err)
	}
	got, err := q.GetIdea(bg, "a")
	if err != nil || got.ProjectID != "p" || got.Status != "PLANNED" || got.Archived || !got.UpdatedAt.Equal(at(1)) {
		t.Fatal(got, err)
	}
	a, _ := q.GetIdeaForUpdate(bg, "a")
	a.Archived, a.ArchiveReason, a.ArchivedAt, a.Status, a.Priority, a.UpdatedAt = true, ptr("why"), ptr(at(3)), "QUEUED", ptr(int32(4)), at(3)
	if err := q.SaveIdea(bg, store.SaveIdeaParams{ID: a.ID, Title: "new", Status: a.Status, Archived: a.Archived,
		ArchiveReason: a.ArchiveReason, ArchivedAt: a.ArchivedAt, Priority: a.Priority, UpdatedAt: a.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetIdea(bg, "a"); got.Title != "new" || *got.Priority != 4 || !got.Archived || *got.ArchiveReason != "why" {
		t.Fatal(got)
	}
	names := func(l []store.Idea) (out []string) {
		for _, i := range l {
			out = append(out, i.ID)
		}
		return out
	}
	open, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectIds: []string{"p"}})
	all, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectIds: []string{"p"}, IncludeArchived: true})
	queued, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectIds: []string{"p"}, IncludeArchived: true, Status: ptr("QUEUED")})
	if s := names(open); len(s) != 3 || s[0] != "c" || s[1] != "b" || s[2] != "e" {
		t.Fatal(s)
	}
	if s := names(all); len(s) != 4 || s[1] != "a" {
		t.Fatal(s)
	}
	if s := names(queued); len(s) != 1 || s[0] != "a" {
		t.Fatal(s)
	}
	both, err := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectIds: []string{"p", "o"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := names(both); len(s) != 4 || s[0] != "c" || s[1] != "x" || s[2] != "b" || s[3] != "e" {
		t.Fatal(s)
	}
	if empty, err := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectIds: []string{}}); err != nil || len(empty) != 0 {
		t.Fatalf("empty project list: %v %v", empty, err)
	}
	if l, _ := q.ListIdeasEnabledBy(bg, ptr("c")); len(l) != 1 || l[0].ID != "e" {
		t.Fatal(l)
	}
	if yes, _ := q.IdeaEnablesAny(bg, ptr("c")); !yes {
		t.Fatal("c enables e")
	}
	if yes, _ := q.IdeaEnablesAny(bg, ptr("e")); yes {
		t.Fatal("e enables none")
	}
	put(t, q, item("w1", 1, 0))
	w2 := item("w2", 2, 1)
	w2.InspiredBy, w2.Status = ptr("c"), "DONE"
	put(t, q, w2)
	w3 := item("w3", 3, 0)
	w3.InspiredBy = ptr("c")
	put(t, q, w3)
	if l, _ := q.ListInspiredBy(bg, ptr("c")); len(l) != 2 || l[0].ID != "w3" {
		t.Fatal(l)
	}
	if s, _ := q.StatusesInspiredBy(bg, ptr("c")); len(s) != 2 {
		t.Fatal(s)
	}
	bad := item("w4", 4, 0)
	bad.InspiredBy = ptr("nope")
	if err := q.InsertEntity(bg, bad); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
}
