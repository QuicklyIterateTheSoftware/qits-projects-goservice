package store_test

import (
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The agent's frame writes its four columns and never updated_at.
func TestRecordAgentWaiting(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("t1", 1, 0))
	if err := q.RecordAgentWaiting(bg, store.RecordAgentWaitingParams{AgentActivityAt: ptr(at(5)),
		AgentWaitingSince: ptr(at(4)), AgentWaitingCause: ptr("Wait"), AgentWaitingOn: ptr("ci-run 7"), ID: "t1"}); err != nil {
		t.Fatal(err)
	}
	e, err := q.GetEntity(bg, "t1")
	if err != nil || !e.AgentActivityAt.Equal(at(5)) || !e.AgentWaitingSince.Equal(at(4)) || *e.AgentWaitingCause != "Wait" ||
		*e.AgentWaitingOn != "ci-run 7" || !e.UpdatedAt.Equal(at(0)) {
		t.Fatalf("%+v %v", e, err)
	}
	if err := q.RecordAgentWaiting(bg, store.RecordAgentWaitingParams{AgentActivityAt: ptr(at(6)), ID: "t1"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := q.GetEntity(bg, "t1"); e.AgentWaitingSince != nil || e.AgentWaitingCause != nil || e.AgentWaitingOn != nil {
		t.Fatalf("cleared: %+v", e)
	}
}

// The sweep reads the waits that began in (after, upTo] and name nothing
// they wait on, oldest first.
func TestListAgentWaitingBetween(t *testing.T) {
	q := store.New(testkit.Database(t))
	for i, c := range []struct {
		id    string
		since int
		on    *string
	}{{"before", 1, nil}, {"edge", 2, nil}, {"in", 3, nil}, {"named", 3, ptr("release-request 4")}, {"upto", 4, nil}, {"after", 5, nil}} {
		put(t, q, item(c.id, int64(i+1), 0))
		if err := q.RecordAgentWaiting(bg, store.RecordAgentWaitingParams{AgentActivityAt: ptr(at(c.since)),
			AgentWaitingSince: ptr(at(c.since)), AgentWaitingOn: c.on, ID: c.id}); err != nil {
			t.Fatal(err)
		}
	}
	put(t, q, item("idle", 9, 0))
	rows, err := q.ListAgentWaitingBetween(bg, store.ListAgentWaitingBetweenParams{After: ptr(at(2)), UpTo: ptr(at(4))})
	if err != nil || !slices.Equal(entityIDs(rows), []string{"in", "upto"}) {
		t.Fatalf("%v %v", entityIDs(rows), err)
	}
}

// The boot sweep reads the pre-approved FLOW runs at REFINED that have
// needs, by project and number; any other row is left out.
func TestListPreApprovedAtRefinedWithNeeds(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	ids := []string{"held", "noneeds", "phase", "unapproved", "blocked", "reported", "issue", "held2"}
	for i, id := range ids {
		p := item(id, int64(10-i), 0)
		if id == "issue" {
			p.Archetype = "ISSUE"
		}
		put(t, q, p)
	}
	if _, err := pool.Exec(bg, `update entity set status = 'REFINED', dispatch_continues = true, pre_approved_by = 'dev'`); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`update entity set dispatch_continues = false where id = 'phase'`,
		`update entity set pre_approved_by = null where id = 'unapproved'`,
		`update entity set blocked = true where id = 'blocked'`,
		`update entity set status = 'REPORTED' where id = 'reported'`,
	} {
		if _, err := pool.Exec(bg, sql); err != nil {
			t.Fatal(err)
		}
	}
	put(t, q, item("other", 99, 0))
	for _, id := range ids {
		if id == "noneeds" {
			continue
		}
		if err := q.InsertNeed(bg, store.InsertNeedParams{EntityID: id, NeededEntityID: "other", Status: "DONE", CreatedAt: at(0)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := q.ListPreApprovedAtRefinedWithNeeds(bg)
	if err != nil || !slices.Equal(got, []string{"held2", "held"}) {
		t.Fatalf("%v %v", got, err)
	}
}

// The reconcile reads the VERIFIED tickets, by project and number.
// It reads an epic only when its thread holds the words it is asked with.
func TestListVerifiedToReconcile(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	for i, id := range []string{"b", "a", "epic", "marked", "open"} {
		p := item(id, int64(5-i), 0)
		if id == "epic" || id == "marked" {
			p.Archetype = "EPIC"
		}
		put(t, q, p)
	}
	if _, err := pool.Exec(bg, `update entity set status = 'VERIFIED' where id <> 'open'`); err != nil {
		t.Fatal(err)
	}
	for id, body := range map[string]string{"epic": "It failed.", "marked": "It failed. 100% again_soon."} {
		if err := q.InsertComment(bg, store.InsertCommentParams{ID: "c-" + id, EntityID: id, Body: body, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := q.ListVerifiedToReconcile(bg, "100% again_soon")
	if err != nil || !slices.Equal(entityIDs(got), []string{"marked", "a", "b"}) {
		t.Fatalf("%v %v", entityIDs(got), err)
	}
}
