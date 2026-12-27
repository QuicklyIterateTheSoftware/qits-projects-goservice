package desk_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// One desk and one UI builder for all projects, and the rooms of every project
// beside them, in the workspace of the project qits (qits-5404).

// project is a further project, whose own settings want a desk, with a wrapper.
func (f *fixture) project(slug string) {
	f.t.Helper()
	f.sql("insert into project (id, name, slug, front_desk_lifecycle, delivery_enabled) values ($1, $2, $2, 'ALWAYS_ON', true)", "p-"+slug, slug)
	name := slug + "-" + slug
	if g, ok := f.env.Deps.Githost.(*testkit.Githost); ok {
		g.Repos = append(g.Repos, githost.Repository{ID: "repo-" + slug, ProjectSlug: slug, Name: &name})
	}
}

// roomIn is a room asked for just now, of a ticket of the project.
func (f *fixture) roomIn(slug string, number int) {
	f.t.Helper()
	id := fmt.Sprintf("e-%s-%d", slug, number)
	f.sql(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at)
		values ($1, $2, 'TICKET', $3, 'Export', $1, $2, 'REPORTED', now(), now())`, id, "p-"+slug, number)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at)
		values ($1, $2, 'r', 'l', now(), now())`, "p-"+slug, id)
}

// left are the rows of a desk, its agents and what qits-workspaces runs, of the project.
func (f *fixture) left(project string) (n int) {
	f.t.Helper()
	if err := f.env.Deps.DB.QueryRow(bg, `select (select count(*) from front_desk where project_id = $1) +
		(select count(*) from named_agent where project_id = $1) + (select count(*) from runner_agent where project_id = $1)`, project).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// ownDesk is what a project has left from when it had a desk of its own.
func (f *fixture) ownDesk(project string, onWorkspaces bool) {
	f.t.Helper()
	f.sql("insert into front_desk (project_id, desired, on_workspaces, session_id) values ($1, 'STOPPED', $2, 'old-desk')", project, onWorkspaces)
	f.sql("insert into named_agent (project_id, name, surface, session_id) values ($1, 'ui-builder', 'project.ui-builder', 'old-builder')", project)
	f.sql("insert into runner_agent (project_id, name, agent_id) values ($1, 'ui-builder', 'a-old')", project)
}

// stated are the statements made of the project since the first n of all.
func (r *runner) stated(project string, n int) (out []workspaces.ProjectAgents, all int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.wanted[n:] {
		if w.ProjectSlug == project {
			out = append(out, w)
		}
	}
	return out, len(r.wanted)
}

func TestOneStatementHasTheRoomsOfAllProjects(t *testing.T) {
	r := &runner{sessions: map[string]string{"refinement-beta-3": "its-session"}}
	f := setup(t, elsewhere(r))
	f.project("beta")
	f.alwaysOn(true)
	f.roomIn("qits", 7)
	f.roomIn("beta", 3)
	f.svc.Pass(bg)
	got, _ := r.last()
	if len(got) != 3 || got["refinement-qits-7"].Token.Entity != "qits-7" {
		t.Fatalf("told %+v", got)
	}
	room, err := f.q.GetRefinementByEntity(bg, "e-beta-3")
	if err != nil {
		t.Fatal(err)
	}
	want := workspaces.ProjectAgent{Name: "refinement-beta-3", Surface: "epic.chat", Description: "Export", State: desk.Running,
		Token: workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: fmt.Sprint(room.ID), Entity: "beta-3"}}
	if got["refinement-beta-3"] != want {
		t.Fatalf("told %+v", got["refinement-beta-3"])
	}
	if others, _ := r.stated("beta", 0); len(others) != 0 || f.left("p-beta") != 0 {
		t.Fatalf("beta has its own: %+v", others)
	}
	if *room.SessionState != desk.Running || *room.SessionID != "its-session" {
		t.Fatalf("%+v", room)
	}
	// Its agent is found whichever project it is asked for.
	for _, project := range []string{"p-beta", "p-qits"} {
		if a := f.svc.RoomAgent(bg, project, "beta-3"); a == nil || *a != "id-refinement-beta-3" {
			t.Fatal(project, a)
		}
	}
	if of := f.svc.RoomAgents(bg, []string{"beta-3", "qits-7"}); len(of) != 2 {
		t.Fatal(of)
	}
	// The agent goes an hour after the item is ready, as one of the home's.
	f.sql("update entity set status = 'READY_FOR_DEV' where id = 'e-beta-3'")
	f.svc.Pass(bg)
	f.sql("update refinement set ready_since = $1, last_demand_at = $1 where entity_id = 'e-beta-3'", ago(2*time.Hour))
	f.svc.Pass(bg)
	if got, _ := r.last(); len(got) != 2 || got["refinement-qits-7"].State != desk.Running {
		t.Fatalf("told %+v", got)
	}
}

// A room of another project alone wants the one desk.
func TestARoomOfAnotherProjectWantsTheDesk(t *testing.T) {
	f := setup(t)
	f.project("beta")
	f.roomIn("beta", 1)
	f.env.Deps.Desks().RoomsChanged(bg, "p-beta")
	if f.row().Desired != desk.Running || f.left("p-beta") != 0 {
		t.Fatal(f.row(), f.left("p-beta"))
	}
}

// The statement of the desk is, byte for byte, the one of the version before
// qits-5404: another one would have qits-workspaces start it anew.
func TestTheDeskIsStatedAsBefore(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.sql("insert into front_desk (project_id, desired, on_workspaces, session_id) values ('p-qits', 'RUNNING', true, 'desk-session')")
	f.svc.Pass(bg)
	raw, err := json.Marshal(r.wanted[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"projectSlug":"qits","repositoryName":"qits-qits","agents":[{"name":"desk","surface":"project.work","state":"RUNNING",`+
		`"token":{"kind":"desk-delivery","context":"qits"},"sessionId":"desk-session"}]}` {
		t.Fatalf("%s", raw)
	}
}

// Whatever is done for another project, no statement ends the desk, the UI
// builder or a room of a third project, or states the desk otherwise.
func TestNothingOfAnotherProjectEndsAnAgent(t *testing.T) {
	for name, act := range map[string]func(f *fixture, r *runner){
		"its room is opened, stopped and discarded": func(f *fixture, _ *runner) {
			f.roomIn("beta", 8)
			f.svc.RoomsChanged(bg, "p-beta")
			f.must(200, "POST", "/refinements/beta-8/stop", f.admin, nil)
			f.env.Deps.Refinements.DiscardOf(bg, "e-beta-8")
		},
		"its lifecycle and delivery change": func(f *fixture, _ *runner) {
			f.sql("update project set front_desk_lifecycle = 'ON_DEMAND', delivery_enabled = false where id = 'p-beta'")
			f.svc.ProjectChanged(bg, "p-beta")
			f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-beta'")
			f.svc.ProjectChanged(bg, "p-beta")
		},
		"it is deleted": func(f *fixture, _ *runner) { f.must(200, "DELETE", "/projects/p-beta", f.admin, nil) },
		"it is deleted with a desk of its own": func(f *fixture, _ *runner) {
			f.ownDesk("p-beta", true)
			f.must(200, "DELETE", "/projects/p-beta", f.admin, nil)
		},
		"what it has left is let go of": func(f *fixture, _ *runner) { f.ownDesk("p-beta", true); f.svc.Pass(bg) },
		"that fails": func(f *fixture, r *runner) {
			f.ownDesk("p-beta", true)
			r.refuses = map[string]bool{"beta": true}
			f.svc.Pass(bg)
		},
		"a room of it has no item": func(f *fixture, _ *runner) {
			f.sql("delete from entity where id = 'e-beta-3'")
			f.svc.Pass(bg)
		},
		"a room of it has an item without a number": func(f *fixture, _ *runner) {
			f.sql("update entity set number = 0 where id = 'e-beta-3'")
			f.svc.Pass(bg)
		},
		"it has no slug": func(f *fixture, _ *runner) {
			f.sql("update project set slug = '' where id = 'p-beta'")
			f.svc.Pass(bg)
		},
		"qits-workspaces does not take its room": func(f *fixture, r *runner) {
			r.skips = map[string]bool{"refinement-beta-3": true}
			f.svc.Pass(bg)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := &runner{}
			f := setup(t, elsewhere(r))
			f.project("beta")
			f.project("gamma")
			f.alwaysOn(true)
			f.roomIn("qits", 7)
			f.roomIn("beta", 3)
			f.roomIn("gamma", 1)
			f.must(200, "POST", "/projects/p-qits/agents/ui-builder/start", f.admin, nil)
			before, all := r.stated("qits", 0)
			was := before[len(before)-1].Agents
			if len(was) != 5 {
				t.Fatalf("stated %+v", was)
			}
			act(f, r)
			f.svc.Pass(bg)
			since, _ := r.stated("qits", all)
			if len(since) == 0 {
				t.Fatal("nothing was stated")
			}
			for _, statement := range since {
				for _, a := range was {
					if a.Name != "refinement-beta-3" && !slices.ContainsFunc(statement.Agents, func(now workspaces.ProjectAgent) bool {
						now.SessionID = a.SessionID // it may have become known
						return now == a && a.State == desk.Running
					}) {
						t.Errorf("%s is no longer stated: %+v", a.Name, statement.Agents)
					}
				}
			}
			if others, _ := r.stated("gamma", 0); len(others) != 0 {
				t.Errorf("gamma was told %+v", others)
			}
		})
	}
}

func TestTheDoorsOfAnotherProjectReachTheOneDesk(t *testing.T) {
	f, l := moved(t)
	f.project("beta")
	started := f.must(200, "POST", "/projects/p-beta/agents/ui-builder/start", f.admin, nil)
	if started["agentId"] != "id-ui-builder" {
		t.Fatal(started)
	}
	f.must(200, "POST", "/projects/beta/agents/ui-builder/prompt", f.admin, map[string]string{"text": "draw"})
	f.must(200, "POST", "/projects/beta/agents/desk/prompt", f.admin, map[string]string{"text": "look"})
	f.must(200, "POST", "/projects/beta/front-desk/prompt", f.admin, map[string]string{"text": "look"})
	if len(l.told["id-ui-builder"]) != 1 || len(l.told["id-desk"]) != 2 {
		t.Fatal(l.told)
	}
	for _, door := range []string{"/agents/desk", "/agents/ui-builder", "/front-desk"} {
		if got := f.must(200, "GET", "/projects/beta"+door+"/last-answer", f.admin, nil); got["text"] == nil {
			t.Fatal(door, got)
		}
	}
	beta, home := f.must(200, "GET", "/projects/beta/agents", f.admin, nil), f.must(200, "GET", "/projects/qits/agents", f.admin, nil)
	if len(beta["agents"].([]any)) != 2 || fmt.Sprint(beta) != fmt.Sprint(home) {
		t.Fatal(beta, home)
	}
	if o := (desk.Prompter{S: f.svc}).Prompt(bg, "p-beta", "x"); o.Kind != desktriggers.PromptTaken {
		t.Fatalf("%+v", o)
	}
	if f.left("p-beta") != 0 {
		t.Fatal("beta has rows of its own")
	}
	waitFor(t, "the UI builder is announced", func() bool { return len(f.announced()) > 0 })
	for _, e := range f.announced() {
		if e["projectId"] != "qits" {
			t.Fatal(e)
		}
	}
	// An agent of beta reads them there, and may not act; one of another project does neither.
	of := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project, "context_kind": "workspace"}, "qits:agent")
	}
	if code, _ := f.call("GET", "/projects/beta/desk-triggers", of("p-beta"), nil); code != 200 {
		t.Fatal(code)
	}
	if code, _ := f.call("GET", "/projects/beta/desk-triggers", of("p-qits"), nil); code != 403 {
		t.Fatal(code)
	}
}

func TestASweepMakesNoDeskForAnotherProject(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.project("beta")
	f.svc.Pass(bg)
	f.svc.ProjectChanged(bg, "p-beta")
	if n := f.left("p-beta") + f.left("p-qits"); n != 0 || len(r.projects) != 0 {
		t.Fatal(n, r.projects)
	}
}

func TestWhatOtherProjectsHaveLeftIsLetGoOf(t *testing.T) {
	r := &runner{refuses: map[string]bool{"beta": true}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.must(200, "POST", "/projects/p-qits/agents/ui-builder/start", f.admin, nil)
	home := f.left("p-qits")
	f.project("beta")
	f.ownDesk("p-beta", true)
	// Never ran in qits-workspaces, and no wrapper: there is nothing to say.
	f.sql("insert into project (id, name, slug) values ('p-gamma', 'gamma', 'gamma')")
	f.ownDesk("p-gamma", false)
	f.svc.Pass(bg)
	if f.left("p-beta") != 3 || f.left("p-gamma") != 0 {
		t.Fatal("beta's stay until qits-workspaces let its agents go, gamma's do not", f.left("p-beta"), f.left("p-gamma"))
	}
	r.refuses = nil
	f.svc.Pass(bg)
	told, _ := r.stated("beta", 0)
	if len(told) != 1 || len(told[0].Agents) != 0 || told[0].RepositoryName != "beta-beta" || f.left("p-beta") != 0 {
		t.Fatalf("told %+v, left %d", told, f.left("p-beta"))
	}
	if strings.Count(f.log.String(), `sessions="[desk=old-desk ui-builder=old-builder]"`) != 2 {
		t.Fatal(f.log.String())
	}
	f.svc.Pass(bg)
	if told, _ := r.stated("beta", 0); len(told) != 1 {
		t.Fatal("told again")
	}
	if none, _ := r.stated("gamma", 0); len(none) != 0 || f.left("p-qits") != home || home == 0 {
		t.Fatal(none, f.left("p-qits"), home)
	}
	if got, _ := r.last(); got["desk"].State != desk.Running || got["ui-builder"].State != desk.Running {
		t.Fatalf("%+v", got)
	}
}

// Without the platform's project nobody can tell what is another's: nothing
// is stated, made or removed.
func TestWithoutTheHomeNothingIsDone(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.project("beta")
	f.ownDesk("p-beta", true)
	f.roomIn("beta", 3)
	f.sql("delete from project where id = 'p-qits'")
	f.svc.Pass(bg)
	f.svc.RoomsChanged(bg, "p-beta")
	if len(r.projects) != 0 || f.left("p-beta") != 3 {
		t.Fatal(r.projects, f.left("p-beta"))
	}
	for _, a := range f.must(200, "GET", "/projects/p-beta/agents", f.admin, nil)["agents"].([]any) {
		if a.(map[string]any)["state"] != "STOPPED" {
			t.Fatal(a)
		}
	}
	for _, name := range []string{"desk", "ui-builder"} {
		if code, body := f.call("POST", "/projects/p-beta/agents/"+name+"/start", f.admin, nil); code != 409 ||
			!strings.Contains(fmt.Sprint(body["message"]), "There is no project qits") {
			t.Fatal(name, code, body)
		}
	}
	if code, _ := f.call("GET", "/projects/p-beta/front-desk/last-answer", f.admin, nil); code != 503 {
		t.Fatal(code)
	}
}

// qits-workspaces skips an entry it cannot take: that room says so, and is
// asked for again until it is taken.
func TestARoomThatIsNotTakenSaysSo(t *testing.T) {
	r := &runner{skips: map[string]bool{"refinement-beta-3": true, "refinement-beta-4": true}}
	f := setup(t, elsewhere(r))
	f.project("beta")
	f.alwaysOn(true)
	for i := 3; i <= 5; i++ {
		f.roomIn("beta", i)
	}
	f.sql("update refinement set last_demand_at = null, session_id = 's' where entity_id = 'e-beta-4'")
	f.sql("insert into front_desk (project_id, on_workspaces) values ('p-qits', true)")
	f.sql("insert into runner_agent (project_id, name, agent_id) values ('p-qits', 'refinement-beta-4', 'a-4')")
	shown := func(item string) string {
		t.Helper()
		got := f.must(200, "GET", "/refinements/"+item, f.admin, nil)["refinement"].(map[string]any)
		return fmt.Sprint(got["runtimeStatus"], " ", got["runtimeError"])
	}
	for range 2 {
		f.svc.Pass(bg)
		if got := shown("beta-3"); got != "FAILED qits-workspaces did not take this room's agent; it is asked again within a minute" {
			t.Fatal(got)
		}
		// Stopped by hand, it is only stopped; and the one that was taken runs.
		if a, b := shown("beta-4"), shown("beta-5"); a != "STOPPED <nil>" || b != "RUNNING <nil>" {
			t.Fatal(a, b)
		}
		if room, err := f.q.GetRefinementByEntity(bg, "e-beta-3"); err != nil || room.LastDemandAt == nil {
			t.Fatal("it is no longer asked for", err)
		}
	}
	r.skips = nil
	f.svc.Pass(bg)
	if got := shown("beta-3"); got != "RUNNING <nil>" {
		t.Fatal(got)
	}
}

func TestDeletingAnotherProjectRemovesOnlyItsRooms(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.project("beta")
	f.alwaysOn(true)
	f.roomIn("qits", 7)
	f.roomIn("beta", 3)
	f.roomIn("beta", 4)
	f.svc.Pass(bg)
	f.must(200, "DELETE", "/projects/p-beta", f.admin, nil)
	got, _ := r.last()
	if len(got) != 2 || got["desk"].State != desk.Running || got["refinement-qits-7"].State != desk.Running {
		t.Fatalf("told %+v", got)
	}
	if rooms, err := f.q.ListRefinements(bg); err != nil || len(rooms) != 1 || rooms[0].EntityID != "e-qits-7" {
		t.Fatal(rooms, err)
	}
	if f.row().Desired != desk.Running {
		t.Fatal(f.row())
	}
	if others, _ := r.stated("beta", 0); len(others) != 0 {
		t.Fatalf("beta was told %+v", others)
	}
}
