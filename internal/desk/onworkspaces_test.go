package desk_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// runner is a fake qits-workspaces that runs what it is told to.
type runner struct {
	mu     sync.Mutex
	wanted []workspaces.ProjectAgents
	err    error
	// sessions are the sessions it reports by agent, else the one it was given.
	sessions map[string]string
}

func (r *runner) WantProjectAgents(_ context.Context, _ string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	r.wanted = append(r.wanted, want)
	var out []workspaces.RunningAgent
	for _, a := range want.Agents {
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

// elsewhere runs the project's agents on r; off, the project has the desk this service leased until
// now, and f.svc.Runner = r moves it.
func elsewhere(r *runner, on bool) func(*fixture) func(*app.Deps) {
	return func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) {
			name := "alpha-alpha"
			d.Githost = &testkit.Githost{Repos: []githost.Repository{{ID: "repo-1", ProjectID: "p-alpha", Name: &name}}}
			if on {
				d.Desk.(*desk.Service).Runner = r
			}
		}
	}
}

func (f *fixture) alwaysOn(delivery bool) {
	f.t.Helper()
	f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON', delivery_enabled = $1 where id = 'p-alpha'", delivery)
}

func TestAProjectRunsItsDeskInQitsWorkspaces(t *testing.T) {
	r := &runner{}
	f := setup(t, owned, elsewhere(r, true))
	f.alwaysOn(true)
	f.svc.Pass(bg)
	got, _ := r.last()
	d := got["desk"]
	if len(got) != 1 || d.State != "RUNNING" || d.Surface != "project.work" || d.Token != (workspaces.ProjectAgentToken{Kind: desk.KindDelivery, Context: "p-alpha"}) {
		t.Fatalf("told %+v", got)
	}
	if r.wanted[0].RepositoryID != "repo-1" || r.wanted[0].ProjectSlug != "alpha" {
		t.Fatalf("told %+v", r.wanted[0])
	}
	if f.leases.Created != 0 {
		t.Fatal("it leased a desk of its own as well")
	}
	// Delivery goes off: the desk loses its rights with the same statement.
	f.alwaysOn(false)
	f.svc.Pass(bg)
	if got, _ := r.last(); got["desk"].Token.Kind != desk.KindSession {
		t.Fatalf("told %+v", got)
	}
}

// During a deploy the version before runs beside a new process, and would take a moved desk back.
func TestANewProcessMovesNoDeskYet(t *testing.T) {
	r := &runner{}
	f := setup(t, owned, elsewhere(r, false))
	f.alwaysOn(false)
	f.svc.Pass(bg)
	lease := f.lease()
	f.svc.Runner = r
	f.svc.SetStarted(f.env.Deps.Clock().Add(-time.Minute))
	f.svc.Pass(bg)
	if _, n := r.last(); n != 0 || slices.Contains(f.leases.Ended, lease) {
		t.Fatalf("qits-workspaces was told %d times, ended %v", n, f.leases.Ended)
	}
	f.svc.SetStarted(f.env.Deps.Clock().Add(-4 * time.Minute))
	f.svc.Pass(bg)
	if !slices.Contains(f.leases.Ended, lease) {
		t.Fatal("a process up for a while does not move the desk")
	}
	// One that has moved is kept in line at once: a restart leaves no gap.
	f.svc.Pass(bg)
	f.svc.SetStarted(f.env.Deps.Clock())
	_, before := r.last()
	f.svc.Pass(bg)
	if _, after := r.last(); before == 0 || after <= before {
		t.Fatalf("told %d times before the restart, %d after", before, after)
	}
}

func TestTheOldDeskEndsBeforeTheNewOneStarts(t *testing.T) {
	r := &runner{}
	f := setup(t, owned, elsewhere(r, false))
	f.alwaysOn(false)
	f.svc.Pass(bg)
	lease := f.lease()
	f.sql("update front_desk set session_id = 'the-session' where project_id = 'p-alpha'")

	f.leases.Linger = true
	f.svc.Runner = r
	f.svc.Pass(bg)
	if !slices.Contains(f.leases.Ended, lease) {
		t.Fatalf("the old lease was not ended: %v", f.leases.Ended)
	}
	if _, n := r.last(); n != 0 || f.row().LeaseID == nil {
		t.Fatalf("two desks at once: qits-workspaces was told %d times while the old lease ends", n)
	}
	f.svc.Observe(systemleases.Lease{ID: lease, State: systemleases.Ended})
	got, _ := r.last()
	if got["desk"].SessionID != "the-session" || got["desk"].State != "RUNNING" {
		t.Fatalf("the desk does not go on with its session: %+v", got)
	}
}

func TestTheSessionOfADeskElsewhereIsKeptHere(t *testing.T) {
	r := &runner{sessions: map[string]string{"desk": "newer-session"}}
	f := setup(t, owned, elsewhere(r, true))
	f.alwaysOn(false)
	f.svc.Pass(bg)
	if s := f.row().SessionID; s == nil || *s != "newer-session" {
		t.Fatalf("the desk's session is kept as %v", s)
	}
	// Not reachable is no reason for a desk of its own.
	r.err = errors.New("not reachable")
	f.svc.Pass(bg)
	if f.leases.Created != 0 {
		t.Fatal("two desks at once")
	}
}
