package work_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	releaseclient "qits.wohlben.eu/qits-projects-goservice/internal/releases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// estate is a qits-release and the branches of a git host, for the real client
// of internal/releases. A branch is keyed "<repository id> <branch>".
type estate struct {
	mu       sync.Mutex
	repos    func() []githost.Repository
	projects map[string]string // a project's id by its slug
	steps    map[string]string // the ledger
	heads    map[string]bool   // the branches the git host has
	posts    []string
	calls    []string
	// down are parts of paths that answer 502; noFamily is a qits-release from
	// before the read of a branch's family.
	down     []string
	noFamily bool
	// changed is when the ledger wrote a row, ended the state of a request that is withdrawn or declined, and commits what the branches are at.
	changed map[string]time.Time
	// detail is that of an ended request, one that dana withdrew without it.
	detail  string
	ended   map[string]string
	commits map[string]string
	deleted map[string]string // deletedCommit on the ledger row, by "<repository id> <branch>"
	// without is the state of the requests that carry main alone, by qualified
	// id, and onMain the commits that main has.
	without map[string]string
	onMain  []string
	// names are what the ledger still calls a repository, by its id, and gone
	// are rows of a repository that was deleted.
	names map[string]string
	gone  []map[string]any
}

func (e *estate) row(key string) map[string]any {
	repoID, branch, _ := strings.Cut(key, " ")
	for _, r := range e.repos() {
		if r.ID == repoID {
			row := map[string]any{"projectId": e.projects[r.ProjectSlug], "projectSlug": r.ProjectSlug, "repoId": r.ID, "repository": cmp.Or(e.names[r.ID], *r.Name),
				"branch": branch, "step": e.steps[key], "qualifiedId": nil, "changedAt": e.changed[key]}
			if e.steps[key] != "PUSHED" {
				row["qualifiedId"] = repoID + "-rr-1"
			}
			if sha := e.deleted[key]; sha != "" {
				row["deletedCommit"] = sha
			}
			return row
		}
	}
	panic("no repository " + repoID)
}

func (e *estate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/release/api/")
	e.calls = append(e.calls, r.Method+" "+path)
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	rows := func(fits func(row map[string]any) bool) []map[string]any {
		out := []map[string]any{}
		for key := range e.steps {
			if row := e.row(key); fits(row) {
				out = append(out, row)
			}
		}
		for _, row := range e.gone {
			if fits(row) {
				out = append(out, maps.Clone(row))
			}
		}
		return out
	}
	asked := r.URL.Query().Get("branch")
	parts := strings.Split(path, "/")
	switch {
	case slices.ContainsFunc(e.down, func(d string) bool { return strings.Contains(r.URL.RequestURI(), d) }):
		w.WriteHeader(http.StatusBadGateway)
	case path == "branch-deliveries/family" && e.noFamily:
		w.WriteHeader(http.StatusNotFound)
	case path == "branch-deliveries/family": // all of them: the client is to tell whose they are
		family := rows(func(row map[string]any) bool { return strings.HasPrefix(row["branch"].(string), asked) })
		for _, row := range family { // names alone say where the branch is (qits-4928)
			delete(row, "projectId")
			delete(row, "repoId")
		}
		answer(map[string]any{"branch": asked, "deliveries": family})
	case path == "branch-deliveries":
		answer(map[string]any{"deliveries": rows(func(row map[string]any) bool {
			return row["branch"] == asked && row["projectId"] == r.URL.Query().Get("project")
		})})
	case r.Method == http.MethodPost:
		var body struct{ Branch string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		key := parts[1] + " " + body.Branch
		e.posts, e.steps[key] = append(e.posts, key), "JOINED"
		delete(e.ended, key)
		answer(map[string]any{"request": map[string]any{"qualifiedId": parts[1] + "-rr-1", "state": "PENDING"}})
	case parts[0] == "projects" && len(parts) == 4 && e.without[parts[3]] != "":
		answer(map[string]any{"request": map[string]any{"qualifiedId": parts[3], "state": e.without[parts[3]], "sources": []any{map[string]any{"name": "main"}}}})
	case parts[0] == "projects" && len(parts) == 4:
		answer(map[string]any{"request": map[string]any{"qualifiedId": parts[3], "state": "PENDING"}})
	default: // the requests of a project or a repository: the ledger's rows that name one
		out := []map[string]any{}
		for _, row := range rows(func(row map[string]any) bool { return row["projectId"] == parts[1] || row["repoId"] == parts[1] }) {
			key := row["repoId"].(string) + " " + row["branch"].(string)
			if e.without[row["repoId"].(string)+"-rr-1"] != "" {
				continue // the list says nothing of the branch
			}
			if state := e.ended[key]; state != "" {
				out = append(out, map[string]any{"qualifiedId": row["repoId"].(string) + "-rr-1", "state": state, "detail": cmp.Or(e.detail, "Withdrawn by dana"),
					"sources": []any{map[string]any{"name": row["branch"]}}})
			} else if row["qualifiedId"] != nil {
				state := "PENDING"
				if row["step"] == "LIVE" {
					state = "FINALIZED"
				}
				out = append(out, map[string]any{"qualifiedId": row["qualifiedId"], "state": state, "sources": []any{map[string]any{"name": row["branch"]}}})
			}
		}
		answer(map[string]any{"requests": out})
	}
}

// ListBranches and Repository are the git host's side.
func (e *estate) ListBranches(_ context.Context, slug, name string) ([]githost.Branch, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, "branches "+slug+"/"+name)
	if slices.Contains(e.down, slug+"/"+name) {
		return nil, errors.New("githost answered 502")
	}
	out := []githost.Branch{{Name: "main"}}
	for _, r := range e.repos() {
		for key := range e.heads {
			if id, branch, _ := strings.Cut(key, " "); id == r.ID && r.ProjectSlug == slug && *r.Name == name {
				out = append(out, githost.Branch{Name: branch, Sha: e.commits[key]})
			}
		}
	}
	return out, nil
}

func (e *estate) Repository(_ context.Context, id string) (githost.Repository, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.Contains(e.down, "repository") {
		return githost.Repository{}, errors.New("githost answered 502")
	}
	for _, r := range e.repos() {
		if r.ID == id {
			return r, nil
		}
	}
	return githost.Repository{}, githost.ErrNotFound
}

func (e *estate) Contains(_ context.Context, _, _, commit, in string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.Contains(e.down, "contains") {
		return false, errors.New("githost answered 502")
	}
	return in == "main" && slices.Contains(e.onMain, commit), nil
}

// drop deletes the branch, which its request goes on without, to its end.
func (e *estate) drop(key, state string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.heads, key)
	id, _, _ := strings.Cut(key, " ")
	e.without = map[string]string{id + "-rr-1": state}
}

// push is a push of each branch: the git host has it, and the ledger.
func (e *estate) push(keys ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, key := range keys {
		e.heads[key], e.steps[key], e.changed[key] = true, "PUSHED", time.Now()
		delete(e.deleted, key)
	}
}

func (e *estate) step(step string, keys ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, key := range keys {
		e.steps[key], e.changed[key] = step, time.Now()
		if step == "WITHDRAWN" {
			e.ended[key] = step
		}
	}
}

// across is an alpha ticket whose agent pushed its branch to each repository of
// repos, with a wrapper wrap-b in beta, and the real client before estate.
func across(t *testing.T, repos ...string) (f *fixture, e *estate, id, q string) {
	t.Helper()
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })
	f, ws, _ := dispatching(t)
	gh := f.env.Deps.Githost.(*testkit.Githost)
	name := "beta-beta"
	gh.Repos = append(gh.Repos, githost.Repository{ID: "wrap-b", ProjectSlug: "beta", Name: &name})
	gh.Repos[1].ID = "repo-b"
	e = &estate{repos: func() []githost.Repository { return gh.Repos }, projects: map[string]string{"alpha": f.alpha, "beta": f.beta},
		steps: map[string]string{}, heads: map[string]bool{},
		changed: map[string]time.Time{}, ended: map[string]string{}, commits: map[string]string{}, deleted: map[string]string{}}
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	f.env.Deps.Releases = &releaseclient.Client{BaseURL: srv.URL, HTTP: srv.Client(), Githost: e}
	tk := f.ticket("alpha", "Both")
	id, q = f.idOf(tk), str(tk, "qualifiedId")
	agent := workspaces.Agent{AgentID: "agent-41", Repository: testkit.Repo("wrap-a"), Item: id}
	for _, r := range repos {
		e.push(r + " ticket/" + q)
		agent.Branches = append(agent.Branches, workspaces.Branch{Repository: testkit.Repo(r), Branch: "ticket/" + q})
	}
	ws.Agents = []workspaces.Agent{agent}
	f.set(id, "status", "VERIFYING")
	return f, e, id, q
}

func (f *fixture) pass() int {
	return work.Service{D: f.env.Deps}.ReconcileVerified(context.Background())
}

// wrapperLive says that the branch is LIVE in the project's wrapper, and runs
// the check of its ticket, which is due by now.
func (f *fixture) wrapperLive(t *testing.T, slug, branch string) {
	t.Helper()
	f.clock().add(work.CloseAfter)
	f.live(slug, slug+"-"+slug, branch)
	f.checks()
}

// A ticket with branches in two projects is DONE once, when all of them are
// released, each project's wrapper included; no wrapper alone closes it.
func TestATicketWithBranchesInTwoProjects(t *testing.T) {
	f, e, _, q := across(t, "wrap-a", "repo-a", "repo-b")
	b := " ticket/" + q
	stays := func(when string) {
		t.Helper()
		if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" {
			t.Fatalf("%s: closed %d, %s, said %q", when, n, f.status(q), f.said(q))
		}
	}
	f.move(200, q, f.admin, target("VERIFIED"))
	if want := []string{"repo-a" + b, "wrap-a" + b, "repo-b" + b}; !slices.Equal(e.posts, want) {
		t.Fatalf("asked for %v, want %v", e.posts, want)
	}
	if got := last(f.said(q)); got != "Asked qits-release to release `repo-a-rr-1` (`ticket/"+q+"`), `wrap-a-rr-1` (`ticket/"+q+"`)."+
		" Asked qits-release to release `repo-b-rr-1` (`ticket/"+q+"` in project `beta`)." {
		t.Fatalf("said %q", got)
	}
	e.step("LIVE", "repo-a"+b, "wrap-a"+b)
	f.wrapperLive(t, "alpha", "ticket/"+q)
	stays("the ticket's own project released")
	// The bump puts the version of repo-b on beta's wrapper.
	e.step("LIVE", "repo-b"+b)
	e.push("wrap-b" + b)
	e.step("JOINED", "wrap-b"+b)
	f.wrapperLive(t, "alpha", "ticket/"+q)
	stays("beta's wrapper is under way")
	said := len(f.said(q))
	e.step("LIVE", "wrap-b"+b)
	f.wrapperLive(t, "beta", "ticket/"+q)
	if f.status(q) != "DONE" || len(f.said(q)) != said+1 || last(f.said(q)) != "Nothing of this ticket is left to release in any project"+
		" (`alpha`, `beta`). The platform moves this ticket to **DONE**." {
		t.Fatalf("released: %s %q", f.status(q), f.said(q))
	}
	f.wrapperLive(t, "alpha", "ticket/"+q)
	if n := f.pass(); n != 0 || len(f.said(q)) != said+1 || len(e.posts) != 3 {
		t.Fatalf("again: closed %d, said %q, asked for %v", n, f.said(q), e.posts)
	}
}

// Another project in which the ticket has no wrapper branch holds it no longer
// than its other branches there; nor does the ticket's own.
func TestAProjectWithoutAWrapperBranchHoldsNothing(t *testing.T) {
	f, e, id, q := across(t, "repo-b")
	f.set(id, "status", "VERIFIED")
	e.step("RELEASED", "repo-b ticket/"+q)
	if n := f.pass(); n != 0 || len(e.posts) != 0 {
		t.Fatalf("not live: closed %d, asked for %v", n, e.posts)
	}
	e.step("LIVE", "repo-b ticket/"+q)
	if n := f.pass(); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %s, %q", n, f.status(q), f.said(q))
	}
}

// A branch in another project that no agent reports any more is found in the
// ledger, held and named with its project. A branch of an item with a longer
// number is not the ticket's.
func TestABranchInAnotherProjectThatNoAgentReports(t *testing.T) {
	f, e, id, q := across(t, "wrap-a")
	f.set(id, "status", "VERIFIED")
	e.step("LIVE", "wrap-a ticket/"+q)
	e.push("repo-b ticket/"+q+"-x", "repo-b ticket/"+q+"0", "wrap-b ticket/"+q+"0", "wrap-b ticket/"+q+"0-x", "repo-b epic/"+q)
	for range 2 {
		if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" || len(e.posts) != 0 {
			t.Fatalf("closed %d, %s, asked for %v", n, f.status(q), e.posts)
		}
	}
	if said := f.said(q); len(said) != 1 || said[0] != "No release request carries `ticket/"+q+"-x` in repository `beta/repo-b`."+
		" Ask for its release, or have a person or an admin agent delete the branch if it needs none." {
		t.Fatalf("said %q", said)
	}
	e.step("JOINED", "repo-b ticket/"+q+"-x")
	if n := f.pass(); n != 0 {
		t.Fatal("closed with an open request")
	}
	e.step("LIVE", "repo-b ticket/"+q+"-x")
	if n := f.pass(); n != 1 || f.status(q) != "DONE" || len(e.posts) != 0 {
		t.Fatalf("closed %d, %s, asked for %v", n, f.status(q), e.posts)
	}
}

// The ledger may name a repository as it was called before: the branch is then
// looked for in the whole project, and holds the ticket where one has it.
func TestARepositoryThatTheLedgerCallsByItsOldName(t *testing.T) {
	for id, shown := range map[string]string{"repo-a": "repo-a", "repo-b": "beta/repo-b"} {
		t.Run(id, func(t *testing.T) {
			f, e, _, q := across(t, "wrap-a")
			f.move(200, q, f.admin, target("VERIFIED"))
			f.waited()
			e.step("LIVE", "wrap-a ticket/"+q)
			e.names = map[string]string{id: "before"}
			e.push(id + " ticket/" + q + "-x")
			if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" || !strings.Contains(last(f.said(q)), "`ticket/"+q+"-x` in repository `"+shown+"`") {
				t.Fatalf("closed %d, %s, %q", n, f.status(q), f.said(q))
			}
			e.names = nil
			e.step("LIVE", id+" ticket/"+q+"-x")
			if n := f.pass(); n != 1 || f.status(q) != "DONE" {
				t.Fatalf("live: closed %d, %s, %q", n, f.status(q), f.said(q))
			}
		})
	}
}

// Rows of a deleted repository and of a deleted project hold nothing.
func TestRowsOfWhatIsDeletedHoldNothing(t *testing.T) {
	f, e, _, q := across(t, "wrap-a")
	f.move(200, q, f.admin, target("VERIFIED"))
	f.waited()
	e.step("LIVE", "wrap-a ticket/"+q)
	for project, id := range map[string]string{"alpha": f.alpha, "beta": f.beta, "deleted": "p-deleted"} {
		for _, branch := range []string{"ticket/" + q, "ticket/" + q + "-x"} {
			e.gone = append(e.gone, map[string]any{"projectId": id, "projectSlug": project, "repoId": "r-gone", "repository": "gone",
				"branch": branch, "step": "PUSHED", "qualifiedId": nil})
		}
	}
	if n := f.pass(); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %s, %q", n, f.status(q), f.said(q))
	}
}

// What cannot be read of another project is not known: the ticket stays, its
// own project is released all the same, and the thread hears it once.
func TestAnotherProjectThatCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		breaks func(*fixture, *estate)
		said   string
	}{
		"its repositories": {func(f *fixture, _ *estate) {
			f.env.Deps.Githost = &oneDown{f.env.Deps.Githost.(*testkit.Githost), "beta"}
		},
			"in project `beta` could not be read"},
		"its branches":     {func(_ *fixture, e *estate) { e.down = []string{"beta/repo-b"} }, "`beta/repo-b` could not be read"},
		"its ledger":       {func(f *fixture, e *estate) { e.down = []string{"project=" + f.beta} }, "in project `beta` stands"},
		"where to look":    {func(_ *fixture, e *estate) { e.down = []string{"/family"} }, "in which other projects"},
		"an old release":   {func(_ *fixture, e *estate) { e.noFamily = true }, "in which other projects"},
		"its open request": {func(f *fixture, e *estate) { e.down = []string{"projects/" + f.beta + "/release-requests"} }, "in project `beta`"},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, _, q := across(t, "repo-a", "repo-b")
			gh := f.env.Deps.Githost
			if name == "its open request" { // it is asked last, when nothing else is left
				e.step("LIVE", "repo-b ticket/"+q)
			}
			c.breaks(f, e)
			f.move(200, q, f.admin, target("VERIFIED"))
			f.waited()
			if !slices.Contains(e.posts, "repo-a ticket/"+q) {
				t.Fatalf("its own project waits: %v", e.posts)
			}
			e.step("LIVE", "repo-a ticket/"+q)
			if slices.Contains(e.posts, "repo-b ticket/"+q) {
				e.step("LIVE", "repo-b ticket/"+q)
			}
			for range 2 {
				if n := f.pass(); n != 0 || f.status(q) != "VERIFIED" {
					t.Fatalf("closed %d, %s, %q", n, f.status(q), f.said(q))
				}
			}
			all := strings.Join(f.said(q), "\n")
			if strings.Count(all, c.said) != 1 || !strings.Contains(all, asksAgain) {
				t.Fatalf("said %q", all)
			}
			e.down, e.noFamily, f.env.Deps.Githost = nil, false, gh
			if n := f.pass(); n == 0 {
				e.step("LIVE", "repo-b ticket/"+q)
				n = f.pass()
				if n != 1 {
					t.Fatalf("readable: closed %d, %q", n, f.said(q))
				}
			}
			if f.status(q) != "DONE" || !slices.Contains(e.posts, "repo-b ticket/"+q) && name != "its open request" {
				t.Fatalf("%s, asked for %v", f.status(q), e.posts)
			}
		})
	}
}

// oneDown is a githost that cannot list the repositories of one project.
type oneDown struct {
	*testkit.Githost
	slug string
}

func (g *oneDown) ProjectRepositories(ctx context.Context, slug string) ([]githost.Repository, error) {
	if slug == g.slug {
		return nil, errors.New("githost answered 502")
	}
	return g.Githost.ProjectRepositories(ctx, slug)
}

// A project this service has no more holds nothing.
func TestTheBranchesOfADeletedProject(t *testing.T) {
	f, e, id, q := across(t, "repo-a")
	f.set(id, "status", "VERIFIED")
	f.env.Deps.Githost.(*testkit.Githost).Repos[1].ProjectSlug = "gone"
	e.projects["gone"] = "p-gone"
	e.push("repo-b ticket/" + q)
	e.step("LIVE", "repo-a ticket/"+q)
	if n := f.pass(); n != 1 || f.status(q) != "DONE" {
		t.Fatalf("closed %d, %q", n, f.said(q))
	}
}

// A ticket that stays in its project costs these reads more in a pass: the
// families of its branch and of others' for it, and each request under way.
func TestAPassOverATicketOfOneProject(t *testing.T) {
	f, e, id, q := across(t, "repo-a", "wrap-a")
	f.set(id, "status", "VERIFIED")
	e.step("JOINED", "repo-a ticket/"+q, "wrap-a ticket/"+q)
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Asked, e.calls = nil, nil
	f.pass()
	request := "GET projects/" + f.alpha + "/release-requests/"
	want := []string{"GET branch-deliveries/family", "GET branch-deliveries/family", "GET branch-deliveries", "branches alpha/repo-a", "branches alpha/alpha-alpha",
		request + "repo-a-rr-1", request + "wrap-a-rr-1"}
	if !slices.Equal(e.calls, want) || !slices.Equal(gh.Asked, []string{"alpha"}) {
		t.Fatalf("asked %v and the projects %v", e.calls, gh.Asked)
	}
}

// The release that stands open after a move back is named with its project.
func TestTheReleaseThatStandsOpenInAnotherProject(t *testing.T) {
	f, e, id, q := across(t, "repo-b")
	f.workspaces().Outcome = workspaces.NoAgent
	e.step("JOINED", "repo-b ticket/"+q)
	f.set(id, "status", "VERIFIED")
	f.move(200, q, f.admin, target("VERIFYING"))
	if got := last(f.said(q)); !strings.HasPrefix(got, "Release request repo-b-rr-1 still names `ticket/"+q+"` in project `beta` as a source:") {
		t.Fatalf("said %q", got)
	}
}

// The wrapper closings do not say CLOSING while another project's wrapper
// carries the ticket's branch: they show that one.
func TestTheWrapperClosingOfTwoProjects(t *testing.T) {
	f, e, id, q := across(t, "wrap-a", "wrap-b")
	b := " ticket/" + q
	f.set(id, "status", "VERIFIED")
	e.step("LIVE", "wrap-a"+b)
	e.step("JOINED", "wrap-b"+b)
	if raw := f.raw(200, "/projects/alpha/wrapper-closings"); !strings.Contains(raw, `"verdict":"IN_FLIGHT","step":"JOINED","requestQualifiedId":"wrap-b-rr-1"`) {
		t.Fatal(raw)
	}
	e.down = []string{"/family"}
	if code, _ := f.call("GET", "/projects/alpha/wrapper-closings", f.admin, nil); code != 502 {
		t.Fatalf("unread: %d", code)
	}
	e.down = nil
	e.step("LIVE", "wrap-b"+b)
	if raw := f.raw(200, "/projects/alpha/wrapper-closings"); !strings.Contains(raw, `"verdict":"CLOSING","step":"LIVE","requestQualifiedId":"wrap-a-rr-1"`) {
		t.Fatal(raw)
	}
}
