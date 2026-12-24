package work_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// rowsDown is a githost whose lists of repositories (fail) and single rows
// (failRow) fail their next reads.
type rowsDown struct {
	app.Githost
	fail, failRow int
}

func (g *rowsDown) ProjectRepositories(ctx context.Context, slug string) ([]githost.Repository, error) {
	if g.fail > 0 {
		g.fail--
		return nil, errors.New("githost answered 404: <html>")
	}
	return g.Githost.ProjectRepositories(ctx, slug)
}

func (g *rowsDown) Repository(ctx context.Context, id string) (githost.Repository, error) {
	if g.failRow > 0 {
		g.failRow--
		return githost.Repository{}, errors.New("githost answered 404: <html>")
	}
	return g.Githost.Repository(ctx, id)
}

// A branch whose repository the githost could not read is not a branch
// outside the item's scope: the read is made again, and when it still fails
// no release is asked for, the thread hears it, and the ticket stays
// VERIFIED (qits-4626).
func TestAVerifiedItemWhoseRepositoryCannotBeRead(t *testing.T) {
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })
	f, ws, rel := dispatching(t)
	gh := &rowsDown{Githost: f.env.Deps.Githost}
	f.env.Deps.Githost = gh
	tk := f.ticket("alpha", "Fix it")
	id, q := str(tk, "id"), str(tk, "qualifiedId")
	ws.Agents = []workspaces.Agent{{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id, Branches: []workspaces.Branch{
		{Repository: testkit.Repo("repo-a"), Branch: "ticket/" + q}, {Repository: testkit.Repo("repo-nowhere"), Branch: "ticket/" + q + "-x"}}}}
	rel.released = app.Released{Sentence: "Asked."}
	verify := func() {
		t.Helper()
		f.set(id, "status", "VERIFYING")
		f.move(200, q, f.admin, target("VERIFIED"))
		if s := f.status(q); s != "VERIFIED" {
			t.Fatalf("status %s", s)
		}
	}
	for _, c := range []struct {
		lists, rows int
		said        string
	}{{3, 0, "The project's repositories could not be read"}, {0, 3, "`ticket/" + q + "-x`"}} {
		gh.fail, gh.failRow = c.lists, c.rows
		verify()
		if got := last(f.said(q)); len(rel.verified) != 0 || !strings.Contains(got, c.said) || !strings.Contains(got, "no release was asked for") {
			t.Fatalf("down: %+v, said %q", rel.verified, got)
		}
	}
	// A project of which the githost lists nothing is one it does not know, and
	// a repository without a project may be this one's.
	known := gh.Githost
	gh.Githost = &testkit.Githost{}
	verify()
	gh.Githost = &testkit.Githost{Repos: append(known.(*testkit.Githost).Repos[:3:3], githost.Repository{ID: "repo-nowhere"})}
	verify()
	if got := last(f.said(q)); len(rel.verified) != 0 || !strings.Contains(got, "`ticket/"+q+"-x`") {
		t.Fatalf("unknown project: %+v, said %q", rel.verified, got)
	}
	gh.Githost = known
	gh.fail, gh.failRow = 2, 2
	verify()
	if len(rel.verified) != 1 || len(rel.verified[0].Branches) != 1 || strings.Join(rel.verified[0].OutOfScope, ",") != "ticket/"+q+"-x" {
		t.Fatalf("back again: %+v, said %q", rel.verified, f.said(q))
	}
}

// A repository row the githost could not read is no missing repository: the
// create fails, and does not say 404.
func TestACreateWhoseRepositoryCannotBeRead(t *testing.T) {
	f, _, _ := dispatching(t)
	parent := str(f.child(str(f.epic("alpha", "Billing"), "qualifiedId"), "Feature", nil), "qualifiedId")
	gh := &rowsDown{Githost: f.env.Deps.Githost, fail: 1}
	f.env.Deps.Githost = gh
	for _, c := range []struct {
		repo string
		want int
	}{{f.repoA, 500}, {f.repoA, 201}, {"repo-nowhere", 404}} {
		f.must(c.want, "POST", "/work/"+parent+"/children", f.admin, map[string]any{"title": "T", "repositoryId": c.repo})
	}
}
