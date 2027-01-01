package work_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestRefinerAssigneeMatchesDesk(t *testing.T) {
	if work.RefinerAssignee != desk.Refiner.Name {
		t.Fatalf("work.RefinerAssignee = %q, want desk.Refiner.Name = %q", work.RefinerAssignee, desk.Refiner.Name)
	}
}

func TestAutoAssignRefinerOnCreate(t *testing.T) {
	f := setup(t)
	// No live refiner agent exists in Assignees; auto-assign still succeeds.
	f.env.Bus.Reset()
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Auto-assigned epic",
	})
	if str(epic, "assignee") != work.RefinerAssignee || epic["assigneeType"] != nil || epic["assigneeId"] != nil {
		t.Fatalf("epic assignee: %v", epic)
	}
	if claimed := f.row(f.idOf(epic), "assignee_claimed"); claimed != true {
		t.Fatalf("epic assignee_claimed = %v, want true", claimed)
	}
	if got := f.env.Bus.Names(); len(got) != 2 || got[0] != "EntityAssigned" || got[1] != "EntityCreated" {
		t.Fatalf("epic create events: %v", got)
	}

	// Improvement ticket without assignee fields auto-assigns to refiner.
	imp := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Auto-assigned improvement",
		"ticketType": "IMPROVEMENT", "impetus": "make it better",
	})
	if str(imp, "assignee") != work.RefinerAssignee || imp["assigneeType"] != nil || imp["assigneeId"] != nil {
		t.Fatalf("improvement assignee: %v", imp)
	}

	// Explicit assignee: null opts out for both EPIC and IMPROVEMENT.
	optOutEpic := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Unassigned epic", "assignee": nil,
	})
	if optOutEpic["assignee"] != nil {
		t.Fatalf("explicit null epic assignee: %v", optOutEpic["assignee"])
	}
	optOutImp := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Unassigned improvement",
		"ticketType": "IMPROVEMENT", "impetus": "make it better", "assignee": nil,
	})
	if optOutImp["assignee"] != nil {
		t.Fatalf("explicit null improvement assignee: %v", optOutImp["assignee"])
	}

	// Explicit assignee on EPIC / IMPROVEMENT assigns to that holder.
	explicit := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Owned improvement",
		"ticketType": "IMPROVEMENT", "impetus": "why", "assignee": "dev",
	})
	if str(explicit, "assignee") != "dev" {
		t.Fatalf("explicit assignee: %v", explicit["assignee"])
	}

	// BUG, MAINTENANCE, FEATURE, TASK, ISSUE stay unassigned by default.
	bug := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Bug", "ticketType": "BUG", "impetus": "broken",
	})
	maint := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Maint", "ticketType": "MAINTENANCE", "impetus": "tidy",
	})
	feat := f.child(str(epic, "qualifiedId"), "Feature", nil)
	task := f.child(str(feat, "qualifiedId"), "Task", map[string]any{"repositoryId": f.repoA})
	deskTok := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", deskTok, map[string]any{
		"archetype": "ISSUE", "project": "alpha", "title": "Issue", "description": "needs a person",
	})
	for name, item := range map[string]map[string]any{
		"bug": bug, "maint": maint, "feature": feat, "task": task, "issue": issue,
	} {
		if item["assignee"] != nil {
			t.Fatalf("%s unexpectedly assigned: %v", name, item["assignee"])
		}
	}

	// List query used by Capture dock Work popover returns only active refiner items.
	listed := f.must(200, "GET", "/projects/alpha/work?assignee="+work.RefinerAssignee+"&active=true", f.admin, nil)
	var gotIDs []string
	for _, raw := range listed["entities"].([]any) {
		gotIDs = append(gotIDs, str(raw.(map[string]any), "qualifiedId"))
	}
	want(t, strings.Join(gotIDs, ","), str(epic, "qualifiedId")+","+str(imp, "qualifiedId"))
}

func TestAcceptanceCriteriaOptionalForBugAndMaintenance(t *testing.T) {
	f := setup(t)
	for _, tt := range []string{"BUG", "MAINTENANCE"} {
		tk := f.must(201, "POST", "/work", f.admin, map[string]any{
			"archetype": "TICKET", "project": "alpha", "title": tt + " without AC",
			"ticketType": tt, "impetus": "reason",
		})
		q := str(tk, "qualifiedId")
		f.move(200, q, f.admin, target("REFINED"))
		f.move(200, q, f.admin, target("READY_FOR_DEV"))
		if f.status(q) != "READY_FOR_DEV" {
			t.Fatalf("%s ticket status = %s, want READY_FOR_DEV", tt, f.status(q))
		}
	}

	// EPIC and IMPROVEMENT still require acceptance criteria.
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Epic without AC", "assignee": nil,
	})
	eq := str(epic, "qualifiedId")
	code, body := f.call("POST", "/work/"+eq+"/status", f.admin, target("REFINED"))
	if code != 409 || !strings.Contains(str(body, "message"), "ACCEPTANCE_CRITERIA") {
		t.Fatalf("epic REPORTED->REFINED without AC: %d %v", code, body)
	}

	imp := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Imp without AC",
		"ticketType": "IMPROVEMENT", "impetus": "reason", "assignee": nil,
	})
	iq := str(imp, "qualifiedId")
	code, body = f.call("POST", "/work/"+iq+"/status", f.admin, target("REFINED"))
	if code != 409 || !strings.Contains(str(body, "message"), "ACCEPTANCE_CRITERIA") {
		t.Fatalf("improvement REPORTED->REFINED without AC: %d %v", code, body)
	}
}

func TestRefinerNoStartRefinedAutoAdvance(t *testing.T) {
	f, _, _ := dispatching(t)
	f.platformProject()
	f.delivery("p-qits", true, true)
	f.delivery(f.alpha, true, true)

	// 1. Pre-approved refiner item moved REPORTED -> REFINED does NOT auto-advance.
	imp := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Refiner held",
		"ticketType": "IMPROVEMENT", "impetus": "i", "acceptanceCriteria": []string{"AC 1"},
	})
	iq, iid := str(imp, "qualifiedId"), f.idOf(imp)
	f.set(iid, "pre_approved_by", "delivery desk (start-refined, .config/qits/project.yml)")
	f.move(200, iq, f.admin, target("REFINED"))
	if f.status(iq) != "REFINED" {
		t.Fatalf("refiner item auto-advanced on REPORTED->REFINED: %s", f.status(iq))
	}

	// 2. ResumeHeld skips pre-approved refiner items when needs are cleared.
	other := f.ticket("alpha", "Needed")
	f.must(200, "PATCH", "/work/"+iq, f.admin, map[string]any{
		"needs": []map[string]any{{"item": str(other, "qualifiedId"), "status": "DONE"}},
	})
	f.must(200, "PATCH", "/work/"+iq, f.admin, map[string]any{"needs": []map[string]any{}})
	if f.status(iq) != "REFINED" {
		t.Fatalf("refiner item auto-advanced on resumeHeld: %s", f.status(iq))
	}

	// 3. Delivery desk under start_refined is refused scheduling a refiner item.
	deskTok := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	code, body := f.call("POST", "/work/"+iq+"/status", deskTok, target("READY_FOR_DEV"))
	if code != 409 || !strings.Contains(str(body, "message"), "PERSON_APPROVAL") || !strings.Contains(str(body, "message"), work.RefinerAssignee) {
		t.Fatalf("desk scheduling refiner item: %d %v", code, body)
	}

	// Also when refiner is stored with assigneeType = AGENT and a UUID.
	refID := testkit.HolderID("refiner")
	if _, err := f.env.Deps.DB.Exec(context.Background(),
		"update entity set assignee_type = 'AGENT', assignee_id = $2 where id = $1", iid, refID); err != nil {
		t.Fatal(err)
	}
	code, body = f.call("POST", "/work/"+iq+"/status", deskTok, target("READY_FOR_DEV"))
	if code != 409 || !strings.Contains(str(body, "message"), "PERSON_APPROVAL") {
		t.Fatalf("desk scheduling agent-id refiner item: %d %v", code, body)
	}

	// 4. Existing worker scheduling flow stays intact under platform start_refined.
	h := f.holders()
	workerID := testkit.HolderID("worker-1")
	h.AddAgent(workspaces.LiveAgent{AgentID: workerID, Name: "worker-1", Kind: workspaces.KindWorker})
	workerTok := f.env.Idp.MintClaims(t, map[string]any{
		"context_kind": "workspace", "agent": workerID, "sub": "tok-workspace-agent-worker1",
	}, "qits:agent")
	wtk := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Worker ticket",
		"ticketType": "IMPROVEMENT", "impetus": "i", "assignee": "worker-1",
		"acceptanceCriteria": []string{"AC 1"},
	})
	wq := str(wtk, "qualifiedId")
	f.move(200, wq, workerTok, target("REFINED"))
	f.move(200, wq, workerTok, target("READY_FOR_DEV"))
	if f.status(wq) != "READY_FOR_DEV" {
		t.Fatalf("worker flow broken: status = %s", f.status(wq))
	}
}

func TestRefinerAtomicUnassignToReadyForDev(t *testing.T) {
	f := setup(t)
	// Seed an idea linked to an epic so we verify ideas.Recompute runs too.
	f.idea("idea-ref", f.alpha, 1)

	// 1. Missing ACs on IMPROVEMENT ticket -> 409 Conflict with zero DB writes.
	imp := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Needs AC",
		"ticketType": "IMPROVEMENT", "impetus": "i",
	})
	iq, iid := str(imp, "qualifiedId"), f.idOf(imp)

	// Optimistic concurrency still enforced.
	code, body := f.call("PATCH", "/work/"+iq, f.admin, map[string]any{"assignee": nil})
	if code != 409 || str(body, "error") != work.AssigneeHeld {
		t.Fatalf("missing expectedAssignee: %d %v", code, body)
	}
	code, body = f.call("PATCH", "/work/"+iq, f.admin, map[string]any{"assignee": nil, "expectedAssignee": "someone-else"})
	if code != 409 || str(body, "error") != work.AssigneeChanged {
		t.Fatalf("mismatched expectedAssignee: %d %v", code, body)
	}

	// Missing AC refusal format & zero DB writes.
	wantAC := "Ticket " + iq + " cannot move to READY_FOR_DEV: ACCEPTANCE_CRITERIA: it has no acceptance criteria — write them first" +
		" (acceptanceCriteria: the qits MCP server's work_update, qits work update or PATCH /work/{qualifiedId})"
	f.refused(409, wantAC, "PATCH", "/work/"+iq, f.admin, map[string]any{
		"assignee": nil, "expectedAssignee": work.RefinerAssignee, "title": "Should not save",
	})
	got := f.must(200, "GET", "/work/"+iq, f.admin, nil)
	if str(got, "assignee") != work.RefinerAssignee || str(got, "status") != "REPORTED" || str(got, "title") != "Needs AC" {
		t.Fatalf("409 mutated row: %v", got)
	}

	// Plain machine token & desk under start_refined are refused PERSON_APPROVAL with zero DB writes.
	f.delivery(f.alpha, true, true)
	agentTok := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "sub": "tok-machine"}, "qits:agent")
	deskTok := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "sub": "tok-desk"}, "qits:desk", "qits:agent")
	for name, tok := range map[string]string{"agent": agentTok, "desk": deskTok} {
		code, body := f.call("PATCH", "/work/"+iq, tok, map[string]any{
			"assignee": nil, "expectedAssignee": work.RefinerAssignee, "acceptanceCriteria": []string{"AC 1"},
		})
		if code != 409 || !strings.Contains(str(body, "message"), "PERSON_APPROVAL") {
			t.Fatalf("%s unassign refiner: %d %v", name, code, body)
		}
		if f.status(iq) != "REPORTED" {
			t.Fatalf("%s 409 mutated status: %s", name, f.status(iq))
		}
	}

	// PUT /work/{id} and POST /work/transition refuse clearing refiner while REPORTED or REFINED.
	code, body = f.call("PUT", "/work/"+iq+overwrite, f.admin, map[string]any{
		"archetype": "TICKET", "title": "Needs AC", "ticketType": "IMPROVEMENT", "impetus": "i", "status": "REPORTED",
	})
	if code != 409 || !strings.Contains(str(body, "message"), "PATCH /projects/api/work/{qualifiedId}") {
		t.Fatalf("PUT clearing refiner: %d %v", code, body)
	}
	code, body = f.call("POST", "/work/transition"+overwrite, f.admin, map[string]any{
		iq: map[string]any{"archetype": "TICKET", "title": "Needs AC", "ticketType": "IMPROVEMENT", "impetus": "i", "status": "REPORTED"},
	})
	if code != 409 || !strings.Contains(str(body, "message"), "PATCH /projects/api/work/{qualifiedId}") {
		t.Fatalf("POST /transition clearing refiner: %d %v", code, body)
	}
	// Restating assignee: refiner on PUT succeeds without pinning an agent UUID.
	f.must(200, "PUT", "/work/"+iq, f.admin, map[string]any{
		"archetype": "TICKET", "title": "Still refiner", "ticketType": "IMPROVEMENT", "impetus": "i",
		"status": "REPORTED", "assignee": work.RefinerAssignee,
	})

	// 2. Combined patch supplying acceptanceCriteria + assignee: null atomically moves REPORTED -> READY_FOR_DEV,
	// clears block & pre_approved_by, emits EntityBlockChanged, EntityTransitioned, WorkNeedMet, EntityAssigned,
	// and does NOT stamp returned_at.
	waiter := f.ticket("alpha", "Waits on imp")
	f.must(200, "PATCH", "/work/"+str(waiter, "qualifiedId"), f.admin, map[string]any{
		"needs": []map[string]any{{"item": iq, "status": "READY_FOR_DEV"}},
	})
	f.must(200, "POST", "/work/"+iq+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "waiting on owner"})
	f.set(iid, "pre_approved_by", "dana")
	// Store as AGENT row with UUID to verify both row shapes clear without setting returned_at.
	refID := testkit.HolderID("refiner")
	if _, err := f.env.Deps.DB.Exec(context.Background(),
		"update entity set assignee_type = 'AGENT', assignee_id = $2 where id = $1", iid, refID); err != nil {
		t.Fatal(err)
	}
	f.env.Bus.Reset()
	released := f.must(200, "PATCH", "/work/"+iq, f.admin, map[string]any{
		"assignee": nil, "expectedAssignee": work.RefinerAssignee, "acceptanceCriteria": []string{"AC 1"},
	})
	if str(released, "status") != "READY_FOR_DEV" || released["assignee"] != nil || released["blocked"] != false {
		t.Fatalf("released ticket: %v", released)
	}
	if f.row(iid, "returned_at") != nil || f.row(iid, "pre_approved_by") != nil {
		t.Fatalf("returned_at=%v pre_approved_by=%v, want both nil", f.row(iid, "returned_at"), f.row(iid, "pre_approved_by"))
	}
	names := f.env.Bus.Names()
	for _, wantEv := range []string{"EntityBlockChanged", "EntityTransitioned", "WorkNeedMet", "EntityAssigned"} {
		if !strings.Contains(strings.Join(names, ","), wantEv) {
			t.Fatalf("missing event %s in %v", wantEv, names)
		}
	}

	// 3. BUG ticket assigned to refiner releases to READY_FOR_DEV without acceptanceCriteria (by admin agent too).
	bug := f.ticket("alpha", "Bug in refiner")
	bq, bid := str(bug, "qualifiedId"), f.idOf(bug)
	f.set(bid, "assignee", work.RefinerAssignee)
	adminAgent := f.env.Idp.Mint(t, "qits:agent", "qits:admin-agent")
	gotBug := f.must(200, "PATCH", "/work/"+bq, adminAgent, map[string]any{
		"assignee": nil, "expectedAssignee": work.RefinerAssignee,
	})
	if str(gotBug, "status") != "READY_FOR_DEV" || gotBug["assignee"] != nil {
		t.Fatalf("bug release: %v", gotBug)
	}

	// 4. EPIC with REPORTED, REFINED, and DROPPED descendants carries REPORTED and REFINED to READY_FOR_DEV.
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Refiner epic",
		"acceptanceCriteria": []string{"Epic AC"}, "inspiredBy": "idea-ref",
	})
	eq := str(epic, "qualifiedId")
	feat1 := f.child(eq, "Feat 1", nil)
	task1 := f.child(str(feat1, "qualifiedId"), "Task 1", map[string]any{"repositoryId": f.repoA})
	feat2 := f.child(eq, "Feat 2", nil)
	task2 := f.child(str(feat2, "qualifiedId"), "Task 2", map[string]any{"repositoryId": f.repoA})
	f.move(200, eq, f.admin, target("REFINED"))
	// Move task1 back to REPORTED and drop task2 to verify mixed descendant statuses.
	f.move(200, str(task1, "qualifiedId"), f.admin, target("REPORTED"))
	f.move(200, str(task2, "qualifiedId"), f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})

	f.env.Bus.Reset()
	relEpic := f.must(200, "PATCH", "/work/"+eq, f.admin, map[string]any{
		"assignee": nil, "expectedAssignee": work.RefinerAssignee,
	})
	if str(relEpic, "status") != "READY_FOR_DEV" || relEpic["assignee"] != nil {
		t.Fatalf("released epic: %v", relEpic)
	}
	for _, q := range []string{str(feat1, "qualifiedId"), str(task1, "qualifiedId"), str(feat2, "qualifiedId")} {
		if f.status(q) != "READY_FOR_DEV" {
			t.Fatalf("descendant %s status = %s, want READY_FOR_DEV", q, f.status(q))
		}
	}
	if f.status(str(task2, "qualifiedId")) != "DROPPED" {
		t.Fatalf("dropped descendant changed status to %s", f.status(str(task2, "qualifiedId")))
	}
	// Verify EntityTransitioned carried the epic + 3 descendants.
	var movedCount int
	for _, ev := range f.env.Bus.Events {
		if ev.Name == "EntityTransitioned" {
			var p struct{ Entities []map[string]any }
			raw, _ := json.Marshal(ev.Payload)
			_ = json.Unmarshal(raw, &p)
			movedCount += len(p.Entities)
		}
	}
	if movedCount != 4 {
		t.Fatalf("EntityTransitioned count = %d, want 4 (epic + 3 descendants)", movedCount)
	}

	// 5. Reassigning from refiner to another holder stays at REPORTED without forcing READY_FOR_DEV.
	reassigned := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Reassign me",
		"ticketType": "IMPROVEMENT", "impetus": "i", "acceptanceCriteria": []string{"AC"},
	})
	rq := str(reassigned, "qualifiedId")
	gotRe := f.must(200, "PATCH", "/work/"+rq, f.admin, map[string]any{
		"assignee": "dev", "expectedAssignee": work.RefinerAssignee,
	})
	if str(gotRe, "assignee") != "dev" || str(gotRe, "status") != "REPORTED" {
		t.Fatalf("reassigned item: %v", gotRe)
	}

	// 6. Dropping a refiner-assigned item via POST /status stays allowed.
	dropped := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Drop me",
		"ticketType": "IMPROVEMENT", "impetus": "i",
	})
	dq := str(dropped, "qualifiedId")
	f.move(200, dq, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if f.status(dq) != "DROPPED" {
		t.Fatalf("dropped status: %s", f.status(dq))
	}

	// 7. Clearing refiner when status is already READY_FOR_DEV+ only clears assignee.
	later := f.ticket("alpha", "Already implementing")
	lq, lid := str(later, "qualifiedId"), f.idOf(later)
	f.set(lid, "status", "IMPLEMENTING")
	f.set(lid, "assignee", work.RefinerAssignee)
	gotLater := f.must(200, "PATCH", "/work/"+lq, f.admin, map[string]any{
		"assignee": nil, "expectedAssignee": work.RefinerAssignee,
	})
	if str(gotLater, "status") != "IMPLEMENTING" || gotLater["assignee"] != nil {
		t.Fatalf("clearing refiner at IMPLEMENTING: %v", gotLater)
	}
}

func TestRefinerExcludedFromQueueOrphansIdentifyEndedAndLoads(t *testing.T) {
	// 1. Queue excludes refiner items (both name-only and AGENT-typed) from inWork, free/dispatch, and lost.
	u := queue(t, apigen.WorkQueueModeDry)
	id := func(q string) string { return u.idOf(map[string]any{"qualifiedId": q}) }
	bug := u.item("alpha", "Real bug", "")
	refNameOnly := str(u.must(201, "POST", "/work", u.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Refiner name-only",
		"ticketType": "IMPROVEMENT", "impetus": "i",
	}), "qualifiedId")
	refAgent := str(u.must(201, "POST", "/work", u.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Refiner agent-id",
	}), "qualifiedId")
	refAgentID := testkit.HolderID("refiner")
	u.store(id(refAgent), work.RefinerAssignee, "AGENT", refAgentID)
	u.pass()
	// Only the real bug is in queue items; neither refiner item is dispatched, inWork, or lost.
	want(t, u.named("items"), bug)
	want(t, u.named("next"), "")
	want(t, u.named("heldUp"), "")
	if str(u.must(200, "GET", "/work/"+refNameOnly, u.admin, nil), "assignee") != work.RefinerAssignee ||
		str(u.must(200, "GET", "/work/"+refAgent, u.admin, nil), "assignee") != work.RefinerAssignee {
		t.Fatal("queue altered refiner items")
	}

	// 2. Orphans, WithoutHolder, IdentifyHolders, EndedAgentsListener, and WorkLoads all exclude refiner.
	o := orphans(t)
	o.h.AddAgents(work.RefinerAssignee, "worker-a")
	o.h.AddUser(work.RefinerAssignee) // A USER named "refiner" must still be counted in loads.

	ref1 := str(o.must(201, "POST", "/work", o.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Name-only refiner epic",
	}), "qualifiedId")
	ref2 := str(o.must(201, "POST", "/work", o.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Agent-id refiner ticket",
		"ticketType": "IMPROVEMENT", "impetus": "i",
	}), "qualifiedId")
	ref2ID := o.idOf(o.must(200, "GET", "/work/"+ref2, o.admin, nil))
	refUUID := testkit.HolderID(work.RefinerAssignee)
	if _, err := o.env.Deps.DB.Exec(context.Background(),
		"update entity set assignee_type = 'AGENT', assignee_id = $2 where id = $1", ref2ID, refUUID); err != nil {
		t.Fatal(err)
	}
	workerItem := o.item("alpha", "Worker item", "worker-a")
	userRefItem := o.item("alpha", "User named refiner item", "user:"+work.RefinerAssignee)

	// IdentifyHolders skips refiner name-only rows (never pins ephemeral UUID).
	svc := work.Service{D: o.env.Deps}
	svc.IdentifyHolders(context.Background(), time.Millisecond)
	if got := o.must(200, "GET", "/work/"+ref1, o.admin, nil); got["assigneeId"] != nil || got["assigneeType"] != nil {
		t.Fatalf("IdentifyHolders pinned refiner item: %v", got)
	}

	// GET /work/loads excludes refiner AGENT rows, keeps USER rows and other AGENT rows.
	loads := o.must(200, "GET", "/work/loads", o.admin, nil)
	holders := loads["holders"].([]any)
	seen := map[string]int{}
	for _, raw := range holders {
		h := raw.(map[string]any)
		seen[str(h, "assigneeType")+":"+str(h, "assigneeId")] = int(h["openItems"].(float64))
	}
	if _, found := seen["AGENT:"+refUUID]; found {
		t.Fatalf("refiner agent counted in /work/loads: %v", seen)
	}
	if seen["AGENT:"+testkit.HolderID("worker-a")] != 1 || seen["USER:"+testkit.HolderID("user "+work.RefinerAssignee)] != 1 {
		// Check exact user id stored on userRefItem.
		uid := str(o.must(200, "GET", "/work/"+userRefItem, o.admin, nil), "assigneeId")
		if seen["AGENT:"+testkit.HolderID("worker-a")] != 1 || seen["USER:"+uid] != 1 {
			t.Fatalf("unexpected /work/loads: %v (worker=%s user=%s)", seen, testkit.HolderID("worker-a"), uid)
		}
	}
	_ = workerItem

	// AgentRemoved (DISCARDED) for refiner does NOT unassign ref2.
	o.removed(work.RefinerAssignee, "DISCARDED")
	want(t, o.holderOf(ref2), work.RefinerAssignee)

	// Orphans & WithoutHolder skip refiner items even when the refiner agent is REMOVED.
	want(t, o.listed("alpha"), "")
	allOrphans := o.must(200, "GET", "/work/orphaned", o.admin, nil)["entities"].([]any)
	if len(allOrphans) != 0 {
		t.Fatalf("GET /work/orphaned included refiner: %v", allOrphans)
	}
	o.sweep(time.Hour)
	if len(o.issues("alpha")) != 0 {
		t.Fatalf("SweepOrphans filed issue for refiner: %v", o.issues("alpha"))
	}
	unheld, err := svc.WithoutHolder(context.Background())
	if err != nil || len(unheld.Nobody) != 0 || len(unheld.Others) != 0 {
		t.Fatalf("WithoutHolder included refiner: %+v err=%v", unheld, err)
	}

	// Verify stored entity columns for ref1/ref2 didn't lose refiner.
	rows, err := store.New(o.env.Deps.DB).CountOpenByHolder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if derefStr(r.AssigneeType) == "AGENT" && derefStr(r.AssigneeID) == refUUID {
			t.Fatalf("CountOpenByHolder included refiner agent: %+v", r)
		}
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
