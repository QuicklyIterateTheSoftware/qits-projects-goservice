package store_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// number takes project's next number in a transaction of its own, as the
// create does.
func number(t *testing.T, pool *db.Pool, project string) int64 {
	t.Helper()
	tx, err := pool.Begin(bg)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer func() { _ = tx.Rollback(bg) }()
	n, err := store.New(pool).WithTx(tx).NextEntityNumber(bg, project)
	if err != nil {
		t.Error(err)
		return 0
	}
	if err := tx.Commit(bg); err != nil {
		t.Error(err)
	}
	return n
}

// Parallel creates in one project never share a number and leave no gap.
func TestParallelCreatesTakeDistinctNumbers(t *testing.T) {
	pool := testkit.Database(t)
	const creates = 24
	got := make([]int64, creates)
	var wg sync.WaitGroup
	for i := range creates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = number(t, pool, "p")
		}()
	}
	wg.Wait()
	slices.Sort(got)
	for i, n := range got {
		if n != int64(i+1) {
			t.Fatalf("numbers %v", got)
		}
	}
}

// A number taken in a transaction that rolls back is given again: the
// counter is part of that transaction. This is why the create takes it in
// a transaction of its own.
func TestANumberRolledBackIsTakenAgain(t *testing.T) {
	pool := testkit.Database(t)
	tx, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := store.New(tx).NextEntityNumber(bg, "p"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	_ = tx.Rollback(bg)
	if n := number(t, pool, "p"); n != 1 {
		t.Fatalf("after a rollback: %d", n)
	}
}

// A block of numbers is taken in one go and the next single number
// follows it, in a fresh project and in one that has numbers.
func TestAllocateEntityNumbers(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	first, err := q.AllocateEntityNumbers(bg, store.AllocateEntityNumbersParams{ProjectID: "fresh", Column2: 3})
	if err != nil || first != 1 {
		t.Fatal(first, err)
	}
	if n := number(t, pool, "fresh"); n != 4 {
		t.Fatalf("after a block of 3: %d", n)
	}
	number(t, pool, "used")
	number(t, pool, "used")
	first, err = q.AllocateEntityNumbers(bg, store.AllocateEntityNumbersParams{ProjectID: "used", Column2: 5})
	if err != nil || first != 3 {
		t.Fatal(first, err)
	}
	if n := number(t, pool, "used"); n != 8 {
		t.Fatalf("after numbers 3 to 7: %d", n)
	}
}

// A number is unique in its project only.
func TestANumberIsUniquePerProject(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("a", 1, 0))
	dup := item("b", 1, 0)
	if err := q.InsertEntity(bg, dup); code(err) != uniqueViolation {
		t.Fatalf("a second number 1 in p: %v", err)
	}
	dup.ProjectID = "other"
	dup.SlugScope = "other"
	put(t, q, dup)
	e, err := q.GetEntityByNumber(bg, store.GetEntityByNumberParams{ProjectID: "other", Number: 1})
	if err != nil || e.ID != "b" {
		t.Fatal(e, err)
	}
	if _, err := q.GetEntityByNumber(bg, store.GetEntityByNumberParams{ProjectID: "p", Number: 2}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("an unused number: %v", err)
	}
}

// A slug is unique in its scope only, and the scope lists name its slugs.
func TestSlugScope(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("e", 1, 0))
	f1 := item("f1", 2, 1)
	f1.Slug, f1.SlugScope = "login", "e"
	put(t, q, f1)
	f2 := item("f2", 3, 2)
	f2.Slug, f2.SlugScope = "login", "other-epic"
	put(t, q, f2)
	again := item("f3", 4, 3)
	again.Slug, again.SlugScope = "login", "e"
	if err := q.InsertEntity(bg, again); code(err) != uniqueViolation {
		t.Fatalf("a second slug login in e: %v", err)
	}
	slugs, err := q.SlugsInScope(bg, "e")
	if err != nil || !slices.Equal(slugs, []string{"login"}) {
		t.Fatal(slugs, err)
	}
	if slugs, err := q.SlugsInScope(bg, "empty"); err != nil || len(slugs) != 0 {
		t.Fatal(slugs, err)
	}
	rows, err := q.ListBySlugScopes(bg, []string{"other-epic", "p", "e"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.SlugScope+"/"+r.Slug+"="+r.ID)
	}
	// In the order of creation, whatever the order of the scopes asked.
	if !slices.Equal(got, []string{"p/e=e", "e/login=f1", "other-epic/login=f2"}) {
		t.Fatal(got)
	}
}

// A work item reads back as written. A save writes every field it names
// and leaves the number, the slug and the creation time.
func TestAnEntityRoundTripsAndSaves(t *testing.T) {
	q := store.New(testkit.Database(t))
	if err := q.InsertIdea(bg, idea("idea", "p", 0)); err != nil {
		t.Fatal(err)
	}
	in := item("a", 7, 0)
	in.Description, in.TicketType, in.Impetus = ptr("why"), ptr("BUG"), ptr("seen")
	in.Assignee, in.AssigneeClaimed, in.CreatedBy = ptr("dev"), true, ptr("ci")
	in.CreatedByAgentID, in.CreatedByWorkID = ptr("agent"), ptr("work")
	in.RepositoryID, in.InspiredBy, in.ErrorIssue, in.Priority = ptr("repo"), ptr("idea"), ptr("0123456789abcdef0123456789abcdef"), 5
	put(t, q, in)
	e, err := q.GetEntity(bg, "a")
	if err != nil {
		t.Fatal(err)
	}
	if e.Number != 7 || *e.Description != "why" || *e.TicketType != "BUG" || *e.Impetus != "seen" || *e.Assignee != "dev" ||
		!e.AssigneeClaimed || *e.CreatedBy != "ci" || *e.CreatedByAgentID != "agent" || *e.CreatedByWorkID != "work" ||
		*e.RepositoryID != "repo" || *e.InspiredBy != "idea" ||
		*e.ErrorIssue != "0123456789abcdef0123456789abcdef" || e.Priority != 5 || !e.CreatedAt.Equal(at(0)) {
		t.Fatalf("%+v", e)
	}
	if e.Blocked || !e.DispatchContinues {
		t.Fatalf("defaults: %+v", e)
	}
	put(t, q, item("b", 8, 1))
	save := store.SaveEntityParams{
		ID: "a", Archetype: "EPIC", Title: "new", SlugScope: "p", Description: nil, Status: "IMPLEMENTING",
		Blocked: true, DispatchContinues: false, PreApprovedBy: ptr("owner"), BlockedBy: ptr("ci"), BlockedReason: ptr("red"),
		AgentWaitingSince: ptr(at(4)), AgentWaitingCause: ptr("QUESTION"), AgentWaitingOn: ptr("person"),
		AgentActivityAt: ptr(at(5)), SupersededByEntityID: ptr("b"), Outcome: ptr("SUPERSEDED"),
		ImplementingAt: ptr(at(6)), ImplementedAt: ptr(at(7)), RelatedTo: ptr("b"), Priority: 2, UpdatedAt: at(9),
	}
	if err := q.SaveEntity(bg, save); err != nil {
		t.Fatal(err)
	}
	e, _ = q.GetEntityForUpdate(bg, "a")
	if e.Archetype != "EPIC" || e.Title != "new" || e.Description != nil || e.Status != "IMPLEMENTING" || !e.Blocked ||
		e.DispatchContinues || *e.PreApprovedBy != "owner" || *e.BlockedBy != "ci" || *e.BlockedReason != "red" ||
		!e.AgentWaitingSince.Equal(at(4)) || *e.AgentWaitingCause != "QUESTION" || *e.AgentWaitingOn != "person" ||
		!e.AgentActivityAt.Equal(at(5)) || *e.Assignee != "dev" || !e.AssigneeClaimed || e.CreatedBy != nil ||
		e.CreatedByAgentID != nil || e.CreatedByWorkID != nil ||
		*e.SupersededByEntityID != "b" || *e.Outcome != "SUPERSEDED" || !e.ImplementingAt.Equal(at(6)) ||
		!e.ImplementedAt.Equal(at(7)) || *e.RelatedTo != "b" || e.Priority != 2 || !e.UpdatedAt.Equal(at(9)) {
		t.Fatalf("saved: %+v", e)
	}
	if e.Number != 7 || e.Slug != "a" || !e.CreatedAt.Equal(at(0)) {
		t.Fatalf("a save changed what it must not: %+v", e)
	}
	holder := "00000000-0000-4000-8000-000000000001"
	if err := q.SetHolder(bg, store.SetHolderParams{ID: "a", Assignee: ptr("agent"), AssigneeType: ptr("AGENT"), AssigneeID: &holder}); err != nil {
		t.Fatal(err)
	}
	locked, err := q.LockEntities(bg, []string{"b", "nope", "a"})
	if err != nil || len(locked) != 2 || locked[0].ID != "a" || locked[1].ID != "b" {
		t.Fatalf("locked: %v %v", locked, err)
	}
	if e = locked[0]; *e.Assignee != "agent" || *e.AssigneeType != "AGENT" || *e.AssigneeID != holder || e.AssigneeClaimed || !e.UpdatedAt.Equal(at(9)) {
		t.Fatalf("held: %+v", e)
	}
	if err := q.SetEntityPriority(bg, store.SetEntityPriorityParams{ID: "a", Priority: -3, UpdatedAt: at(10)}); err != nil {
		t.Fatal(err)
	}
	e, _ = q.GetEntity(bg, "a")
	if e.Priority != -3 || !e.UpdatedAt.Equal(at(10)) {
		t.Fatalf("priority: %+v", e)
	}
	if _, err := q.GetEntity(bg, "nope"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.GetEntityForUpdate(bg, "nope"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

// The schema refuses values the service never writes.
func TestEntityRefusals(t *testing.T) {
	q := store.New(testkit.Database(t))
	cases := map[string]func(p *store.InsertEntityParams){
		"an unknown archetype":   func(p *store.InsertEntityParams) { p.Archetype = "STORY" },
		"an unknown status":      func(p *store.InsertEntityParams) { p.Status = "WAITING" },
		"an unknown ticket type": func(p *store.InsertEntityParams) { p.TicketType = ptr("CHORE") },
		"an error issue not hex": func(p *store.InsertEntityParams) { p.ErrorIssue = ptr("not-a-hash") },
	}
	for name, change := range cases {
		p := item("x", 1, 0)
		change(&p)
		if err := q.InsertEntity(bg, p); code(err) != checkViolation {
			t.Errorf("%s: %v", name, err)
		}
	}
	put(t, q, item("a", 1, 0))
	p := item("b", 2, 0)
	p.RelatedTo = ptr("missing")
	if err := q.InsertEntity(bg, p); code(err) != foreignKeyViolation {
		t.Fatalf("related to a missing item: %v", err)
	}
	if err := q.SaveEntity(bg, store.SaveEntityParams{ID: "a", Archetype: "TICKET", Title: "t", SlugScope: "p",
		Status: "REPORTED", Outcome: ptr("BORED"), UpdatedAt: at(1)}); code(err) != checkViolation {
		t.Fatalf("an unknown outcome: %v", err)
	}
	if err := q.SaveEntity(bg, store.SaveEntityParams{ID: "a", Archetype: "TICKET", Title: "t", SlugScope: "p",
		Status: "REPORTED", SupersededByEntityID: ptr("missing"), UpdatedAt: at(1)}); code(err) != foreignKeyViolation {
		t.Fatalf("superseded by a missing item: %v", err)
	}
}

// Deleting an item clears the links that name it instead of refusing.
func TestDeletingAnItemClearsLinksToIt(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("old", 1, 0))
	put(t, q, item("new", 2, 1))
	if err := q.SaveEntity(bg, store.SaveEntityParams{ID: "old", Archetype: "TICKET", Title: "t", SlugScope: "p",
		Status: "DROPPED", SupersededByEntityID: ptr("new"), RelatedTo: ptr("new"), UpdatedAt: at(2)}); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteEntity(bg, "new"); err != nil {
		t.Fatal(err)
	}
	e, err := q.GetEntity(bg, "old")
	if err != nil || e.SupersededByEntityID != nil || e.RelatedTo != nil {
		t.Fatal(e, err)
	}
}

// The lists answer only what they are asked, in the order of creation and
// then id.
func TestEntityLists(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("c", 3, 1))
	put(t, q, item("b", 2, 1))
	put(t, q, item("a", 1, 2))
	other := item("z", 1, 0)
	other.ProjectID, other.SlugScope = "q", "q"
	put(t, q, other)
	all, err := q.ListProjectEntities(bg, "p")
	if err != nil || !slices.Equal(entityIDs(all), []string{"b", "c", "a"}) {
		t.Fatal(entityIDs(all), err)
	}
	some, err := q.ListEntities(bg, []string{"a", "z", "c", "missing"})
	if err != nil || !slices.Equal(entityIDs(some), []string{"z", "c", "a"}) {
		t.Fatal(entityIDs(some), err)
	}
	if none, err := q.ListEntities(bg, nil); err != nil || len(none) != 0 {
		t.Fatal(none, err)
	}
	briefs, err := q.EntityBriefs(bg, store.EntityBriefsParams{ProjectID: "p", Numbers: []int64{1, 3, 9}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, b := range briefs {
		if b.Archetype != "TICKET" || b.Status != "REPORTED" || (b.Title != "title a" && b.Title != "title c") {
			t.Fatalf("%+v", b)
		}
		got[b.Number] = b.Title
	}
	if len(got) != 2 || got[1] != "title a" || got[3] != "title c" {
		t.Fatal(got)
	}
}

// A project's roots are its items without a parent, but not its issues.
func TestProjectRoots(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("epic", 1, 0))
	put(t, q, item("feature", 2, 1))
	child(t, q, "epic", "feature", 0)
	issue := item("issue", 3, 2)
	issue.Archetype, issue.Status = "ISSUE", "OPEN"
	put(t, q, issue)
	put(t, q, item("ticket", 4, 3))
	other := item("elsewhere", 1, 0)
	other.ProjectID, other.SlugScope = "q", "q"
	put(t, q, other)
	roots, err := q.ListProjectRoots(bg, "p")
	if err != nil || !slices.Equal(entityIDs(roots), []string{"epic", "ticket"}) {
		t.Fatal(entityIDs(roots), err)
	}
}
