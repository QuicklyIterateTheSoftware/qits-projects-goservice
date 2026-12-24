package store_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// run runs a statement of the test's own.
func run(t *testing.T, pool *db.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(bg, sql); err != nil {
		t.Fatal(err)
	}
}

func TestFrontDesks(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("q", "q"))

	if n, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "p", CreatedAt: at(1)}); err != nil || n != 1 {
		t.Fatal("a new desk", n, err)
	}
	if n, _ := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "p", CreatedAt: at(2)}); n != 0 {
		t.Fatal("one desk per project: a second insert inserts nothing", n)
	}
	if _, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "nope", CreatedAt: at(2)}); code(err) != foreignKeyViolation {
		t.Fatal("a desk belongs to a project", err)
	}
	d, err := q.GetFrontDesk(bg, "p")
	if err != nil || d.Desired != "STOPPED" || !d.CreatedAt.Equal(at(1)) {
		t.Fatal("a new desk is STOPPED", d, err)
	}
	if _, err := q.GetFrontDesk(bg, "q"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}

	// Wanted or not, written only when it moves.
	desired := func(want string) (int64, error) {
		return q.SetFrontDeskDesired(bg, store.SetFrontDeskDesiredParams{ProjectID: "p", Desired: want})
	}
	if n, err := desired("RUNNING"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := desired("RUNNING"); err != nil || n != 0 {
		t.Fatal("an unmoved desk is not written", n, err)
	}
	if _, err := desired("PAUSED"); code(err) != checkViolation {
		t.Fatal("desired is RUNNING or STOPPED", err)
	}
	if _, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "q", CreatedAt: at(3)}); err != nil {
		t.Fatal(err)
	}

	// Demand: stamped and cleared.
	_ = q.SetFrontDeskDemand(bg, store.SetFrontDeskDemandParams{ProjectID: "q", LastDemandAt: ptr(at(4))})
	if got, _ := q.GetFrontDesk(bg, "q"); !got.LastDemandAt.Equal(at(4)) {
		t.Fatal(got.LastDemandAt)
	}
	_ = q.SetFrontDeskDemand(bg, store.SetFrontDeskDemandParams{ProjectID: "q"})
	if got, _ := q.GetFrontDesk(bg, "q"); got.LastDemandAt != nil {
		t.Fatal(got.LastDemandAt)
	}

	// The tokens an older version stored.
	run(t, pool, "update front_desk set token_id = 't1' where project_id = 'p'")
	run(t, pool, "update front_desk set session_token_id = 's1', delivery_token_id = 'd1' where project_id = 'q'")
	ids, _ := q.ListFrontDeskTokenIDs(bg)
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"d1", "s1", "t1"}) {
		t.Fatal("every token a desk holds", ids)
	}

	_ = q.SetFrontDeskSessionID(bg, store.SetFrontDeskSessionIDParams{ProjectID: "q", SessionID: ptr("sess")})
	if got, _ := q.GetFrontDesk(bg, "q"); *got.SessionID != "sess" {
		t.Fatal(got.SessionID)
	}

	gone, err := q.DeleteFrontDesk(bg, "q")
	if err != nil || *gone.SessionTokenID != "s1" {
		t.Fatal("the delete answers the row, its tokens to revoke", gone, err)
	}
	if _, err := q.DeleteFrontDesk(bg, "q"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.DeleteProject(bg, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetFrontDesk(bg, "p"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("a desk goes with its project", err)
	}
}

func TestNamedAgents(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("q", "q"))
	agent := func(project, name string) store.InsertNamedAgentParams {
		return store.InsertNamedAgentParams{ProjectID: project, Name: name, Surface: "project." + name, CreatedAt: at(1)}
	}
	if n, err := q.InsertNamedAgent(bg, agent("p", "ui-builder")); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, _ := q.InsertNamedAgent(bg, agent("p", "ui-builder")); n != 0 {
		t.Fatal("one row per name", n)
	}
	_, _ = q.InsertNamedAgent(bg, agent("p", "another"))
	_, _ = q.InsertNamedAgent(bg, agent("q", "ui-builder"))
	if l, _ := q.ListNamedAgents(bg, "p"); len(l) != 2 || l[0].Name != "another" {
		t.Fatal("by name", l)
	}
	run(t, pool, "update named_agent set token_id = 'n1', token_subject = 'tok-n1' where project_id = 'p' and name = 'ui-builder'")
	if got, err := q.FindNamedAgentBySubject(bg, store.FindNamedAgentBySubjectParams{ProjectID: "p", TokenSubject: ptr("tok-n1")}); err != nil || got != "ui-builder" {
		t.Fatal(got, err)
	}
	if _, err := q.FindNamedAgentBySubject(bg, store.FindNamedAgentBySubjectParams{ProjectID: "q", TokenSubject: ptr("tok-n1")}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("a subject of another project", err)
	}
	if ids, _ := q.ListNamedAgentTokenIDs(bg); !slices.Equal(ids, []string{"n1"}) {
		t.Fatal(ids)
	}

	_ = q.SetNamedAgentDemand(bg, store.SetNamedAgentDemandParams{ProjectID: "p", Name: "ui-builder", LastDemandAt: ptr(at(5))})
	_ = q.SetNamedAgentSessionID(bg, store.SetNamedAgentSessionIDParams{ProjectID: "p", Name: "ui-builder", SessionID: ptr("s")})
	if l, _ := q.ListNamedAgents(bg, "p"); !l[1].LastDemandAt.Equal(at(5)) || *l[1].SessionID != "s" || l[0].SessionID != nil {
		t.Fatal(l)
	}
	gone, err := q.DeleteNamedAgents(bg, "p")
	if err != nil || len(gone) != 2 {
		t.Fatal(gone, err)
	}
	if l, _ := q.ListNamedAgents(bg, "q"); len(l) != 1 {
		t.Fatal("another project's agents stay", l)
	}
}

func TestDeskTriggerWindows(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	window := func(id string, opened int, state string) store.InsertDeskTriggerWindowParams {
		return store.InsertDeskTriggerWindowParams{ID: id, ProjectID: "p", OpenedAt: at(opened), State: state}
	}
	w1, w2, w3 := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	for _, w := range []store.InsertDeskTriggerWindowParams{window(w1, 1, "DELIVERED"), window(w2, 2, "OPEN"), window(w3, 2, "OWED")} {
		if err := q.InsertDeskTriggerWindow(bg, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDeskTriggerWindow(bg, window("00000000-0000-4000-8000-000000000004", 3, "OPEN")); code(err) != uniqueViolation {
		t.Fatal("one OPEN window per project", err)
	}
	l, err := q.ListDeskTriggerWindows(bg, store.ListDeskTriggerWindowsParams{ProjectID: "p", Limit: 2})
	if err != nil || len(l) != 2 || l[0].ID != w3 || l[1].ID != w2 {
		t.Fatal("newest first, the id breaking a tie, limited", l, err)
	}
	line := func(id, window, ref string, admitted int) store.InsertDeskTriggerEventParams {
		return store.InsertDeskTriggerEventParams{ID: id, WindowID: window, Source: "work-verified", ItemRef: ref, Label: ptr("l"),
			EventID: id, OccurredAt: at(0), AdmittedAt: at(admitted)}
	}
	for _, e := range []store.InsertDeskTriggerEventParams{
		line("00000000-0000-4000-8000-0000000000e1", w1, "b", 5), line("00000000-0000-4000-8000-0000000000e2", w1, "a", 5),
		line("00000000-0000-4000-8000-0000000000e3", w2, "c", 1),
	} {
		if err := q.InsertDeskTriggerEvent(bg, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDeskTriggerEvent(bg, line("00000000-0000-4000-8000-0000000000e4", w1, "a", 6)); code(err) != uniqueViolation {
		t.Fatal("one line per item in a window", err)
	}
	events, err := q.ListDeskTriggerEvents(bg, []string{w1})
	if err != nil || len(events) != 2 || events[0].ItemRef != "a" || events[1].ItemRef != "b" {
		t.Fatal("by admittedAt, then itemRef", events, err)
	}
}
