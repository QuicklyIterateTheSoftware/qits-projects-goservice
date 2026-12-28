package work_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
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

// dispatching is the fixture with qits-workspaces and qits-release wired: alpha has its wrapper
// "alpha-alpha", beta none.
func dispatching(t *testing.T) (*fixture, *testkit.Workspaces, *releases) {
	t.Helper()
	f := setup(t)
	ws := f.workspaces()
	rel := &releases{}
	f.env.Deps.Turns = ws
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

func (f *fixture) row(id, column string) any {
	f.t.Helper()
	var v any
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select "+column+" from entity where id = $1", id).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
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

func text(s string) *string { return &s }
