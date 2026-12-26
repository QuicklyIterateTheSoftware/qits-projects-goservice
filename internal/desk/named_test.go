package desk_test

import (
	"context"
	"encoding/json"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fixture) agents() map[string]map[string]any {
	f.t.Helper()
	out := map[string]map[string]any{}
	for _, a := range f.must(200, "GET", "/projects/p-alpha/agents", f.admin, nil)["agents"].([]any) {
		m := a.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

// announced are the NamedAgentStateChanged events published so far.
func (f *fixture) announced() []map[string]any {
	var out []map[string]any
	for _, e := range f.env.Bus.Snapshot() {
		if e.Name == "NamedAgentStateChanged" {
			raw, _ := json.Marshal(e.Payload)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			out = append(out, m)
		}
	}
	return out
}

func TestTheAgentsBeforeTheyRun(t *testing.T) {
	f := setup(t)
	got := f.agents()
	if got["desk"]["state"] != "STOPPED" || got["desk"]["surface"] != "project.work" || got["ui-builder"]["state"] != "STOPPED" ||
		got["ui-builder"]["surface"] != "project.ui-builder" {
		t.Fatal(got)
	}
	// Starting the UI builder wants the desk and the agent: both read STARTING.
	started := f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	if started["state"] != "STARTING" || started["name"] != "ui-builder" {
		t.Fatal(started)
	}
	if got := f.agents(); got["desk"]["state"] != "STARTING" {
		t.Fatal(got)
	}
	waitFor(t, "the agent's state is announced", func() bool {
		for _, e := range f.announced() {
			if e["agentName"] == "ui-builder" && e["state"] == "STARTING" && e["projectId"] == "alpha" {
				return true
			}
		}
		return false
	})
	// Starting the desk is ensuring it.
	if got := f.must(200, "POST", "/projects/p-alpha/agents/desk/start", f.admin, nil); got["state"] != "STARTING" {
		t.Fatal(got)
	}
	// They have said nothing yet: the last answers are a 503.
	for _, name := range []string{"desk", "ui-builder"} {
		code, body := f.call("GET", "/projects/p-alpha/agents/"+name+"/last-answer", f.admin, nil)
		if code != 503 || body["reason"] != "qits-workspaces has not started this agent yet." {
			t.Fatal(name, code, body)
		}
	}
}

func TestThePromptRefusals(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/front-desk/prompt", "/agents/desk/prompt", "/agents/ui-builder/prompt"} {
		for _, body := range []any{map[string]any{"text": "  "}, map[string]any{}, nil} {
			if code, out := f.call("POST", "/projects/p-alpha"+path, f.admin, body); code != 400 || out["reason"] != "A prompt needs text." {
				t.Fatal(path, body, code, out)
			}
		}
		if code, out := f.call("POST", "/projects/p-nope"+path, f.admin, map[string]any{"text": "x"}); code != 404 ||
			out["reason"] != "No project p-nope." {
			t.Fatal(path, code, out)
		}
	}
	unknown := "No named agent nobody (known: desk, ui-builder)."
	for _, c := range []struct{ method, path string }{{"POST", "/prompt"}, {"POST", "/start"}, {"GET", "/last-answer"}} {
		if code, out := f.call(c.method, "/projects/p-alpha/agents/nobody"+c.path, f.admin, map[string]any{"text": "x"}); code != 404 ||
			out["reason"] != unknown {
			t.Fatal(c, code, out)
		}
	}
	if code, out := f.call("GET", "/projects/p-nope/agents", f.admin, nil); code != 404 || out["message"] != "Project not found: p-nope" {
		t.Fatal(code, out)
	}
	// It does not run: nobody is told.
	if code, out := f.call("POST", "/projects/p-alpha/front-desk/prompt", f.admin, map[string]any{"text": "x"}); code != 503 ||
		out["reason"] != "The project's agent could not be told: qits-workspaces has not started this agent yet." {
		t.Fatal(code, out)
	}
	// Another project's desk is refused.
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	other := f.deskToken("p-beta")
	for _, c := range []struct{ method, path string }{{"GET", "/agents"}, {"POST", "/agents/desk/start"}, {"GET", "/front-desk/last-answer"},
		{"POST", "/front-desk/prompt"}} {
		if code, _ := f.call(c.method, "/projects/p-alpha"+c.path, other, map[string]any{"text": "x"}); code != 403 {
			t.Fatal(c, code)
		}
	}
}

// The announcements: once per move, never a first STOPPED of an agent nobody asked for.
func TestAnnouncingAgentStates(t *testing.T) {
	f := setup(t)
	f.svc.ObserveAgents("p-alpha")
	if len(f.announced()) != 0 {
		t.Fatal("nothing to announce", f.announced())
	}
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	waitFor(t, "announced", func() bool { return len(f.announced()) == 1 })
	f.svc.ObserveAgents("p-alpha")
	time.Sleep(20 * time.Millisecond)
	if len(f.announced()) != 1 {
		t.Fatal("an unmoved state is not announced again", f.announced())
	}
}

// The subject of an agent's token names it in its own project only; a
// refinement session's names nobody.
func TestTheNamedAgentsTokens(t *testing.T) {
	f := setup(t)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	waitFor(t, "the agent is announced starting", func() bool { return len(f.announced()) == 1 })
	f.sql(`insert into runner_agent (project_id, name, agent_id, token_subject) values ('p-alpha', 'desk', 'a-1', 's-desk'),
		('p-alpha', 'ui-builder', 'a-2', 's-agent'), ('p-alpha', 'refinement-alpha-7', 'a-3', 's-room')`)
	resolve := f.env.Deps.NamedAgents.Resolve
	for subject, want := range map[string]string{"s-agent": "ui-builder", "s-desk": "desk"} {
		if got, ok := resolve(bg, "p-alpha", subject); !ok || got != want {
			t.Fatal(subject, got, ok)
		}
	}
	for _, c := range [][2]string{{"p-alpha", "tok-nobody"}, {"p-alpha", ""}, {"p-alpha", "s-room"}, {"p-beta", "s-agent"}} {
		if _, ok := resolve(bg, c[0], c[1]); ok {
			t.Fatal(c)
		}
	}
	// In any project (qits-5427).
	if got, ok := resolve(bg, "", "s-agent"); !ok || got != "ui-builder" {
		t.Fatal(got, ok)
	}
	for _, subject := range []string{"", "s-room", "tok-nobody"} {
		if _, ok := resolve(bg, "", subject); ok {
			t.Fatal(subject)
		}
	}
	free := func(kind string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"context_kind": kind}, "qits:agent")
	}
	f.must(200, "GET", "/projects/p-alpha/desk-triggers", free("workspace"), nil)
	if code, _ := f.call("GET", "/projects/p-alpha/desk-triggers", free("ci-run"), nil); code != 403 {
		t.Fatal(code)
	}
	f.env.Deps.Desks().ProjectDeleting(bg, "p-alpha")
	if list, err := f.q.ListNamedAgents(bg, "p-alpha"); err != nil || len(list) != 0 {
		t.Fatal("the named agents went", list, err)
	}
	waitFor(t, "the agent is announced stopped", func() bool {
		a := f.announced()
		return len(a) > 0 && a[len(a)-1]["state"] == "STOPPED"
	})
}

// gated is a live runner whose next read of the agents, once armed, answers
// only when it is let go: with the state it had when it was asked.
type gated struct {
	*live
	armed          atomic.Bool
	asked, release chan struct{}
}

func (g *gated) ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error) {
	out, err := g.live.ProjectAgents(ctx, project)
	if g.armed.CompareAndSwap(true, false) {
		close(g.asked)
		<-g.release
	}
	return out, err
}

// One look at the agents runs at a time, so an older reading is never
// announced after a newer one.
func TestAnOlderReadingIsNotAnnouncedAfterANewer(t *testing.T) {
	g := &gated{live: &live{}, asked: make(chan struct{}), release: make(chan struct{})}
	g.activity = "IDLE"
	f := setup(t, elsewhere(g))
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.svc.Pass(bg)
	f.svc.ObserveAgents("p-alpha")
	waitFor(t, "the idle agent is announced", func() bool { a := f.announced(); return len(a) > 0 && a[len(a)-1]["state"] == "IDLE" })

	// The first look read BUSY; its answer is on the way when the agent is idle again.
	g.activity = "BUSY"
	g.armed.Store(true)
	look := func() chan struct{} {
		done := make(chan struct{})
		go func() { f.svc.ObserveAgents("p-alpha"); close(done) }()
		return done
	}
	first := look()
	<-g.asked
	g.activity = "IDLE"
	second := look()
	waitFor(t, "the second look waits", func() bool { return f.svc.ObserveWaits("p-alpha") })
	// While one waits, a third leaves it to that one.
	f.svc.ObserveAgents("p-alpha")
	close(g.release)
	<-first
	<-second
	var states []string
	waitFor(t, "all three are announced", func() bool {
		states = nil
		for _, e := range f.announced() {
			states = append(states, e["state"].(string))
		}
		n := len(states)
		return n >= 3 && slices.Equal(states[n-3:], []string{"IDLE", "BUSY", "IDLE"})
	})
}
