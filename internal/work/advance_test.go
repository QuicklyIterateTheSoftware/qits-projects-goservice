package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func last(said []string) string {
	if len(said) == 0 {
		return ""
	}
	return said[len(said)-1]
}

// A FLOW run moved on hands its agent the next phase, and once spoken
// starts it (Java PhaseAdvance.handOff); a PHASE run, an item with no
// agent, or a project with no wrapper starts nothing.
func TestTheNextPhaseIsHandedOn(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	branch := "`ticket/" + q + "`"
	for _, c := range []struct {
		outcome, detail, said, status string
	}{
		{workspaces.Delivered, "", "Started the verify phase: the agent working in the workspace on " + branch + " was told.", "VERIFYING"},
		{workspaces.Launched, "", "Started the verify phase: no agent was running in the workspace on " + branch + ", so one was launched to take it.", "VERIFYING"},
		{workspaces.Resumed, "", "Started the verify phase: the agent on " + branch + " had stopped, so it was resumed to take it.", "VERIFYING"},
		{workspaces.CouldNot, "socket closed", "Could not start the verify phase: socket closed. The ticket is IMPLEMENTED and nothing is running on it.", "IMPLEMENTED"},
		{workspaces.CouldNot, "", "Could not start the verify phase. The ticket is IMPLEMENTED and nothing is running on it.", "IMPLEMENTED"},
	} {
		f.set(id, "status", "IMPLEMENTING")
		ws.Outcome, ws.Detail = c.outcome, c.detail
		f.move(200, q, f.admin, target("IMPLEMENTED"))
		if got := last(f.said(q)); got != c.said || f.status(q) != c.status {
			t.Fatalf("%s: %q %s", c.outcome, got, f.status(q))
		}
		if turn := ws.Turns()[len(ws.Turns())-1]; turn.WorkID != id || !strings.Contains(turn.Text, "Verify ticket") {
			t.Fatalf("turn %+v", turn)
		}
	}
	before := len(f.said(q))
	turns := len(ws.Turns())
	f.set(id, "status", "IMPLEMENTING")
	ws.Outcome = workspaces.NoAgent
	f.move(200, q, f.admin, target("IMPLEMENTED"))
	if len(f.said(q)) != before || f.status(q) != "IMPLEMENTED" || len(ws.Turns()) != turns+1 {
		t.Fatalf("no agent: %q", f.said(q))
	}
	// One phase only: nobody is told.
	f.set(id, "status", "IMPLEMENTING")
	f.set(id, "dispatch_continues", false)
	ws.Outcome = workspaces.Delivered
	f.move(200, q, f.admin, target("IMPLEMENTED"))
	if len(ws.Turns()) != turns+1 || f.status(q) != "IMPLEMENTED" {
		t.Fatalf("a PHASE run was handed on: %v", ws.Turns())
	}
	// Reserved for a person: nobody is told either.
	f.set(id, "dispatch_continues", true)
	f.set(id, "status", "IMPLEMENTING")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{"RESERVED_FOR_HUMAN"}})
	f.move(200, q, f.admin, target("IMPLEMENTED"))
	if len(ws.Turns()) != turns+1 {
		t.Fatal("a reserved item was handed on")
	}
	// A project with no wrapper has no branch to start a phase on.
	beta := f.ticket("beta", "Elsewhere")
	f.set(f.idOf(beta), "status", "IMPLEMENTING")
	f.move(200, str(beta, "qualifiedId"), f.admin, target("IMPLEMENTED"))
	if len(ws.Turns()) != turns+1 {
		t.Fatal("a project with no wrapper was handed on")
	}
	// No dispatch wired: nobody is told.
	f.env.Deps.Dispatch = nil
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"tags": []string{}})
	f.set(id, "status", "IMPLEMENTING")
	f.move(200, q, f.admin, target("IMPLEMENTED"))
	if len(ws.Turns()) != turns+1 {
		t.Fatal("handed on with no dispatch wired")
	}
}

// A dropped item's agent is told to stop (Java
// PhaseAdvance.tellTheAgentToStop).
func TestADroppedItemsAgentIsToldToStop(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	other := f.ticket("alpha", "Better")
	id, q, oq := f.idOf(tk), str(tk, "qualifiedId"), str(other, "qualifiedId")
	f.set(id, "status", "IMPLEMENTING")
	f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "SUPERSEDED", "supersededBy": oq})
	turn := ws.Turns()[len(ws.Turns())-1]
	if turn.Text != "`"+q+"` was moved to DROPPED by dev, outcome SUPERSEDED, superseded by `"+oq+"`. Stop work on it now. Do not"+
		" transition it, and do not comment on it as if a phase ran. Leave the workspace standing." {
		t.Fatalf("turn %q", turn.Text)
	}
	if got := last(f.said(q)); got != "Told the agent working on `ticket/"+q+"` that `"+q+"` was dropped, and to stop work on it." {
		t.Fatalf("said %q", got)
	}
	ws.Outcome, ws.Detail = workspaces.CouldNot, "gone"
	f.set(id, "status", "IMPLEMENTING")
	f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if got := last(f.said(q)); got != "Could not tell an agent on `ticket/"+q+"` that `"+q+"` was dropped: gone. The ticket is DROPPED"+
		" and nothing was told to stop." {
		t.Fatalf("said %q", got)
	}
	if !strings.Contains(ws.Turns()[len(ws.Turns())-1].Text, "outcome WONT_DO. Stop work") {
		t.Fatalf("turn %q", ws.Turns()[len(ws.Turns())-1].Text)
	}
	ws.Detail = ""
	f.set(id, "status", "IMPLEMENTING")
	f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if got := last(f.said(q)); !strings.HasPrefix(got, "Could not tell an agent on `ticket/"+q+"` that `"+q+"` was dropped. The") {
		t.Fatalf("said %q", got)
	}
	n := len(f.said(q))
	ws.Outcome = workspaces.NoAgent
	f.set(id, "status", "IMPLEMENTING")
	f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if len(f.said(q)) != n {
		t.Fatalf("no agent: %q", f.said(q))
	}
	// A reopen starts nothing.
	turns := len(ws.Turns())
	f.move(200, q, f.admin, target("REPORTED"))
	if len(ws.Turns()) != turns {
		t.Fatal("a reopen handed a turn")
	}
}

// A FLOW run that has just refined is scheduled on its pre-approval and
// carries on into implement; with none it waits for a person (Java
// PhaseAdvance's REFINED arm).
func TestARefinedFlowRun(t *testing.T) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.set(id, "pre_approved_by", "dana")
	f.move(200, q, f.admin, target("REFINED"))
	if f.status(q) != "IMPLEMENTING" || f.row(id, "pre_approved_by") != nil ||
		last(f.said(q)) != "Started the implement phase: the agent working in the workspace on `ticket/"+q+"` was told." {
		t.Fatalf("scheduled: %s %v %q", f.status(q), f.row(id, "pre_approved_by"), f.said(q))
	}
	// No pre-approval and a live agent: the thread says the run waits.
	f.set(id, "status", "REPORTED")
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id}}
	f.move(200, q, f.admin, target("REFINED"))
	if f.status(q) != "REFINED" || last(f.said(q)) != "Refined; waiting for a person to schedule it (READY_FOR_DEV)." {
		t.Fatalf("waits: %s %q", f.status(q), f.said(q))
	}
	// The desk's pre-approval with the loop off in qits is withdrawn, whatever
	// the item's project sets.
	f.delivery(f.alpha, true, true)
	f.set(id, "status", "REPORTED")
	f.set(id, "pre_approved_by", "delivery desk (start-refined, .config/qits/project.yml)")
	f.move(200, q, f.admin, target("REFINED"))
	if f.status(q) != "REFINED" || f.row(id, "pre_approved_by") != nil {
		t.Fatalf("withdrawn: %s %v", f.status(q), f.row(id, "pre_approved_by"))
	}
	// With the loop and start_refined on in qits, the desk schedules it.
	f.delivery(f.alpha, false, false)
	f.delivery("p-qits", true, true)
	f.set(id, "status", "REPORTED")
	f.set(id, "pre_approved_by", "delivery desk (start-refined, .config/qits/project.yml)")
	f.move(200, q, f.admin, target("REFINED"))
	if f.status(q) != "IMPLEMENTING" {
		t.Fatalf("the desk's: %s", f.status(q))
	}
}

// A run held at REFINED by its needs resumes once they are met, on the
// needs write, the met need's move, or the boot sweep (Java
// PhaseAdvance.resumeHeld).
func TestAHeldRunResumes(t *testing.T) {
	f, _, _ := dispatching(t)
	first := f.ticket("alpha", "First")
	fid, fq := f.idOf(first), str(first, "qualifiedId")
	held := func(title string) (string, string) {
		tk := f.ticket("alpha", title)
		id, q := f.idOf(tk), str(tk, "qualifiedId")
		f.ready(q)
		f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{{"item": fq, "status": "IMPLEMENTED"}}})
		f.set(id, "status", "REFINED")
		f.set(id, "pre_approved_by", "dana")
		return id, q
	}
	_, q1 := held("Second")
	// The need is met by the move of the item it names.
	f.set(fid, "status", "IMPLEMENTING")
	f.move(200, fq, f.admin, target("IMPLEMENTED"))
	if f.status(q1) != "IMPLEMENTING" {
		t.Fatalf("on the met need: %s", f.status(q1))
	}
	// A needs write that leaves none unmet resumes it.
	id2, q2 := held("Third")
	f.set(fid, "status", "REPORTED")
	f.set(id2, "status", "REFINED")
	f.must(200, "PATCH", "/work/"+q2, f.admin, map[string]any{"needs": []map[string]any{}})
	if f.status(q2) != "IMPLEMENTING" {
		t.Fatalf("on the needs write: %s", f.status(q2))
	}
	// The boot sweep resumes a run whose need was met while nobody listened.
	id3, q3 := held("Fourth")
	f.set(fid, "status", "DONE")
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(context.Background()); n != 1 || f.status(q3) != "IMPLEMENTING" {
		t.Fatalf("the sweep: %d %s", n, f.status(q3))
	}
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(context.Background()); n != 0 {
		t.Fatalf("again: %d", n)
	}
	_ = id3
	f.env.Deps.DB.Close()
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(context.Background()); n != 0 {
		t.Fatalf("no database: %d", n)
	}
}

// A VERIFIED item asks qits-release for its branches' release; a ticket
// with nothing left to release, or whose wrapper release ended, is moved
// to DONE by the platform (Java PhaseAdvance.releaseAgentBranches and
// TicketWrapperDone.verified).
func TestAVerifiedItemAsksForItsRelease(t *testing.T) {
	f, ws, rel := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	verify := func(want string) {
		t.Helper()
		f.set(id, "status", "VERIFYING")
		f.move(200, q, f.admin, target("VERIFIED"))
		if s := f.status(q); s != want {
			t.Fatalf("status %s, want %s", s, want)
		}
	}
	verify("VERIFIED")
	if n := len(rel.verified); n != 1 || rel.verified[0].ReadOnly {
		t.Fatalf("no agent: asked %+v", rel.verified)
	}
	ep := f.epic("alpha", "Billing")
	f.set(f.idOf(ep), "status", "VERIFYING")
	f.move(200, str(ep, "qualifiedId"), f.admin, target("VERIFIED"))
	if n := len(rel.verified); n != 2 || rel.verified[1].ReadOnly || rel.verified[1].WrapperBranch != "epic/"+str(ep, "qualifiedId") {
		t.Fatalf("an epic: asked %+v", rel.verified)
	}

	old, live := "OBSOLETE", "ACTIVE"
	ws.Agents = []workspaces.Agent{
		{AgentID: "agent-40", Repository: testkit.Repo(""), Item: id, State: &old, Branches: []workspaces.Branch{{Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q}}},
		{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, State: &live, Branches: []workspaces.Branch{
			{Repository: testkit.Repo("wrap-a"), Branch: "ticket/" + q}, {Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q},
			{Repository: testkit.Repo(f.repoB), Branch: "ticket/" + q + "0"}, {Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q + "-"}}},
	}
	rel.released = app.Released{Sentence: "Asked for the release of `ticket/" + q + "`."}
	verify("VERIFIED")
	got := rel.verified[len(rel.verified)-1]
	if got.ItemID != id || got.QualifiedID != q || got.Archetype != "TICKET" || got.ProjectID != f.alpha ||
		got.WrapperRepositoryID != "wrap-a" || got.WrapperBranch != "ticket/"+q || got.Requester != "dev" || len(got.Branches) != 2 ||
		strings.Join(got.OutOfScope, ",") != "ticket/"+q+"0,ticket/"+q+"-" {
		t.Fatalf("asked %+v", got)
	}
	if last(f.said(q)) != "Asked for the release of `ticket/"+q+"`." {
		t.Fatalf("said %q", f.said(q))
	}
	// The wrapper release already ended: DONE after the wait, with an agent too (qits-5620).
	closes := func() {
		t.Helper()
		verify("VERIFIED")
		f.waited()
		f.checks()
		f.is(q, "DONE", "after the wait")
	}
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "qits-release-7", Version: "2026.1207.1"}
	closes()
	if got := last(f.said(q)); got != "The wrapper release request `qits-release-7` carrying `ticket/"+q+"` is **FINALIZED**: `2026.1207.1`"+
		" reached main. The platform moves this ticket to **DONE**." {
		t.Fatalf("finalized: %q", got)
	}
	// Nothing left to release: the same.
	rel.ending = app.WrapperEnding{}
	rel.released = app.Released{NothingToRelease: true}
	closes()
	if got := last(f.said(q)); got != "Nothing was left to release for this ticket, so no wrapper release request will end for it: the"+
		" platform moves it to **DONE**." {
		t.Fatalf("nothing: %q", got)
	}
	// qits-release unknown: nothing is said, the ticket stays.
	n := len(f.said(q))
	rel.err = errors.New("unknown")
	verify("VERIFIED")
	if len(f.said(q)) != n {
		t.Fatalf("unknown: %q", f.said(q))
	}
	// No release requests wired: silence, as Java with no agent lookup.
	f.env.Deps.Releases = nil
	verify("VERIFIED")
	if len(f.said(q)) != n {
		t.Fatalf("unwired: %q", f.said(q))
	}
	// A project with no wrapper: the branch cannot be named.
	f.env.Deps.Releases = rel
	rel.err = nil
	beta := f.ticket("beta", "Elsewhere")
	bid, bq := f.idOf(beta), str(beta, "qualifiedId")
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-50", Repository: testkit.Repo(f.repoB), Item: bid})
	f.set(bid, "status", "VERIFYING")
	f.move(200, bq, f.admin, target("VERIFIED"))
	if got := last(f.said(bq)); got != "The ticket's branch cannot be named, so no release was asked for." {
		t.Fatalf("no wrapper: %q", got)
	}
}

// Back from VERIFIED, the thread names the release request that still
// carries the item's branch (Java
// PhaseAdvance.noteTheReleaseThatStandsOpen).
func TestTheReleaseThatStandsOpen(t *testing.T) {
	f, ws, rel := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, Branches: []workspaces.Branch{
		{Repository: testkit.Repo("wrap-a"), Branch: "ticket/" + q}, {Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q + "-api"},
		{Repository: testkit.Repo("repo-a"), Branch: "unrelated"}}}}
	rel.open = "qits-release-rr-3"
	ws.Outcome = workspaces.NoAgent
	f.set(id, "status", "VERIFIED")
	f.move(200, q, f.admin, target("VERIFYING"))
	said := f.said(q)
	if len(rel.asked) != 2 || said[len(said)-1] != "Release request qits-release-rr-3 still names `ticket/"+q+"-api` as a source:"+
		" the release was not withdrawn, and withdrawing or declining it is a person's decision." {
		t.Fatalf("%v %q", rel.asked, said)
	}
	// Unknown: nothing is said.
	n := len(said)
	rel.err = errors.New("unknown")
	f.set(id, "status", "VERIFIED")
	f.move(200, q, f.admin, target("VERIFYING"))
	if len(f.said(q)) != n {
		t.Fatalf("unknown: %q", f.said(q))
	}
	// No live agent: nothing is asked.
	rel.err = nil
	ws.Agents = nil
	asked := len(rel.asked)
	f.set(id, "status", "VERIFIED")
	f.move(200, q, f.admin, target("VERIFYING"))
	if len(rel.asked) != asked {
		t.Fatal("asked with no agent")
	}
}

// closedRooms keeps whose rooms were discarded.
type closedRooms struct {
	discarded []string
	before    func() // called as a room is discarded
}

func (c *closedRooms) DiscardOf(_ context.Context, id string) {
	c.before()
	c.discarded = append(c.discarded, id)
}

// The wrapper-done reconcile closes each VERIFIED ticket whose wrapper
// release ended (Java TicketWrapperDone.reconcile); an unknown answer, or
// a project with no wrapper, closes nothing.
func TestTheWrapperDoneReconcile(t *testing.T) {
	f, _, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	a, b := f.ticket("alpha", "Fix it"), f.ticket("beta", "Elsewhere")
	f.set(f.idOf(a), "status", "VERIFIED")
	f.set(f.idOf(b), "status", "VERIFIED")
	// The DONE is told before the room goes, which asks qits-workspaces: no
	// event is lost when the process ends meanwhile.
	rooms := &closedRooms{before: func() {
		done := false
		for _, e := range f.env.Bus.Snapshot() {
			raw, _ := json.Marshal(e.Payload)
			done = done || e.Name == "EntityTransitioned" && strings.Contains(string(raw), "DONE")
		}
		if !done || !strings.HasPrefix(last(f.said(str(a, "qualifiedId"))), "The platform looked for branches") {
			t.Error("the room goes before its item's DONE is told")
		}
	}}
	f.env.Deps.Refinements = rooms
	rel.err = errors.New("unknown")
	if n := svc.ReconcileVerified(context.Background()); n != 0 {
		t.Fatalf("unknown: %d", n)
	}
	rel.err = nil
	if n := svc.ReconcileVerified(context.Background()); n != 0 {
		t.Fatalf("not ended: %d", n)
	}
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	rel.released = app.Released{NothingToRelease: true}
	if n := svc.ReconcileVerified(context.Background()); n != 1 || f.status(str(a, "qualifiedId")) != "DONE" ||
		f.status(str(b, "qualifiedId")) != "VERIFIED" {
		t.Fatalf("ended: %d", n)
	}
	// Its room goes with it, whoever closes it (qits-5413).
	if len(rooms.discarded) != 1 || rooms.discarded[0] != f.idOf(a) {
		t.Fatalf("discarded the rooms of %v", rooms.discarded)
	}
	if got := last(f.said(str(a, "qualifiedId"))); !strings.HasPrefix(got, "The platform looked for branches named `ticket/"+str(a, "qualifiedId")+"` and `external/") {
		t.Fatalf("said %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	svc.KeepReconcilingVerified(ctx, time.Millisecond, 5*time.Millisecond)
	f.env.Deps.DB.Close()
	if n := svc.ReconcileVerified(context.Background()); n != 0 {
		t.Fatalf("no database: %d", n)
	}
}

// Not owning the dispatch, a move tells no agent its new state.
func TestNoSignalsWithoutTheDispatch(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	tk := f.ticket("alpha", "Fix it")
	f.set(f.idOf(tk), "status", "IMPLEMENTING")
	f.move(200, str(tk, "qualifiedId"), f.admin, target("IMPLEMENTED"))
	if len(ws.Signals()) != 0 || len(ws.Turns()) != 0 {
		t.Fatalf("told %v %v", ws.Signals(), ws.Turns())
	}
}
