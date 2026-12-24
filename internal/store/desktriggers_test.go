package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The admission: one OPEN window a project, and a line once.
func TestDeskTriggerAdmission(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("o", "o"))
	w1, w2 := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	if _, err := q.LockOpenDeskTriggerWindow(bg, "p"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("no window yet", err)
	}
	open := func(id string) int64 {
		t.Helper()
		n, err := q.OpenDeskTriggerWindow(bg, store.OpenDeskTriggerWindowParams{ID: id, ProjectID: "p", OpenedAt: at(1)})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if open(w1) != 1 || open(w2) != 0 {
		t.Fatal("one OPEN window a project")
	}
	if id, err := q.LockOpenDeskTriggerWindow(bg, "p"); err != nil || id != w1 {
		t.Fatal(id, err)
	}
	line := func(id, ref, event string) int64 {
		t.Helper()
		n, err := q.AdmitDeskTriggerEvent(bg, store.AdmitDeskTriggerEventParams{ID: id, WindowID: w1, Source: "s", ItemRef: ref,
			ItemID: ptr("item-" + ref), Label: ptr("l"), EventID: event, OccurredAt: at(2), AdmittedAt: at(3)})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	e1 := "00000000-0000-4000-8000-0000000000e1"
	if line(e1, "a", e1) != 1 || line("00000000-0000-4000-8000-0000000000e2", "a", e1) != 0 ||
		line("00000000-0000-4000-8000-0000000000e3", "b", "00000000-0000-4000-8000-0000000000f3") != 1 {
		t.Fatal("a line once")
	}
	for _, c := range []struct {
		n    func() (int64, error)
		want int64
	}{
		{func() (int64, error) {
			return q.CountDeskTriggerLinesOfRef(bg, store.CountDeskTriggerLinesOfRefParams{Source: "s", ItemRef: "a", ProjectID: "p"})
		}, 1},
		{func() (int64, error) {
			return q.CountDeskTriggerLinesOfRef(bg, store.CountDeskTriggerLinesOfRefParams{Source: "s", ItemRef: "a", ProjectID: "o"})
		}, 0},
		{func() (int64, error) {
			return q.CountDeskTriggerLinesOfRef(bg, store.CountDeskTriggerLinesOfRefParams{Source: "x", ItemRef: "a", ProjectID: "p"})
		}, 0},
		{func() (int64, error) {
			return q.CountDeskTriggerLinesOfItem(bg, store.CountDeskTriggerLinesOfItemParams{Source: "s", ItemID: ptr("item-b")})
		}, 1},
	} {
		if n, err := c.n(); err != nil || n != c.want {
			t.Fatal(n, err)
		}
	}
	if l, err := q.ListOpenDeskTriggerWindows(bg); err != nil || len(l) != 1 || l[0].ID != w1 || l[0].ProjectID != "p" {
		t.Fatal(l, err)
	}
	if n, err := q.DropDeskTriggerLine(bg, store.DropDeskTriggerLineParams{ID: e1, DroppedAt: ptr(at(11)), DroppedReason: ptr("resolved")}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := q.DropDeskTriggerLine(bg, store.DropDeskTriggerLineParams{ID: e1, DroppedAt: ptr(at(12))}); err != nil || n != 0 {
		t.Fatal("dropped once", n, err)
	}
	if l, err := q.ListLiveDeskTriggerLines(bg, w1); err != nil || len(l) != 1 || l[0].ItemRef != "b" {
		t.Fatal("the live lines", l, err)
	}
	if err := q.DeleteDeskTriggerWindow(bg, w1); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetDeskTriggerWindow(bg, w1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("deleted with its lines", err)
	}
}

// The sweep's reads: owed heads skip a project waiting on a typed window,
// the typed and undelivered ones await confirming, and the open issue of
// another window is shared.
func TestDeskTriggerSweepReads(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("o", "o"))
	id := func(n int) string { return "00000000-0000-4000-8000-00000000000" + string(rune('0'+n)) }
	put := func(n int, projectID, state string, closed int, change func(*store.SaveDeskTriggerWindowParams)) {
		t.Helper()
		if err := q.InsertDeskTriggerWindow(bg, store.InsertDeskTriggerWindowParams{ID: id(n), ProjectID: projectID,
			OpenedAt: at(n), State: "OPEN"}); err != nil {
			t.Fatal(err)
		}
		w, err := q.LockDeskTriggerWindow(bg, id(n))
		if err != nil {
			t.Fatal(err)
		}
		p := store.SaveDeskTriggerWindowParams{ID: w.ID, State: state, ClosedAt: ptr(at(closed)), Attempts: 2}
		if change != nil {
			change(&p)
		}
		if err := q.SaveDeskTriggerWindow(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	put(1, "p", "OWED", 5, nil)
	put(2, "p", "OWED", 4, nil)
	put(3, "o", "OWED", 3, nil)
	put(4, "o", "SENT", 2, nil)
	put(5, "p", "UNDELIVERED", 1, func(p *store.SaveDeskTriggerWindowParams) { p.Issue = ptr("p-9") })
	put(6, "p", "UNDELIVERED", 1, func(p *store.SaveDeskTriggerWindowParams) {
		p.Issue, p.IssueResolvedAt = ptr("p-8"), ptr(at(9))
	})
	owed, err := q.ListOwedDeskTriggerWindows(bg)
	if err != nil || len(owed) != 2 || owed[0].ID != id(2) || owed[1].ID != id(1) {
		t.Fatal("the owed windows of projects with nothing typed, oldest close first", owed, err)
	}
	un, err := q.ListUnconfirmedDeskTriggerWindowIDs(bg)
	if err != nil || len(un) != 2 || un[0] != id(5) || un[1] != id(4) {
		t.Fatal("typed, or undelivered with an issue unsettled", un, err)
	}
	w, err := q.GetDeskTriggerWindow(bg, id(5))
	if err != nil || w.Attempts != 2 || *w.Issue != "p-9" {
		t.Fatal(w, err)
	}
	sib, err := q.FindOpenDeskTriggerIssue(bg, store.FindOpenDeskTriggerIssueParams{ProjectID: "p", ID: id(1)})
	if err != nil || *sib.Issue != "p-9" || sib.ID != id(5) {
		t.Fatal(sib, err)
	}
	if _, err := q.FindOpenDeskTriggerIssue(bg, store.FindOpenDeskTriggerIssueParams{ProjectID: "p", ID: id(5)}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("not its own", err)
	}
}

// The closing time goes in two releases (qits-5128). The version before reads
// a window this one opened, and this one a window of the version before; and
// this one runs once the next release has dropped the column. That release
// drops this test with it.
func TestDeskTriggerWindowsBesideTheVersionsAround(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("o", "o"))
	ours, theirs, later := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	if n, err := q.OpenDeskTriggerWindow(bg, store.OpenDeskTriggerWindowParams{ID: ours, ProjectID: "p", OpenedAt: at(1)}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var closes time.Time
	if err := pool.QueryRow(bg, "select closes_at from desk_trigger_window where id = $1", ours).Scan(&closes); err != nil || closes.IsZero() {
		t.Fatal("the version before scans it into a value that cannot be null", closes, err)
	}
	if _, err := pool.Exec(bg, `insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts)
		values ($1, 'o', $2, $2::timestamptz + interval '15 minutes', 'OPEN', 0)`, theirs, at(1)); err != nil {
		t.Fatal(err)
	}
	read := func(id, projectID string) {
		t.Helper()
		if w, err := q.GetDeskTriggerWindow(bg, id); err != nil || w.ProjectID != projectID || !w.OpenedAt.Equal(at(1)) {
			t.Fatal(w, err)
		}
		if w, err := q.LockDeskTriggerWindow(bg, id); err != nil || w.ID != id {
			t.Fatal(w, err)
		}
		if l, err := q.ListDeskTriggerWindows(bg, store.ListDeskTriggerWindowsParams{ProjectID: projectID, Limit: 9}); err != nil || len(l) != 1 {
			t.Fatal(l, err)
		}
		if n, err := q.CloseDeskTriggerWindow(bg, store.CloseDeskTriggerWindowParams{ID: id, At: ptr(at(2))}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if w, err := q.ClaimOwedDeskTriggerWindow(bg, store.ClaimOwedDeskTriggerWindowParams{ID: id, UntriedSince: ptr(at(3))}); err != nil || w.ID != id {
			t.Fatal(w, err)
		}
	}
	read(theirs, "o")
	if _, err := pool.Exec(bg, "delete from desk_trigger_window where id = $1", theirs); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, "alter table desk_trigger_window drop column closes_at"); err != nil {
		t.Fatal(err)
	}
	read(ours, "p")
	if n, err := q.OpenDeskTriggerWindow(bg, store.OpenDeskTriggerWindowParams{ID: later, ProjectID: "o", OpenedAt: at(1)}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	read(later, "o")
}
