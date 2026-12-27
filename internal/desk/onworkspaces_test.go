package desk_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// runner is a fake qits-workspaces that runs what it is told to.
type runner struct {
	mu     sync.Mutex
	wanted []workspaces.ProjectAgents
	err    error
	// projects are the projects it was asked for, as they were named.
	projects []string
	// sessions are the sessions it reports by agent, else the one it was given.
	sessions map[string]string
	// refuses are the projects whose statements fail, skips the agents it leaves out of its answer.
	refuses, skips map[string]bool
}

func (r *runner) WantProjectAgents(_ context.Context, project string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.projects = append(r.projects, project)
	if r.err != nil {
		return nil, r.err
	}
	if r.refuses[project] {
		return nil, errors.New("refused")
	}
	r.wanted = append(r.wanted, want)
	var out []workspaces.RunningAgent
	for _, a := range want.Agents {
		if r.skips[a.Name] {
			continue
		}
		session, command := a.SessionID, "cmd-"+a.Name
		if s := r.sessions[a.Name]; s != "" {
			session = s
		}
		out = append(out, workspaces.RunningAgent{AgentID: "id-" + a.Name, Name: a.Name, RunState: a.State, SessionID: &session, CommandID: &command})
	}
	return out, nil
}

func (r *runner) ProjectAgents(context.Context, string) ([]workspaces.RunningAgent, error) {
	return nil, nil
}
func (r *runner) ProjectAgentAnswer(context.Context, string, string) (workspaces.AgentAnswer, error) {
	return workspaces.AgentAnswer{}, nil
}
func (r *runner) PromptProjectAgent(context.Context, string, string) error { return nil }
func (r *runner) WorkspaceHarnesses(context.Context, int64) (workspaces.CapabilityReport, error) {
	return workspaces.CapabilityReport{}, nil
}

func (r *runner) set(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

// last is what it was told last, by agent; asked how often it was told.
func (r *runner) last() (map[string]workspaces.ProjectAgent, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]workspaces.ProjectAgent{}
	if n := len(r.wanted); n > 0 {
		for _, a := range r.wanted[n-1].Agents {
			out[a.Name] = a
		}
	}
	return out, len(r.wanted)
}

// elsewhere runs the project's agents on r.
func elsewhere(r desk.Runner) func(*fixture) func(*app.Deps) {
	return func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) {
			name := "qits-qits"
			d.Githost = &testkit.Githost{Repos: []githost.Repository{{ID: "repo-1", ProjectSlug: "qits", Name: &name}}}
			d.Desk.(*desk.Service).Runner = r
		}
	}
}

func (f *fixture) alwaysOn(delivery bool) {
	f.t.Helper()
	f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON', delivery_enabled = $1 where id = 'p-qits'", delivery)
}

func TestAProjectRunsItsDeskInQitsWorkspaces(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.svc.Pass(bg)
	got, _ := r.last()
	d := got["desk"]
	if len(got) != 1 || d.State != "RUNNING" || d.Surface != "project.work" || d.Token != (workspaces.ProjectAgentToken{Kind: desk.KindDelivery, Context: "qits"}) {
		t.Fatalf("told %+v", got)
	}
	if r.wanted[0].RepositoryName != "qits-qits" || r.wanted[0].ProjectSlug != "qits" {
		t.Fatalf("told %+v", r.wanted[0])
	}
	// Delivery goes off: the desk loses its rights with the same statement.
	f.alwaysOn(false)
	f.svc.Pass(bg)
	if got, _ := r.last(); got["desk"].Token.Kind != desk.KindSession {
		t.Fatalf("told %+v", got)
	}
}

// A project whose wrapper the githost does not list is told nothing: a statement that named another
// repository, or none, is worse than none.
func TestWithoutAWrapperNothingIsStated(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.env.Deps.Githost.(*testkit.Githost).Repos[0].Name = nil
	f.svc.Pass(bg)
	if _, n := r.last(); n != 0 {
		t.Fatalf("told %+v", r.wanted)
	}
}

func TestTheSessionOfADeskElsewhereIsKeptHere(t *testing.T) {
	r := &runner{sessions: map[string]string{"desk": "newer-session"}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(false)
	f.svc.Pass(bg)
	if s := f.row().SessionID; s == nil || *s != "newer-session" {
		t.Fatalf("the desk's session is kept as %v", s)
	}
	// Not reachable, it is asked again, and what is known of the desk stays.
	_, before := r.last()
	r.set(errors.New("not reachable"))
	f.svc.Pass(bg)
	r.set(nil)
	f.svc.Pass(bg)
	if _, n := r.last(); n != before+1 || *f.row().SessionID != "newer-session" {
		t.Fatalf("told %d times, then %d", before, n)
	}
}

// The statement names the project by its slug and a room's work item by its qualified id; the room
// itself keeps its number. What is reported comes back to the room by its technical id.
func TestTheStatementNamesItsAgentsReadably(t *testing.T) {
	r := &runner{sessions: map[string]string{"refinement-qits-7": "room-session"}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.sql(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at)
		values ('e-1', 'p-qits', 'TICKET', 7, 'Export', 'e-1', 'p-qits', 'REPORTED', now(), now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at) values ('p-qits', 'e-1', 'r', 'l', now(), now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-qits', 'e-gone', 'r', 'l', now())`)
	f.sql(`insert into named_agent (project_id, name, surface, last_demand_at) values ('p-qits', 'ui-builder', 'project.ui-builder', now())
		on conflict (project_id, name) do update set last_demand_at = now()`)
	f.svc.Pass(bg)
	room, err := f.q.GetRefinementByEntity(bg, "e-1")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := r.last()
	if len(got) != 3 || r.projects[0] != "qits" ||
		got["desk"].Token != (workspaces.ProjectAgentToken{Kind: desk.KindDelivery, Context: "qits"}) ||
		got["ui-builder"].Token != (workspaces.ProjectAgentToken{Kind: desk.KindNamedAgent, Context: "qits"}) ||
		got["refinement-qits-7"].Token != (workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: fmt.Sprint(room.ID), Entity: "qits-7"}) {
		t.Fatalf("told %v: %+v", r.projects, got)
	}
	if room.SessionID == nil || *room.SessionID != "room-session" {
		t.Fatalf("the room's session is kept as %v", room.SessionID)
	}

	// An agent left out is removed. A work item that cannot be read now is no
	// reason to leave its room out.
	_, before := r.last()
	f.sql("alter table entity rename to entity_away")
	t.Cleanup(func() { f.sql("alter table if exists entity_away rename to entity") })
	f.svc.Pass(bg)
	if got, n := r.last(); n != before {
		t.Fatalf("told %+v", got)
	}
	f.sql("alter table entity_away rename to entity")
	f.svc.Pass(bg)
	if got, n := r.last(); n == before || len(got) != 3 {
		t.Fatalf("told %d times, last %+v", n, got)
	}
}
