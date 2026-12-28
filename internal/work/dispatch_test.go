package work_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// releases is a fake qits-release: it records what it is asked and
// answers as set.
type releases struct {
	mu       sync.Mutex
	verified []app.VerifiedItem
	released app.Released
	open     string
	ending   app.WrapperEnding
	rows     map[string]*app.WrapperRow    // by branch
	requests map[string]app.NeededRequest  // by qualified id
	branches map[string]app.BranchStanding // by "<repository id> <branch>"
	listed   []app.ListedBranch            // the item's branches in the ledger
	err      error
	asked    []string
	onAsk    func() // runs in each ReleaseVerified
}

func (r *releases) ReleaseVerified(_ context.Context, item app.VerifiedItem) (app.Released, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.verified = append(r.verified, item)
	if r.onAsk != nil {
		r.onAsk()
	}
	return r.released, r.err
}

func (r *releases) ItemBranches(context.Context, string) ([]app.ListedBranch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listed, r.err
}

func (r *releases) OpenCarrying(_ context.Context, repositoryID, branch string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, repositoryID+" "+branch)
	return r.open, r.err
}

func (r *releases) WrapperEnded(_ context.Context, projectID, _, wrapperRepositoryID, branch string) (app.WrapperEnding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, projectID+" "+wrapperRepositoryID+" "+branch)
	return r.ending, r.err
}

func (r *releases) WrapperRow(_ context.Context, projectID, projectSlug, branch string) (*app.WrapperRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, "row "+projectID+" "+projectSlug+" "+branch)
	return r.rows[branch], r.err
}

func (r *releases) RequestState(context.Context, string, string) (*app.RequestState, error) {
	return nil, app.ErrUnknown
}

func (r *releases) NeededRequest(_ context.Context, ref string) (*app.NeededRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, "request "+ref)
	if r.err != nil {
		return nil, r.err
	}
	if n, ok := r.requests[strings.ToLower(ref)]; ok {
		return &n, nil
	}
	return nil, nil
}

func (r *releases) NeededBranch(_ context.Context, b app.NeededBranch) (app.BranchStanding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, "branch "+b.ProjectSlug+"/"+b.Repository+" "+b.Branch)
	return r.branches[b.Repository+" "+b.Branch], r.err
}

func (r *releases) OpenRequests(context.Context, string) ([]app.OpenRequest, error) {
	return nil, app.ErrUnknown
}

func (r *releases) RequestComments(context.Context, string) ([]app.RequestComment, error) {
	return nil, app.ErrUnknown
}

// stands sets a release request's state.
func (r *releases) stands(q string, n app.NeededRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests == nil {
		r.requests = map[string]app.NeededRequest{}
	}
	n.QualifiedID = q
	r.requests[q] = n
}

// branch sets where a branch stands.
func (r *releases) branch(repository, branch string, b app.BranchStanding) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.branches == nil {
		r.branches = map[string]app.BranchStanding{}
	}
	r.branches[repository+" "+branch] = b
}

// fails sets every read's error; nil for none.
func (r *releases) fails(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

// dispatching is the fixture with the dispatch wired: alpha has its wrapper
// "alpha-alpha", beta none.
func dispatching(t *testing.T) (*fixture, *testkit.Workspaces, *releases) {
	t.Helper()
	f := setup(t)
	ws := f.workspaces()
	rel := &releases{}
	f.env.Deps.Dispatch = ws
	f.env.Deps.Releases = rel
	gh := f.env.Deps.Githost.(*testkit.Githost)
	name, repoA, repoB := "alpha-alpha", "repo-a", "repo-b"
	gh.Repos[0].Name, gh.Repos[1].Name = &repoA, &repoB
	gh.Repos = append(gh.Repos, githost.Repository{ID: "wrap-a", ProjectSlug: "alpha", Name: &name})
	return f, ws, rel
}

// platformProject adds the platform's own project, with the delivery loop off.
func (f *fixture) platformProject() {
	f.t.Helper()
	if err := store.New(f.env.Deps.DB).InsertProject(context.Background(),
		store.InsertProjectParams{ID: "p-qits", Name: "qits", Slug: "qits"}); err != nil {
		f.t.Fatal(err)
	}
}

// platformDesk is a token of the platform's one delivery desk.
func (f *fixture) platformDesk() string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"project": "p-qits"}, "qits:agent", "qits:desk", "qits:desk-admin")
}

// claimlessDesk is the same desk's token without a project claim (qits-5426).
func (f *fixture) claimlessDesk() string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"context_kind": "desk-delivery"}, "qits:agent", "qits:desk", "qits:desk-admin")
}

// platformDesks are the two tokens the platform's desk may come with.
var platformDesks = map[string]func(*fixture) string{"with the claim": (*fixture).platformDesk, "without the claim": (*fixture).claimlessDesk}

// delivery sets the delivery loop and start_refined of the project.
func (f *fixture) delivery(projectID string, enabled, startRefined bool) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(),
		"update project set delivery_enabled = $2, delivery_start_refined = $3 where id = $1", projectID, enabled, startRefined); err != nil {
		f.t.Fatal(err)
	}
}

// said are the bodies on id's thread, oldest first.
func (f *fixture) said(id string) []string {
	f.t.Helper()
	var out []string
	for _, e := range f.must(200, "GET", "/work/"+id+"/comments", f.admin, nil)["entries"].([]any) {
		out = append(out, str(comment(e.(map[string]any)), "body"))
	}
	return out
}

// ready gives id acceptance criteria, so it may be scheduled.
func (f *fixture) ready(q string) {
	f.t.Helper()
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
}

func (f *fixture) press(want int, id, mode, bearer string) map[string]any {
	f.t.Helper()
	got := f.must(want, "POST", "/work/"+id+"/dispatch", bearer, map[string]any{"mode": mode})
	d, _ := got["dispatch"].(map[string]any)
	return d
}

func (f *fixture) state(id string) map[string]any {
	f.t.Helper()
	s, _ := f.must(200, "GET", "/work/"+id+"/dispatch", f.admin, nil)["state"].(map[string]any)
	return s
}

func (f *fixture) row(id, column string) any {
	f.t.Helper()
	var v any
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select "+column+" from entity where id = $1", id).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

// The mode is read before the item is looked up (Java
// WorkDispatchController.dispatch); a body that is not an object is a 400.
func TestDispatchReadsTheModeFirst(t *testing.T) {
	f, _, _ := dispatching(t)
	tk := str(f.ticket("alpha", "Fix it"), "qualifiedId")
	f.refused(400, "mode is required: FLOW (run the whole flow) or PHASE (run the next phase).", "POST", "/work/nope-9/dispatch", f.admin, nil)
	f.refused(400, "mode is required: FLOW (run the whole flow) or PHASE (run the next phase).", "POST", "/work/"+tk+"/dispatch", f.admin, map[string]any{"mode": " "})
	f.refused(400, "Unknown mode walk: FLOW (run the whole flow) or PHASE (run the next phase).", "POST", "/work/nope-9/dispatch", f.admin, map[string]any{"mode": "walk"})
	f.refused(400, `a dispatch must be a JSON object: {"mode": "FLOW"} or {"mode": "PHASE"}`, "POST", "/work/"+tk+"/dispatch", f.admin, []string{"FLOW"})
	f.refused(404, "Entity not found: nope-9", "POST", "/work/nope-9/dispatch", f.admin, map[string]any{"mode": "phase"})
	f.refused(404, "Entity not found: nope-9", "GET", "/work/nope-9/dispatch", f.admin, nil)
}

// What a press starts nothing on is refused, in Java's order
// (EntityDispatch.phaseOrRefuse).
func TestDispatchRefusals(t *testing.T) {
	f, ws, _ := dispatching(t)
	ep := f.epic("alpha", "Billing")
	feat := f.child(str(ep, "qualifiedId"), "Ranges", nil)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	path := "/work/" + q + "/dispatch"
	flow := map[string]any{"mode": "FLOW"}

	f.refused(409, "A FEATURE runs no phase of its own, so there is no phase to dispatch an agent onto — dispatch its epic instead.",
		"POST", "/work/"+str(feat, "qualifiedId")+"/dispatch", f.admin, flow)
	issue := f.must(201, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "It fails.", "project": "alpha"})
	f.refused(409, "An issue is never dispatched: "+f.name(f.idOf(issue)), "POST", "/work/"+str(issue, "qualifiedId")+"/dispatch", f.admin, flow)

	f.set(id, "status", "REFINED")
	f.refused(409, "Ticket "+f.name(id)+" is REFINED. REFINED waits for a person or an admin agent to schedule it (READY_FOR_DEV) before it can be dispatched.",
		"POST", path, f.admin, map[string]any{"mode": "PHASE"})
	f.set(id, "status", "READY_FOR_DEV")
	f.set(id, "blocked", true)
	f.refused(409, "Ticket "+f.name(id)+" is blocked, so its READY_FOR_DEV phase is not started — something is in the way and the ticket's"+
		" thread says what. Clear the block once that is resolved, then dispatch.", "POST", path, f.admin, flow)
	f.set(id, "blocked", false)
	f.set(id, "status", "REFINED") // a person's FLOW press at REFINED schedules, but a block still refuses
	f.set(id, "blocked", true)
	f.refused(409, "Ticket "+f.name(id)+" is blocked, so its REFINED phase is not started — something is in the way and the ticket's"+
		" thread says what. Clear the block once that is resolved, then dispatch.", "POST", path, f.admin, flow)
	f.set(id, "blocked", false)
	f.set(id, "status", "READY_FOR_DEV")

	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{"RESERVED_FOR_HUMAN"}})
	f.refused(409, "Ticket "+f.name(id)+" is tagged reserved for human, so no agent is dispatched onto it — a person does this work and"+
		" moves its status by hand. Clear the tag if an agent should take it after all, then dispatch.", "POST", path, f.admin, flow)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{"CONDITION"}})
	f.refused(409, "Ticket "+q+" is tagged condition: other work waits for it, and it is not work of its own. A person or an"+
		" agent moves its status; no agent is dispatched onto it.", "POST", path, f.admin, flow)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{}})

	f.set(id, "assignee", "dana")
	f.set(id, "assignee_claimed", true)
	f.refused(409, "Ticket "+f.name(id)+" is assigned to `dana`, so no agent is dispatched onto it. Ask the holder, clear the assignee ({\"assignee\":null} with `qits work update --overwrite-assignee`), then dispatch.", "POST", path, f.admin, flow)
	f.set(id, "assignee_claimed", false)

	other := f.ticket("alpha", "First")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{{"item": str(other, "qualifiedId"), "status": "DONE"}}})
	f.refused(409, "Ticket "+q+" needs "+str(other, "qualifiedId")+" at DONE (now REPORTED), so its implementation does not start"+
		" yet. Dispatch it once those are met, or change its needs.", "POST", path, f.admin, flow)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{}})

	f.set(id, "status", "DONE")
	f.refused(409, "Ticket "+f.name(id)+" is DONE, so there is no phase left to start — what remains is a person's to decide, and an"+
		" agent is not dispatched onto work that is over or that was decided against.", "POST", path, f.admin, flow)
	if len(ws.Dispatches) != 0 {
		t.Fatalf("a refused press dispatched: %v", ws.Dispatches)
	}
}

// With no dispatch wired a press is a 503; a project with no wrapper is a
// 409; the agent side failing is Java's 502, anything else a 500.
func TestDispatchNeedsItsWiring(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	beta := f.ticket("beta", "Elsewhere")
	f.refused(409, "Project beta has no wrapper repository (beta-beta), so there is nothing to dispatch an agent onto.",
		"POST", "/work/"+str(beta, "qualifiedId")+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})

	ws.DispatchErr = &workspaces.DispatchError{Message: "Could not dispatch an agent onto ticket/" + q + ": down"}
	f.refused(502, "Could not dispatch an agent onto ticket/"+q+": down", "POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})
	ws.DispatchErr = errors.New("boom")
	if code, _ := f.call("POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"}); code != 500 {
		t.Fatalf("an unexpected failure: %d", code)
	}
	ws.DispatchErr = nil

	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Err = errors.New("githost down")
	if code, _ := f.call("POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"}); code != 500 {
		t.Fatalf("an unreadable githost: %d", code)
	}
	gh.Err = nil

	f.env.Deps.Dispatch = nil
	f.refused(503, "No workspaces context is configured, so no agent can be dispatched onto ticket "+f.name(id)+".",
		"POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})
}

// A PHASE press at READY_FOR_DEV starts the implement phase: the item
// moves to IMPLEMENTING, the agent holds it, and the thread says so.
func TestDispatchStartsThePhase(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.set(id, "status", "READY_FOR_DEV")
	f.set(id, "pre_approved_by", "dana")
	row := int64(41)
	ws.Made = workspaces.Dispatched{AgentID: testkit.AgentID, WorkspaceRowID: &row, Fresh: true, AgentLaunch: text("SCHEDULED")}
	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "POST", api+"/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	want := `{"dispatch":{"qualifiedId":"` + q + `","archetype":"TICKET","phase":"implement","mode":"PHASE","agentId":"` + testkit.AgentID + `",` +
		`"workspaceRowId":41,"repositoryName":"alpha-alpha","branch":"ticket/` + q + `","fresh":true,"agentLaunch":"SCHEDULED",` +
		`"assignee":"` + q + `"}}`
	if strings.TrimSpace(string(raw)) != want {
		t.Fatalf("answer\n%s\nwant\n%s", raw, want)
	}
	if f.status(q) != "IMPLEMENTING" || f.row(id, "dispatch_continues") != false || f.row(id, "pre_approved_by") != nil ||
		f.row(id, "assignee") != q || f.row(id, "assignee_type") != "AGENT" || f.row(id, "assignee_id::text") != testkit.AgentID || f.row(id, "assignee_claimed") != false {
		t.Fatalf("row: %s %v %v %v", f.status(q), f.row(id, "dispatch_continues"), f.row(id, "pre_approved_by"), f.row(id, "assignee"))
	}
	d := ws.Dispatches[0]
	if d.Wrapper != (workspaces.Wrapper{ProjectSlug: "alpha", Name: "alpha-alpha"}) || d.Branch != "ticket/"+q || d.Subject.WorkID != id || d.Subject.QualifiedID != q ||
		d.Subject.Status != "IMPLEMENTING" || d.Subject.Archetype != "TICKET" ||
		!strings.Contains(d.Instruction, "Implement ticket") || !strings.Contains(d.Instruction, q) {
		t.Fatalf("dispatched %+v", d)
	}
	said := f.said(q)
	if said[len(said)-1] != "Dispatched a coding agent onto `ticket/"+q+"` for the implement phase. Assignee: `"+q+"`."+
		" This run stops after that phase: the next one starts when somebody presses again." {
		t.Fatalf("said %q", said)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); !strings.Contains(names, "EntityTransitioned") || !strings.Contains(names, "EntityAssigned") {
		t.Fatalf("events %s", names)
	}
	// The same agent again: no EntityAssigned.
	f.env.Bus.Reset()
	f.press(200, q, "FLOW", f.admin)
	if strings.Contains(strings.Join(f.env.Bus.Names(), ","), "EntityAssigned") || f.row(id, "dispatch_continues") != true {
		t.Fatalf("again: %v", f.env.Bus.Names())
	}
}

// A person's FLOW press at REFINED schedules the item first; at REPORTED it
// records the person's pre-approval, which a PHASE press clears.
func TestAPersonsFlowPress(t *testing.T) {
	f, _, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.press(200, q, "FLOW", f.admin)
	if f.status(q) != "REPORTED" || f.row(id, "pre_approved_by") != "dev" || f.row(id, "dispatch_continues") != true {
		t.Fatalf("reported: %s %v", f.status(q), f.row(id, "pre_approved_by"))
	}
	f.press(200, q, "PHASE", f.admin)
	if f.row(id, "pre_approved_by") != nil {
		t.Fatalf("PHASE kept %v", f.row(id, "pre_approved_by"))
	}
	f.set(id, "status", "REFINED")
	f.set(id, "pre_approved_by", "dev")
	got := f.press(200, q, "FLOW", f.admin)
	if got["phase"] != "implement" || f.status(q) != "IMPLEMENTING" || f.row(id, "pre_approved_by") != nil {
		t.Fatalf("scheduled: %v %s %v", got, f.status(q), f.row(id, "pre_approved_by"))
	}
}

// openRoom gives the item a refinement room, as its open leaves the row;
// its id.
func (f *fixture) openRoom(entityID string) int64 {
	f.t.Helper()
	var id int64
	if err := f.env.Deps.DB.QueryRow(context.Background(), `insert into refinement (entity_id, project_id, repository_id, label, created_at)
		values ($1, $2, 'wrap-a', 'refining-' || $1, now()) returning id`, entityID, f.alpha).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// A refine press onto an item whose refinement room is open is a 409
// (qits-3459, Java EntityDispatch.refuseRoomRefining) and its state reads
// not dispatchable; past REPORTED the room refuses nothing, and once it is
// gone the refine press goes through.
func TestAnOpenRoomRefusesTheRefinePress(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Being refined")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	ep := f.epic("alpha", "Being planned")
	room := f.openRoom(id)
	epicRoom := f.openRoom(f.idOf(ep))
	says := func(noun, name string, room int64) string {
		return fmt.Sprintf("%s %s has a refinement room open (refinement %d), so no agent is dispatched to refine it beside"+
			" the room — two authors on one draft would overwrite each other. Finish refining in the room, or discard it,"+
			" then dispatch.", noun, name, room)
	}
	f.refused(409, says("Ticket", q, room), "POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})
	f.refused(409, says("Ticket", q, room), "POST", "/work/"+q+"/dispatch", f.admin, map[string]any{"mode": "FLOW"})
	eq := str(ep, "qualifiedId")
	f.refused(409, says("Epic", eq, epicRoom), "POST", "/work/"+eq+"/dispatch", f.admin, map[string]any{"mode": "PHASE"})
	if f.state(q)["dispatchable"] != false || f.state(eq)["dispatchable"] != false {
		t.Fatalf("dispatchable: %v %v", f.state(q), f.state(eq))
	}
	if len(ws.Dispatches) != 0 || f.row(id, "pre_approved_by") != nil {
		t.Fatalf("a refused press wrote: %v %v", ws.Dispatches, f.row(id, "pre_approved_by"))
	}
	f.set(id, "status", "READY_FOR_DEV")
	if f.state(q)["dispatchable"] != true {
		t.Fatalf("ready: %v", f.state(q))
	}
	if got := f.press(200, q, "PHASE", f.admin); got["phase"] != "implement" {
		t.Fatalf("ready: %v", got)
	}
	if _, err := f.env.Deps.DB.Exec(context.Background(), "delete from refinement where id = $1", epicRoom); err != nil {
		t.Fatal(err)
	}
	if got := f.press(200, eq, "PHASE", f.admin); got["phase"] != "refine" {
		t.Fatalf("gone: %v", got)
	}
}

// An agent already running is left to carry on, or handed the phase the
// press started.
func TestDispatchOntoARunningAgent(t *testing.T) {
	f, ws, _ := dispatching(t)
	ws.Made = workspaces.Dispatched{AgentLaunch: text("SKIPPED_RUNNING")}
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.set(id, "status", "IMPLEMENTING")
	f.press(200, q, "PHASE", f.admin)
	said := f.said(q)
	if said[len(said)-1] != "An agent is already working on this ticket on `ticket/"+q+"`; left it to carry on. Assignee: `"+q+"`."+
		" It stops after its current phase: the next one starts when somebody presses again." || len(ws.Turns()) != 0 {
		t.Fatalf("left: %q %v", said, ws.Turns())
	}
	f.set(id, "status", "READY_FOR_DEV")
	f.press(200, q, "FLOW", f.admin)
	if said := f.said(q); said[len(said)-1] != "An agent was already working on this ticket on `ticket/"+q+"`; handed it the implement"+
		" phase. Assignee: `"+q+"`." || len(ws.Turns()) != 1 {
		t.Fatalf("handed: %q", said)
	}
	f.set(id, "status", "READY_FOR_DEV")
	ws.Outcome, ws.Detail = workspaces.CouldNot, "socket closed"
	f.press(200, q, "FLOW", f.admin)
	if said := f.said(q); said[len(said)-1] != "Started the implement phase, but its turn could not be handed to the agent already"+
		" running on `ticket/"+q+"`: socket closed. The status stands; prompt the agent by hand. Assignee: `"+q+"`." {
		t.Fatalf("not handed: %q", said)
	}
	f.set(id, "status", "READY_FOR_DEV")
	ws.Detail = ""
	f.press(200, q, "PHASE", f.admin)
	if said := f.said(q); said[len(said)-1] != "Started the implement phase, but its turn could not be handed to the agent already"+
		" running on `ticket/"+q+"`: COULD_NOT. The status stands; prompt the agent by hand. Assignee: `"+q+"`."+
		" This run stops after that phase: the next one starts when somebody presses again." {
		t.Fatalf("no detail: %q", said)
	}
}

// The delivery desk's own refusals and its start_refined approval (Java
// EntityDispatch.deskChecked).
func TestTheDesksPress(t *testing.T) {
	f, ws, _ := dispatching(t)
	desk := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project}, "qits:desk")
	}
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	path := "/work/" + q + "/dispatch"
	rule := map[string]any{"mode": "FLOW", "rule": "ready-tickets"}
	f.refused(403, "The delivery desk may dispatch only the items of its own project.", "POST", path, desk(f.beta), rule)
	f.refused(400, "The delivery desk names the rule it dispatches under.", "POST", path, desk(f.alpha), map[string]any{"mode": "FLOW"})
	f.refused(409, "The delivery loop is off for this project (front_desk.delivery.enabled in .config/qits/project.yml).", "POST", path, desk(f.alpha), rule)
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_enabled = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	issue := f.must(201, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "It fails.", "project": "alpha"})
	f.refused(409, "An issue is never dispatched: "+f.name(f.idOf(issue)), "POST", "/work/"+str(issue, "qualifiedId")+"/dispatch", desk(f.alpha), rule)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{"CONDITION"}})
	f.refused(409, "Ticket "+q+" is tagged condition: other work waits for it, and it is not work of its own. A person or an"+
		" agent moves its status; no agent is dispatched onto it.", "POST", path, desk(f.alpha), rule)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{}})

	f.set(id, "status", "REFINED")
	f.refused(409, "Ticket "+f.name(id)+" is REFINED. REFINED waits for a person or an admin agent to schedule it (READY_FOR_DEV) before it can be"+
		" dispatched. start_refined is off.", "POST", path, desk(f.alpha), rule)
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_start_refined = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	// PHASE at REFINED is still refused as REFINED.
	f.refused(409, "Ticket "+f.name(id)+" is REFINED. REFINED waits for a person or an admin agent to schedule it (READY_FOR_DEV) before it can be dispatched.",
		"POST", path, desk(f.alpha), map[string]any{"mode": "PHASE", "rule": "r"})
	got := f.must(200, "POST", path, desk(f.alpha), rule)["dispatch"].(map[string]any)
	if got["phase"] != "implement" || f.status(q) != "IMPLEMENTING" ||
		f.row(id, "pre_approved_by") != "delivery desk (start-refined, .config/qits/project.yml)" {
		t.Fatalf("scheduled: %v %v", got, f.row(id, "pre_approved_by"))
	}
	if said := f.said(q); !strings.HasSuffix(said[len(said)-1], " Dispatched by the delivery desk under rule `ready-tickets`.") {
		t.Fatalf("said %q", said)
	}
	// Another item at REPORTED: FLOW records the desk's pre-approval.
	next := f.ticket("alpha", "Next")
	nq := str(next, "qualifiedId")
	f.must(200, "POST", "/work/"+nq+"/dispatch", desk(f.alpha), rule)
	if f.row(f.idOf(next), "pre_approved_by") != "delivery desk (start-refined, .config/qits/project.yml)" {
		t.Fatalf("reported: %v", f.row(f.idOf(next), "pre_approved_by"))
	}
	// A person's pre-approval is kept by the desk's press; a PHASE press
	// clears the desk's own.
	f.set(f.idOf(next), "pre_approved_by", "dana")
	f.must(200, "POST", "/work/"+nq+"/dispatch", desk(f.alpha), map[string]any{"mode": "PHASE", "rule": "r"})
	if f.row(f.idOf(next), "pre_approved_by") != "dana" {
		t.Fatalf("kept: %v", f.row(f.idOf(next), "pre_approved_by"))
	}
	f.set(f.idOf(next), "pre_approved_by", "delivery desk (start-refined, .config/qits/project.yml)")
	f.must(200, "POST", "/work/"+nq+"/dispatch", desk(f.alpha), map[string]any{"mode": "PHASE", "rule": "r"})
	if f.row(f.idOf(next), "pre_approved_by") != nil {
		t.Fatalf("cleared: %v", f.row(f.idOf(next), "pre_approved_by"))
	}

	// An item of the project whose agent waits for a workspace refuses
	// the next press.
	queued := "QUEUED"
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, Slot: &queued}}
	third := f.ticket("alpha", "Third")
	f.refused(409, "1 of this project's items waits for a workspace: "+q+". Dispatch again once its lease is granted.",
		"POST", "/work/"+str(third, "qualifiedId")+"/dispatch", desk(f.alpha), rule)
	nid := f.idOf(next)
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-42", Repository: testkit.Repo("wrap-a"), Item: nid, Slot: &queued})
	f.refused(409, "2 of this project's items wait for a workspace: "+q+", "+nq+". Dispatch again once their leases are granted.",
		"POST", "/work/"+str(third, "qualifiedId")+"/dispatch", desk(f.alpha), rule)

	// The targets' workspace capacity (qits-3455): none free refuses, with
	// the refusing targets' reasons; one free passes; an unreadable one
	// passes, as above.
	held := "HELD"
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, Slot: &held}}
	room := &testkit.Leases{Room: &systemleases.Capacity{Grantable: -1, Targets: []systemleases.TargetCapacity{
		{Name: "lab", Detail: "target lab has no free WORKSPACE slot"}, {Name: "ws", Detail: "offline"},
		{Name: "quiet"}, {Name: "big", Grantable: 1, Detail: "fine"}}}}
	f.env.Deps.Capacity = room
	t.Cleanup(func() { f.env.Deps.Capacity = nil })
	f.refused(409, "No target can grant a workspace lease now (running 1, free 0 of 1): lab has no free WORKSPACE slot; offline.",
		"POST", "/work/"+str(third, "qualifiedId")+"/dispatch", desk(f.alpha), rule)
	room.Room = &systemleases.Capacity{}
	f.refused(409, "No target can grant a workspace lease now (running 1, free 0 of 1).",
		"POST", "/work/"+str(third, "qualifiedId")+"/dispatch", desk(f.alpha), rule)
	room.Room = &systemleases.Capacity{Grantable: 1}
	f.must(200, "POST", "/work/"+str(third, "qualifiedId")+"/dispatch", desk(f.alpha), rule)
}

// GET .../dispatch says what a press would start (Java
// EntityDispatch.state), the block's details only when set.
func TestDispatchState(t *testing.T) {
	f, _, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	own := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	code, raw := f.env.Call(t, "GET", api+"/work/"+q+"/dispatch", own, nil)
	want := `{"state":{"qualifiedId":"` + q + `","archetype":"TICKET","status":"REPORTED","nextPhase":"refine","blocked":false,` +
		`"dispatchable":true,"mode":"FLOW","preApprovedBy":null}}`
	if code != 200 || strings.TrimSpace(string(raw)) != want {
		t.Fatalf("%d\n%s\nwant\n%s", code, raw, want)
	}
	f.set(id, "status", "REFINED")
	f.set(id, "dispatch_continues", false)
	if s := f.state(q); s["nextPhase"] != nil || s["dispatchable"] != true || s["mode"] != "PHASE" {
		t.Fatalf("refined: %v", s)
	}
	f.set(id, "blocked", true)
	f.set(id, "blocked_reason", "waits on a fix")
	if s := f.state(q); s["blocked"] != true || s["dispatchable"] != false || s["blockSource"] != "EXPLICIT" || s["blockReason"] != "waits on a fix" {
		t.Fatalf("blocked: %v", s)
	}
	ep := f.epic("alpha", "Billing")
	feat := f.child(str(ep, "qualifiedId"), "Ranges", nil)
	if s := f.state(str(feat, "qualifiedId")); s["mode"] != nil || s["dispatchable"] != false || s["nextPhase"] != nil {
		t.Fatalf("feature: %v", s)
	}
}
func text(s string) *string { return &s }

// Who may read and press a dispatch (qits-3459, Java
// WorkDispatchController): the read binds every caller but a platform-wide
// one to its project claim, and qits:desk-admin presses only beside
// qits:desk.
func TestTheDispatchAuthorization(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	q := str(tk, "qualifiedId")
	path := "/work/" + q + "/dispatch"
	reads := "This token may read the dispatch state of its own project's items only."
	other := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta, "agent": "a-9"}, "qits:agent")
	f.refused(403, reads, "GET", path, other, nil)
	f.refused(403, reads, "GET", path, f.env.Idp.Mint(t, "qits:agent"), nil)
	f.refused(403, reads, "GET", path, f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:desk-admin"), nil)
	if code, _ := f.call("GET", "/work/alpha-999/dispatch", other, nil); code != 404 {
		t.Fatalf("an unknown item: %d", code)
	}
	f.must(200, "GET", path, f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent"), nil)
	f.must(200, "GET", path, f.env.Idp.Mint(t, "qits:admin-agent"), nil)

	presses := "qits:desk-admin dispatches only beside qits:desk, as the delivery desk."
	f.refused(403, presses, "POST", path, f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:desk-admin"),
		map[string]any{"mode": "PHASE"})
	f.refused(403, presses, "POST", path, f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent", "qits:desk-admin"),
		map[string]any{"mode": "PHASE"})
	// The desk's own token passes it, to the desk's refusals.
	f.refused(403, "The delivery desk may dispatch only the items of its own project.", "POST", path,
		f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:agent", "qits:desk", "qits:desk-admin"),
		map[string]any{"mode": "PHASE", "rule": "ready-tickets"})
	if len(ws.Dispatches) != 0 {
		t.Fatalf("a refused press dispatched: %v", ws.Dispatches)
	}
	// What else Java enforces: a plain agent may not press, agent-waiting
	// is qits:system's alone.
	if code, _ := f.call("POST", path, other, map[string]any{"mode": "PHASE"}); code != 403 {
		t.Fatalf("an agent pressed: %d", code)
	}
	if code, _ := f.call("POST", "/work/"+q+"/agent-waiting", f.admin, map[string]any{"waiting": true}); code != 403 {
		t.Fatalf("an admin reported a wait: %d", code)
	}
}

// The no-slot refusal breaks the targets' WORKSPACE leases down into
// running, yielded, other and free, of their held plus grantable
// (qits-4235); a bucket at 0 is left out.
func TestTheNoSlotRefusalBreaksTheLeasesDown(t *testing.T) {
	f, ws, _ := dispatching(t)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_enabled = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	run := f.idOf(f.ticket("alpha", "Running"))
	f.set(run, "assignee", "bot")
	asking := f.idOf(f.ticket("alpha", "Asking"))
	f.set(asking, "assignee", "bot")
	f.set(asking, "blocked", true)
	next := f.ticket("alpha", "Next")
	f.ready(str(next, "qualifiedId"))
	path := "/work/" + str(next, "qualifiedId") + "/dispatch"
	rule := map[string]any{"mode": "FLOW", "rule": "ready-tickets"}
	held, yielded := "HELD", "YIELDED"
	room := &testkit.Leases{Room: &systemleases.Capacity{Held: 3}}
	f.env.Deps.Capacity = room
	t.Cleanup(func() { f.env.Deps.Capacity = nil })

	// One delivery agent, an item-less one, a lease nobody here knows.
	ws.Agents = []workspaces.Agent{{AgentID: "agent-run", Item: run, Slot: &held},
		{AgentID: "agent-loose", Slot: &held}}
	f.refused(409, "No target can grant a workspace lease now (running 1, other 2, free 0 of 3).", "POST", path, desk, rule)

	// A yielded agent on a blocked item still holds its lease.
	asker := workspaces.Agent{AgentID: "agent-ask", Item: asking, Slot: &held, RunState: &yielded}
	ws.Agents = append(ws.Agents, asker)
	f.refused(409, "No target can grant a workspace lease now (running 1, yielded 1, other 1, free 0 of 3).", "POST", path, desk, rule)

	// A blocked item's agent that still runs counts as running, never
	// shrinking the total.
	ws.Agents[2].RunState = nil
	f.refused(409, "No target can grant a workspace lease now (running 2, other 1, free 0 of 3).", "POST", path, desk, rule)
}

// A qits-workspaces that cannot be read leaves the free slots unknown: the desk's press is refused with
// a 503 and dispatches nothing, where an empty answer would have let it through.
func TestTheNoSlotRefusalHoldsWhenTheAgentsCannotBeRead(t *testing.T) {
	f, ws, _ := dispatching(t)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set delivery_enabled = true where id = $1", f.alpha); err != nil {
		t.Fatal(err)
	}
	f.env.Deps.Capacity = &testkit.Leases{Room: &systemleases.Capacity{Held: 3}}
	t.Cleanup(func() { f.env.Deps.Capacity = nil })
	run := f.idOf(f.ticket("alpha", "Running")) // a running item is what makes the slots ask qits-workspaces
	f.set(run, "assignee", "bot")
	next := f.ticket("alpha", "Next")
	f.ready(str(next, "qualifiedId"))
	id := f.idOf(next)
	before := f.row(id, "status")
	held := "HELD"
	ws.Agents = []workspaces.Agent{{AgentID: "agent-run", Item: run, Slot: &held}}
	ws.AgentsErr = errors.New("qits-workspaces is down")

	f.refused(503, "The agents of this project's items could not be read from qits-workspaces, so the free slots are not"+
		" known; nothing was dispatched. Try again.", "POST", "/work/"+str(next, "qualifiedId")+"/dispatch", desk,
		map[string]any{"mode": "FLOW", "rule": "ready-tickets"})
	if got := f.row(id, "status"); got != before {
		t.Fatal("the item moved", before, got)
	}
	if turns := ws.Turns(); len(turns) != 0 {
		t.Fatal("a turn was handed", turns)
	}
}

// The platform's one desk (qits-5058) writes, schedules and dispatches the items
// of every project; start_refined of qits holds for the REFINED ones of all of
// them (qits-5340). No other token of the platform's project does, and no other
// project's desk.
func TestThePlatformsDeskServesEveryProject(t *testing.T) {
	for name, desk := range platformDesks {
		t.Run(name, func(t *testing.T) { servesEveryProject(t, desk) })
	}
}

func servesEveryProject(t *testing.T, deskOf func(*fixture) string) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	token := func(project string, roles ...string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project}, roles...)
	}
	desk := deskOf(f)
	unbound := func(claims map[string]any, roles ...string) string { return f.env.Idp.MintClaims(t, claims, roles...) }
	others := map[string]string{
		"another project's desk of the kind": unbound(map[string]any{"project": f.beta, "context_kind": "desk-delivery"},
			"qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk of another kind without a project": unbound(map[string]any{"context_kind": "desk-session"}, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk without a project and a kind":      unbound(nil, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk whose project is a list": unbound(map[string]any{"project": []string{"p-qits"}, "context_kind": "desk-delivery"},
			"qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk admin without a desk and a project": unbound(map[string]any{"context_kind": "desk-delivery"}, "qits:agent", "qits:desk-admin"),
		"another project's desk":                    token(f.beta, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a plain agent of the project":              token("p-qits", "qits:agent"),
		"a desk admin without a desk":               token("p-qits", "qits:agent", "qits:desk-admin"),
	}
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	path := "/work/" + q
	rule := map[string]any{"mode": "FLOW", "rule": "ready-tickets"}
	f.refused(409, "The delivery loop is off for this project (front_desk.delivery.enabled in .config/qits/project.yml).",
		"POST", path+"/dispatch", desk, rule)
	f.delivery("p-qits", true, true)
	for name, bearer := range others {
		for _, w := range []struct {
			method, path string
			body         any
		}{
			{"PATCH", path, map[string]any{"title": "Taken"}},
			{"POST", path + "/status", map[string]any{"target": "DROPPED", "outcome": "WONT_DO"}},
			{"POST", path + "/dispatch", rule},
			{"POST", "/work", map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "x"}},
		} {
			if code, raw := f.env.Call(t, w.method, api+w.path, bearer, w.body); code != 403 {
				t.Errorf("%s, %s %s: %d %s", name, w.method, w.path, code, raw)
			}
		}
	}
	f.must(200, "PATCH", path, desk, map[string]any{"title": "Fixed by the desk"})
	f.must(201, "POST", "/work", desk, map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "x"})

	// A REFINED item: with start_refined off in qits both doors refuse,
	// whatever the item's own project sets.
	f.ready(q)
	f.set(id, "status", "REFINED")
	f.delivery("p-qits", true, false)
	f.delivery(f.alpha, true, true)
	waits := "Ticket " + f.name(id) + " is REFINED. REFINED waits for a person or an admin agent to schedule it (READY_FOR_DEV) before it can be dispatched."
	unscheduled := "Ticket " + f.name(id) + " cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; "
	f.refused(409, waits+" start_refined is off.", "POST", path+"/dispatch", desk, rule)
	f.refused(409, unscheduled+"test-subject is a machine credential — the delivery desk schedules only under front_desk.delivery.start_refined",
		"POST", path+"/status", desk, target("READY_FOR_DEV"))

	// On in qits alone, it opens the item to the platform's desk and to nobody else.
	f.delivery("p-qits", true, true)
	f.delivery(f.alpha, false, false)
	for name, bearer := range others {
		t.Log(name)
		f.move(403, q, bearer, target("READY_FOR_DEV"))
		f.press(403, q, "FLOW", bearer)
	}
	// The claim "*" is no desk's: it presses nothing and schedules nothing.
	every := unbound(map[string]any{"project": "*", "context_kind": "desk-delivery"}, "qits:agent", "qits:desk", "qits:desk-admin")
	f.move(409, q, every, target("READY_FOR_DEV"))
	f.refused(403, "The delivery desk may dispatch only the items of its own project.", "POST", path+"/dispatch", every, rule)
	own := token(f.alpha, "qits:agent", "qits:desk", "qits:desk-admin")
	f.move(409, q, own, target("READY_FOR_DEV"))
	f.refused(409, "The delivery loop is off for this project (front_desk.delivery.enabled in .config/qits/project.yml).",
		"POST", path+"/dispatch", own, rule)
	plain := token(f.alpha, "qits:agent")
	f.move(409, q, plain, target("READY_FOR_DEV"))
	f.press(403, q, "FLOW", plain)
	f.set(id, "assignee", "bob")
	projectAgent := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project, "context_kind": "project-agent",
			"sub": "tok-project-agent-alpha-bob"}, "qits:agent")
	}
	f.refused(409, unscheduled+"tok-project-agent-alpha-bob is a machine credential — a project agent schedules only under"+
		" front_desk.delivery.start_refined", "POST", path+"/status", projectAgent(f.alpha), target("READY_FOR_DEV"))
	f.move(403, q, projectAgent("p-qits"), target("READY_FOR_DEV"))
	f.set(id, "assignee", nil)
	if f.status(q) != "REFINED" || len(ws.Dispatches) != 0 {
		t.Fatalf("somebody else scheduled it: %s %v", f.status(q), ws.Dispatches)
	}

	f.move(200, q, desk, target("READY_FOR_DEV"))
	if f.status(q) != "READY_FOR_DEV" || len(ws.Dispatches) != 0 {
		t.Fatalf("scheduled: %s %v", f.status(q), ws.Dispatches)
	}
	f.set(id, "status", "REFINED")
	f.must(200, "POST", path+"/dispatch", desk, map[string]any{"mode": "FLOW", "rule": "start-refined"})
	if f.status(q) != "IMPLEMENTING" || len(ws.Dispatches) != 1 {
		t.Fatalf("dispatched: %s %v", f.status(q), ws.Dispatches)
	}
	// Closing it is the desk's too.
	other := str(f.ticket("beta", "Old"), "qualifiedId")
	f.must(200, "POST", "/work/"+other+"/status", desk, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
}

// While the platform's project cannot be read, its desk without a project claim
// still writes and closes the items of every project, but has no start_refined
// and dispatches nothing (qits-5426).
func TestTheDeskWithoutAClaimWhileThePlatformsProjectIsUnread(t *testing.T) {
	f, ws, _ := dispatching(t)
	desk := f.claimlessDesk()
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.must(200, "PATCH", "/work/"+q, desk, map[string]any{"title": "Fixed by the desk"})
	f.refused(503, "The delivery settings of the platform's project could not be read, so nothing was dispatched. Try again.",
		"POST", "/work/"+q+"/dispatch", desk, map[string]any{"mode": "FLOW", "rule": "ready-tickets"})
	f.set(id, "status", "REFINED")
	f.refused(409, "Ticket "+q+" cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; "+
		"test-subject is a machine credential — the delivery desk schedules only under front_desk.delivery.start_refined",
		"POST", "/work/"+q+"/status", desk, target("READY_FOR_DEV"))
	if len(ws.Dispatches) != 0 {
		t.Fatalf("dispatched: %v", ws.Dispatches)
	}
	f.must(200, "POST", "/work/"+q+"/status", desk, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
}

// The desk's FLOW press at REPORTED carries an item of any project on to
// implement once its own agent refined it, under start_refined of qits; turned
// off in between, the pre-approval is withdrawn; not readable, it is kept
// (qits-5340).
func TestThePlatformsDeskPreApprovesInEveryProject(t *testing.T) {
	for name, desk := range platformDesks {
		t.Run(name, func(t *testing.T) { preApprovesInEveryProject(t, desk) })
	}
}

func preApprovesInEveryProject(t *testing.T, deskOf func(*fixture) string) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	f.delivery("p-qits", true, true)
	const byTheDesk = "delivery desk (start-refined, .config/qits/project.yml)"
	const waits = "Refined; waiting for a person to schedule it (READY_FOR_DEV)."
	agent := f.agent(f.alpha, testkit.AgentID)
	// pressed is an item of alpha the desk pressed FLOW on at REPORTED, with its agent at work.
	pressed := func(title string) (string, string) {
		t.Helper()
		tk := f.ticket("alpha", title)
		id, q := f.idOf(tk), str(tk, "qualifiedId")
		f.ready(q)
		ws.Agents = nil
		f.must(200, "POST", "/work/"+q+"/dispatch", deskOf(f), map[string]any{"mode": "FLOW", "rule": "backlog-order"})
		if f.status(q) != "REPORTED" || f.row(id, "pre_approved_by") != byTheDesk {
			t.Fatalf("pressed: %s %v", f.status(q), f.row(id, "pre_approved_by"))
		}
		ws.Agents = []workspaces.Agent{{AgentID: testkit.AgentID, Repository: testkit.Repo("wrap-a"), Item: id}}
		return id, q
	}

	id, q := pressed("Goes on")
	f.move(200, q, agent, target("REFINED"))
	if f.status(q) != "IMPLEMENTING" || f.row(id, "pre_approved_by") != nil {
		t.Fatalf("goes on: %s %v %q", f.status(q), f.row(id, "pre_approved_by"), f.said(q))
	}

	for name, off := range map[string][2]bool{"start_refined off": {true, false}, "the loop off": {false, true}} {
		id, q = pressed(name)
		f.delivery("p-qits", off[0], off[1])
		f.move(200, q, agent, target("REFINED"))
		if f.status(q) != "REFINED" || f.row(id, "pre_approved_by") != nil || last(f.said(q)) != waits {
			t.Fatalf("%s: %s %v %q", name, f.status(q), f.row(id, "pre_approved_by"), f.said(q))
		}
		f.delivery("p-qits", true, true)
	}

	// The platform's project cannot be read: the pre-approval is kept, and the
	// boot sweep, which carries no caller, resumes the run once it can be. The
	// sweep reads the items with needs, so this one has a met one.
	first := f.ticket("alpha", "First")
	f.set(f.idOf(first), "status", "DONE")
	id, q = pressed("Kept")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{{"item": str(first, "qualifiedId"), "status": "DONE"}}})
	rename := func(slug string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set slug = $1 where id = 'p-qits'", slug); err != nil {
			t.Fatal(err)
		}
	}
	rename("gone")
	f.move(200, q, agent, target("REFINED"))
	if f.status(q) != "REFINED" || f.row(id, "pre_approved_by") != byTheDesk || last(f.said(q)) != waits {
		t.Fatalf("kept: %s %v %q", f.status(q), f.row(id, "pre_approved_by"), f.said(q))
	}
	rename("qits")
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(context.Background()); n != 1 || f.status(q) != "IMPLEMENTING" {
		t.Fatalf("the sweep: %d %s", n, f.status(q))
	}
}

// What holds an item back in qits holds the platform's desk back in every
// project: a block, the tag reserved for human and unmet needs refuse its press.
func TestThePlatformsDeskIsHeldBackInEveryProject(t *testing.T) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	f.delivery("p-qits", true, true)
	desk := f.platformDesk()
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.set(id, "status", "REFINED")
	refused := func(why string) {
		t.Helper()
		code, body := f.call("POST", "/work/"+q+"/dispatch", desk, map[string]any{"mode": "FLOW", "rule": "start-refined"})
		if code != 409 || !strings.Contains(str(body, "message"), why) || f.status(q) != "REFINED" {
			t.Fatalf("%s: %d %v %s", why, code, body, f.status(q))
		}
	}
	f.set(id, "blocked", true)
	refused(" is blocked, so its REFINED phase is not started")
	f.set(id, "blocked", false)
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{"RESERVED_FOR_HUMAN"}})
	refused(" is tagged reserved for human, so no agent is dispatched onto it")
	other := str(f.ticket("alpha", "First"), "qualifiedId")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{}, "needs": []map[string]any{{"item": other, "status": "DONE"}}})
	refused(" needs " + other + " at DONE")
	if len(ws.Dispatches) != 0 {
		t.Fatalf("dispatched: %v", ws.Dispatches)
	}
}
