package desk_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// live is a fake qits-workspaces whose agents are up; told is what they were
// told, by agent id.
type live struct {
	runner
	unheard  bool
	activity string
	told     map[string][]string
	tellErr  error
	idle     *time.Time
	// session is the conversation of every agent; "" for the one it was asked to keep.
	session string
	// noSession: no agent says its conversation. waitsFor is why the one that is to end goes on.
	noSession bool
	waitsFor  *string
	// harness is what every agent runs; "" is a qits-workspaces that does not say it. refusal is why none starts.
	harness, model, effort, refusal string
}

func (l *live) as(a workspaces.RunningAgent) workspaces.RunningAgent {
	subject := "tok-" + a.Name + "-elsewhere"
	a.TokenSubject, a.MessageUnheard, a.WaitingSince = &subject, l.unheard, l.idle
	if l.session != "" {
		a.SessionID = &l.session
	}
	if l.noSession {
		a.SessionID = nil
	}
	a.EndSessionWaitsFor = l.waitsFor
	if l.harness != "" {
		a.Harness = &l.harness
	}
	if l.model != "" {
		a.Model = &l.model
	}
	if l.effort != "" {
		a.Effort = &l.effort
	}
	if l.refusal != "" {
		a.StartRefusal = &l.refusal
	}
	if l.activity != "" {
		activity := l.activity
		a.Activity = &activity
	}
	return a
}

func (l *live) WantProjectAgents(ctx context.Context, id string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error) {
	out, err := l.runner.WantProjectAgents(ctx, id, want)
	for i := range out {
		out[i] = l.as(out[i])
	}
	return out, err
}

func (l *live) ProjectAgents(_ context.Context, project string) ([]workspaces.RunningAgent, error) {
	l.named(project)
	wanted, _ := l.last()
	var out []workspaces.RunningAgent
	for name, a := range wanted {
		session, command := a.SessionID, "cmd-"+name
		out = append(out, l.as(workspaces.RunningAgent{AgentID: "id-" + name, Name: name, RunState: a.State, SessionID: &session, CommandID: &command}))
	}
	return out, l.err
}

func (l *live) ProjectAgentAnswer(_ context.Context, project, name string) (workspaces.AgentAnswer, error) {
	l.named(project)
	text, at := name+" said this", "2026-01-01T00:00:00Z"
	return workspaces.AgentAnswer{Text: &text, At: &at}, nil
}

func (l *live) PromptProjectAgent(_ context.Context, agentID, text string) error {
	if l.tellErr != nil {
		return l.tellErr
	}
	if l.told == nil {
		l.told = map[string][]string{}
	}
	l.told[agentID] = append(l.told[agentID], text)
	return nil
}

func (l *live) named(project string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.projects = append(l.projects, project)
}

// moved is a project whose agents run on a live one, which is only ever
// asked for the project by its slug.
func moved(t *testing.T) (*fixture, *live) {
	t.Helper()
	l := &live{}
	f := setup(t, elsewhere(l))
	t.Cleanup(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, p := range l.projects {
			if p != "qits" {
				t.Errorf("asked for the project %q", p)
			}
		}
	})
	f.alwaysOn(true)
	f.svc.Pass(bg)
	return f, l
}

func TestATriggerIsDeliveredOnceTheDesksSessionTookIt(t *testing.T) {
	f, l := moved(t)
	p := desk.Prompter{S: f.svc}
	if o := p.Prompt(bg, "p-qits", "desk trigger w-1: look"); o.Kind != desktriggers.PromptTaken {
		t.Fatalf("%+v", o)
	}
	if got := l.told["id-desk"]; len(got) != 1 || got[0] != "desk trigger w-1: look" {
		t.Fatalf("the desk was told %v", got)
	}
	l.unheard = true
	if r := p.Turn(bg, "p-qits"); r.Unknown || r.TakenAt != nil {
		t.Fatalf("still to be heard, it reads %+v", r)
	}
	// Idle and not taking it: since when, so that the sweep can file the outage. A busy desk gets to it.
	since := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	l.idle = &since
	if r := p.Turn(bg, "p-qits"); r.IdleSince == nil || !r.IdleSince.Equal(since) {
		t.Fatalf("idle, it reads %+v", r)
	}
	l.activity = "BUSY"
	if r := p.Turn(bg, "p-qits"); r.IdleSince != nil || r.TakenAt != nil {
		t.Fatalf("busy, it reads %+v", r)
	}
	l.unheard, l.activity = false, ""
	if r := p.Turn(bg, "p-qits"); r.TakenAt == nil {
		t.Fatalf("heard, it reads %+v", r)
	}
	// Not known is neither: nothing is counted as delivered on a guess.
	l.err = errors.New("not reachable")
	if r := p.Turn(bg, "p-qits"); !r.Unknown || r.TakenAt != nil {
		t.Fatalf("%+v", r)
	}
}

// The desk is idle by what qits-workspaces delivers messages by: its session
// is up, its turn ended, whatever the activity reads since, and it has heard
// all it was told.
func TestADeskElsewhereIsIdleSinceItsTurnEnded(t *testing.T) {
	f, l := moved(t)
	p := desk.Prompter{S: f.svc}
	since := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, activity string
		since          *time.Time
		unheard        bool
		want           bool
	}{
		{"its turn ended", "IDLE", &since, false, true},
		{"reminded of its idle prompt", "WAITING", &since, false, true},
		{"background work goes on", "BUSY", &since, false, true},
		{"a session made anew", "IDLE", nil, false, true},
		{"a turn runs", "BUSY", nil, false, false},
		{"it asks in the middle of a turn", "WAITING", nil, false, false},
		{"not known yet", "", nil, false, false},
		{"held back by a half-typed prompt", "IDLE", &since, true, false},
	} {
		l.activity, l.idle, l.unheard = c.activity, c.since, c.unheard
		if r := p.Rest(bg, "p-qits"); r.Idle != c.want || r.Idle && r.Since != c.since {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
	l.activity, l.idle, l.unheard, l.err = "IDLE", &since, false, errors.New("not reachable")
	if r := p.Rest(bg, "p-qits"); r.Idle {
		t.Fatalf("%+v", r)
	}
}

func TestATriggerThatWasNotTakenIsOwedStill(t *testing.T) {
	f, l := moved(t)
	p := desk.Prompter{S: f.svc}
	for name, c := range map[string]struct {
		err  error
		want desktriggers.OutcomeKind
	}{
		"broken off": {errors.New("connection reset"), desktriggers.PromptUnreachable},
		"refused":    {&workspaces.Refused{Status: 409, Message: "removed"}, desktriggers.PromptRefused},
		"malformed":  {&workspaces.Refused{Status: 400, Message: "no text"}, desktriggers.PromptInvalid},
	} {
		l.tellErr = c.err
		if o := p.Prompt(bg, "p-qits", "x"); o.Kind != c.want {
			t.Errorf("%s: %+v", name, o)
		}
	}
}

func TestTheDoorsReachTheAgentsElsewhere(t *testing.T) {
	f, l := moved(t)
	l.activity = "BUSY"
	got := f.must(200, "GET", "/projects/p-qits/agents/desk/last-answer", f.admin, nil)
	if got["text"] != "desk said this" || got["state"] != "BUSY" || got["commandId"] != "cmd-desk" {
		t.Fatalf("%v", got)
	}
	// Queued until its session took it, and the answer names the command it goes to.
	code, raw := f.env.Call(t, "POST", api+"/projects/p-qits/front-desk/prompt", f.admin, map[string]string{"text": "hello"})
	if code != 200 || string(raw) != `{"commandId":"cmd-desk","state":"BUSY","delivered":false,"queued":true,"position":null}` {
		t.Fatalf("%d %s", code, raw)
	}
	if got := l.told["id-desk"]; len(got) != 1 || !strings.HasPrefix(got[0], "guide ") ||
		!strings.HasSuffix(got[0], "\n\nhello") {
		t.Fatalf("told %v", l.told)
	}
	// Asked for, the ui-builder is wanted, and told at once: qits-workspaces keeps it until it is up.
	f.must(200, "POST", "/projects/p-qits/agents/ui-builder/prompt", f.admin, map[string]string{"text": "draw"})
	if got := l.told["id-ui-builder"]; len(got) != 1 || got[0] != "draw" {
		t.Fatalf("told %v", l.told)
	}
	if row := f.row(); row.Desired != desk.Running || !row.OnWorkspaces {
		t.Fatalf("the desk is %+v", row)
	}
	agents := f.must(200, "GET", "/projects/p-qits/agents", f.admin, nil)["agents"].([]any)
	for _, a := range agents {
		if v := a.(map[string]any); v["state"] != "BUSY" || v["agentId"] != "id-"+v["name"].(string) {
			t.Errorf("%v", v)
		}
	}
	if len(agents) != 2 {
		t.Fatalf("%v", agents)
	}
	// A room is found by its item, in any spelling; one without an agent has none.
	f.sql("insert into runner_agent (project_id, name, agent_id) values ('p-qits', 'refinement-qits-7', 'id-room')")
	if got := f.svc.RoomAgent(bg, "p-qits", "Qits-7"); got == nil || *got != "id-room" {
		t.Fatalf("the room's agent is %v", got)
	}
	if got := f.svc.RoomAgent(bg, "p-qits", "qits-8"); got != nil {
		t.Fatalf("a room without an agent has %v", *got)
	}
	if got := f.svc.RoomAgents(bg, []string{"Qits-7", "qits-8"}); len(got) != 1 || got["Qits-7"] != "id-room" {
		t.Fatalf("the rooms' agents are %v", got)
	}
	// Not told of its agents, qits-workspaces runs none of them.
	f.sql("update front_desk set on_workspaces = false where project_id = 'p-qits'")
	if got := f.svc.RoomAgent(bg, "p-qits", "qits-7"); got != nil {
		t.Fatalf("a room nobody runs has %v", *got)
	}
	if got := f.svc.RoomAgents(bg, []string{"qits-7"}); len(got) != 0 {
		t.Fatalf("rooms nobody runs have %v", got)
	}
}

func TestTheAgentsElsewhereAreKnownByTheirTokens(t *testing.T) {
	f, _ := moved(t)
	named := f.env.Deps.NamedAgents
	if name, ok := named.Resolve(bg, "p-qits", "tok-desk-elsewhere"); !ok || name != "desk" {
		t.Fatalf("the desk is %q %v", name, ok)
	}
	if name, ok := named.Resolve(bg, "p-qits", "tok-somebody"); ok {
		t.Fatalf("a stranger is %q", name)
	}
	// Its desk deleted, the token is nobody's.
	f.env.Deps.Desks().ProjectDeleting(bg, "p-qits")
	if name, ok := named.Resolve(bg, "p-qits", "tok-desk-elsewhere"); ok {
		t.Fatalf("a token of an agent that is gone is %q", name)
	}
}

// Told, but not to be read back, a prompt is still taken; a refusal is passed on.
func TestAPromptIsTakenWhateverIsReadAfter(t *testing.T) {
	f, l := moved(t)
	l.err = errors.New("not reachable")
	got := f.must(200, "POST", "/projects/p-qits/front-desk/prompt", f.admin, map[string]string{"text": "hello"})
	if got["commandId"] != nil || got["state"] != "STARTING" || got["queued"] != true || len(l.told["id-desk"]) != 1 {
		t.Fatal(got, l.told)
	}
	for want, err := range map[int]error{409: &workspaces.Refused{Status: 409, Message: "removed"}, 503: errors.New("connection reset")} {
		l.tellErr = err
		if code, body := f.call("POST", "/projects/p-qits/front-desk/prompt", f.admin, map[string]string{"text": "hello"}); code != want {
			t.Error(want, code, body)
		}
	}
}

// Before qits-workspaces was told of the agents, the sweep reads no desk and hands it nothing.
func TestASweepWithoutADesk(t *testing.T) {
	f := setup(t)
	p := desk.Prompter{S: f.svc}
	if p.Rest(bg, "p-qits").Idle || !p.Turn(bg, "p-qits").Unknown ||
		p.Prompt(bg, "p-qits", "x").Kind != desktriggers.PromptUnreachable {
		t.Fatal("a desk that does not run is read")
	}
}

// A desk in a conversation that no pass recorded yet is told nothing: its
// opening message comes first there (qits-5515).
func TestADeskInAnUnrecordedConversationIsNotIdle(t *testing.T) {
	f, l := moved(t)
	l.activity = "IDLE"
	p := desk.Prompter{S: f.svc}
	if !p.Rest(bg, "p-qits").Idle {
		t.Fatal("it is up and idle")
	}
	l.session = "s-new"
	if p.Rest(bg, "p-qits").Idle {
		t.Fatal("no pass recorded its conversation yet")
	}
	f.sql("update project set delivery_enabled = true where id = 'p-qits'")
	f.svc.Pass(bg)
	if !p.Rest(bg, "p-qits").Idle || f.openings() != "OWED" {
		t.Fatal("the pass recorded it and owes the opening", f.openings())
	}
}
