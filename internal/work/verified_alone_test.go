package work_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	releaseclient "qits.wohlben.eu/qits-projects-goservice/internal/releases"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The release of a VERIFIED item that no agent was started for (qits-5420).

// oneHost is the git host whose branches are the estate's.
type oneHost struct {
	*testkit.Githost
	e *estate
}

func (h oneHost) ListBranches(ctx context.Context, slug, name string) ([]githost.Branch, error) {
	return h.e.ListBranches(ctx, slug, name)
}

func (h oneHost) Contains(ctx context.Context, slug, name, commit, in string) (bool, error) {
	return h.e.Contains(ctx, slug, name, commit, in)
}

func (h oneHost) Repository(ctx context.Context, id string) (githost.Repository, error) {
	return h.e.Repository(ctx, id)
}

// alone is across without an agent: the branches are only at the git host and
// in the ledger.
func alone(t *testing.T, repos ...string) (f *fixture, e *estate, id, q string) {
	t.Helper()
	f, e, id, q = across(t, repos...)
	f.workspaces().Agents = nil
	f.env.Deps.Turns = nil
	f.env.Deps.Githost = oneHost{f.env.Deps.Githost.(*testkit.Githost), e}
	return f, e, id, q
}

// missed is a push that the ledger did not hear of.
func (e *estate) missed(key string) {
	e.push(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.steps, key)
}

func (f *fixture) verify(q string) { f.t.Helper(); f.move(200, q, f.admin, target("VERIFIED")) }

// The move asks for the branch of the item's name in every project, once; the
// passes ask for nothing again, and the ticket is DONE when all are live.
func TestAVerifiedTicketIsReleasedWithoutAnAgent(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a", "repo-a")
	b := " ticket/" + q
	e.missed("repo-b" + b)
	e.push("repo-b"+b+"0", "repo-b epic/"+q) // other items'
	f.verify(q)
	f.waited()
	asked := []string{"repo-a" + b, "wrap-a" + b, "repo-b" + b}
	if !slices.Equal(e.posts, asked) {
		t.Fatalf("asked for %v, want %v", e.posts, asked)
	}
	if got := last(f.said(q)); !strings.HasPrefix(got, "Asked qits-release to release `repo-a-rr-1`") || !strings.Contains(got, "in project `beta`") {
		t.Fatalf("said %q", got)
	}
	// A build that is rejected or a conflict keeps the request: the same one goes on.
	e.step("FAILED", "repo-a"+b)
	e.step("CONFLICTED", "wrap-a"+b)
	f.pass()
	f.pass()
	if !slices.Equal(e.posts, asked) || f.status(q) != "VERIFIED" || len(f.said(q)) != 1 {
		t.Fatalf("again: asked for %v, %s, said %q", e.posts, f.status(q), f.said(q))
	}
	e.step("LIVE", asked...)
	if n := f.pass(); n != 1 || f.status(q) != "DONE" || !slices.Equal(e.posts, asked) {
		t.Fatalf("live: closed %d, %s, asked for %v", n, f.status(q), e.posts)
	}
}

// A suffix can mean that a branch is held back: only an agent's report of it
// asks for its release. Any other is named once and holds the DONE.
func TestABranchWithASuffixIsOnlyNamed(t *testing.T) {
	f, e, _, _ := alone(t)
	ep := f.epic("alpha", "Idp")
	id, q := f.idOf(ep), str(ep, "qualifiedId")
	e.push("repo-a epic/"+q, "repo-a epic/"+q+"-join")
	e.missed("repo-a epic/" + q + "-join-public")
	e.missed("repo-b epic/" + q + "-wip")
	e.push("wrap-a epic/" + q + "-bump")
	f.set(id, "status", "VERIFYING")
	f.verify(q)
	if !slices.Equal(e.posts, []string{"repo-a epic/" + q}) {
		t.Fatalf("asked for %v", e.posts)
	}
	for _, b := range []string{"-join`", "-join-public`", "-wip`", "-bump`"} {
		if !strings.Contains(last(f.said(q)), "No release request carries `epic/"+q+b) {
			t.Fatalf("%s: said %q", b, f.said(q))
		}
	}

	f, e, id, q = alone(t, "repo-a")
	e.push("repo-b ticket/"+q+"-pact", "repo-a ticket/"+q+"-wip")
	f.workspaces().Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id,
		Branches: []workspaces.Branch{{Repository: testkit.Repo("repo-b"), Branch: "ticket/" + q + "-pact"}}}}
	f.verify(q)
	f.waited()
	f.pass()
	f.pass()
	if want := []string{"repo-a ticket/" + q, "repo-b ticket/" + q + "-pact"}; !slices.Equal(e.posts, want) {
		t.Fatalf("asked for %v, want %v", e.posts, want)
	}
	e.step("LIVE", e.posts...)
	if n := f.pass(); n != 0 || strings.Count(strings.Join(f.said(q), "\n"), "-wip`") != 1 {
		t.Fatalf("closed %d, said %q", n, f.said(q))
	}
}

// What is released is fixed at the move: a branch that comes later, a release
// that is followed by new commits, and commits pushed before the platform could
// ask are named, until the item is moved to VERIFIED anew.
func TestWorkPushedAfterVerifiedIsNotReleased(t *testing.T) {
	const late = "The platform does not ask for the release of `ticket/"
	for name, c := range map[string]struct {
		before, after func(f *fixture, e *estate, b string)
	}{
		"a new branch": {func(_ *fixture, e *estate, b string) {}, func(_ *fixture, e *estate, b string) { e.push("repo-b" + b) }},
		"after its release": {func(_ *fixture, e *estate, b string) { e.push("repo-b" + b) },
			func(f *fixture, e *estate, b string) {
				e.step("LIVE", "repo-b"+b)
				f.pass()
				e.push("repo-b" + b)
			}},
		"after its request was declined": {func(_ *fixture, e *estate, b string) {
			e.push("repo-b" + b)
			e.commits["repo-b"+b] = "c1"
		}, func(_ *fixture, e *estate, b string) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.steps["repo-b"+b], e.ended["repo-b"+b] = "PUSHED", "DECLINED"
		}},
		"before the asking": {func(f *fixture, e *estate, b string) {
			e.push("repo-b" + b)
			e.commits["repo-b"+b] = "c1"
			e.down = []string{"repositories/repo-b/"}
		}, func(_ *fixture, e *estate, b string) { e.down, e.commits["repo-b"+b] = nil, "c2" }},
		"while it is held, the repositories unread": {func(f *fixture, e *estate, b string) {
			e.push("repo-b" + b)
			e.down = []string{"repositories/repo-b/", "beta/repo-b"}
		}, func(_ *fixture, e *estate, b string) { e.down = nil; e.push("repo-b" + b) }},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, _, q := alone(t, "repo-a")
			b := " ticket/" + q
			c.before(f, e, b)
			f.verify(q)
			f.waited()
			c.after(f, e, b)
			asked := len(e.posts)
			f.pass()
			f.pass()
			if len(e.posts) != asked || f.status(q) != "VERIFIED" || strings.Count(strings.Join(f.said(q), "\n"), late+q+"` in repository `beta/repo-b`") != 1 {
				t.Fatalf("asked for %v, said %q", e.posts, f.said(q))
			}
			f.move(200, q, f.admin, target("VERIFYING"))
			f.verify(q)
			if len(e.posts) != asked+1 || last(e.posts) != "repo-b"+b {
				t.Fatalf("anew: asked for %v", e.posts)
			}
		})
	}
}

// When the move could not read everything, the ledger's time tells what was
// there: a push before the move is asked for, a later one is not, and one that
// the ledger never heard of counts as later.
func TestWhatAnIncompleteMoveMissed(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	b := " ticket/" + q
	e.push("repo-b" + b)
	e.down = []string{"/family", "beta/repo-b"}
	f.verify(q)
	if !slices.Equal(e.posts, []string{"repo-a" + b}) {
		t.Fatalf("asked for %v", e.posts)
	}
	e.push("wrap-b" + b)
	e.down = []string{"/family"}
	f.pass() // which cannot tell yet
	if all := strings.Join(f.said(q), "\n"); len(e.posts) != 1 || strings.Contains(all, "it was not there") {
		t.Fatalf("asked for %v, said %q", e.posts, all)
	}
	e.down = nil
	f.pass()
	if !slices.Equal(e.posts, []string{"repo-a" + b, "repo-b" + b}) || !strings.Contains(last(f.said(q)), "`beta/beta-beta`: it was not there") {
		t.Fatalf("asked for %v, said %q", e.posts, f.said(q))
	}
}

// The move reads for a limited time and says nothing of the rest; the pass
// reads that. Archived repositories are not read.
func TestTheMoveReadsForALimitedTime(t *testing.T) {
	defer work.SetSweepAtMove(100 * time.Millisecond)()
	f, e, _, q := alone(t, "wrap-a", "repo-b")
	host := f.env.Deps.Githost.(oneHost)
	name := "old"
	host.Repos = append(host.Repos, githost.Repository{ID: "old", ProjectSlug: "beta", Name: &name, Archived: true})
	f.env.Deps.Githost = slowHost{host, "beta/repo-b"}
	e.down = []string{"/family"}
	began := time.Now()
	f.verify(q)
	if took := time.Since(began); took > 10*time.Second || !slices.Equal(e.posts, []string{"wrap-a ticket/" + q}) {
		t.Fatalf("%s, asked for %v", took, e.posts)
	}
	if strings.Contains(last(f.said(q)), "Not every repository") {
		t.Fatalf("said %q", f.said(q))
	}
	f.env.Deps.Githost, e.down = host, nil
	e.missed("wrap-b ticket/" + q) // only the git host knows it
	f.pass()
	if !slices.Equal(e.posts, []string{"wrap-a ticket/" + q, "repo-b ticket/" + q}) || !strings.Contains(last(f.said(q)), "`beta/beta-beta`: it was not there") {
		t.Fatalf("asked for %v, said %q", e.posts, f.said(q))
	}
	if slices.Contains(e.calls, "branches beta/old") {
		t.Fatal("an archived repository was read")
	}
}

// slowHost does not answer for one repository.
type slowHost struct {
	oneHost
	slow string
}

func (h slowHost) ListBranches(ctx context.Context, slug, name string) ([]githost.Branch, error) {
	if slug+"/"+name == h.slow {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return h.oneHost.ListBranches(ctx, slug, name)
}

// A tag, a block or an open need holds the release, also of what an agent
// reported; once it is lifted the pass goes on.
func TestWhatHoldsAnItemHoldsItsRelease(t *testing.T) {
	for name, c := range map[string]struct {
		set, lift m
		says      string
	}{
		"reserved": {m{"tags": []any{"RESERVED_FOR_HUMAN"}}, m{"tags": []any{}}, "it is reserved for a person"},
		"a need":   {needing(m{"at": "2099-01-01T00:00:00Z"}), needing(), "it needs "},
		"a block":  {nil, nil, "it is blocked"},
	} {
		for _, agent := range []bool{false, true} {
			f, e, id, q := alone(t, "repo-a")
			if agent {
				f.workspaces().Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id,
					Branches: []workspaces.Branch{{Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q}}}}
			}
			if c.set == nil { // only a whole state brings a block to VERIFIED
				f.set(id, "status", "VERIFIED")
				f.set(id, "release_due_at", time.Now())
				f.set(id, "blocked", true)
			} else {
				f.must(200, "PATCH", "/work/"+q, f.admin, c.set)
				f.verify(q)
			}
			f.waited()
			f.pass()
			f.pass()
			if all := strings.Join(f.said(q), "\n"); len(e.posts) != 0 || f.status(q) != "VERIFIED" || strings.Count(all, "The release of this ticket waits: "+c.says) != 1 {
				t.Fatalf("%s, agent %v: asked for %v, said %q", name, agent, e.posts, all)
			}
			if c.set == nil {
				f.set(id, "blocked", false)
			} else {
				f.must(200, "PATCH", "/work/"+q, f.admin, c.lift)
			}
			f.pass()
			if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) {
				t.Fatalf("%s, agent %v, lifted: asked for %v", name, agent, e.posts)
			}
		}
	}
}

// An impossible need does not count as met, so a VERIFIED item's release stays
// held until its needs are changed (qits-6131).
func TestImpossibleNeedStillHoldsVerifiedRelease(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	dep := str(f.ticket("alpha", "DroppedDep"), "qualifiedId")
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(item(dep, "DONE")))
	f.must(200, "POST", "/work/"+dep+"/status", f.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	f.verify(q)
	f.waited()
	f.pass()
	if all := strings.Join(f.said(q), "\n"); len(e.posts) != 0 || f.status(q) != "VERIFIED" ||
		!strings.Contains(all, "The release of this ticket waits: it needs "+dep+" at DONE (it can no longer be met: the ticket was dropped)") {
		t.Fatalf("expected VERIFIED release to stay held on impossible need: asked for %v, said %q", e.posts, all)
	}
	f.must(200, "PATCH", "/work/"+q, f.admin, needing())
	f.pass()
	if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) {
		t.Fatalf("after clearing impossible need, expected release: asked for %v", e.posts)
	}
}

// VERIFIED by a transition is VERIFIED by the status API.
func TestATransitionToVerifiedAsksForTheRelease(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	f.must(200, "POST", "/work/transition", f.admin, m{q: ticketState("VERIFIED", m{})})
	if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) || f.row(id, "release_due_at") == nil {
		t.Fatalf("asked for %v, said %q", e.posts, f.said(q))
	}
	f.must(200, "POST", "/work/transition", f.admin, m{q: ticketState("VERIFYING", m{})})
	if f.row(id, "release_due_at") != nil {
		t.Fatal("still due")
	}
}

// Passes at once on a small pool: none waits for a connection that another one
// keeps while it reads.
func TestPassesAtOnceOnASmallPool(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	cfg := f.env.Deps.DB.Config()
	cfg.MaxConns = 2
	small, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	old := f.env.Deps.DB
	f.env.Deps.DB = &db.Pool{Pool: small}
	defer func() { f.env.Deps.DB = old }()
	for _, i := range []string{q, str(f.ticket("alpha", "Two"), "qualifiedId"), str(f.ticket("alpha", "Three"), "qualifiedId")} {
		id := f.idOf(m{"qualifiedId": i})
		f.set(id, "status", "VERIFIED")
		f.set(id, "release_due_at", time.Now())
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() { work.Service{D: f.env.Deps}.ReconcileVerified(ctx) })
	}
	all.Wait()
	if ctx.Err() != nil || !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) {
		t.Fatalf("%v, asked for %v", ctx.Err(), e.posts)
	}
}

// Before the DONE every repository is looked at: a branch the ledger missed
// holds the ticket.
func TestABranchTheLedgerMissedHoldsTheDone(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a")
	f.verify(q)
	e.missed("repo-b ticket/" + q)
	e.step("LIVE", "wrap-a ticket/"+q)
	f.wrapperLive(t, "alpha", "ticket/"+q)
	if f.status(q) != "VERIFIED" {
		t.Fatal("the wrapper alone closed it")
	}
	if n := f.pass(); n != 0 || !strings.Contains(last(f.said(q)), "in repository `beta/repo-b`: it was not there") {
		t.Fatalf("closed %d, said %q", n, f.said(q))
	}
}

// A repository that cannot be read is not one without a branch.
func TestAnUnreadableRepositoryHoldsTheDone(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a")
	e.down = []string{"beta/repo-b"}
	f.verify(q)
	f.waited()
	if !slices.Equal(e.posts, []string{"wrap-a ticket/" + q}) {
		t.Fatalf("asked for %v", e.posts)
	}
	e.step("LIVE", "wrap-a ticket/"+q)
	if n := f.pass() + f.pass(); n != 0 {
		t.Fatal("closed")
	}
	all := strings.Join(f.said(q), "\n")
	if strings.Count(all, "Not every repository could be read from the git host") != 1 || !strings.Contains(all, "@desk ") {
		t.Fatalf("said %q", all)
	}
	e.down = nil
	if n := f.pass(); n != 1 {
		t.Fatalf("readable: %q", f.said(q))
	}
}

// A restart between the move and the asking loses nothing, and what was
// VERIFIED before the platform did this is not released unasked.
func TestThePassTakesUpWhatIsDue(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	f.set(id, "status", "VERIFIED")
	f.pass()
	f.pass()
	if len(e.posts) != 0 || len(f.said(q)) != 1 || !strings.Contains(f.said(q)[0], "No release request carries `ticket/"+q+"`") {
		t.Fatalf("an old one: asked for %v, said %q", e.posts, f.said(q))
	}
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set release_due_at = now() where id = $1", id); err != nil {
		t.Fatal(err)
	}
	f.pass()
	f.pass()
	if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) {
		t.Fatalf("asked for %v", e.posts)
	}
	// Moved back it is not due any more.
	f.move(200, q, f.admin, target("VERIFYING"))
	if f.row(id, "release_due_at") != nil {
		t.Fatal("still due")
	}
}

// One at a time: while another replica asks for an item, this one leaves it. A
// hold whose replica ended ends too.
func TestOneReplicaAsksForARelease(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	if n, err := store.New(f.env.Deps.DB).HoldItemRelease(t.Context(), store.HoldItemReleaseParams{EntityID: id, Holder: "other", Seconds: 300}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.verify(q)
	f.pass()
	if len(e.posts) != 0 {
		t.Fatalf("asked for %v", e.posts)
	}
	if _, err := f.env.Deps.DB.Exec(t.Context(), "update item_release set held_until = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	f.pass()
	if len(e.posts) != 1 {
		t.Fatalf("asked for %v", e.posts)
	}
}

// A withdrawn request is somebody's decision until the item is moved to
// VERIFIED anew, also when the branch is pushed again, and also when it was
// withdrawn before the first VERIFIED. The holder and the desk hear of it once.
func TestAWithdrawnRequestIsNotAskedForAgain(t *testing.T) {
	for _, first := range []bool{true, false} {
		f, e, id, q := alone(t, "repo-a")
		b := "repo-a ticket/" + q
		asked := 0
		if first {
			e.step("WITHDRAWN", b)
			e.push(b)
		}
		f.store(id, "bot", "AGENT", testkit.HolderID("bot"))
		f.verify(q)
		f.waited()
		if !first {
			asked = 1
			e.step("WITHDRAWN", b)
			f.pass()
			e.push(b) // the ledger says PUSHED again
		}
		f.pass()
		f.pass()
		if said := f.said(q); len(e.posts) != asked || f.status(q) != "VERIFIED" || len(said) != asked+1 ||
			!strings.HasPrefix(said[asked], "@desk @bot Release request `repo-a-rr-1`") || !strings.Contains(said[asked], "Ask for its release") {
			t.Fatalf("asked for %v, said %q", e.posts, said)
		}
		f.move(200, q, f.admin, target("VERIFYING"))
		f.verify(q)
		if len(e.posts) != asked+1 {
			t.Fatalf("anew: asked for %v, said %q", e.posts, f.said(q))
		}
	}
}

// The name ticket/alpha-1-5 is also that of the item 5 of a project alpha-1.
func TestABranchThatFitsTwoItemsIsNotReleased(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	if err := store.New(f.env.Deps.DB).InsertProject(t.Context(), store.InsertProjectParams{ID: "p-one", Name: "one", Slug: "alpha-1"}); err != nil {
		t.Fatal(err)
	}
	e.push("repo-b ticket/" + q + "-5")
	f.verify(q)
	if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) {
		t.Fatalf("asked for %v", e.posts)
	}
	if got := last(f.said(q)); !strings.Contains(got, "No release request carries `ticket/"+q+"-5` in repository `beta/repo-b`") {
		t.Fatalf("said %q", got)
	}
}

// An epic is asked for once. A failure is repeated by the pass, without
// anything of it on the thread; afterwards the epic is left alone.
func TestAVerifiedEpicIsReleasedWithoutAnAgent(t *testing.T) {
	f, e, _, _ := alone(t)
	ep := f.epic("alpha", "Billing")
	id, q := f.idOf(ep), str(ep, "qualifiedId")
	e.push("repo-a epic/"+q, "repo-b epic/"+q)
	f.set(id, "status", "VERIFYING")
	e.down = []string{"repositories/repo-b"}
	f.verify(q)
	if f.row(id, "release_due_at") == nil {
		t.Fatal("the failure is forgotten")
	}
	e.down = nil
	f.pass()
	if want := []string{"repo-a epic/" + q, "repo-b epic/" + q}; !slices.Equal(e.posts, want) || f.row(id, "release_due_at") != nil {
		t.Fatalf("asked for %v", e.posts)
	}
	e.push("repo-a epic/" + q + "-late")
	f.set(id, "assignee", nil)
	f.pass()
	if len(e.posts) != 2 || f.status(q) != "VERIFIED" {
		t.Fatalf("asked for %v, %s", e.posts, f.status(q))
	}
}

// Agents that cannot be read keep the ticket from DONE, not from its release.
func TestUnreadableAgentsDoNotHoldTheRelease(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	f.workspaces().AgentsErr = errors.New("down")
	f.verify(q)
	f.waited()
	e.step("LIVE", "repo-a ticket/"+q)
	if n := f.pass(); n != 0 || len(e.posts) != 1 {
		t.Fatalf("closed %d, asked for %v", n, e.posts)
	}
	f.workspaces().AgentsErr = nil
	if n := f.pass(); n != 1 {
		t.Fatalf("%s %q", f.status(q), f.said(q))
	}
}

// A ticket without any branch is DONE by the pass, not in the move: whoever
// verified it may still be at it.
func TestATicketWithoutABranchIsDoneByThePass(t *testing.T) {
	f, _, _, q := alone(t)
	f.verify(q)
	if f.status(q) != "VERIFIED" || last(f.said(q)) != "Nothing was left to release for this ticket. The platform moves this ticket to DONE shortly." {
		t.Fatalf("%s %q", f.status(q), f.said(q))
	}
	f.waited()
	if n := f.pass(); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %s", n, f.status(q))
	}
}

// reported gives the item an agent that pushed its branch in repo-a.
func (f *fixture) reported(id, q string) {
	f.workspaces().Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id,
		Branches: []workspaces.Branch{{Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q}}}}
}

// Who withdrew a request asks anew by the move to VERIFIED, also when a
// need holds the asking first. What somebody else withdrew, or nobody knows who, holds,
// and the holder is told, an agent of the item or not.
func TestTheMoverMayAskForWhatTheyWithdrew(t *testing.T) {
	for name, c := range map[string]struct {
		detail string
		held   bool
		asked  bool
	}{
		"their own":                  {detail: "Withdrawn by dev", asked: true},
		"their own, asked for later": {detail: "Withdrawn by dev", held: true, asked: true},
		"somebody else's":            {detail: "Withdrawn by developer"},
		"with a reason":              {detail: "Waits for a review"},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, id, q := alone(t, "repo-a")
			b := "repo-a ticket/" + q
			f.reported(id, q)
			f.store(id, "bot", "AGENT", testkit.HolderID("bot"))
			e.step("WITHDRAWN", b)
			e.push(b)
			e.detail = c.detail
			if c.held {
				f.must(200, "PATCH", "/work/"+q, f.admin, needing(m{"at": "2099-01-01T00:00:00Z"}))
			}
			f.verify(q)
			if c.held {
				if len(e.posts) != 0 {
					t.Fatalf("asked for %v", e.posts)
				}
				f.must(200, "PATCH", "/work/"+q, f.admin, needing())
			}
			f.pass()
			said := f.said(q)
			if c.asked {
				if !slices.Equal(e.posts, []string{b}) || strings.Contains(strings.Join(said, "\n"), "was withdrawn") {
					t.Fatalf("asked for %v, said %q", e.posts, said)
				}
				e.step("WITHDRAWN", b) // after the move: it holds
				f.pass()
				if len(e.posts) != 1 {
					t.Fatalf("asked again: %v", e.posts)
				}
				return
			}
			if len(e.posts) != 0 || len(said) != 1 || !strings.HasPrefix(said[0], "@bot Release request `repo-a-rr-1`") {
				t.Fatalf("asked for %v, said %q", e.posts, said)
			}
		})
	}
}

// aheadHost counts what these branches add to main.
type aheadHost struct {
	oneHost
	ahead map[string]int
}

func (h aheadHost) ListBranches(ctx context.Context, slug, name string) ([]githost.Branch, error) {
	out, err := h.oneHost.ListBranches(ctx, slug, name)
	for i := range out {
		if n, ok := h.ahead[out[i].Name]; ok {
			out[i].Ahead = &n
		}
	}
	return out, err
}

// A branch that adds nothing to main and never had a request needs none: it
// holds no DONE. One that adds something does.
func TestABranchThatAddsNothingHoldsNoDone(t *testing.T) {
	for ahead, want := range []string{"DONE", "VERIFIED"} {
		f, e, _, q := alone(t, "repo-a")
		host := aheadHost{f.env.Deps.Githost.(oneHost), map[string]int{"ticket/" + q + "-part": ahead}}
		f.env.Deps.Githost = host
		f.env.Deps.Releases.(*releaseclient.Client).Githost = host
		e.push("repo-a ticket/"+q+"-part", "repo-b ticket/"+q+"-part")
		f.verify(q)
		e.step("LIVE", "repo-a ticket/"+q)
		f.waited()
		f.pass()
		if f.status(q) != want || ahead == 0 && strings.Contains(strings.Join(f.said(q), "\n"), "-part") {
			t.Fatalf("%d ahead: %s, said %q", ahead, f.status(q), f.said(q))
		}
	}
}

// An item may need its own branch LIVE: that waits for the release, not the
// release for it. Another branch still holds it.
func TestTheNeedOfItsOwnBranchHoldsNoRelease(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	own := m{"project": "alpha", "repository": "repo-a", "branch": "ticket/" + q}
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(own))
	f.verify(q)
	if !slices.Equal(e.posts, []string{"repo-a ticket/" + q}) || strings.Contains(strings.Join(f.said(q), "\n"), "waits") {
		t.Fatalf("asked for %v, said %q", e.posts, f.said(q))
	}

	f, e, _, q = alone(t, "repo-a")
	own["branch"] = "ticket/" + q
	e.push("repo-a feature")
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(own, m{"project": "alpha", "repository": "repo-a", "branch": "feature"}))
	f.verify(q)
	if got := last(f.said(q)); len(e.posts) != 0 || !strings.Contains(got, "it needs branch feature") || strings.Contains(got, "branch ticket/") {
		t.Fatalf("asked for %v, said %q", e.posts, got)
	}
}

// What the platform does not ask for is said once for each move to VERIFIED.
func TestLateWorkIsNamedAfterEveryMove(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	b := "repo-a ticket/" + q
	for round := 1; round <= 2; round++ {
		f.verify(q)
		e.step("LIVE", b)
		e.push(b)
		f.pass()
		f.pass()
		if n := strings.Count(strings.Join(f.said(q), "\n"), "The platform does not ask for the release"); n != round || len(e.posts) != round {
			t.Fatalf("round %d: named %d times, asked for %v", round, n, e.posts)
		}
		if round == 1 {
			f.move(200, q, f.admin, target("VERIFYING"))
		}
	}
}

// A branch that was deleted while its request went on without it is named once
// and holds the DONE, until it is there with nothing to release (qits-5549).
func TestABranchLostOnItsRequestIsNamedOnce(t *testing.T) {
	for _, state := range []string{"FINALIZED", "WITHDRAWN"} {
		f, e, _, q := alone(t, "repo-a")
		key := "repo-a ticket/" + q
		e.commits[key] = "c1"
		f.verify(q)
		f.waited()
		e.drop(key, state)
		f.pass()
		f.pass()
		lost := "`ticket/" + q + "` in repository `repo-a` was deleted while release request `repo-a-rr-1` carried it"
		if n := strings.Count(strings.Join(f.said(q), "\n"), lost); f.status(q) != "VERIFIED" || n != 1 || len(e.posts) != 1 {
			t.Fatalf("%s: %s, said %q", state, f.status(q), f.said(q))
		}
		// As the sentence says: main's commit is pushed as that branch.
		e.heads[key], e.commits[key] = true, "m"
		f.env.Deps.Releases.(*releaseclient.Client).Githost = aheadHost{f.env.Deps.Githost.(oneHost), map[string]int{"ticket/" + q: 0}}
		if n := f.pass(); n != 1 || f.status(q) != "DONE" {
			t.Fatalf("%s, pushed again: closed %d, said %q", state, n, f.said(q))
		}
	}
}

// One that was deleted after its work came to main by another way is settled.
func TestABranchDeletedAfterItsWorkCameToMainIsSettled(t *testing.T) {
	f, e, _, q := alone(t, "repo-a")
	key := "repo-a ticket/" + q
	e.commits[key], e.onMain = "c1", []string{"c1"}
	f.verify(q)
	e.drop(key, "FINALIZED")
	f.waited()
	if n := f.pass(); n != 1 || f.status(q) != "DONE" || strings.Contains(strings.Join(f.said(q), "\n"), "was deleted while") {
		t.Fatalf("closed %d, %s, said %q", n, f.status(q), f.said(q))
	}
}

// A branch deleted before the item reaches VERIFIED (so no commit was captured
// at VERIFIED) is still settled when its deletedCommit reached main through
// another branch; when deletedCommit is not on main, the question is raised;
// and when the git host is unreachable, the item stays VERIFIED without a
// false alarm and closes once the git host answers (qits-5789).
func TestABranchDeletedBeforeVerifiedUsesDeletedCommit(t *testing.T) {
	for name, tc := range map[string]struct {
		repo, step, dropState string
		deletedCommit         string
		onMain                []string
		wantDone              bool
		wantSubstr            string
	}{
		"single-source withdrawn, on main": {
			repo: "repo-a", step: "JOINED", dropState: "WITHDRAWN",
			deletedCommit: "fe7dba6", onMain: []string{"fe7dba6"},
			wantDone: true,
		},
		"multi-source finalized, on main": {
			repo: "repo-a", step: "JOINED", dropState: "FINALIZED",
			deletedCommit: "fe7dba6", onMain: []string{"fe7dba6"},
			wantDone: true,
		},
		"withdrawn wrapper, on main": {
			repo: "wrap-a", step: "WITHDRAWN",
			deletedCommit: "fe7dba6", onMain: []string{"fe7dba6"},
			wantDone: true,
		},
		"single-source withdrawn, not on main": {
			repo: "repo-a", step: "JOINED", dropState: "WITHDRAWN",
			deletedCommit: "unmerged", onMain: []string{"fe7dba6"},
			wantSubstr: "was deleted while release request `repo-a-rr-1`",
		},
		"single-source withdrawn, unknown deletedCommit": {
			repo: "repo-a", step: "JOINED", dropState: "WITHDRAWN",
			onMain:     []string{"fe7dba6"},
			wantSubstr: "was deleted while release request `repo-a-rr-1`",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, _, q := alone(t, tc.repo)
			key := tc.repo + " ticket/" + q
			e.step(tc.step, key)
			if tc.dropState != "" {
				e.drop(key, tc.dropState)
			} else {
				delete(e.heads, key)
			}
			if tc.deletedCommit != "" {
				e.deleted[key] = tc.deletedCommit
			}
			e.onMain = tc.onMain
			// Move to VERIFIED after the branch was already deleted.
			f.verify(q)
			f.waited()
			n := f.pass()
			if tc.wantDone {
				if n != 1 || f.status(q) != "DONE" || strings.Contains(strings.Join(f.said(q), "\n"), "was deleted while") ||
					strings.Contains(strings.Join(f.said(q), "\n"), "was withdrawn and the branch is gone") {
					t.Fatalf("closed %d, %s, said %q", n, f.status(q), f.said(q))
				}
				return
			}
			if n != 0 || f.status(q) != "VERIFIED" || !strings.Contains(strings.Join(f.said(q), "\n"), tc.wantSubstr) {
				t.Fatalf("closed %d, %s, said %q", n, f.status(q), f.said(q))
			}
		})
	}

	t.Run("newer unmerged deletedCommit overrides merged item.Commits", func(t *testing.T) {
		f, e, _, q := alone(t, "repo-a")
		key := "repo-a ticket/" + q
		e.commits[key], e.onMain = "c1-merged", []string{"c1-merged"}
		f.verify(q)
		e.drop(key, "FINALIZED")
		e.deleted[key] = "c2-unmerged"
		f.waited()
		if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" || !strings.Contains(strings.Join(f.said(q), "\n"), "was deleted while release request `repo-a-rr-1`") {
			t.Fatalf("closed %d, %s, said %q", n, f.status(q), f.said(q))
		}
	})

	t.Run("unreachable git host holds without false alarm and closes on retry", func(t *testing.T) {
		f, e, _, q := alone(t, "repo-a")
		key := "repo-a ticket/" + q
		e.step("JOINED", key)
		e.drop(key, "WITHDRAWN")
		e.deleted[key], e.onMain = "fe7dba6", []string{"fe7dba6"}
		e.down = []string{"contains"}
		f.verify(q)
		f.waited()
		if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" || strings.Contains(strings.Join(f.said(q), "\n"), "was deleted while") {
			t.Fatalf("down: closed %d, %s, said %q", n, f.status(q), f.said(q))
		}
		e.down = nil
		if n := f.pass(); n != 1 || f.status(q) != "DONE" || strings.Contains(strings.Join(f.said(q), "\n"), "was deleted while") {
			t.Fatalf("recovered: closed %d, %s, said %q", n, f.status(q), f.said(q))
		}
	})
}

// The order of qits-5132: VERIFIED before qits-5420, its agent gone, its branch
// joined another request and was deleted.
func TestAnOldTicketWhoseBranchIsLostSaysWhyItStays(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	key := "repo-a ticket/" + q
	e.step("JOINED", key)
	e.drop(key, "FINALIZED")
	f.set(id, "status", "VERIFIED")
	f.pass()
	f.pass()
	if said := f.said(q); f.status(q) != "VERIFIED" || len(said) != 1 || !strings.Contains(said[0], "was deleted while release request `repo-a-rr-1`") || len(e.posts) != 0 {
		t.Fatalf("%s, said %q, asked for %v", f.status(q), said, e.posts)
	}
}

// A branch external/<id> is somebody else's: it is never asked for, named once
// while nobody released it, waited for without a word while a request carries
// it, and done with when it is live or deleted (qits-5549).
func TestAnExternalBranchHoldsTheTicket(t *testing.T) {
	for name, over := range map[string]func(e *estate, key string){
		"live":    func(e *estate, key string) { e.step("LIVE", key) },
		"deleted": func(e *estate, key string) { delete(e.heads, key) },
	} {
		for _, repo := range []string{"repo-a", "repo-b"} {
			for _, old := range []bool{false, true} {
				f, e, id, q := alone(t)
				key := repo + " external/" + q + "-go"
				e.push(key, repo+" external/"+q+"0") // the other is another item's
				if old {
					f.set(id, "status", "VERIFIED")
				} else {
					e.missed(key)
					f.verify(q)
				}
				f.waited()
				f.pass()
				f.pass()
				if all := strings.Join(f.said(q), "\n"); f.status(q) != "VERIFIED" || len(e.posts) != 0 || strings.Count(all, "external/"+q) != 1 ||
					!strings.Contains(all, "`external/"+q+"-go` in repository `") {
					t.Fatalf("%s in %s, old %v: %s, asked for %v, said %q", name, repo, old, f.status(q), e.posts, all)
				}
				said := len(f.said(q))
				e.step("JOINED", key)
				if f.pass(); f.status(q) != "VERIFIED" || len(f.said(q)) != said {
					t.Fatalf("%s in %s, on its way: %s, said %q", name, repo, f.status(q), f.said(q))
				}
				e.step("PUSHED", key)
				over(e, key)
				if n := f.pass(); n != 1 || f.status(q) != "DONE" || len(e.posts) != 0 {
					t.Fatalf("%s in %s, old %v: closed %d, said %q", name, repo, old, n, f.said(q))
				}
			}
		}
	}
}

// An agent's report of an external branch does not say it a second time.
func TestAnExternalBranchOfAnAgentIsNamedOnce(t *testing.T) {
	f, e, id, q := alone(t)
	e.push("repo-a external/" + q)
	f.workspaces().Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id,
		Branches: []workspaces.Branch{{Repository: testkit.Repo("repo-a"), Branch: "external/" + q}}}}
	f.verify(q)
	f.pass()
	if all := strings.Join(f.said(q), "\n"); strings.Count(all, "external/"+q) != 1 || strings.Contains(all, "outside this item's scope") {
		t.Fatalf("said %q", all)
	}
}

// The first pass comes soon after a start, not after the interval (qits-5549).
func TestThePassRunsSoonAfterAStart(t *testing.T) {
	if work.WrapperDoneAfterStart > time.Minute {
		t.Fatal(work.WrapperDoneAfterStart)
	}
	f, _, _, q := alone(t)
	f.verify(q)
	f.waited()
	ctx, stop := context.WithCancel(context.Background())
	var pass sync.WaitGroup
	pass.Go(func() { work.Service{D: f.env.Deps}.KeepReconcilingVerified(ctx, time.Millisecond, time.Hour) })
	for end := time.Now().Add(10 * time.Second); f.status(q) != "DONE" && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	pass.Wait()
	if f.status(q) != "DONE" {
		t.Fatalf("%s, said %q", f.status(q), f.said(q))
	}
}

// What the platform says of the release and of the phases is its own, whoever
// moved the item (qits-5549).
func TestThePlatformSignsItsOwnSentences(t *testing.T) {
	signed := func(f *fixture, q, start string) {
		t.Helper()
		for _, e := range f.must(200, "GET", "/work/"+q+"/comments", f.admin, nil)["entries"].([]any) {
			if c := comment(e.(m)); strings.HasPrefix(str(c, "body"), start) {
				if str(c, "author") != "qits-projects" {
					t.Fatalf("%q is signed by %v", str(c, "body"), c["author"])
				}
				return
			}
		}
		t.Fatalf("no %q in %q", start, f.said(q))
	}
	f, _, _, q := alone(t, "repo-a")
	f.verify(q)
	signed(f, q, "Asked qits-release to release")

	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.set(id, "status", "IMPLEMENTING")
	f.set(id, "dispatch_continues", true)
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id}}
	f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	signed(f, q, "Told the agent working on")
}
