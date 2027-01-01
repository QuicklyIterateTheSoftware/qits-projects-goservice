package desk_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func (f *fixture) agents() map[string]map[string]any {
	f.t.Helper()
	out := map[string]map[string]any{}
	for _, a := range f.must(200, "GET", "/projects/p-qits/agents", f.admin, nil)["agents"].([]any) {
		m := a.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

// announced are the states of one named agent that an open page was told since
// it began to follow (follow).
func (f *fixture) announced() []string {
	var out []string
	for _, row := range f.told.Rows() {
		if row["agentName"] == "refiner" {
			out = append(out, row["state"].(string))
		}
	}
	return out
}

func (f *fixture) follow() { f.told = testkit.Listen(f.t, f.env.Deps.Live, desk.LiveKind) }

// last is the state the page shows.
func (f *fixture) last() string {
	if a := f.announced(); len(a) > 0 {
		return a[len(a)-1]
	}
	return ""
}

func TestTheAgentsBeforeTheyRun(t *testing.T) {
	f := setup(t)
	f.follow()
	got := f.agents()
	if got["desk"]["state"] != "STOPPED" || got["desk"]["surface"] != "project.work" || got["refiner"]["state"] != "STOPPED" ||
		got["refiner"]["surface"] != "project.refiner" {
		t.Fatal(got)
	}
	// Starting the Refiner wants the desk and the agent: both read STARTING.
	started := f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	if started["state"] != "STARTING" || started["name"] != "refiner" {
		t.Fatal(started)
	}
	if got := f.agents(); got["desk"]["state"] != "STARTING" {
		t.Fatal(got)
	}
	waitFor(t, "the agent's state is told", func() bool { return f.last() == "STARTING" })
	// Starting the desk is ensuring it.
	if got := f.must(200, "POST", "/projects/p-qits/agents/desk/start", f.admin, nil); got["state"] != "STARTING" {
		t.Fatal(got)
	}
	// They have said nothing yet: the last answers are a 503.
	for _, name := range []string{"desk", "refiner"} {
		code, body := f.call("GET", "/projects/p-qits/agents/"+name+"/last-answer", f.admin, nil)
		if code != 503 || body["reason"] != "qits-workspaces has not started this agent yet." {
			t.Fatal(name, code, body)
		}
	}
}

func TestThePromptRefusals(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/front-desk/prompt", "/agents/desk/prompt", "/agents/refiner/prompt"} {
		for _, body := range []any{map[string]any{"text": "  "}, map[string]any{}, nil} {
			if code, out := f.call("POST", "/projects/p-qits"+path, f.admin, body); code != 400 || out["reason"] != "A prompt needs text." {
				t.Fatal(path, body, code, out)
			}
		}
		if code, out := f.call("POST", "/projects/p-nope"+path, f.admin, map[string]any{"text": "x"}); code != 404 ||
			out["reason"] != "No project p-nope." {
			t.Fatal(path, code, out)
		}
	}
	unknown := "No named agent nobody (known: desk, refiner)."
	for _, c := range []struct{ method, path string }{{"POST", "/prompt"}, {"POST", "/start"}, {"GET", "/last-answer"}} {
		if code, out := f.call(c.method, "/projects/p-qits/agents/nobody"+c.path, f.admin, map[string]any{"text": "x"}); code != 404 ||
			out["reason"] != unknown {
			t.Fatal(c, code, out)
		}
	}
	if code, out := f.call("GET", "/projects/p-nope/agents", f.admin, nil); code != 404 || out["message"] != "Project not found: p-nope" {
		t.Fatal(code, out)
	}
	// It does not run: nobody is told.
	if code, out := f.call("POST", "/projects/p-qits/front-desk/prompt", f.admin, map[string]any{"text": "x"}); code != 503 ||
		out["reason"] != "The project's agent could not be told: qits-workspaces has not started this agent yet." {
		t.Fatal(code, out)
	}
	// Another project's desk is refused.
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	other := f.deskToken("p-beta")
	for _, c := range []struct{ method, path string }{{"GET", "/agents"}, {"POST", "/agents/desk/start"}, {"GET", "/front-desk/last-answer"},
		{"POST", "/front-desk/prompt"}} {
		if code, _ := f.call(c.method, "/projects/p-qits"+c.path, other, map[string]any{"text": "x"}); code != 403 {
			t.Fatal(c, code)
		}
	}
}

// An open page is told the states, and no event says them (qits-5603).
func TestTellingAgentStates(t *testing.T) {
	f := setup(t)
	f.follow()
	f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	waitFor(t, "told", func() bool { return f.last() == "STARTING" })
	for _, e := range f.env.Bus.Snapshot() {
		if e.Name == "NamedAgentStateChanged" {
			t.Fatal(e)
		}
	}
}

// The subject of an agent's token names it in its own project only; a
// refinement session's names nobody.
func TestTheNamedAgentsTokens(t *testing.T) {
	f := setup(t)
	f.follow()
	f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	waitFor(t, "the agent is told starting", func() bool { return f.last() == "STARTING" })
	f.sql(`insert into runner_agent (project_id, name, agent_id, token_subject) values ('p-qits', 'desk', 'a-1', 's-desk'),
		('p-qits', 'refiner', 'a-2', 's-agent'), ('p-qits', 'refinement-qits-7', 'a-3', 's-room')`)
	resolve := f.env.Deps.NamedAgents.Resolve
	for subject, want := range map[string]string{"s-agent": "refiner", "s-desk": "desk"} {
		if got, ok := resolve(bg, "p-qits", subject); !ok || got != want {
			t.Fatal(subject, got, ok)
		}
	}
	for _, c := range [][2]string{{"p-qits", "tok-nobody"}, {"p-qits", ""}, {"p-qits", "s-room"}, {"p-beta", "s-agent"}} {
		if _, ok := resolve(bg, c[0], c[1]); ok {
			t.Fatal(c)
		}
	}
	// In any project (qits-5427).
	if got, ok := resolve(bg, "", "s-agent"); !ok || got != "refiner" {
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
	f.must(200, "GET", "/projects/p-qits/desk-triggers", free("workspace"), nil)
	if code, _ := f.call("GET", "/projects/p-qits/desk-triggers", free("ci-run"), nil); code != 403 {
		t.Fatal(code)
	}
	f.env.Deps.Desks().ProjectDeleting(bg, "p-qits")
	if list, err := f.q.ListNamedAgents(bg, "p-qits"); err != nil || len(list) != 0 {
		t.Fatal("the named agents went", list, err)
	}
	waitFor(t, "the agent is told stopped", func() bool { return f.last() == "STOPPED" })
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
// told after a newer one.
func TestAnOlderReadingIsNotToldAfterANewer(t *testing.T) {
	g := &gated{live: &live{}, asked: make(chan struct{}), release: make(chan struct{})}
	g.activity = "IDLE"
	f := setup(t, elsewhere(g))
	f.follow()
	f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	f.svc.Pass(bg)
	f.svc.ObserveAgents()
	waitFor(t, "the idle agent is told", func() bool { return f.last() == "IDLE" })

	// The first look read BUSY; its answer is on the way when the agent is idle again.
	g.activity = "BUSY"
	g.armed.Store(true)
	look := func() chan struct{} {
		done := make(chan struct{})
		go func() { f.svc.ObserveAgents(); close(done) }()
		return done
	}
	first := look()
	<-g.asked
	g.activity = "IDLE"
	second := look()
	waitFor(t, "the second look waits", func() bool { return f.svc.ObserveWaits() })
	// While one waits, a third leaves it to that one.
	f.svc.ObserveAgents()
	close(g.release)
	<-first
	<-second
	time.Sleep(300 * time.Millisecond) // the page is told in time
	if got := f.last(); got != "IDLE" {
		t.Fatal("the older reading came last", f.announced())
	}
}

// qits-6153: "ui-builder" stays accepted as a backward-compatible alias for
// "refiner" across start, prompt, last-answer, and token resolution while the
// listing advertises only canonical "refiner".
func TestLegacyUIBuilderAliasesToRefiner(t *testing.T) {
	f, l := moved(t)
	started := f.must(200, "POST", "/projects/p-qits/agents/ui-builder/start", f.admin, nil)
	if started["name"] != "refiner" || started["surface"] != "project.refiner" || started["agentId"] != "id-refiner" {
		t.Fatalf("start alias: %+v", started)
	}
	f.must(200, "POST", "/projects/p-qits/agents/ui-builder/prompt", f.admin, map[string]string{"text": "refine"})
	if got := l.told["id-refiner"]; len(got) != 1 || got[0] != "refine" {
		t.Fatalf("prompt alias: %v", l.told)
	}
	ans := f.must(200, "GET", "/projects/p-qits/agents/ui-builder/last-answer", f.admin, nil)
	if ans["text"] != "refiner said this" {
		t.Fatalf("last-answer alias: %+v", ans)
	}
	listed := f.agents()
	if _, legacy := listed["ui-builder"]; legacy || listed["refiner"] == nil {
		t.Fatalf("list should contain only canonical refiner: %+v", listed)
	}
	// A legacy runner_agent row named ui-builder also resolves to canonical refiner.
	f.sql(`insert into runner_agent (project_id, name, agent_id, token_subject) values ('p-qits', 'ui-builder', 'a-legacy', 's-legacy')`)
	if got, ok := f.env.Deps.NamedAgents.Resolve(bg, "p-qits", "s-legacy"); !ok || got != "refiner" {
		t.Fatalf("resolve legacy runner_agent: %q %v", got, ok)
	}
}
