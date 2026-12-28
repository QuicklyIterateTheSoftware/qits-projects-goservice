package work_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// A VERIFIED ticket is DONE soon after what held it, without the regular pass
// (qits-5572).

// clock gives the platform a clock that only the test moves on, but for a
// microsecond at each look, which keeps the order of what is written.
func (f *fixture) clock() *clock {
	c := &clock{now: time.Now()}
	f.env.Deps.Now = func() time.Time { c.add(time.Microsecond); return c.Now() }
	return c
}

// checks runs the checks that are due, and those they ask for.
func (f *fixture) checks() { work.Service{D: f.env.Deps}.RunDueChecks(context.Background()) }

// hears gives the event to the listener, which has to select it or not.
func (f *fixture) hears(consumer, name string, selected bool, payload m) {
	f.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	fr := eventstream.Frame{ID: "e1", Name: name, Payload: string(raw)}
	for _, l := range work.Listeners(f.env.Deps) {
		if l.ConsumerID != consumer {
			continue
		}
		if l.Selects(fr) != selected {
			f.t.Fatalf("%s: selected %v, want %v", raw, !selected, selected)
		}
		if err := l.Handle(context.Background(), nil, fr); selected && err != nil {
			f.t.Fatal(err)
		}
		return
	}
	f.t.Fatalf("no listener %s", consumer)
}

// live says that the branch is LIVE in the repository.
func (f *fixture) live(slug, repository, branch string) {
	f.t.Helper()
	f.hears(work.WrapperEndingsConsumer, "BranchDeliveryChanged", true,
		m{"projectSlug": slug, "repository": repository, "branch": branch, "qualifiedId": "rr-7", "step": "LIVE"})
}

func (f *fixture) agentIs(activity, q string, selected bool) {
	f.t.Helper()
	f.hears(work.FinishedAgentsConsumer, "AgentActivityChanged", selected, m{"agentId": "agent-41", "activity": activity, "workQualifiedId": q})
}

// dones is how many events say that an item is DONE.
func (f *fixture) dones() (n int) {
	for _, e := range f.env.Bus.Snapshot() {
		raw, _ := json.Marshal(e.Payload)
		if e.Name == "EntityTransitioned" && strings.Contains(string(raw), `"DONE"`) {
			n++
		}
	}
	return n
}

func (f *fixture) is(q, status, when string) {
	f.t.Helper()
	if got := f.status(q); got != status {
		f.t.Fatalf("%s: %s, want %s, said %q", when, got, status, f.said(q))
	}
}

func TestAVerifiedTicketAloneIsClosedSoon(t *testing.T) {
	f, _, _, q := alone(t)
	c := f.clock()
	f.verify(q)
	f.checks()
	f.is(q, "VERIFIED", "at once")
	// An event does not shorten the wait: a commit made before VERIFIED may be on its way.
	f.live("alpha", "repo-a", "ticket/"+q)
	f.checks()
	f.is(q, "VERIFIED", "a branch LIVE at once")
	c.add(work.CloseAfter)
	f.checks()
	f.is(q, "DONE", "after the wait")
	if f.dones() != 1 || len(f.said(q)) != 2 {
		t.Fatalf("%d events, said %q", f.dones(), f.said(q))
	}

	f, e, _, q := alone(t)
	c = f.clock()
	f.verify(q)
	e.missed("repo-b ticket/" + q)
	c.add(work.CloseAfter)
	f.checks()
	f.is(q, "VERIFIED", "a branch pushed meanwhile")
	if got := last(f.said(q)); !strings.Contains(got, "`ticket/"+q+"`") || !strings.Contains(got, "`beta/repo-b`") {
		t.Fatalf("said %q", got)
	}
}

func TestABranchGoingLiveClosesItsTicket(t *testing.T) {
	for _, c := range []struct{ id, slug, repository, kind, suffix string }{
		{"repo-a", "alpha", "repo-a", "ticket/", ""},
		{"repo-b", "beta", "repo-b", "ticket/", ""},
		{"repo-a", "alpha", "repo-a", "ticket/", "-pact"},
		{"repo-a", "alpha", "repo-a", "external/", ""},
		{"repo-b", "beta", "repo-b", "external/", "-pact"},
	} {
		f, e, _, q := alone(t)
		branch := c.kind + q + c.suffix
		key := c.id + " " + branch
		e.push(key)
		now := f.clock()
		f.verify(q)
		now.add(work.CloseAfter)
		f.checks()
		f.is(q, "VERIFIED", branch+" is not released")
		e.step("LIVE", key)
		f.checks()
		f.is(q, "VERIFIED", "nobody told of "+branch)
		f.live(c.slug, c.repository, branch)
		f.checks()
		f.is(q, "DONE", branch+" is LIVE")
	}
}

func TestABranchGoingLiveClosesNothingElse(t *testing.T) {
	// Another branch is left.
	f, e, _, q := alone(t, "repo-a", "repo-b")
	c := f.clock()
	f.verify(q)
	c.add(work.CloseAfter)
	e.step("LIVE", "repo-a ticket/"+q)
	f.live("alpha", "repo-a", "ticket/"+q)
	f.checks()
	f.is(q, "VERIFIED", "repo-b is left")
	e.step("LIVE", "repo-b ticket/"+q)
	f.live("beta", "repo-b", "ticket/"+q)
	f.checks()
	f.is(q, "DONE", "both are LIVE")

	// The branch of another item, and one of an epic: nobody is looked at.
	f, e, id, q := alone(t)
	f.set(id, "status", "VERIFIED")
	ep := f.epic("alpha", "Billing")
	f.set(f.idOf(ep), "status", "VERIFIED")
	f.set(f.idOf(ep), "release_due_at", time.Now().Add(-time.Hour))
	for _, branch := range []string{"ticket/" + q + "0", "external/" + q + "0", "ticket/nope-1", "external/" + str(ep, "qualifiedId")} {
		f.live("alpha", "repo-a", branch)
	}
	f.checks()
	f.is(q, "VERIFIED", "another item's branch")
	f.is(str(ep, "qualifiedId"), "VERIFIED", "an epic")
	if len(e.calls) != 0 {
		t.Fatalf("looked at %v", e.calls)
	}
	f.live("alpha", "repo-a", "ticket/"+q)
	f.checks()
	f.is(q, "DONE", "its own branch")
}

func TestAnAgentThatFinishesClosesItsTicket(t *testing.T) {
	f, ws, rel := dispatching(t)
	_, q, verify := verifiedTicket(f, &ws.Agents)
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	c := f.clock()
	ws.Agents[0].Activity = new("BUSY")
	verify()
	c.add(work.CloseAfter)
	f.agentIs("BUSY", q, false)
	f.checks()
	f.is(q, "VERIFIED", "busy")
	f.agentIs("IDLE", q, true) // of its turn before
	f.checks()
	f.is(q, "VERIFIED", "busy again")
	ws.Agents[0].Activity = new("IDLE")
	f.agentIs("IDLE", "", false) // an agent without an item
	f.agentIs("IDLE", "nope-1", true)
	f.checks()
	f.is(q, "VERIFIED", "another agent")
	f.agentIs("IDLE", q, true)
	f.checks()
	f.is(q, "DONE", "finished")

	for _, l := range work.Listeners(f.env.Deps) {
		if l.ConsumerID != work.FinishedAgentsConsumer {
			continue
		}
		if err := l.Handle(context.Background(), nil, eventstream.Frame{Payload: "nope"}); err != nil {
			t.Fatalf("unreadable: %v", err)
		}
		f.env.Deps.DB.Close()
		if err := l.Handle(context.Background(), nil, eventstream.Frame{Payload: `{"activity":"IDLE","workQualifiedId":"` + q + `"}`}); err == nil {
			t.Fatal("no database, no error")
		}
	}
}

func TestGivingUpTheLastBranchClosesItsTicket(t *testing.T) {
	b := withBranch(t)
	b.set(b.id, "status", "VERIFIED")
	b.rel.released = app.Released{NothingToRelease: true}
	b.rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	if code, _, _, msg := b.giveUp(b.admin); code != 200 {
		t.Fatal(code, msg)
	}
	b.checks()
	b.is(b.q, "DONE", "given up")
}

func TestACheckAndThePassCloseOnce(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	c := f.clock()
	ticket := func() (id, q string) {
		tk := f.ticket("alpha", "Fix it")
		id, q = f.idOf(tk), str(tk, "qualifiedId")
		f.set(id, "status", "VERIFIED")
		return id, q
	}
	once := func(q, when string) {
		t.Helper()
		f.is(q, "DONE", when)
		if n := f.dones(); n != 1 || len(f.said(q)) != 1 {
			t.Fatalf("%s: %d events, said %q", when, n, f.said(q))
		}
		f.env.Bus.Reset()
	}

	// The check comes while the pass reads.
	id, q := ticket()
	reads, goOn := make(chan struct{}), make(chan struct{})
	rel.onAsk = sync.OnceFunc(func() { close(reads); <-goOn })
	closed := make(chan int)
	go func() { closed <- f.pass() }()
	<-reads
	f.env.Deps.CheckVerifiedSoon(id, 0)
	f.checks()
	f.is(q, "VERIFIED", "the pass reads")
	close(goOn)
	if n := <-closed; n != 1 {
		t.Fatalf("the pass closed %d", n)
	}
	c.add(work.HeldAgain)
	f.checks()
	once(q, "the check met the pass")

	// Both at once, in whichever order.
	id, q = ticket()
	f.env.Deps.CheckVerifiedSoon(id, 0)
	var both sync.WaitGroup
	both.Go(func() { f.pass() })
	both.Go(f.checks)
	both.Wait()
	once(q, "both at once")

	// Another replica looks at it: the check comes again until that has ended.
	id, q = ticket()
	rows := store.New(f.env.Deps.DB)
	hold := func() {
		t.Helper()
		if n, err := rows.HoldItemRelease(t.Context(), store.HoldItemReleaseParams{EntityID: id, Holder: "other", Seconds: 3600}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	letGo := func() {
		t.Helper()
		if err := rows.LetGoOfItemRelease(t.Context(), store.LetGoOfItemReleaseParams{EntityID: id, Holder: "other"}); err != nil {
			t.Fatal(err)
		}
	}
	hold()
	f.env.Deps.CheckVerifiedSoon(id, 0)
	f.checks()
	letGo()
	f.checks()
	f.is(q, "VERIFIED", "not yet again")
	c.add(work.HeldAgain)
	f.checks()
	once(q, "the hold ended")
}

// gated is a qits-release that answers when the gate is open, and counts who waits.
type gated struct {
	*releases
	gate          chan struct{}
	waiting, most atomic.Int32
	full          chan struct{}
}

func (g *gated) ReleaseVerified(ctx context.Context, item app.VerifiedItem) (app.Released, error) {
	n := g.waiting.Add(1)
	defer g.waiting.Add(-1)
	for most := g.most.Load(); n > most && !g.most.CompareAndSwap(most, n); most = g.most.Load() {
	}
	if n == 4 {
		close(g.full)
	}
	<-g.gate
	return g.releases.ReleaseVerified(ctx, item)
}

// The loop of the service, on its own clock: it sleeps until a check is due,
// looks at four at once, and ends with its context when they have ended.
func TestTheLoopOfTheChecks(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "NO_BRANCH"}
	g := &gated{releases: rel, gate: make(chan struct{}), full: make(chan struct{})}
	f.env.Deps.Releases = g
	ticket := func() (id, q string) {
		tk := f.ticket("alpha", "Fix it")
		id, q = f.idOf(tk), str(tk, "qualifiedId")
		f.set(id, "status", "VERIFIED")
		return id, q
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		work.Service{D: f.env.Deps}.KeepClosingVerified(ctx)
	}()
	var all []string
	for range 6 {
		id, q := ticket()
		all = append(all, q)
		f.env.Deps.CheckVerifiedSoon(id, 20*time.Millisecond)
	}
	<-g.full
	stop()
	select {
	case <-ended:
		t.Fatal("the loop ended before its checks")
	case <-time.After(20 * time.Millisecond): // passing here proves little, failing proves it
	}
	close(g.gate)
	<-ended
	if g.most.Load() != 4 || g.waiting.Load() != 0 {
		t.Fatalf("%d at once, %d still run", g.most.Load(), g.waiting.Load())
	}
	f.checks() // what was not begun is still asked for
	for _, q := range all {
		f.pass()
		f.is(q, "DONE", "the pass finds the rest")
	}
}
