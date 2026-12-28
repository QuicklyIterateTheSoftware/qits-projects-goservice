package work_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What this service does about an item's agent, which qits-workspaces names by
// its qualified id (qits-4913).
func TestAnAgentIsItsItemsByItsQualifiedID(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk, other := f.ticket("alpha", "Fix it"), f.ticket("alpha", "Another")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	held := "HELD"
	ws.Agents = []workspaces.Agent{{AgentID: testkit.AgentID, Repository: testkit.Repo("wrap-a"), Item: id, Slot: &held}}

	for at, want := range map[string]int{q: 1, str(other, "qualifiedId"): 0} {
		if got := f.must(200, "GET", "/work/"+at+"/workspaces", f.admin, nil)["workspaces"].([]any); len(got) != want {
			t.Errorf("%s has the agents %v", at, got)
		}
	}
	if got := f.must(200, "GET", "/projects/alpha/work/workspaces", f.admin, nil)["workspaces"].([]any); len(got) != 1 ||
		str(got[0].(map[string]any), "qualifiedId") != q {
		t.Errorf("the project's: %v", got)
	}

	// Pressed again, the running agent is found: the dispatch names the
	// item, and the phase is handed to it.
	f.set(id, "status", "READY_FOR_DEV")
	ws.Made = workspaces.Dispatched{AgentID: testkit.AgentID, AgentLaunch: text("SKIPPED_RUNNING")}
	f.press(200, q, "FLOW", f.admin)
	if len(ws.Dispatches) != 1 || ws.Dispatches[0].Subject.WorkID != id || ws.Dispatches[0].Subject.QualifiedID != q {
		t.Errorf("dispatched %+v", ws.Dispatches)
	}
	if turns := ws.Turns(); len(turns) != 1 || turns[0].WorkID != id || turns[0].QualifiedID != q {
		t.Errorf("handed on: %+v", turns)
	}
	// It holds the project's slot.
	r, err := work.Service{D: f.env.Deps}.Slots(context.Background(), f.alpha, "")
	if err != nil || len(r.Running) != 1 || r.Running[0].ID != id || r.RunningAgentIDs[0] != testkit.AgentID {
		t.Errorf("running: %+v %v", r, err)
	}

	for _, items := range ws.Asked {
		for _, i := range items {
			if i.ID == "" || i.QualifiedID == "" {
				t.Errorf("asked for %+v", i)
			}
		}
	}

	// A busy agent keeps its ticket from DONE.
	busy := "BUSY"
	ws.Agents[0].Activity = &busy
	f.env.Deps.Releases.(*releases).released = app.Released{NothingToRelease: true}
	f.set(id, "status", "VERIFIED")
	svc := work.Service{D: f.env.Deps}
	svc.ReconcileVerified(context.Background())
	if s := f.status(q); s != "VERIFIED" {
		t.Errorf("done beside its busy agent: %s", s)
	}
	ws.Agents[0].Activity = nil
	svc.ReconcileVerified(context.Background())
	if s := f.status(q); s != "DONE" {
		t.Errorf("not done: %s", s)
	}

	// An agent whose item is not known is not no agent.
	ws.Nameless = true
	f.set(id, "status", "VERIFIED")
	svc.ReconcileVerified(context.Background())
	if s := f.status(q); s != "VERIFIED" {
		t.Errorf("done beside an agent of an unknown item: %s", s)
	}
}

// A repository's name is looked up in the project of the item: another
// project's repository of the same name is not meant. The name comes alone here,
// as from a qits-workspaces from before the project's slug.
func TestABranchsRepositoryIsTheProjects(t *testing.T) {
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })
	f, ws, rel := dispatching(t)
	gh := f.env.Deps.Githost.(*testkit.Githost)
	name, wrapper := "api", "beta-beta"
	gh.Repos = append(gh.Repos, githost.Repository{ID: "api-b", ProjectSlug: "beta", Name: &name},
		githost.Repository{ID: "api-a", ProjectSlug: "alpha", Name: &name}, githost.Repository{ID: "wrap-b", ProjectSlug: "beta", Name: &wrapper})
	rel.released = app.Released{Sentence: "Asked."}
	repo := func(n string) workspaces.Repository { return workspaces.Repository{Name: n} }
	for project, want := range map[string][2]string{"alpha": {"wrap-a", "api-a"}, "beta": {"wrap-b", "api-b"}} {
		tk := f.ticket(project, "Fix it")
		id, q := f.idOf(tk), str(tk, "qualifiedId")
		ws.Agents = []workspaces.Agent{{AgentID: "a", Repository: repo(project + "-" + project), Item: q,
			Branches: []workspaces.Branch{{Repository: repo(name), Branch: "ticket/" + q}}}}
		f.set(id, "status", "VERIFYING")
		f.move(200, q, f.admin, target("VERIFIED"))
		got := rel.verified[len(rel.verified)-1]
		if got.WrapperRepositoryID != want[0] || len(got.Branches) != 1 || got.Branches[0] != (app.ItemBranch{RepositoryID: want[1], Branch: "ticket/" + q}) ||
			got.Repositories[want[1]] != name || len(got.OutOfScope) != 0 {
			t.Errorf("%s: %+v", project, got)
		}
		refs := f.must(200, "GET", "/work/"+q+"/workspaces", f.admin, nil)["workspaces"].([]any)
		if r := refs[0].(map[string]any); r["repositoryName"] != project+"-"+project {
			t.Errorf("%s answers %v", project, r)
		}

		// A repository nobody can tell is no reason to call the ticket done.
		asked := len(rel.verified)
		ws.Agents[0].Branches[0].Repository = repo("unheard-of")
		f.set(id, "status", "VERIFYING")
		f.move(200, q, f.admin, target("VERIFIED"))
		if said := last(f.said(q)); len(rel.verified) != asked || f.status(q) != "VERIFIED" || !strings.Contains(said, "no release was asked for") {
			t.Errorf("%s: %s, said %q", project, f.status(q), said)
		}
	}
}

// Whose a repository is decides whether an item is released and closed. Gone:
// nothing of it is the item's to release. Another project's: it is released there
// (qits-5428), and the ticket stays while it is not known which one it is.
// Not known: nothing is asked for and nothing closed, and once it is known the
// next pass goes on.
func TestWhoseARepositoryIs(t *testing.T) {
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })
	type repository = workspaces.Repository
	const outside, later, there, laterThere = "outside", "later", "there", "later there"
	for name, c := range map[string]struct {
		named repository
		want  string // the repository's id or one of the four above; an agent that stands in another project is outside
	}{
		"gone":                              {repository{Gone: true}, outside},
		"another project's":                 {repository{ProjectSlug: "beta", Name: "ledger"}, laterThere},
		"another project's of a known name": {repository{ProjectSlug: "beta", Name: "api"}, there},
		"another project's without a name":  {repository{ProjectSlug: "beta"}, laterThere},
		"the project's":                     {repository{ProjectSlug: "alpha", Name: "api"}, "api-a"},
		"the project's, not in its list":    {repository{ProjectSlug: "alpha", Name: "renamed"}, later},
		"the project's without a name":      {repository{ProjectSlug: "alpha"}, later},
		"a name alone":                      {repository{Name: "api"}, "api-a"},
		"a name alone, not in the list":     {repository{Name: "renamed"}, later},
		"nothing":                           {repository{}, later},
	} {
		t.Run(name, func(t *testing.T) {
			f, ws, rel := dispatching(t)
			gh := f.env.Deps.Githost.(*testkit.Githost)
			api := "api"
			gh.Repos = append(gh.Repos, githost.Repository{ID: "api-b", ProjectSlug: "beta", Name: &api},
				githost.Repository{ID: "api-a", ProjectSlug: "alpha", Name: &api}, githost.Repository{ID: "bare", ProjectSlug: "alpha"})
			wrapper := repository{ProjectSlug: "alpha", Name: "alpha-alpha"}
			svc := work.Service{D: f.env.Deps}
			for _, of := range []string{"the branch", "the agent"} {
				tk := f.ticket("alpha", "Fix it")
				id, q := f.idOf(tk), str(tk, "qualifiedId")
				agent, branch, wantWrapper := wrapper, c.named, "wrap-a"
				if of == "the agent" {
					agent, branch = c.named, wrapper
					if c.want == "api-a" {
						wantWrapper = c.want
					}
				}
				ws.Agents = []workspaces.Agent{{AgentID: "a", Repository: agent, Item: q,
					Branches: []workspaces.Branch{{Repository: branch, Branch: "ticket/" + q}}}}
				rel.verified = nil
				rel.released = app.Released{NothingToRelease: true} // it closes once it is asked
				f.set(id, "status", "VERIFYING")
				f.move(200, q, f.admin, target("VERIFIED"))
				f.waited()
				asked := slices.Clone(rel.verified) // by the move; the pass asks again before it closes
				closes := func(when string) {
					t.Helper()
					if n := svc.ReconcileVerified(context.Background()); n != 1 || f.status(q) != "DONE" {
						t.Fatalf("%s%s: closed %d, %s, asked %+v, said %q", of, when, n, f.status(q), rel.verified, f.said(q))
					}
				}
				if c.want == later {
					svc.ReconcileVerified(context.Background())
					if said := f.said(q); f.status(q) != "VERIFIED" || len(rel.verified) != 0 || len(said) != 1 ||
						!strings.Contains(said[0], "no release was asked for") || !strings.HasSuffix(said[0], asksAgain) {
						t.Fatalf("%s: %s, asked %+v, said %q", of, f.status(q), rel.verified, said)
					}
					ws.Agents[0].Repository, ws.Agents[0].Branches[0].Repository = wrapper, wrapper
					closes(", once known")
					continue
				}
				if of == "the branch" && c.want == laterThere {
					svc.ReconcileVerified(context.Background())
					if said := f.said(q); f.status(q) != "VERIFIED" || len(said) != 1 || !strings.Contains(said[0], "in project `beta` could not be read") ||
						slices.ContainsFunc(rel.verified, func(v app.VerifiedItem) bool { return v.ProjectID != f.alpha || len(v.Branches) != 0 }) {
						t.Fatalf("%s: %s, asked %+v, said %q", of, f.status(q), rel.verified, said)
					}
					ws.Agents[0].Branches[0].Repository = wrapper
					closes(", once known")
					continue
				}
				if of == "the branch" && c.want == there {
					if len(asked) != 2 || f.status(q) != "VERIFIED" || len(asked[0].Branches)+len(asked[0].OutOfScope) != 0 ||
						asked[1].InProject != "beta" || !slices.Equal(asked[1].Branches, []app.ItemBranch{{RepositoryID: "api-b", Branch: "ticket/" + q}}) {
						t.Fatalf("%s: %s, asked %+v, said %q", of, f.status(q), asked, f.said(q))
					}
					closes("")
					continue
				}
				if len(asked) != 1 || f.status(q) != "VERIFIED" {
					t.Fatalf("%s: %s, asked %+v, said %q", of, f.status(q), asked, f.said(q))
				}
				closes("")
				got, out := asked[0], ""
				var in []app.ItemBranch
				switch {
				case of == "the agent":
					in = []app.ItemBranch{{RepositoryID: "wrap-a", Branch: "ticket/" + q}}
				case c.want == outside:
					out = "ticket/" + q
				default:
					in = []app.ItemBranch{{RepositoryID: c.want, Branch: "ticket/" + q}}
				}
				if got.WrapperRepositoryID != wantWrapper || !slices.Equal(got.Branches, in) || strings.Join(got.OutOfScope, ",") != out {
					t.Errorf("%s: asked %+v", of, got)
				}
			}
		})
	}
}

// The author's item is stored by its id; an item nobody knows is not stored.
func TestACommentStoresItsAuthorsItemByID(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	tk := f.ticket("alpha", "Broken invoice")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	agent := f.agent(f.alpha, agentA)
	for _, c := range []struct {
		named string
		want  any
	}{{q, id}, {"alpha-99", nil}, {"00000000-0000-4000-8000-0000000000ff", nil}, {"", nil}} {
		ws.Works = map[string]string{agentA: c.named}
		cm := comment(f.must(200, "POST", "/work/"+q+"/comments", agent, map[string]any{"body": "x"}))
		var stored *string
		if err := f.env.Deps.DB.QueryRow(context.Background(), "select author_work_id from entity_comment where id = $1", str(cm, "id")).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if (c.want == nil) != (stored == nil) || stored != nil && *stored != c.want {
			t.Errorf("%q is stored as %v", c.named, stored)
		}
		if c.want != nil && cm["authorAgentOf"] != q {
			t.Errorf("%q: %v", c.named, cm)
		}
	}
}

// An ad-hoc agent of a project this service does not have schedules nothing.
func TestAnAdhocAgentOfAnUnknownProject(t *testing.T) {
	f, ws, _ := dispatching(t)
	const fox = "01a2a244-8fc2-7585-aee6-2c7d6b450b3e"
	ws.Adhoc = map[string]workspaces.AdhocAgent{fox: {Name: "red-fox", ProjectSlug: "gone"}}
	tk := f.ticket("alpha", "Mine")
	f.ready(str(tk, "qualifiedId"))
	f.set(f.idOf(tk), "status", "REFINED")
	f.set(f.idOf(tk), "assignee", "red-fox")
	bearer := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "agent": fox, "context_kind": "workspace", "sub": "tok-workspace-agent-x"}, "qits:agent")
	schedule := func() int {
		code, _ := f.call("POST", "/work/"+str(tk, "qualifiedId")+"/status", bearer, target("READY_FOR_DEV"))
		return code
	}
	if code := schedule(); code != 409 {
		t.Fatalf("scheduled: %d", code)
	}
	ws.Adhoc[fox] = workspaces.AdhocAgent{Name: "red-fox", ProjectSlug: "alpha"}
	if code := schedule(); code != 200 {
		t.Fatalf("its own project: %d", code)
	}
}

// An agent answered for an item that names another one is a mismatch between
// the two services: the ticket is not called done over it.
func TestAnAgentThatNamesAnotherItem(t *testing.T) {
	f, _, rel := dispatching(t)
	f.env.Deps.Workspaces = strangers{}
	tk := f.ticket("alpha", "Fix it")
	rel.released = app.Released{NothingToRelease: true}
	f.set(f.idOf(tk), "status", "VERIFYING")
	f.move(200, "alpha-1", f.admin, target("VERIFIED"))
	f.waited()
	work.Service{D: f.env.Deps}.ReconcileVerified(context.Background())
	if said := last(f.said("alpha-1")); f.status("alpha-1") != "VERIFIED" || !strings.Contains(said, "the agents of this ticket could not be read") {
		t.Fatalf("%s, said %q", f.status("alpha-1"), said)
	}
}

// strangers answers every question with an agent of another item.
type strangers struct{ app.NoWorkspaces }

func (strangers) AgentsFor(context.Context, []workspaces.Item) []workspaces.Agent {
	return []workspaces.Agent{{AgentID: "a", Item: "old-1"}}
}

func (s strangers) ReadAgents(ctx context.Context, items []workspaces.Item) ([]workspaces.Agent, error) {
	return s.AgentsFor(ctx, items), nil
}
