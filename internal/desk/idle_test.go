package desk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func ago(d time.Duration) *time.Time {
	t := time.Now().Add(-d)
	return &t
}

// uiBuilder is the UI builder's state as the last statement has it; the desk
// is wanted in every one.
func (f *fixture) uiBuilder(l *live) string {
	f.t.Helper()
	f.svc.Pass(bg)
	got, _ := l.last()
	if got["desk"].State != desk.Running {
		f.t.Fatalf("the desk is stated %+v", got["desk"])
	}
	return got["ui-builder"].State
}

func (f *fixture) uiBuilderAskedFor(at *time.Time) {
	f.t.Helper()
	f.sql("update named_agent set last_demand_at = $1 where name = 'ui-builder'", at)
}

func TestTheUIBuilderStopsAfterAnHourWithoutUse(t *testing.T) {
	for name, c := range map[string]struct {
		asked    time.Duration
		activity string
		since    *time.Time
		unheard  bool
		want     string
	}{
		"asked for within the hour":             {59 * time.Minute, "IDLE", ago(2 * time.Hour), false, desk.Running},
		"idle for an hour":                      {61 * time.Minute, "IDLE", ago(61 * time.Minute), false, desk.Stopped},
		"idle for an hour, it reads WAITING":    {61 * time.Minute, "WAITING", ago(61 * time.Minute), false, desk.Stopped},
		"its last turn ended within the hour":   {5 * time.Hour, "WAITING", ago(59 * time.Minute), false, desk.Running},
		"a turn runs":                           {5 * time.Hour, "BUSY", nil, false, desk.Running},
		"it asks in the middle of a turn":       {5 * time.Hour, "WAITING", nil, false, desk.Running},
		"background work goes on after a turn":  {5 * time.Hour, "BUSY", ago(3 * time.Hour), false, desk.Running},
		"idle, with a message it did not hear":  {5 * time.Hour, "IDLE", ago(3 * time.Hour), true, desk.Running},
		"its activity is not known, it is idle": {5 * time.Hour, "", ago(3 * time.Hour), false, desk.Stopped},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := moved(t)
			f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
			l.activity, l.idle, l.unheard = c.activity, c.since, c.unheard
			f.uiBuilderAskedFor(ago(c.asked))
			if got := f.uiBuilder(l); got != c.want {
				t.Fatalf("stated %s, want %s", got, c.want)
			}
		})
	}
}

func TestAStoppedUIBuilderStaysSoUntilItIsUsed(t *testing.T) {
	f, l := moved(t)
	l.sessions = map[string]string{"ui-builder": "its-session"}
	start := func() { f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil) }
	stop := func() {
		t.Helper()
		l.activity, l.idle = "IDLE", ago(2*time.Hour)
		f.uiBuilderAskedFor(ago(2 * time.Hour))
		if got := f.uiBuilder(l); got != desk.Stopped {
			t.Fatal(got)
		}
		// Stopped, it waits for nothing: that is no work.
		l.activity, l.idle = "", nil
		if got := f.uiBuilder(l); got != desk.Stopped {
			t.Fatal("it started by itself: " + got)
		}
	}
	started := func(how string) {
		t.Helper()
		got, _ := l.last()
		if a := got["ui-builder"]; a.State != desk.Running || a.SessionID != "its-session" {
			t.Fatalf("%s: %+v", how, a)
		}
	}
	start()
	stop()
	start()
	started("opened")
	stop()
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]string{"text": "draw"})
	started("prompted")
	if got := l.told["id-ui-builder"]; len(got) != 1 {
		t.Fatalf("told %v", got)
	}
	stop()
	l.unheard = true // told by its agent id
	f.svc.Pass(bg)
	started("a message for it")
}

// replaced is the agent after its container was replaced and its session resumed: idle, and since when
// is not said until its next turn. A pass saw it before as l says.
func (f *fixture) replaced(l *live) {
	f.svc.Pass(bg)
	l.activity, l.idle = "IDLE", nil
}

func TestTheUIBuilderKeepsItsHourWhenItsContainerIsReplaced(t *testing.T) {
	for name, c := range map[string]struct {
		activity string
		since    *time.Time
		asked    time.Duration
		want     string
	}{
		"used 5 minutes before":             {"WAITING", ago(5 * time.Minute), 5 * time.Hour, desk.Running},
		"used 61 minutes ago":               {"WAITING", ago(61 * time.Minute), 5 * time.Hour, desk.Stopped},
		"cut off in a turn":                 {"BUSY", nil, 5 * time.Hour, desk.Running},
		"asked for 5 minutes ago, no turn":  {"IDLE", nil, 5 * time.Minute, desk.Running},
		"asked for 61 minutes ago, no turn": {"IDLE", nil, 61 * time.Minute, desk.Stopped},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := moved(t)
			f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
			f.sql("update runner_agent set last_active_at = null")
			l.activity, l.idle = c.activity, c.since
			f.replaced(l)
			f.uiBuilderAskedFor(ago(c.asked))
			if got := f.uiBuilder(l); got != c.want {
				t.Fatalf("stated %s, want %s", got, c.want)
			}
		})
	}
}

// Replaced again and again, the agent's hour does not begin anew.
func TestAReplacedContainerIsNoUse(t *testing.T) {
	f, l := moved(t)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	l.activity, l.idle = "WAITING", ago(50*time.Minute)
	f.replaced(l)
	f.uiBuilderAskedFor(ago(5 * time.Hour))
	for range 3 {
		if got := f.uiBuilder(l); got != desk.Running {
			t.Fatal(got)
		}
	}
	f.sql("update runner_agent set last_active_at = last_active_at - interval '11 minutes'")
	if got := f.uiBuilder(l); got != desk.Stopped {
		t.Fatal(got)
	}
}

// While its container is being replaced, the agent waits for the new one.
func TestAnAgentThatWaitsForItsContainerKeepsItsHour(t *testing.T) {
	r := &queued{live: &live{}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	r.activity, r.idle = "WAITING", ago(5*time.Minute)
	f.svc.Pass(bg)
	f.uiBuilderAskedFor(ago(5 * time.Hour))
	r.queued, r.activity, r.idle = true, "", nil
	if got := f.uiBuilder(r.live); got != desk.Running {
		t.Fatal(got)
	}
	f.sql("update runner_agent set last_active_at = last_active_at - interval '1 hour'")
	if got := f.uiBuilder(r.live); got != desk.Stopped {
		t.Fatal(got)
	}
}

// queued is a live runner whose agents wait for their workspace while queued is set.
type queued struct {
	*live
	queued bool
}

func (q *queued) ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error) {
	out, err := q.live.ProjectAgents(ctx, project)
	for i := range out {
		if q.queued {
			out[i].RunState, out[i].CommandID = "QUEUED", nil
		}
	}
	return out, err
}

// Agents that cannot be read may work: the pass states nothing.
func TestAgentsThatCannotBeReadAreNotStopped(t *testing.T) {
	r := &unread{live: &live{}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.uiBuilderAskedFor(ago(2 * time.Hour))
	r.idle, r.readErr = ago(2*time.Hour), errors.New("not reachable")
	_, before := r.last()
	f.svc.Pass(bg)
	if got, n := r.last(); n != before {
		t.Fatalf("stated %+v", got)
	}
	r.readErr = nil
	if got := f.uiBuilder(r.live); got != desk.Stopped {
		t.Fatal(got)
	}
}

func TestTheUIBuildersIdleRuleTurnedOff(t *testing.T) {
	f, l := moved(t)
	f.env.Deps.Config.Desk.UIBuilderIdleTimeout = config.Never
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	l.idle = ago(50 * time.Hour)
	f.uiBuilderAskedFor(ago(50 * time.Hour))
	if got := f.uiBuilder(l); got != desk.Running {
		t.Fatal(got)
	}
}

// A room keeps its four hours, whatever the UI builder's are.
func TestARoomKeepsItsFourHours(t *testing.T) {
	f, l := moved(t)
	f.room("e-1", 7, "REPORTED")
	l.idle = ago(4 * time.Hour)
	for asked, want := range map[time.Duration]string{3 * time.Hour: desk.Running, 5 * time.Hour: desk.Stopped} {
		f.sql("update refinement set last_demand_at = $1", ago(asked))
		f.svc.Pass(bg)
		if got, _ := l.last(); got["refinement-alpha-7"].State != want {
			t.Fatalf("asked for %s ago: %+v", asked, got["refinement-alpha-7"])
		}
	}
}

// room is a refinement room of a ticket with this id, number and status.
func (f *fixture) room(id string, number int, status string) {
	f.t.Helper()
	f.sql(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at)
		values ($1, 'p-alpha', 'TICKET', $2, 'Export', $1, 'p-alpha', $3, now(), now())`, id, number, status)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at)
		values ('p-alpha', $1, 'r', 'l', now(), now())`, id)
}

// unread is a live runner whose agents cannot be read while readErr is set,
// though it takes statements.
type unread struct {
	*live
	readErr error
}

func (u *unread) ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error) {
	if u.readErr != nil {
		return nil, u.readErr
	}
	return u.live.ProjectAgents(ctx, project)
}
