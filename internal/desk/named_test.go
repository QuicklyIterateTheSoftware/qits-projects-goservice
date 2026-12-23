package desk_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const (
	deskAnswer   = `{"commandId":"desk-command-1","sessionId":"desk-session-1","state":"RUNNING","text":"Two tickets.","at":"2026-01-01T00:00:00Z"}`
	agentsListed = `{"agents":[{"name":"ui-builder","key":"agent:ui-builder","surface":"project.ui-builder","state":"RUNNING",` +
		`"commandId":"ui-command-1","sessionId":"ui-session-1"}]}`
	agentPrompted = `{"commandId":"ui-command-1","state":"IDLE","delivered":true,"queued":false,"position":null}`
	agentAnswer   = `{"commandId":"ui-command-1","sessionId":"ui-session-1","state":"IDLE","text":"Pitched.","at":"2026-01-01T00:00:00Z"}`
)

// connect connects a fake daemon of capability for p-alpha as qits:system, and waits until the
// service holds it.
func (f *fixture) connect(capability int, routes http.Handler) *daemontest.Daemon {
	f.t.Helper()
	d := &daemontest.Daemon{Base: f.env.URL, ProjectID: "p-alpha", Bearer: f.env.Idp.Mint(f.t, "qits:system"),
		Capability: capability, API: routes}
	if code := d.Connect(f.t); code != 101 {
		f.t.Fatalf("the fake daemon was refused %d", code)
	}
	waitFor(f.t, "the service holds the daemon", func() bool {
		info, ok := f.svc.Host.Registry.Lookup("p-alpha")
		return ok && info.CapabilityVersion == capability
	})
	return d
}

func (f *fixture) agents() map[string]map[string]any {
	f.t.Helper()
	out := map[string]map[string]any{}
	for _, a := range f.must(200, "GET", "/projects/p-alpha/agents", f.admin, nil)["agents"].([]any) {
		m := a.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func (f *fixture) named(name string) store.NamedAgent {
	f.t.Helper()
	row, err := f.q.GetNamedAgent(bg, store.GetNamedAgentParams{ProjectID: "p-alpha", Name: name})
	if err != nil {
		f.t.Fatal(err)
	}
	return row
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

func TestTheAgentsWithNoDaemon(t *testing.T) {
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
	if f.named("ui-builder").TokenID == nil {
		t.Fatal("a named agent holds its own token")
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
	// No daemon: the last answers are a 503.
	for _, name := range []string{"desk", "ui-builder"} {
		code, body := f.call("GET", "/projects/p-alpha/agents/"+name+"/last-answer", f.admin, nil)
		if code != 503 || body["reason"] != "No front desk daemon is connected for project p-alpha." {
			t.Fatal(name, code, body)
		}
	}
}

func TestAPromptHeldUntilTheAgentRuns(t *testing.T) {
	f := setup(t)
	code, raw := f.env.Call(t, "POST", api+"/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Pitch a header."})
	if code != 202 || string(raw) != `{"commandId":null,"state":"STARTING","delivered":false,"queued":true,"position":null}` {
		t.Fatal(code, string(raw))
	}
	code, body := f.call("POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Another."})
	if code != 409 || body["reason"] != "A prompt is already waiting for ui-builder to start; it is delivered once its session is up. Try again then." {
		t.Fatal(code, body)
	}
	if got := f.agents()["ui-builder"]; got["state"] != "STARTING" {
		t.Fatal(got)
	}
	// The daemon comes: the held prompt is delivered and cleared.
	routes := &daemontest.Routes{}
	routes.Set("POST named-agents/ui-builder/prompt", 200, agentPrompted)
	routes.Set("GET named-agents", 200, agentsListed)
	f.connect(daemon.NamedAgentsCapability, routes)
	waitFor(t, "the held prompt is delivered", func() bool { return f.named("ui-builder").PendingPrompt == nil })
	var delivered string
	for _, r := range routes.Requests() {
		if strings.HasSuffix(r.Path, "/named-agents/ui-builder/prompt") {
			delivered = r.Body
		}
	}
	if delivered != `{"text":"Pitch a header."}` {
		t.Fatal(delivered)
	}
}

func TestAHeldPromptTheDaemonRefuses(t *testing.T) {
	f := setup(t)
	f.must(202, "POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Pitch."})
	routes := &daemontest.Routes{}
	routes.Set("POST named-agents/ui-builder/prompt", 400, `{"reason":"malformed"}`)
	f.connect(daemon.NamedAgentsCapability, routes)
	waitFor(t, "a malformed prompt is dropped", func() bool { return f.named("ui-builder").PendingPrompt == nil })
	// One the daemon cannot take yet waits.
	f.sql("update named_agent set pending_prompt = 'again' where name = 'ui-builder'")
	routes.Set("POST named-agents/ui-builder/prompt", 503, `{"reason":"busy"}`)
	f.svc.DeliverPending("p-alpha")
	if f.named("ui-builder").PendingPrompt == nil {
		t.Fatal("a prompt the daemon could not take stays held")
	}
	// An answer that breaks off counts by its status: a 5xx took nothing, a 200 took it (qits-4770).
	routes.SetCut("POST named-agents/ui-builder/prompt", 503, `{"reason":`)
	f.svc.DeliverPending("p-alpha")
	if f.named("ui-builder").PendingPrompt == nil {
		t.Fatal("a prompt the daemon could not take stays held")
	}
	routes.SetCut("POST named-agents/ui-builder/prompt", 200, `{"commandId":`)
	f.svc.DeliverPending("p-alpha")
	if f.named("ui-builder").PendingPrompt != nil {
		t.Fatal("a prompt the daemon took is not held for a second delivery")
	}
}

// A held prompt whose demand lapsed is replaced, not refused.
func TestAStaleHeldPromptIsReplaced(t *testing.T) {
	f := setup(t)
	f.must(202, "POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Old."})
	f.sql("update named_agent set last_demand_at = null where name = 'ui-builder'")
	f.must(202, "POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "New."})
	if *f.named("ui-builder").PendingPrompt != "New." {
		t.Fatal(*f.named("ui-builder").PendingPrompt)
	}
}

func TestTheAgentsWithARunningDaemon(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("GET named-agents", 200, agentsListed)
	routes.Set("GET front-desk/last-answer", 200, deskAnswer)
	routes.Set("POST named-agents/ui-builder/prompt", 200, agentPrompted)
	routes.Set("GET named-agents/ui-builder/last-answer", 200, agentAnswer)
	f.connect(daemon.NamedAgentsCapability, routes)
	got := f.agents()
	if got["desk"]["state"] != "IDLE" || got["desk"]["sessionId"] != "desk-session-1" || got["desk"]["commandId"] != "desk-command-1" ||
		got["ui-builder"]["state"] != "IDLE" || got["ui-builder"]["sessionId"] != "ui-session-1" || got["ui-builder"]["commandId"] != "ui-command-1" {
		t.Fatal(got)
	}
	code, raw := f.env.Call(t, "POST", api+"/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Pitch."})
	if code != 200 || string(raw) != agentPrompted {
		t.Fatal(code, string(raw))
	}
	code, raw = f.env.Call(t, "GET", api+"/projects/p-alpha/agents/ui-builder/last-answer", f.admin, nil)
	if code != 200 || string(raw) != agentAnswer {
		t.Fatal(code, string(raw))
	}
	code, raw = f.env.Call(t, "GET", api+"/projects/p-alpha/agents/desk/last-answer", f.admin, nil)
	if code != 200 || string(raw) != deskAnswer {
		t.Fatal(code, string(raw))
	}
	// A busy session reads BUSY.
	routes.Set("GET front-desk/last-answer", 200, `{"commandId":"desk-command-1","sessionId":"desk-session-1","state":"BUSY"}`)
	routes.Set("GET named-agents", 200, strings.Replace(agentsListed, `"state":"RUNNING"`, `"state":"FAILED"`, 1))
	got = f.agents()
	if got["desk"]["state"] != "BUSY" || got["ui-builder"]["state"] != "FAILED" {
		t.Fatal(got)
	}
	// The desk's answer says no session runs: STOPPED; anything else: STARTING.
	routes.Set("GET front-desk/last-answer", 404, `{"reason":"no session"}`)
	routes.Set("GET named-agents", 500, ``)
	got = f.agents()
	// The agent was asked for, on a desk that is wanted: STARTING.
	if got["desk"]["state"] != "STOPPED" || got["ui-builder"]["state"] != "STARTING" {
		t.Fatal(got)
	}
	routes.Set("GET front-desk/last-answer", 500, `{}`)
	if got := f.agents(); got["desk"]["state"] != "STARTING" {
		t.Fatal(got)
	}
	// The daemon no longer has the agent's session: the prompt is held.
	routes.Set("POST named-agents/ui-builder/prompt", 404, `{"reason":"no session"}`)
	if code, _ := f.call("POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Pitch."}); code != 202 {
		t.Fatal(code)
	}
}

// A last answer over the client's limit is refused with the limit, never
// passed on cut (qits-4372).
func TestALastAnswerOverTheLimit(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	big := `{"state":"IDLE","text":"` + strings.Repeat("x", 4<<20) + `"}`
	routes.Set("GET front-desk/last-answer", 200, big)
	routes.Set("GET named-agents/ui-builder/last-answer", 200, big)
	f.connect(daemon.NamedAgentsCapability, routes)
	for _, path := range []string{"/agents/ui-builder/last-answer", "/agents/desk/last-answer", "/front-desk/last-answer"} {
		code, raw := f.env.Call(t, "GET", api+"/projects/p-alpha"+path, f.admin, nil)
		if code != 503 || !strings.Contains(string(raw), "over the limit of 4194304 bytes") {
			t.Errorf("%s: %d, %d bytes", path, code, len(raw))
		}
	}
}

func TestADaemonTooOldForNamedAgents(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("GET front-desk/last-answer", 200, deskAnswer)
	f.connect(daemon.SessionsCapability, routes)
	tooOld := "The project's front desk runs a daemon too old to host named agents; it is rolled onto the current one once it is quiet."
	code, body := f.call("POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Pitch."})
	if code != 409 || body["reason"] != tooOld {
		t.Fatal(code, body)
	}
	code, body = f.call("GET", "/projects/p-alpha/agents/ui-builder/last-answer", f.admin, nil)
	if code != 409 || body["reason"] != tooOld {
		t.Fatal(code, body)
	}
	if got := f.agents(); got["ui-builder"]["state"] != "STARTING" || got["desk"]["state"] != "IDLE" {
		t.Fatal("asked for, on a daemon that cannot host it", got)
	}
}

func TestTheFrontDeskPrompt(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("POST front-desk/prompt", 200, `{"commandId":"desk-command-1","state":"RUNNING","delivered":true,"queued":false,"position":null}`)
	routes.Set("GET front-desk/last-answer", 200, deskAnswer)
	f.connect(daemon.SessionsCapability, routes)
	for _, path := range []string{"/projects/p-alpha/front-desk/prompt", "/projects/p-alpha/agents/desk/prompt"} {
		code, raw := f.env.Call(t, "POST", api+path, f.admin, map[string]any{"text": "What is ready?"})
		if code != 200 || !strings.Contains(string(raw), `"delivered":true`) {
			t.Fatal(path, code, string(raw))
		}
	}
	for _, r := range routes.Requests() {
		if !strings.HasSuffix(r.Path, "/front-desk/prompt") {
			continue
		}
		var body map[string]string
		_ = json.Unmarshal([]byte(r.Body), &body)
		if !strings.HasPrefix(body["text"], "Run `qits help guide` and follow your brief. Its guide-hash is ") ||
			!strings.HasSuffix(body["text"], "\n\nWhat is ready?") {
			t.Fatal(body["text"])
		}
		if r.Auth != "Bearer qits-projects-daemon" {
			t.Fatal("the daemon sees this service's bearer", r.Auth)
		}
	}
	code, raw := f.env.Call(t, "GET", api+"/projects/p-alpha/front-desk/last-answer", f.admin, nil)
	if code != 200 || string(raw) != deskAnswer {
		t.Fatal(code, string(raw))
	}
	// The daemon's 429 passes through; an answer with no body is not ready.
	routes.Set("POST front-desk/prompt", 429, `{"reason":"queue full"}`)
	if code, body := f.call("POST", "/projects/p-alpha/front-desk/prompt", f.admin, map[string]any{"text": "x"}); code != 429 ||
		body["reason"] != "queue full" {
		t.Fatal(code, body)
	}
	routes.Set("GET front-desk/last-answer", 502, ``)
	if code, body := f.call("GET", "/projects/p-alpha/front-desk/last-answer", f.admin, nil); code != 503 ||
		body["reason"] != "The project's front desk answered 502 with no body; it is not ready to take this yet." {
		t.Fatal(code, body)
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
	// No daemon: the desk is unreachable.
	if code, out := f.call("POST", "/projects/p-alpha/front-desk/prompt", f.admin, map[string]any{"text": "x"}); code != 503 ||
		out["reason"] != "No front desk daemon is connected for project p-alpha." {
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

// An agent's token resolves to its named agent; the desk's session and delivery tokens to the
// desk.
func TestTheNamedAgentResolver(t *testing.T) {
	f := setup(t)
	f.sql("update project set delivery_enabled = true where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	waitFor(t, "the agent is announced starting", func() bool { return len(f.announced()) == 1 })
	row, agent := f.row(), f.named("ui-builder")
	resolve := f.env.Deps.NamedAgents.Resolve
	for subject, want := range map[string]string{*agent.TokenSubject: "ui-builder", *row.SessionTokenSubject: "desk",
		*row.DeliveryTokenSubject: "desk"} {
		if got, ok := resolve(bg, "p-alpha", subject); !ok || got != want {
			t.Fatal(subject, got, ok)
		}
	}
	for _, c := range [][2]string{{"p-alpha", "tok-nobody"}, {"p-alpha", ""}, {"p-beta", *agent.TokenSubject}} {
		if _, ok := resolve(bg, c[0], c[1]); ok {
			t.Fatal(c)
		}
	}
	// The project goes: its agents and their tokens go too, and the agent is announced STOPPED.
	f.env.Deps.Desks().ProjectDeleting(bg, "p-alpha")
	if _, err := f.q.GetNamedAgent(bg, store.GetNamedAgentParams{ProjectID: "p-alpha", Name: "ui-builder"}); err == nil {
		t.Fatal("the named agent went")
	}
	waitFor(t, "the agent is announced stopped", func() bool {
		a := f.announced()
		return len(a) > 0 && a[len(a)-1]["state"] == "STOPPED"
	})
}

func TestANamedAgentTokenThatCannotBeMinted(t *testing.T) {
	f := setup(t)
	f.tokens.Fail = true
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	if f.named("ui-builder").TokenID != nil || !strings.Contains(f.log.String(), "could not mint a named agent's token") {
		t.Fatal("no token, said so")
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
	// Commands and sessions map back to their agent.
	f.svc.Note("p-alpha", "ui-builder", "cmd-9", "sess-9")
	if f.svc.CommandAgent("p-alpha", "cmd-9") != "ui-builder" || f.svc.CommandAgent("p-alpha", "sess-9") != "ui-builder" ||
		f.svc.CommandAgent("p-alpha", "") != "" || f.svc.CommandAgent("p-beta", "cmd-9") != "" {
		t.Fatal("commands map to their agent")
	}
}

func TestTheDaemonStatesOfAnAgent(t *testing.T) {
	for _, c := range [][3]string{
		{daemon.Running, "", "IDLE"}, {daemon.Running, daemon.ActivityIdle, "IDLE"}, {daemon.Running, daemon.ActivityBusy, "BUSY"},
		{daemon.Running, daemon.ActivityWaiting, "BUSY"}, {"STARTING", "", "STARTING"}, {"FAILED", "", "FAILED"}, {"STOPPED", "", "STOPPED"},
		{"", "", "STOPPED"},
	} {
		if got := desk.FromDaemon(c[0], c[1]); got != c[2] {
			t.Error(c, got)
		}
	}
}
