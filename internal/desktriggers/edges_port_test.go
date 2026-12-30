package desktriggers_test

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// An event without a node, or of a name the source does not read, is nothing; a
// node without a name is named by its id, and a maintenance line whose until
// cannot be read is no maintenance.
func TestNodeConnectivityEdges(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	src := f.source("target-connectivity")
	const other = "0b5e0000-0000-4000-8000-000000000002"
	f.stored("w-1", "DELIVERED", "l-1", "target-connectivity", "x", "odd", "", f.now.Add(-time.Hour), nil)
	f.exec("update desk_trigger_event set item_id = $1, cause = 'maintenance until tomorrow: odd'", other)
	f.on("NodeLost", map[string]any{"nodeId": other, "lastContactAt": "2026-12-08T09:10:00Z"})
	f.on("NodeMaintenanceStarted", map[string]any{"nodeName": "nobody", "reason": "x"})
	f.on("NodeMaintenanceEnded", map[string]any{"nodeName": "nobody", "endedBy": "alice"})
	if got, err := src.Qualify(bg, f.q(), "NodeRetired", f.frame("NodeRetired", map[string]any{"nodeId": other})); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if got := f.labels(); len(got) != 2 || got[0] != other+" offline since 09:10Z" {
		t.Fatal(got)
	}
}

// Lines that carry no node id are told apart by their item: only the
// newest about each holds.
func TestNodeNewestLineByItemRef(t *testing.T) {
	f := setup(t)
	src := f.source("target-connectivity")
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	line := func(id, ref string, minute int) store.DeskTriggerEvent {
		return store.DeskTriggerEvent{ID: id, ItemRef: ref, OccurredAt: at.Add(time.Duration(minute) * time.Minute)}
	}
	got := src.Resolved(bg, "p1", []store.DeskTriggerEvent{line("a", "ws-a", 1), line("b", "ws-b", 1), line("c", "ws-a", 2)})
	if len(got) != 1 || !got["a"] {
		t.Fatal(got)
	}
}

// counting is a fake qits-release that counts its reads.
type counting struct {
	requests
	reads int
}

func (c *counting) RequestState(ctx context.Context, projectID, ref string) (*app.RequestState, error) {
	c.reads++
	return c.requests.RequestState(ctx, projectID, ref)
}

func (*counting) NeededRequest(context.Context, string) (*app.NeededRequest, error) {
	return nil, app.ErrUnknown
}

func (*counting) NeededBranch(context.Context, app.NeededBranch) (app.BranchStanding, error) {
	return app.BranchStanding{}, app.ErrUnknown
}

// Java ApprovalNeededSource.theRequirementIsReadOffARepeatsLabel and its
// fold: a line naming no requirement holds while any requirement is open; a
// line whose fold is unknown, or that names none, holds on any fold; one of
// a request with no requirement at all holds (nothing to read an answer
// from); each
// request is read once however many lines name it.
func TestApprovalNeededLinesOfEveryForm(t *testing.T) {
	f := setup(t)
	rel := &counting{requests: requests{known: map[string]*app.RequestState{}}}
	f.env.Deps.Releases = rel
	src := f.source("approval-needed")
	str := func(s string) *string { return &s }
	line := func(id, ref string, label, cause *string) store.DeskTriggerEvent {
		return store.DeskTriggerEvent{ID: id, ItemRef: ref, Label: label, Cause: cause}
	}
	rel.known["rr-open"] = &app.RequestState{State: "PENDING", MergedSha: "0ddba11",
		Requirements: []app.RequirementState{{ID: "a", Satisfied: true}, {ID: "b"}}}
	rel.known["rr-done"] = &app.RequestState{State: "PENDING", MergedSha: "0ddba11",
		Requirements: []app.RequirementState{{ID: "a", Satisfied: true}}}
	rel.known["rr-none"] = &app.RequestState{State: "FOLDED", MergedSha: "0ddba11"}
	got := src.Resolved(bg, "p1", []store.DeskTriggerEvent{
		line("1", "rr-open", str("Release qits-1"), str("fold unknown")),
		line("2", "rr-open", nil, str("comment 01234567")),
		line("3", "rr-open", str("waits on b"), str("fold 0ddba11")),
		line("4", "rr-done", str("Release qits-2"), str("fold unknown")),
		line("5", "rr-none", nil, nil),
	})
	want := map[string]bool{"1": false, "2": false, "3": false, "4": true, "5": false}
	for id, gone := range want {
		if got[id] != gone {
			t.Errorf("line %s: %v", id, got[id])
		}
	}
	if rel.reads != 3 {
		t.Fatal("each request is read once", rel.reads)
	}
}

// A failed line whose label names no state holds while the request is in
// any failed state; a stalled line with no label names no state, so it
// holds in none.
func TestFailedAndStalledLinesWithoutAState(t *testing.T) {
	f := setup(t)
	rel := &requests{known: map[string]*app.RequestState{}}
	f.env.Deps.Releases = rel
	label := "conflict with main"
	rel.known["rr-failed"] = &app.RequestState{State: "CONFLICTED", MergedSha: "c0ffee00"}
	rel.known["rr-ready"] = &app.RequestState{State: "READY", MergedSha: "c0ffee00"}
	failed := f.source("request-failed").Resolved(bg, "p1", []store.DeskTriggerEvent{
		{ID: "1", ItemRef: "rr-failed", Label: &label}, {ID: "2", ItemRef: "rr-ready", Label: &label}})
	if failed["1"] || !failed["2"] {
		t.Fatal(failed)
	}
	if got := f.source("request-stalled").Resolved(bg, "p1", []store.DeskTriggerEvent{{ID: "1", ItemRef: "rr-ready"}}); !got["1"] {
		t.Fatal(got)
	}
	if got := f.source("request-failed").Render([]store.DeskTriggerEvent{{ItemRef: "rr-failed", Label: &label}}); got[0] != "Failed: rr-failed (conflict with main)" {
		t.Fatal(got)
	}
}
