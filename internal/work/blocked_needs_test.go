package work_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

func strSlice(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		out[i], _ = v.(string)
	}
	return out
}

// TestBlockedByUnmetNeeds verifies central two-source (+ agent-waiting) block
// evaluation across every wire endpoint, signal transition, closed status,
// non-phase archetype, combined sources, unblock semantics, and queue/takeable
// behavior with IMPOSSIBLE needs.
func TestBlockedByUnmetNeeds(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	f.env.Deps.Turns = ws

	// Create a prerequisite ticket and a dependent ticket created WITH an unmet need.
	dep := f.ticket("alpha", "Prerequisite")
	dq := str(dep, "qualifiedId")
	created := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Dependent",
		"ticketType": "IMPROVEMENT", "impetus": "needs dep", "assignee": nil,
		"needs": []any{map[string]any{"item": dq, "status": "REFINED"}},
	})
	wq, wid := str(created, "qualifiedId"), f.idOf(created)
	wantReason := "Waiting on unmet needs: " + dq + " at REFINED (now REPORTED)"

	assertUnmetBlock := func(label string, m map[string]any) {
		t.Helper()
		if m["blocked"] != true || m["blockSource"] != "UNMET_NEEDS" ||
			!slices.Equal(strSlice(m, "blockSources"), []string{"UNMET_NEEDS"}) ||
			m["blockReason"] != wantReason || m["blockedBy"] != nil {
			t.Fatalf("%s: unexpected block fields: blocked=%v source=%v sources=%v reason=%v blockedBy=%v",
				label, m["blocked"], m["blockSource"], m["blockSources"], m["blockReason"], m["blockedBy"])
		}
	}

	// 1. POST /work (create)
	assertUnmetBlock("create", created)

	// 2. GET /work/{q} (detail)
	assertUnmetBlock("detail", f.must(200, "GET", "/work/"+wq, f.admin, nil))

	// 3. GET /projects/alpha/work and GET /work (list)
	for _, path := range []string{"/projects/alpha/work", "/work?project=alpha&archetype=TICKET"} {
		found := false
		for _, e := range f.must(200, "GET", path, f.admin, nil)["entities"].([]any) {
			m := e.(map[string]any)
			if str(m, "qualifiedId") == wq {
				assertUnmetBlock("list "+path, m)
				found = true
			}
		}
		if !found {
			t.Fatalf("%s did not return %s", path, wq)
		}
	}

	// 4. POST /work/{q}/status (move) keeps blocked: true while unmet needs remain
	f.must(200, "PATCH", "/work/"+wq, f.admin, map[string]any{"acceptanceCriteria": []string{"works"}})
	moved := f.must(200, "POST", "/work/"+wq+"/status", f.admin, map[string]any{"target": "REFINED"})
	if moved["status"] != "REFINED" {
		t.Fatalf("status: %v", moved["status"])
	}
	assertUnmetBlock("move", moved)

	// 5. PUT /work/{q} and POST /work/transition
	put := f.must(200, "PUT", "/work/"+wq, f.admin, map[string]any{
		"archetype": "TICKET", "title": "Dependent updated", "status": "REFINED",
		"ticketType": "IMPROVEMENT", "impetus": "needs dep", "acceptanceCriteria": []string{"works"},
	})
	assertUnmetBlock("put", put)
	tr := f.must(200, "POST", "/work/transition", f.admin, map[string]any{
		wq: map[string]any{
			"archetype": "TICKET", "title": "Dependent again", "status": "REFINED",
			"ticketType": "IMPROVEMENT", "impetus": "needs dep", "acceptanceCriteria": []string{"works"},
		},
	})
	assertUnmetBlock("transition", tr[wq].(map[string]any))

	// 6. Combined sources: EXPLICIT + UNMET_NEEDS, and EXPLICIT + AGENT_WAITING + UNMET_NEEDS.
	// Move back to REPORTED so explicit block is allowed (phase status).
	f.must(200, "POST", "/work/"+wq+"/status", f.admin, map[string]any{"target": "REPORTED"})
	sigBefore := len(ws.Signals())
	blk := f.must(200, "POST", "/work/"+wq+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "Waiting for vendor"})["block"].(map[string]any)
	if blk["blocked"] != true || blk["blockSource"] != "EXPLICIT" ||
		!slices.Equal(strSlice(blk, "blockSources"), []string{"EXPLICIT", "UNMET_NEEDS"}) ||
		blk["blockReason"] != "Waiting for vendor" || blk["blockedBy"] != "dev" {
		t.Fatalf("explicit+unmet block: %v", blk)
	}
	// Source transitioned UNMET_NEEDS -> EXPLICIT, so agent is signalled.
	if sig := ws.Signals(); len(sig) != sigBefore+1 || !sig[len(sig)-1].Blocked || *sig[len(sig)-1].BlockSource != "EXPLICIT" {
		t.Fatalf("signal on UNMET_NEEDS->EXPLICIT: %+v", sig)
	}

	// Add AGENT_WAITING past debounce -> EXPLICIT + AGENT_WAITING + UNMET_NEEDS.
	f.set(wid, "agent_waiting_since", time.Now().Add(-time.Hour))
	allThree := f.must(200, "GET", "/work/"+wq, f.admin, nil)
	if allThree["blocked"] != true || allThree["blockSource"] != "BOTH" ||
		!slices.Equal(strSlice(allThree, "blockSources"), []string{"EXPLICIT", "AGENT_WAITING", "UNMET_NEEDS"}) ||
		allThree["blockReason"] != "Waiting for vendor" || allThree["blockedBy"] != "dev" {
		t.Fatalf("all three sources: %v", allThree)
	}

	// 7. Unblock clears EXPLICIT + AGENT_WAITING, leaves needs intact, returns UNMET_NEEDS, and signals agent.
	sigBefore = len(ws.Signals())
	unblk := f.must(200, "POST", "/work/"+wq+"/blocked", f.admin, map[string]any{"blocked": false})["block"].(map[string]any)
	assertUnmetBlock("unblock with unmet needs", unblk)
	if sig := ws.Signals(); len(sig) != sigBefore+1 || !sig[len(sig)-1].Blocked || *sig[len(sig)-1].BlockSource != "UNMET_NEEDS" || sig[len(sig)-1].BlockedBy != nil {
		t.Fatalf("signal on BOTH->UNMET_NEEDS: %+v", sig)
	}

	// 8. Meeting the needed item transitions waiter back to blocked=false and signals its agent.
	f.must(200, "PATCH", "/work/"+dq, f.admin, map[string]any{"acceptanceCriteria": []string{"dep ok"}})
	sigBefore = len(ws.Signals())
	f.must(200, "POST", "/work/"+dq+"/status", f.admin, map[string]any{"target": "REFINED"})
	afterMet := f.must(200, "GET", "/work/"+wq, f.admin, nil)
	if afterMet["blocked"] != false || afterMet["blockSource"] != nil || afterMet["blockSources"] != nil || afterMet["blockReason"] != nil {
		t.Fatalf("after need met: %v", afterMet)
	}
	// Check waiter got an unblocked signal.
	sawWaiterUnblocked := false
	for _, s := range ws.Signals()[sigBefore:] {
		if s.WorkID == wid && !s.Blocked && s.BlockSource == nil {
			sawWaiterUnblocked = true
		}
	}
	if !sawWaiterUnblocked {
		t.Fatalf("expected unblocked signal for waiter %s, got %+v", wid, ws.Signals()[sigBefore:])
	}

	// Moving dep back to REPORTED re-opens the need and re-blocks waiter + signals agent.
	sigBefore = len(ws.Signals())
	f.must(200, "POST", "/work/"+dq+"/status", f.admin, map[string]any{"target": "REPORTED"})
	assertUnmetBlock("after need reopened", f.must(200, "GET", "/work/"+wq, f.admin, nil))
	sawWaiterReblocked := false
	for _, s := range ws.Signals()[sigBefore:] {
		if s.WorkID == wid && s.Blocked && s.BlockSource != nil && *s.BlockSource == "UNMET_NEEDS" {
			sawWaiterReblocked = true
		}
	}
	if !sawWaiterReblocked {
		t.Fatalf("expected UNMET_NEEDS signal for waiter %s, got %+v", wid, ws.Signals()[sigBefore:])
	}

	// 9. Clearing needs via PATCH unblocks and signals agent.
	sigBefore = len(ws.Signals())
	patched := f.must(200, "PATCH", "/work/"+wq, f.admin, map[string]any{"needs": []any{}})
	if patched["blocked"] != false || patched["blockSource"] != nil || patched["blockSources"] != nil {
		t.Fatalf("after clearing needs: %v", patched)
	}
	if sig := ws.Signals(); len(sig) != sigBefore+1 || sig[len(sig)-1].WorkID != wid || sig[len(sig)-1].Blocked || sig[len(sig)-1].BlockSource != nil {
		t.Fatalf("signal after clearing needs: %+v", sig[sigBefore:])
	}

	// 10. IMPOSSIBLE need still sets blocked: true (UNMET_NEEDS) on wire, while keeping item takeable (?unassigned=true).
	f.must(200, "PATCH", "/work/"+wq, f.admin, map[string]any{"needs": []any{map[string]any{"item": dq, "status": "DONE"}}})
	f.must(200, "POST", "/work/"+dq+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
	imp := f.must(200, "GET", "/work/"+wq, f.admin, nil)
	if imp["blocked"] != true || imp["blockSource"] != "UNMET_NEEDS" ||
		!slices.Equal(strSlice(imp, "blockSources"), []string{"UNMET_NEEDS"}) ||
		!strings.Contains(str(imp, "blockReason"), "it can no longer be met") {
		t.Fatalf("impossible need wire: %v", imp)
	}
	// ?unassigned=true must still include wq because IMPOSSIBLE need does not hold it out of takeable/queue.
	unassigned := f.must(200, "GET", "/projects/alpha/work?unassigned=true", f.admin, nil)["entities"].([]any)
	foundTakeable := false
	for _, e := range unassigned {
		if str(e.(map[string]any), "qualifiedId") == wq {
			foundTakeable = true
		}
	}
	if !foundTakeable {
		t.Fatalf("item %s with only IMPOSSIBLE need should remain takeable in ?unassigned=true", wq)
	}

	// 11. Closed items (DROPPED and DONE) with unmet needs are NOT blocked.
	dropped := f.must(200, "POST", "/work/"+wq+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
	if dropped["blocked"] != false || dropped["blockSource"] != nil || dropped["blockSources"] != nil {
		t.Fatalf("dropped item with unmet need should not be blocked: %v", dropped)
	}
	if got := f.must(200, "GET", "/work/"+wq, f.admin, nil); got["blocked"] != false || got["blockSource"] != nil {
		t.Fatalf("GET dropped item with unmet need: %v", got)
	}
	f.set(wid, "status", "DONE")
	if got := f.must(200, "GET", "/work/"+wq, f.admin, nil); got["blocked"] != false || got["blockSource"] != nil || got["blockSources"] != nil {
		t.Fatalf("GET done item with unmet need: %v", got)
	}

	// 12. Non-phase archetypes (FEATURE, TASK, ISSUE) keep omitting blocked even with unmet needs.
	ep := f.epic("alpha", "Plan")
	feat := f.child(str(ep, "qualifiedId"), "Piece", nil)
	fq := str(feat, "qualifiedId")
	task := f.child(fq, "Step", map[string]any{"repositoryId": f.repoA})
	tq := str(task, "qualifiedId")
	dep2 := f.ticket("alpha", "Other dep")
	d2q := str(dep2, "qualifiedId")
	f.must(200, "PATCH", "/work/"+fq, f.admin, map[string]any{"needs": []any{map[string]any{"item": d2q, "status": "DONE"}}})
	f.must(200, "PATCH", "/work/"+tq, f.admin, map[string]any{"needs": []any{map[string]any{"item": d2q, "status": "DONE"}}})
	for _, q := range []string{fq, tq} {
		got := f.must(200, "GET", "/work/"+q, f.admin, nil)
		if _, has := got["blocked"]; has {
			t.Fatalf("%s must omit blocked: %v", q, got)
		}
		if _, has := got["blockSource"]; has {
			t.Fatalf("%s must omit blockSource: %v", q, got)
		}
	}
	// Children endpoint also omits blocked on FEATURE/TASK.
	kids := f.must(200, "GET", "/work/"+str(ep, "qualifiedId")+"/children", f.admin, nil)["children"].([]any)
	if len(kids) != 1 {
		t.Fatalf("children: %v", kids)
	}
	if _, has := kids[0].(map[string]any)["blocked"]; has {
		t.Fatalf("children feature must omit blocked: %v", kids[0])
	}
	issue := f.must(201, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "title": "Note", "description": "d", "project": "alpha"})
	if _, has := issue["blocked"]; has {
		t.Fatalf("issue must omit blocked: %v", issue)
	}

	// 13. Desk BlockedWork only reports explicit manual blocks, not UNMET_NEEDS.
	dep3 := f.ticket("alpha", "Dep3")
	d3q := str(dep3, "qualifiedId")
	onlyNeeds := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Only needs",
		"ticketType": "IMPROVEMENT", "impetus": "needs dep3",
		"needs": []any{map[string]any{"item": d3q, "status": "DONE"}},
	})
	if onlyNeeds["blocked"] != true || onlyNeeds["blockSource"] != "UNMET_NEEDS" {
		t.Fatalf("onlyNeeds: %v", onlyNeeds)
	}
	deskBlocked, err := (work.Service{D: f.env.Deps}).BlockedWork(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(deskBlocked) != 0 {
		t.Fatalf("desk BlockedWork should ignore UNMET_NEEDS, got %+v", deskBlocked)
	}
}

// TestOrphanedWorkWithUnmetNeeds verifies GET /projects/{p}/work/orphaned
// exposes blocked, blockSource, blockSources, and blockReason from unmet needs.
func TestOrphanedWorkWithUnmetNeeds(t *testing.T) {
	o := orphans(t)
	dep := o.ticket("alpha", "Dep")
	dq := str(dep, "qualifiedId")
	tk := o.must(201, "POST", "/work", o.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Orphaned needy",
		"ticketType": "IMPROVEMENT", "impetus": "needs dep",
		"needs": []any{map[string]any{"item": dq, "status": "DONE"}},
	})
	q := str(tk, "qualifiedId")
	o.give(q, "dana")
	o.h.RemoveUser("dana") // dana is now gone -> orphaned

	got := o.must(200, "GET", "/projects/alpha/work/orphaned", o.admin, nil)["entities"].([]any)
	if len(got) != 1 {
		t.Fatalf("orphaned: %v", got)
	}
	m := got[0].(map[string]any)
	if m["blocked"] != true || m["blockSource"] != "UNMET_NEEDS" ||
		!slices.Equal(strSlice(m, "blockSources"), []string{"UNMET_NEEDS"}) ||
		m["blockReason"] != "Waiting on unmet needs: "+dq+" at DONE (now REPORTED)" {
		t.Fatalf("orphaned unmet block: %v", m)
	}
}

// TestOutsideNeedSettleSignalsAgent verifies that when an outside need settles
// to MET and clears the last unmet need, the item's agent is signalled with
// blocked: false.
func TestOutsideNeedSettleSignalsAgent(t *testing.T) {
	f, ws, rel := dispatching(t)
	rel.stands("alpha-rr-1", app.NeededRequest{State: "BUILDING"})

	tk := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Waits on RR",
		"ticketType": "IMPROVEMENT", "impetus": "waits",
		"needs": []any{map[string]any{"releaseRequest": "alpha-rr-1"}},
	})
	q, id := str(tk, "qualifiedId"), f.idOf(tk)
	if tk["blocked"] != true || tk["blockSource"] != "UNMET_NEEDS" {
		t.Fatalf("expected UNMET_NEEDS on create: %v", tk)
	}

	rel.stands("alpha-rr-1", app.NeededRequest{State: "FINALIZED"})
	sigBefore := len(ws.Signals())
	if ok := (work.Service{D: f.env.Deps}).SweepNeeds(context.Background()); !ok {
		t.Fatal("SweepNeeds failed")
	}
	after := f.must(200, "GET", "/work/"+q, f.admin, nil)
	if after["blocked"] != false || after["blockSource"] != nil || after["blockSources"] != nil {
		t.Fatalf("after RR finalized: %v", after)
	}
	if sig := ws.Signals(); len(sig) != sigBefore+1 || sig[len(sig)-1].WorkID != id || sig[len(sig)-1].Blocked || sig[len(sig)-1].BlockSource != nil {
		t.Fatalf("expected unblocked signal after settle: %+v", sig[sigBefore:])
	}
}
