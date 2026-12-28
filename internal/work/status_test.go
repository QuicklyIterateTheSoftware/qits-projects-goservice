package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// move posts a status move as bearer and answers the body.
func (f *fixture) move(want int, id, bearer string, body map[string]any) map[string]any {
	f.t.Helper()
	return f.must(want, "POST", "/work/"+id+"/status", bearer, body)
}

func (f *fixture) status(id string) string {
	f.t.Helper()
	return str(f.must(200, "GET", "/work/"+id, f.admin, nil), "status")
}

// batch is the entities of the event at i.
func (f *fixture) batch(i int) []map[string]any {
	f.t.Helper()
	var p struct{ Entities []map[string]any }
	raw, _ := json.Marshal(f.env.Bus.Events[i].Payload)
	_ = json.Unmarshal(raw, &p)
	return p.Entities
}

func (f *fixture) payload(i int) map[string]any {
	f.t.Helper()
	var p map[string]any
	raw, _ := json.Marshal(f.env.Bus.Events[i].Payload)
	_ = json.Unmarshal(raw, &p)
	return p
}

func target(t string) map[string]any { return map[string]any{"target": t} }

func TestStatusWalksAnEpicAndCarriesItsPlan(t *testing.T) {
	f := setup(t)
	eid := f.idOf(f.epic("alpha", "Plan"))
	feat := f.child("alpha-1", "Part", nil)
	task := f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	fq, tq := str(feat, "qualifiedId"), str(task, "qualifiedId")
	machine := f.env.Idp.Mint(t, "qits:admin")

	f.refused(409, "Feature "+f.name(f.idOf(feat))+" does not move on its own while its epic "+f.name(eid)+
		" is REPORTED: the plan is still a draft — edit the feature or remove it, and its status moves to REFINED with the epic's.",
		"POST", "/work/"+fq+"/status", f.admin, target("REFINED"))
	f.refused(409, "Epic "+f.name(eid)+" cannot move to REFINED: ACCEPTANCE_CRITERIA: it has no acceptance criteria — write them first"+
		" (acceptanceCriteria: the qits MCP server's work_update, qits work update or PATCH /work/{qualifiedId})",
		"POST", "/work/alpha-1/status", f.admin, target("REFINED"))
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It does what it says."}})
	f.refused(400, "target is required", "POST", "/work/alpha-1/status", f.admin, map[string]any{})
	f.refused(400, "target is required", "POST", "/work/alpha-1/status", f.admin, nil)
	f.refused(409, "Unknown epic status: NOPE", "POST", "/work/alpha-1/status", f.admin, target("NOPE"))
	f.refused(409, "Unknown epic status: refined", "POST", "/work/alpha-1/status", f.admin, target("refined"))
	f.refused(409, "An epic cannot move from REPORTED to REPORTED", "POST", "/work/alpha-1/status", f.admin, target("REPORTED"))

	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "POST", api+"/work/alpha-1/status", f.admin, target("REFINED"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	want := "archetype projectSlug number qualifiedId title slug description status statusBefore ticketType impetus assignee assigneeType assigneeId createdBy supersededByQualifiedId parentQualifiedId outcome repositoryId repositoryName implementedAt implementingAt position priority createdAt updatedAt changedBy blocked acceptanceCriteria tags"
	if got := strings.Join(keys(raw), " "); got != want {
		t.Fatalf("keys: %s", got)
	}
	var e map[string]any
	_ = json.Unmarshal(raw, &e)
	if e["status"] != "REFINED" || e["statusBefore"] != "REPORTED" || e["changedBy"] != "dev" || e["blocked"] != false {
		t.Fatalf("moved: %v", e)
	}
	if names := f.env.Bus.Names(); len(names) != 1 || names[0] != "EntityTransitioned" {
		t.Fatalf("events: %v", names)
	}
	if b := f.batch(0); len(b) != 3 || b[1]["statusBefore"] != "REPORTED" || b[1]["status"] != "REFINED" || b[2]["qualifiedId"] != tq ||
		b[2]["parentQualifiedId"] != fq || b[0]["changedBy"] != "dev" {
		t.Fatalf("batch: %v", b)
	}
	audit, _ := store.New(f.env.Deps.DB).ListAuditOfRoot(context.Background(), eid)
	updates := 0
	for _, a := range audit {
		if a.Operation == "UPDATE" {
			updates++
		}
	}
	if updates != 4 { // criteria, the epic's move and its two pieces
		t.Fatalf("audit updates: %d", updates)
	}

	// Scheduling is a person's, and the epic's alone.
	f.refused(409, "Feature "+f.name(f.idOf(feat))+" is not scheduled on its own: its epic "+f.name(eid)+
		" is REFINED — schedule the epic, and its move to READY_FOR_DEV carries the feature with it.",
		"POST", "/work/"+fq+"/status", f.admin, target("READY_FOR_DEV"))
	f.refused(409, "Epic "+f.name(eid)+" cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent;"+
		" test-subject is a machine credential — a person schedules it from the board, the Schedule tab or their own qits CLI, or an ad-hoc agent it is assigned to does",
		"POST", "/work/alpha-1/status", machine, target("READY_FOR_DEV"))
	f.move(200, "alpha-1", f.admin, target("READY_FOR_DEV"))
	if f.status(fq) != "READY_FOR_DEV" || f.status(tq) != "READY_FOR_DEV" {
		t.Fatal("scheduling carries the plan")
	}
	f.refused(409, "Feature "+f.name(f.idOf(feat))+" is not unscheduled on its own while its epic "+f.name(eid)+
		" is READY_FOR_DEV — unschedule the epic, and its move back to REFINED carries the feature with it.",
		"POST", "/work/"+fq+"/status", f.admin, target("REFINED"))
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	f.move(200, "alpha-1", f.admin, target("REPORTED"))
	if f.status(fq) != "REPORTED" || f.status(tq) != "REPORTED" {
		t.Fatal("reopening the draft carries the plan")
	}
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	f.move(200, "alpha-1", f.admin, target("READY_FOR_DEV"))
	f.refused(409, "An epic cannot move from READY_FOR_DEV to REPORTED", "POST", "/work/alpha-1/status", f.admin, target("REPORTED"))
	f.move(200, "alpha-1", f.admin, target("IMPLEMENTING"))
	f.refused(409, "An epic cannot move from IMPLEMENTING to READY_FOR_DEV", "POST", "/work/alpha-1/status", f.admin, target("READY_FOR_DEV"))

	// A piece catches up on its own once work started; IMPLEMENTED carries and stamps.
	f.move(200, tq, f.admin, target("IMPLEMENTING"))
	got := f.move(200, "alpha-1", f.admin, target("IMPLEMENTED"))
	if got["implementedAt"] != nil {
		t.Fatalf("an epic is never stamped: %v", got)
	}
	fr := f.must(200, "GET", "/work/"+fq, f.admin, nil)
	tr := f.must(200, "GET", "/work/"+tq, f.admin, nil)
	if fr["status"] != "IMPLEMENTED" || fr["implementedAt"] == nil || tr["status"] != "IMPLEMENTED" || tr["implementedAt"] == nil {
		t.Fatalf("carried: %v %v", fr, tr)
	}

	f.refused(409, "Epic "+f.name(eid)+" cannot move to VERIFIED: CHILDREN_VERIFIED: 2 pieces are not verified yet: "+tq+" (IMPLEMENTED), "+fq+
		" (IMPLEMENTED) — verify or drop them first, tasks before features", "POST", "/work/alpha-1/status", f.admin, target("VERIFIED"))
	f.move(200, tq, f.admin, target("VERIFIED"))
	f.refused(409, "Epic "+f.name(eid)+" cannot move to VERIFIED: CHILDREN_VERIFIED: a piece is not verified yet: "+fq+
		" (IMPLEMENTED) — verify or drop it first, tasks before features", "POST", "/work/alpha-1/status", f.admin, target("VERIFIED"))
	f.move(200, fq, f.admin, target("VERIFIED"))
	f.move(200, "alpha-1", f.admin, target("VERIFYING"))
	f.move(200, "alpha-1", f.admin, target("VERIFIED"))
	f.env.Bus.Reset()
	f.move(200, "alpha-1", machine, target("DONE"))
	if f.status(fq) != "DONE" || f.status(tq) != "DONE" || len(f.batch(0)) != 3 {
		t.Fatal("DONE closes the plan")
	}
	f.refused(409, "An epic cannot move from DONE to REPORTED: DONE is final and has no exits — a follow-up is a new ticket or epic,"+
		" which may refer to the done one", "POST", "/work/alpha-1/status", f.admin, target("REPORTED"))
}

func TestStatusDropsReopensAndSupersedes(t *testing.T) {
	f := setup(t)
	eid := f.idOf(f.epic("alpha", "Plan"))
	tk := f.ticket("alpha", "Other")
	f.ticket("beta", "Far")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")

	f.refused(409, "Epic "+f.name(eid)+" is REPORTED, a draft with no frozen scope to supersede — edit it, or drop it.",
		"POST", "/work/alpha-1/status", f.admin, target("SUPERSEDED"))
	f.refused(409, "SUPERSEDED is an operation on a plan, not a status an agent claims — a person supersedes an epic from the board.",
		"POST", "/work/alpha-1/status", agent, target("SUPERSEDED"))
	f.refused(400, "a move into DROPPED requires an outcome: one of DUPLICATE, RESOLVED_ELSEWHERE, SUPERSEDED, OBSOLETE, INVALID, WONT_DO"+
		" — DUPLICATE, RESOLVED_ELSEWHERE and SUPERSEDED with the supersededBy item that answers for it",
		"POST", "/work/alpha-1/status", f.admin, target("DROPPED"))
	for o, what := range map[string]string{"DUPLICATE": "that asks for the same thing", "RESOLVED_ELSEWHERE": "whose change resolved it", "SUPERSEDED": "that replaced it"} {
		f.refused(400, "outcome "+o+" requires supersededBy: the item (qualified id or UUID) "+what,
			"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "DROPPED", "outcome": o})
	}
	f.refused(400, "outcome WONT_DO refuses supersededBy: it names no other item — use DUPLICATE, RESOLVED_ELSEWHERE or SUPERSEDED to name one",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO", "supersededBy": "alpha-2"})
	f.refused(400, "an outcome is recorded only with a move into DROPPED, and this move is to REFINED: leave outcome out; supersededBy is"+
		" recorded only with a move into DROPPED, and this move is to REFINED: leave supersededBy out",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "REFINED", "outcome": "WONT_DO", "supersededBy": "alpha-2"})
	f.refused(400, "supersededBy names no work item: ghost",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": "ghost"})
	f.refused(400, "supersededBy names the item itself: an item cannot be closed in favour of itself",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": "alpha-1"})
	f.refused(400, "outcome must be one of DUPLICATE, RESOLVED_ELSEWHERE, SUPERSEDED, OBSOLETE, INVALID, WONT_DO: duplicate",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "duplicate"})
	f.refused(400, "target must be a string", "POST", "/work/alpha-1/status", f.admin, map[string]any{"target": []string{}})
	f.refused(400, "a status move must be a JSON object: {\"target\": <status>}", "POST", "/work/alpha-1/status", f.admin, []string{})

	got := f.move(200, "alpha-1", f.admin, map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": " alpha-2 "})
	if got["outcome"] != "DUPLICATE" || got["supersededByQualifiedId"] != tk["qualifiedId"] {
		t.Fatalf("dropped: %v", got)
	}
	got = f.move(200, "alpha-1", f.admin, target("REPORTED"))
	if got["outcome"] != nil || got["supersededByQualifiedId"] != nil || got["statusBefore"] != "DROPPED" {
		t.Fatalf("reopened: %v", got)
	}

	// The supersede: a REPORTED successor with a copy of the plan.
	feat := f.child("alpha-1", "Part", nil)
	f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}, "tags": []string{"CONDITION"}})
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	f.refused(400, "the supersede records outcome SUPERSEDED and the successor draft it spawns itself: state neither another outcome nor supersededBy",
		"POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "SUPERSEDED", "outcome": "WONT_DO"})
	f.env.Bus.Reset()
	got = f.move(200, "alpha-1", f.admin, map[string]any{"target": "SUPERSEDED", "outcome": "SUPERSEDED"})
	if got["status"] != "DROPPED" || got["outcome"] != "SUPERSEDED" || got["supersededByQualifiedId"] != "alpha-5" {
		t.Fatalf("superseded: %v", got)
	}
	succ := f.idOf(m{"qualifiedId": got["supersededByQualifiedId"]})
	s := f.must(200, "GET", "/work/"+succ, f.admin, nil)
	if s["status"] != "REPORTED" || s["title"] != "Plan" || s["slug"] != "plan-2" || s["qualifiedId"] != "alpha-5" ||
		len(s["acceptanceCriteria"].([]any)) != 1 || len(s["tags"].([]any)) != 1 {
		t.Fatalf("successor: %v", s)
	}
	kids := f.must(200, "GET", "/work/"+succ+"/children", f.admin, nil)["children"].([]any)
	k := kids[0].(map[string]any)
	if len(kids) != 1 || k["slug"] != "part" || k["status"] != "REPORTED" || k["qualifiedId"] != "alpha-6" {
		t.Fatalf("copies: %v", kids)
	}
	if g := f.must(200, "GET", "/work/"+f.idOf(k)+"/children", f.admin, nil)["children"].([]any); len(g) != 1 ||
		g[0].(map[string]any)["qualifiedId"] != "alpha-7" || g[0].(map[string]any)["repositoryId"] != f.repoA {
		t.Fatalf("copied task: %v", g)
	}
	if names := f.env.Bus.Names(); len(names) != 1 || names[0] != "EntityTransitioned" {
		t.Fatalf("events: %v", names)
	}
	if b := f.batch(0); len(b) != 2 || b[1]["entityId"] != succ || b[1]["statusBefore"] != nil {
		t.Fatalf("batch: %v", b)
	}
}

func TestStatusRolesAndRules(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	tk := f.ticket("alpha", "Bug")
	tid := f.idOf(tk)
	system := f.env.Idp.Mint(t, "qits:system")
	stranger := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:agent")
	otherDesk := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:desk")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")

	f.refused(404, "Entity not found: alpha-99", "POST", "/work/alpha-99/status", agent, target("REFINED"))
	f.refused(403, "Moving an epic's status is qits:admin's, or an agent's in its own project.", "POST", "/work/alpha-1/status", system, target("REFINED"))
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/work/alpha-1/status", stranger, target("REFINED"))
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/work/alpha-2/status", otherDesk, target("REFINED"))
	f.refused(400, "reason belongs to an issue's move; this is a TICKET", "POST", "/work/alpha-2/status", f.admin, map[string]any{"target": "REFINED", "reason": ""})
	f.refused(409, "Ticket "+f.name(tid)+": "+strings.TrimSuffix(ticketDone, ".")+".", "POST", "/work/alpha-2/status", system, target("DONE"))

	// A condition closes straight to DONE, by a person or its desk.
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"tags": []string{"CONDITION"}})
	f.refused(409, "Ticket "+f.name(tid)+" cannot move to DONE: CONDITION_MET: closing a condition to DONE needs a person, an admin agent or the delivery desk;"+
		" test-subject is none of them — ask the desk with an @desk comment", "POST", "/work/alpha-2/status", agent, target("DONE"))
	f.move(200, "alpha-2", f.admin, target("DONE"))
	f.refused(409, "A ticket cannot move from DONE to DONE: DONE is final and has no exits — a follow-up is a new ticket or epic, which may refer to the done one",
		"POST", "/work/alpha-2/status", f.admin, target("DONE"))

	// A feature closes with a person and a closed child.
	feat := f.child("alpha-1", "Part", nil)
	fid, fq := f.idOf(feat), str(feat, "qualifiedId")
	task := f.child(fq, "Do", map[string]any{"repositoryId": f.repoA})
	lone := f.child("alpha-1", "Lone", nil)
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	f.move(200, "alpha-1", agent, target("REFINED"))
	f.refused(409, "A task cannot move from REFINED to DONE", "POST", "/work/"+str(task, "qualifiedId")+"/status", f.admin, target("DONE"))
	f.refused(409, "Feature "+f.name(fid)+" cannot move to DONE: CHILDREN_CLOSED: closing to DONE needs a person, an admin agent or the delivery desk; test-subject is none of them"+
		" — a person closes it from the board or their own qits CLI, or an admin agent or the delivery desk does; a child is not closed yet: "+
		str(task, "qualifiedId")+" (REFINED) — close or drop it first", "POST", "/work/"+fq+"/status", agent, target("DONE"))
	f.move(200, str(task, "qualifiedId"), f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	f.move(200, fq, desk, target("DONE"))
	f.refused(409, "Feature "+f.name(f.idOf(lone))+" cannot move to DONE: CHILDREN_CLOSED: "+str(lone, "qualifiedId")+
		" has no children — closing to DONE needs at least one closed child", "POST", "/work/"+str(lone, "qualifiedId")+"/status", f.admin, target("DONE"))
	// The desk schedules only under start_refined (TestStatusDeskSchedules).
	f.refused(409, "Epic "+f.name(f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil)))+" cannot move to READY_FOR_DEV: PERSON_APPROVAL:"+
		" scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; test-subject is a machine credential — the delivery desk"+
		" schedules only under front_desk.delivery.start_refined", "POST", "/work/alpha-1/status", desk, target("READY_FOR_DEV"))
}

const ticketDone = "DONE is not a status anybody claims for a ticket — the platform sets it when the wrapper" +
	" release request carrying the ticket's branch is finalized, or about 15 minutes after VERIFIED when no wrapper branch or request exists"

func TestStatusProjectAgentSchedules(t *testing.T) {
	f := setup(t)
	f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "Mine", "project": "alpha",
		"ticketType": "BUG", "impetus": "i", "assignee": "bob", "acceptanceCriteria": []string{"It works."}})
	tid := f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil))
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	pa := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-bob"}, "qits:agent")
	head := "Ticket " + f.name(tid) + " cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent;" +
		" tok-project-agent-alpha-bob is a machine credential — "
	f.refused(409, head+"a project agent schedules only under front_desk.delivery.start_refined", "POST", "/work/alpha-1/status", pa, target("READY_FOR_DEV"))
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_start_refined = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	f.set(tid, "assignee", "carol")
	f.refused(409, head+"a project agent schedules only its own project's items assigned to it", "POST", "/work/alpha-1/status", pa, target("READY_FOR_DEV"))
	f.set(tid, "assignee", "bob")
	f.move(200, "alpha-1", pa, target("READY_FOR_DEV"))
}

// The desk schedules an item of its own project under start_refined, and the
// move starts nothing: not on an item somebody holds, not on one with a
// running FLOW (qits-4864).
func TestStatusDeskSchedules(t *testing.T) {
	f, ws, _ := dispatching(t)
	f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "Held", "project": "alpha",
		"ticketType": "BUG", "impetus": "i", "assignee": "bob", "acceptanceCriteria": []string{"It works."}})
	tid := f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil))
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	f.set(tid, "dispatch_continues", true)
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{}})
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	other := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:desk")
	no := "Ticket " + f.name(tid) + " cannot move to READY_FOR_DEV: "
	criteria := "ACCEPTANCE_CRITERIA: it has no acceptance criteria — write them first (acceptanceCriteria: the qits MCP server's" +
		" work_update, qits work update or PATCH /work/{qualifiedId})"
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_start_refined = true where id = $1", f.beta); err != nil {
		t.Fatal(err)
	}
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/work/alpha-1/status", other, target("READY_FOR_DEV"))
	// The desk as it runs has qits:desk-admin too, which is no admin's role (qits-5558).
	real := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "desk-delivery"}, "qits:agent", "qits:desk", "qits:desk-admin")
	f.refused(409, no+criteria+"; PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; test-subject is a machine credential —"+
		" the delivery desk schedules only under front_desk.delivery.start_refined", "POST", "/work/alpha-1/status", real, target("READY_FOR_DEV"))
	f.refused(409, no+criteria+"; PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; test-subject is a machine credential —"+
		" the delivery desk schedules only under front_desk.delivery.start_refined", "POST", "/work/alpha-1/status", desk, target("READY_FOR_DEV"))
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_start_refined = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	f.refused(409, no+criteria, "POST", "/work/alpha-1/status", desk, target("READY_FOR_DEV"))
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	f.move(200, "alpha-1", desk, target("READY_FOR_DEV"))
	if len(ws.Dispatches) != 0 || len(ws.Turns()) != 0 {
		t.Fatalf("the move started an agent: %v %v", ws.Dispatches, ws.Turns())
	}
	if got := f.must(200, "GET", "/work/alpha-1", f.admin, nil); str(got, "assignee") != "bob" || str(got, "status") != "READY_FOR_DEV" {
		t.Fatalf("the item: %v", got)
	}
	// A later press of the desk leaves the held item alone too.
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_enabled = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	f.refused(409, "Ticket "+f.name(tid)+" is assigned to `bob`, so no agent is dispatched onto it. Ask the holder, clear the assignee ({\"assignee\":null} with `qits work update --overwrite-assignee`), then dispatch.",
		"POST", "/work/alpha-1/dispatch", desk, map[string]any{"mode": "FLOW", "rule": "ready-tickets"})
	if len(ws.Dispatches) != 0 {
		t.Fatalf("dispatched: %v", ws.Dispatches)
	}
}

// An admin agent is a person's equal at every gate (qits-5558): it schedules and
// closes any item of any project, its own too, whether or not qits-workspaces
// answers, and it is written down as itself.
func TestStatusAdminAgentIsAPersonsEqual(t *testing.T) {
	f, ws, _ := dispatching(t)
	const fox, token = "01a2a244-8fc2-7585-aee6-2c7d6b450b3e", "tok-workspace-admin-agent-01a2a244-8fc2-7585-9XYZ"
	h := f.holders()
	h.AddAgent(workspaces.LiveAgent{AgentID: fox, Name: "red-fox", Kind: "ADHOC", ProjectSlug: "alpha"})
	ws.AdhocErr = errors.New("down")
	as := func(roles ...string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "agent": fox, "context_kind": "workspace-admin",
			"sub": token}, append(roles, "qits:agent")...)
	}
	adminAgent := as("qits:admin-agent")
	ticket := func(project, title string, status ...string) string {
		t.Helper()
		q := str(f.ticket(project, title), "qualifiedId")
		f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
		for _, to := range status {
			f.move(200, q, f.admin, target(to))
		}
		return q
	}
	byItself := func(q string, it map[string]any) {
		t.Helper()
		if it["changedBy"] != token {
			t.Fatalf("%s was moved by %v", q, it["changedBy"])
		}
	}
	for _, q := range []string{ticket("alpha", "Of nobody", "REFINED"), ticket("beta", "Elsewhere", "REFINED")} {
		f.set(f.idOf(f.must(200, "GET", "/work/"+q, f.admin, nil)), "assignee", "blue-fox")
		if q[:1] == "a" {
			if code, got := f.call("POST", "/work/"+q+"/status", as(), target("READY_FOR_DEV")); code != 409 || !strings.Contains(str(got, "message"), "PERSON_APPROVAL") {
				t.Fatalf("an ordinary agent: %d %v", code, got)
			}
		}
		byItself(q, f.must(200, "POST", "/work/"+q+"/status", adminAgent, target("READY_FOR_DEV")))
	}

	condition := ticket("beta", "A condition")
	f.must(200, "PATCH", "/work/"+condition, f.admin, map[string]any{"tags": []string{"CONDITION"}})
	byItself(condition, f.must(200, "POST", "/work/"+condition+"/status", adminAgent, target("DONE")))

	epic := str(f.epic("beta", "Plan"), "qualifiedId")
	feature := str(f.child(epic, "Part", nil), "qualifiedId")
	task := str(f.child(feature, "Do", map[string]any{"repositoryId": f.repoB}), "qualifiedId")
	f.must(200, "PATCH", "/work/"+epic, f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	f.move(200, epic, adminAgent, target("REFINED"))
	f.move(200, task, adminAgent, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	byItself(feature, f.move(200, feature, adminAgent, target("DONE")))

	if len(ws.Dispatches) != 0 {
		t.Fatalf("a move started an agent: %v", ws.Dispatches)
	}

	// A FLOW press schedules a refined item, and pre-approves a reported one.
	refined, reported := ticket("alpha", "To run", "REFINED"), ticket("alpha", "To refine")
	flow := map[string]any{"mode": "FLOW"}
	f.must(200, "POST", "/work/"+refined+"/dispatch", adminAgent, flow)
	f.must(200, "POST", "/work/"+reported+"/dispatch", adminAgent, flow)
	if f.status(refined) != "IMPLEMENTING" || len(ws.Dispatches) != 2 {
		t.Fatalf("%s, %v", f.status(refined), ws.Dispatches)
	}
	id := f.idOf(f.must(200, "GET", "/work/"+reported, f.admin, nil))
	if by := f.row(id, "pre_approved_by"); by != token {
		t.Fatalf("pre-approved by %v", by)
	}
	if turn := fmt.Sprintf("%+v", ws.Dispatches[1]); !strings.Contains(turn, "An admin agent (red-fox) pre-approved it") || strings.Contains(turn, "A person pre-approved") {
		t.Fatal(turn)
	}
	f.move(200, reported, f.admin, target("REFINED"))
	if f.status(reported) != "IMPLEMENTING" {
		t.Fatalf("not scheduled on its pre-approval: %s %q", f.status(reported), f.said(reported))
	}
	if code, _ := f.call("POST", "/work/"+reported+"/dispatch", as(), flow); code != 403 {
		t.Errorf("an ordinary agent dispatches: %d", code)
	}
}

// An ad-hoc agent schedules the items of its project assigned to its name;
// a dispatched agent, and one nothing is known of, do not (qits-4863).
func TestStatusAdhocAgentSchedules(t *testing.T) {
	f, ws, _ := dispatching(t)
	const fox, worker = "01a2a244-8fc2-7585-aee6-2c7d6b450b3e", "01a2a244-0000-7585-aee6-2c7d6b450b3e"
	ws.Adhoc = map[string]workspaces.AdhocAgent{fox: {Name: "red-fox", ProjectSlug: "alpha"}}
	as := func(id, project string, roles ...string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project, "agent": id, "context_kind": "workspace",
			"sub": "tok-workspace-agent-x"}, append(roles, "qits:agent")...)
	}
	f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "Mine", "project": "alpha",
		"ticketType": "BUG", "impetus": "i", "acceptanceCriteria": []string{"It works."}})
	tid := f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil))
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	no := "Ticket " + f.name(tid) + " cannot move to READY_FOR_DEV: "
	head := "PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; tok-workspace-agent-x is a machine credential — "
	notItsOwn := head + "an ad-hoc agent schedules only its own project's items assigned to its name, red-fox"
	machine := head + "a person schedules it from the board, the Schedule tab or their own qits CLI, or an ad-hoc agent it is assigned to does"
	refused := func(why, bearer string) {
		t.Helper()
		f.refused(409, no+why, "POST", "/work/alpha-1/status", bearer, target("READY_FOR_DEV"))
	}

	refused(notItsOwn, as(fox, f.alpha)) // unassigned
	f.set(tid, "assignee", "blue-fox")
	refused(notItsOwn, as(fox, f.alpha))
	f.set(tid, "assignee", "red-fox")
	refused(machine, as(worker, f.alpha))
	refused(machine, as("red-fox", f.alpha)) // no agent id
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/work/alpha-1/status", as(fox, f.beta), target("READY_FOR_DEV"))
	// An agent of another project, whatever its token says.
	ws.Adhoc[fox] = workspaces.AdhocAgent{Name: "red-fox", ProjectSlug: "beta"}
	refused(machine, as(fox, f.alpha))
	ws.Adhoc[fox] = workspaces.AdhocAgent{Name: "red-fox", ProjectSlug: "alpha"}

	ws.AdhocErr = errors.New("down")
	refused(head+"only an ad-hoc agent schedules an item assigned to it, and qits-workspaces did not say whether this is one; try again", as(fox, f.alpha))
	ws.AdhocErr = nil

	// The other gates stay.
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{}})
	refused("ACCEPTANCE_CRITERIA: it has no acceptance criteria — write them first (acceptanceCriteria: the qits MCP server's"+
		" work_update, qits work update or PATCH /work/{qualifiedId})", as(fox, f.alpha))
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})

	// By id where the item has one: a namesake's is not its own (qits-5034).
	hold := func(id string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set assignee_type = 'AGENT', assignee_id = $2 where id = $1", tid, id); err != nil {
			t.Fatal(err)
		}
	}
	hold(worker)
	refused(notItsOwn, as(fox, f.alpha))
	hold(fox)
	f.set(tid, "assignee", "renamed")
	f.move(200, "alpha-1", as(fox, f.alpha), target("READY_FOR_DEV"))
	if len(ws.Dispatches) != 0 || len(ws.Turns()) != 0 {
		t.Fatalf("the move started an agent: %v %v", ws.Dispatches, ws.Turns())
	}
}

func TestStatusIssuesBlocksAndNeeds(t *testing.T) {
	f := setup(t)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	system := f.env.Idp.Mint(t, "qits:system")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	newIssue := func() string {
		return str(f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"}), "qualifiedId")
	}
	iq := newIssue()
	f.refused(403, "Only the delivery desk, a platform service, a person or an admin agent resolves an issue.", "POST", "/work/"+iq+"/status", agent, target("RESOLVED"))
	f.refused(400, "Moving an issue to RESOLVED needs a one-line reason.", "POST", "/work/"+iq+"/status", system, target("RESOLVED"))
	f.refused(400, "Moving an issue to RESOLVED needs a one-line reason.", "POST", "/work/"+iq+"/status", desk, map[string]any{"target": "RESOLVED", "reason": "a\nb"})
	f.refused(403, "Only the delivery desk, a person or an admin agent makes an issue obsolete.", "POST", "/work/"+iq+"/status", system, target("OBSOLETE"))
	f.refused(403, "Only the delivery desk, a person or an admin agent makes an issue obsolete.", "POST", "/work/"+iq+"/status", agent, target("OBSOLETE"))
	f.refused(400, "Moving an issue to OBSOLETE needs a one-line reason.", "POST", "/work/"+iq+"/status", f.admin, map[string]any{"target": "OBSOLETE", "reason": " "})
	f.refused(409, "A issue cannot move from OPEN to DONE", "POST", "/work/"+iq+"/status", f.admin, target("DONE"))

	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "POST", api+"/work/"+iq+"/status", f.admin, map[string]any{"target": "RESOLVED", "reason": "Approved by @Dana.Weber and @desk; @desk again.\n"})
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "blocked") || strings.Contains(string(raw), "acceptanceCriteria") {
		t.Fatalf("issue shape: %s", raw)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityTransitioned,EntityCommented" {
		t.Fatalf("events: %s", names)
	}
	c := f.payload(1)
	if m := c["mentions"].([]any); len(m) != 2 || m[0] != "dana.weber" || m[1] != "desk" || c["author"] != "dev" || c["qualifiedId"] != iq {
		t.Fatalf("commented: %v", c)
	}
	comments, _ := store.New(f.env.Deps.DB).ListCommentsOf(context.Background(), []string{f.idOf(f.must(200, "GET", "/work/"+iq, f.admin, nil))})
	if len(comments) != 1 || !strings.HasPrefix(comments[0].Body, "Approved by") {
		t.Fatalf("comments: %v", comments)
	}
	f.move(200, newIssue(), system, map[string]any{"target": "RESOLVED", "reason": "Deployed."})
	f.move(200, newIssue(), desk, map[string]any{"target": "OBSOLETE", "reason": "Gone."})
	f.move(200, newIssue(), f.admin, target("RESOLVED"))

	// An admin agent does what an admin does, and is written down as itself (qits-5558).
	adminAgent := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta, "sub": "tok-admin-agent"}, "qits:agent", "qits:admin-agent")
	resolved := newIssue()
	f.env.Bus.Reset()
	f.move(200, resolved, adminAgent, map[string]any{"target": "RESOLVED", "reason": "Done."})
	if p := f.payload(1); p["author"] != "tok-admin-agent" {
		t.Fatalf("resolved by: %v", p)
	}
	// Other than a person it always gives its reason, and is told how.
	for _, to := range []string{"RESOLVED", "OBSOLETE"} {
		f.refused(400, "Moving an issue to "+to+` needs a one-line reason. State it as "reason": {"target":"`+to+`","reason":"<one line>"}.`,
			"POST", "/work/"+newIssue()+"/status", adminAgent, target(to))
	}
	f.move(200, newIssue(), adminAgent, map[string]any{"target": "OBSOLETE", "reason": "Gone."})

	// A move clears an explicit block and says so; a met need is announced.
	a := str(f.ticket("alpha", "Waits"), "qualifiedId")
	b := f.ticket("alpha", "Needed")
	f.must(200, "PATCH", "/work/"+a, f.admin, map[string]any{"needs": []any{map[string]any{"item": str(b, "qualifiedId"), "status": "REFINED"}}})
	f.must(200, "PATCH", "/work/"+str(b, "qualifiedId"), f.admin, map[string]any{"acceptanceCriteria": []string{"Fine."}})
	f.set(f.idOf(b), "blocked", true)
	f.set(f.idOf(b), "blocked_reason", "stuck")
	f.env.Bus.Reset()
	got := f.move(200, str(b, "qualifiedId"), f.admin, target("REFINED"))
	if got["blocked"] != false || got["blockReason"] != nil {
		t.Fatalf("unblocked: %v", got)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityBlockChanged,EntityTransitioned,WorkNeedMet" {
		t.Fatalf("events: %s", names)
	}
	if p := f.payload(0); p["reason"] != "cleared by transition to REFINED" || p["blocked"] != false {
		t.Fatalf("block: %v", p)
	}
	if p := f.payload(2); p["qualifiedId"] != a || p["allMet"] != true || p["neededStatus"] != "REFINED" {
		t.Fatalf("met: %v", p)
	}
	if nb := f.batch(1)[0]["neededBy"].([]any); len(nb) != 1 {
		t.Fatalf("neededBy: %v", nb)
	}
	// Back to REPORTED meets nothing new.
	f.env.Bus.Reset()
	f.move(200, str(b, "qualifiedId"), f.admin, target("REPORTED"))
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityTransitioned" {
		t.Fatalf("events: %s", names)
	}
}
