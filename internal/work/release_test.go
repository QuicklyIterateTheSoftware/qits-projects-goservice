package work_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const asksAgain = "The platform asks again every 10 minutes."

// verifiedTicket is an alpha ticket with an agent that pushed its branch to
// the wrapper and to repo-a, moved to VERIFIED.
func verifiedTicket(f *fixture, agents *[]workspaces.Agent) (id, q string, verify func()) {
	tk := f.ticket("alpha", "Fix it")
	id, q = str(tk, "id"), str(tk, "qualifiedId")
	*agents = append(*agents, workspaces.Agent{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, Branches: []workspaces.Branch{
		{Repository: testkit.Repo("wrap-a"), Branch: "ticket/" + q}, {Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q}}})
	return id, q, func() {
		f.t.Helper()
		f.set(id, "status", "VERIFYING")
		f.move(200, q, f.admin, target("VERIFIED"))
	}
}

// A release that could not be asked for keeps the ticket VERIFIED. The pass
// asks again until it is asked for, the thread hears the failure once, and
// the ticket is DONE only when nothing is left to release (qits-4666).
func TestAFailedReleaseKeepsTheTicketVerified(t *testing.T) {
	f, ws, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	_, q, verify := verifiedTicket(f, &ws.Agents)
	stays := func(when string, asks, said int) {
		t.Helper()
		if s := f.status(q); s != "VERIFIED" || len(rel.verified) != asks || len(f.said(q)) != said {
			t.Fatalf("%s: %s, asked %d times, said %q", when, s, len(rel.verified), f.said(q))
		}
	}
	rel.released = app.Released{Held: []string{"One failed."}, Failed: true}
	verify()
	stays("the move", 1, 1)
	if got := last(f.said(q)); got != "One failed. "+asksAgain {
		t.Fatalf("said %q", got)
	}
	if v := rel.verified[0]; v.Again || v.ReadOnly || v.Repositories["wrap-a"] != "alpha-alpha" {
		t.Fatalf("the move asked %+v", v)
	}
	for range 3 {
		if n := svc.ReconcileVerified(context.Background()); n != 0 {
			t.Fatalf("closed %d", n)
		}
	}
	stays("three passes", 4, 1)
	if v := rel.verified[3]; !v.Again || v.ReadOnly || len(v.Branches) != 2 || v.Requester != "ticket-lifecycle" {
		t.Fatalf("the pass asked %+v", v)
	}
	// Another branch fails too: only the new sentence is said.
	rel.released.Held = []string{"One failed.", "Two is refused."}
	svc.ReconcileVerified(context.Background())
	svc.ReconcileVerified(context.Background())
	stays("another", 6, 2)
	if got := last(f.said(q)); !strings.HasPrefix(got, "Two is refused.") || strings.Contains(got, "One") {
		t.Fatalf("said %q", got)
	}
	// The wrapper's release alone ends no ticket.
	rel.ending = app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "wrap-rr-1", Version: "1"}
	svc.ReconcileVerified(context.Background())
	stays("the wrapper alone", 7, 2)
	rel.released = app.Released{Sentence: "Asked qits-release to release `r-1`."}
	svc.ReconcileVerified(context.Background())
	svc.ReconcileVerified(context.Background())
	stays("asked", 9, 3)
	rel.released = app.Released{NothingToRelease: true}
	if n := svc.ReconcileVerified(context.Background()); n != 1 || f.status(q) != "DONE" || !strings.Contains(last(f.said(q)), "`wrap-rr-1`") {
		t.Fatalf("released: closed %d, %s, %q", n, f.status(q), last(f.said(q)))
	}
}

// A refusal is named once, and does not promise that asking again helps.
func TestARefusedReleaseIsNamedOnce(t *testing.T) {
	f, ws, rel := dispatching(t)
	_, q, verify := verifiedTicket(f, &ws.Agents)
	rel.released = app.Released{Held: []string{"It is archived."}}
	verify()
	(work.Service{D: f.env.Deps}).ReconcileVerified(context.Background())
	if said := f.said(q); f.status(q) != "VERIFIED" || len(said) != 1 || said[0] != "It is archived." {
		t.Fatalf("%s %q", f.status(q), said)
	}
}

// Agents that could not be read are not no agents: nothing is asked for, the
// ticket stays, and the pass asks once they are readable, even when the git
// host says there is no wrapper branch.
func TestUnreadableAgentsKeepTheTicketVerified(t *testing.T) {
	f, ws, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	_, q, verify := verifiedTicket(f, &ws.Agents)
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	rel.released = app.Released{NothingToRelease: true}
	ws.AgentsErr = errors.New("a gateway's 404")
	verify()
	svc.ReconcileVerified(context.Background())
	if said := f.said(q); f.status(q) != "VERIFIED" || len(rel.verified) != 0 || len(said) != 1 || !strings.HasSuffix(said[0], asksAgain) {
		t.Fatalf("%s, asked %v, said %q", f.status(q), rel.verified, said)
	}
	ws.AgentsErr = nil
	if n := svc.ReconcileVerified(context.Background()); n != 1 || len(rel.verified) != 1 || f.status(q) != "DONE" {
		t.Fatalf("readable: %d %v %s", n, rel.verified, f.status(q))
	}
}

// With no agent nothing is asked for, but the branches the release ledger
// names are read all the same.
func TestATicketWithoutAnAgentWaitsForItsBranches(t *testing.T) {
	f, _, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	tk := f.ticket("alpha", "By hand")
	id, q := str(tk, "id"), str(tk, "qualifiedId")
	f.set(id, "status", "VERIFYING")
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	f.move(200, q, f.admin, target("VERIFIED"))
	svc.ReconcileVerified(context.Background())
	if f.status(q) != "VERIFIED" || len(rel.verified) != 2 || !rel.verified[0].ReadOnly || !rel.verified[1].ReadOnly || len(f.said(q)) != 1 {
		t.Fatalf("%s %+v %q", f.status(q), rel.verified, f.said(q))
	}
	rel.released = app.Released{NothingToRelease: true}
	if n := svc.ReconcileVerified(context.Background()); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("%d %s", n, f.status(q))
	}
}

// The pass asks again for an epic whose thread says so, and for no other
// VERIFIED epic: they are the old ones. An epic is never closed.
func TestThePassAsksAgainForAnEpicItSaidSoOf(t *testing.T) {
	f, ws, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	old, ep := f.epic("alpha", "Old"), f.epic("alpha", "Billing")
	f.set(str(old, "id"), "status", "VERIFIED")
	id, q := str(ep, "id"), str(ep, "qualifiedId")
	oldID := str(old, "id")
	ws.Agents = []workspaces.Agent{{AgentID: "a", Repository: testkit.Repo("wrap-a"), Item: id}, {AgentID: "b", Repository: testkit.Repo("wrap-a"), Item: oldID}}
	rel.released = app.Released{Held: []string{"One failed."}, Failed: true}
	f.set(id, "status", "VERIFYING")
	f.move(200, q, f.admin, target("VERIFIED"))
	rel.released = app.Released{NothingToRelease: true}
	if n := svc.ReconcileVerified(context.Background()); n != 0 || len(rel.verified) != 2 || rel.verified[1].ItemID != id ||
		f.status(q) != "VERIFIED" || len(f.said(q)) != 1 {
		t.Fatalf("%d %+v %s %q", n, rel.verified, f.status(q), f.said(q))
	}
}

// The wrapper going LIVE closes no ticket that has another branch left.
func TestAWrapperGoingLiveWaitsForTheOtherBranches(t *testing.T) {
	f, ws, rel := dispatching(t)
	id, q, _ := verifiedTicket(f, &ws.Agents)
	f.set(id, "status", "VERIFIED")
	live := frame(t, map[string]any{"projectId": "alpha", "repository": "alpha-alpha", "branch": "ticket/" + q, "qualifiedId": "w-rr-7", "step": "LIVE"})
	handle := work.Listeners(f.env.Deps)[0].Handle
	rel.released = app.Released{Held: []string{"One waits."}}
	if err := handle(context.Background(), nil, live); err != nil || f.status(q) != "VERIFIED" || len(f.said(q)) != 0 ||
		len(rel.verified) != 1 || !rel.verified[0].ReadOnly {
		t.Fatalf("%v %s %q %+v", err, f.status(q), f.said(q), rel.verified)
	}
	rel.released = app.Released{NothingToRelease: true}
	if err := handle(context.Background(), nil, live); err != nil || f.status(q) != "DONE" {
		t.Fatalf("%v %s", err, f.status(q))
	}
}

// An item moved back while the pass was at another one is not asked for.
func TestThePassSkipsAnItemMovedBack(t *testing.T) {
	f, ws, rel := dispatching(t)
	first, _, _ := verifiedTicket(f, &ws.Agents)
	second, _, _ := verifiedTicket(f, &ws.Agents)
	f.set(first, "status", "VERIFIED")
	f.set(second, "status", "VERIFIED")
	rel.onAsk = func() { f.set(second, "status", "VERIFYING") }
	(work.Service{D: f.env.Deps}).ReconcileVerified(context.Background())
	if len(rel.verified) != 1 || rel.verified[0].ItemID != first {
		t.Fatalf("asked %+v", rel.verified)
	}
}

// The order of qits-4786: its agent sets VERIFIED with a message of the desk
// still to hear, takes it, and works on, first on nothing qits-release knows
// of. The ticket is DONE only after that, by the pass (qits-4802).
func TestATicketWaitsForItsWorkingAgent(t *testing.T) {
	f, ws, rel := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	_, q, verify := verifiedTicket(f, &ws.Agents)
	rel.released = app.Released{NothingToRelease: true, Sentence: "Nothing was left to release for this ticket."}
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	agent := func(state, activity, waitingOn string) {
		a := &ws.Agents[0]
		a.State, a.RunState, a.Activity, a.WaitingOn = &state, new("RUNNING"), &activity, nil
		if waitingOn != "" {
			a.WaitingOn = &waitingOn
		}
	}
	stays := func(when string) {
		t.Helper()
		if n := svc.ReconcileVerified(context.Background()); n != 0 || f.status(q) != "VERIFIED" || len(f.said(q)) != 1 {
			t.Fatalf("%s: closed %d, %s, said %q", when, n, f.status(q), f.said(q))
		}
	}
	agent("ACTIVE", "BUSY", "")
	verify() // 00:46:18, in the agent's own turn
	if f.status(q) != "VERIFIED" {
		t.Fatalf("the move: %s, said %q", f.status(q), f.said(q))
	}
	agent("OBSOLETE", "BUSY", "") // 00:46:18.4
	stays("still in the turn that set VERIFIED")
	agent("OBSOLETE", "IDLE", "the platform's message of 00:45, not heard yet") // 00:46:54
	stays("the message is not heard")
	agent("OBSOLETE", "BUSY", "") // 00:46:56
	stays("at work on the message")
	ws.AgentsErr = errors.New("no answer")
	if n := svc.ReconcileVerified(context.Background()); n != 0 || f.status(q) != "VERIFIED" {
		t.Fatalf("unread: closed %d, %s", n, f.status(q))
	}
	ws.AgentsErr = nil
	agent("OBSOLETE", "IDLE", "") // 00:56:41
	if n := svc.ReconcileVerified(context.Background()); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("finished: closed %d, %s", n, f.status(q))
	}
}

// The wrapper going LIVE closes no ticket whose agent works; the pass does,
// once it is finished.
func TestAWrapperGoingLiveWaitsForTheAgent(t *testing.T) {
	f, ws, rel := dispatching(t)
	id, q, _ := verifiedTicket(f, &ws.Agents)
	f.set(id, "status", "VERIFIED")
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "w-rr-7"}
	ws.Agents[0].Activity = new("BUSY")
	live := frame(t, map[string]any{"projectId": "alpha", "repository": "alpha-alpha", "branch": "ticket/" + q, "qualifiedId": "w-rr-7", "step": "LIVE"})
	if err := work.Listeners(f.env.Deps)[0].Handle(context.Background(), nil, live); err != nil || f.status(q) != "VERIFIED" {
		t.Fatalf("%v %s", err, f.status(q))
	}
	ws.Agents[0].Activity = new("IDLE")
	if n := (work.Service{D: f.env.Deps}).ReconcileVerified(context.Background()); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %s", n, f.status(q))
	}
}
