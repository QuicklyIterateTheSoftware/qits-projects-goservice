package work_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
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

// alone is across without an agent: the branches are only at the git host and
// in the ledger.
func alone(t *testing.T, repos ...string) (f *fixture, e *estate, id, q string) {
	t.Helper()
	f, e, id, q = across(t, repos...)
	f.workspaces().Agents = nil
	f.env.Deps.Dispatch = nil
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

// The move asks for every branch of the item's name in every project, once; the
// passes ask for nothing again, and the ticket is DONE when all are live.
func TestAVerifiedTicketIsReleasedWithoutAnAgent(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a", "repo-a")
	b := " ticket/" + q
	e.missed("repo-b" + b + "-pact")
	e.push("repo-b"+b+"0", "repo-b epic/"+q) // other items'
	f.verify(q)
	asked := []string{"repo-a" + b, "wrap-a" + b, "repo-b" + b + "-pact"}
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

// Before the DONE every repository is looked at: a branch the ledger missed is
// released first.
func TestABranchTheLedgerMissedIsReleasedBeforeTheDone(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a")
	f.verify(q)
	e.missed("repo-b ticket/" + q)
	e.step("LIVE", "wrap-a ticket/"+q)
	f.wrapperLive(t, "alpha", "ticket/"+q)
	if f.status(q) != "VERIFIED" {
		t.Fatal("the wrapper alone closed it")
	}
	if n := f.pass(); n != 0 || !slices.Contains(e.posts, "repo-b ticket/"+q) {
		t.Fatalf("closed %d, asked for %v", n, e.posts)
	}
}

// A repository that cannot be read is not one without a branch.
func TestAnUnreadableRepositoryHoldsTheDone(t *testing.T) {
	f, e, _, q := alone(t, "wrap-a")
	e.down = []string{"beta/repo-b"}
	f.verify(q)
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

// One at a time: while another replica asks for an item, this one leaves it.
func TestOneReplicaAsksForARelease(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	ctx := context.Background()
	tx, err := f.env.Deps.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if mine, err := store.New(tx).TryItemRelease(ctx, id); err != nil || !mine {
		t.Fatal(mine, err)
	}
	f.verify(q)
	f.pass()
	if len(e.posts) != 0 {
		t.Fatalf("asked for %v", e.posts)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	f.pass()
	if len(e.posts) != 1 {
		t.Fatalf("asked for %v", e.posts)
	}
}

// A withdrawn request is somebody's decision: the pass does not ask again, and
// the holder and the desk hear of it once.
func TestAWithdrawnRequestIsNotAskedForAgain(t *testing.T) {
	f, e, id, q := alone(t, "repo-a")
	f.verify(q)
	e.step("WITHDRAWN", "repo-a ticket/"+q)
	f.store(id, "bot", "AGENT", testkit.HolderID("bot"))
	f.pass()
	f.pass()
	if said := f.said(q); len(e.posts) != 1 || f.status(q) != "VERIFIED" || len(said) != 2 ||
		!strings.HasPrefix(said[1], "@desk @bot Release request `repo-a-rr-1`") || !strings.Contains(said[1], "Ask for its release") {
		t.Fatalf("asked for %v, said %q", e.posts, said)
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
	if f.status(q) != "VERIFIED" || last(f.said(q)) != "Nothing was left to release for this ticket. The platform moves this ticket to DONE within the next 10 minutes." {
		t.Fatalf("%s %q", f.status(q), f.said(q))
	}
	if n := f.pass(); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %s", n, f.status(q))
	}
}
