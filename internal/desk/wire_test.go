package desk_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// credentialKeys are the keys of a sessionCredentials frame, in order.
func credentialKeys(frame map[string]any) []string {
	var out []string
	for _, c := range frame["credentials"].([]any) {
		out = append(out, c.(map[string]any)["key"].(string))
	}
	return out
}

func sessionKeys(frame map[string]any) map[string]string {
	out := map[string]string{}
	for _, s := range frame["sessions"].([]any) {
		m := s.(map[string]any)
		out[m["key"].(string)] = m["state"].(string)
	}
	return out
}

// A daemon that says hello is sent its sessions' credentials and the sessions to keep.
func TestHelloPushesCredentialsAndSessions(t *testing.T) {
	f := setup(t)
	f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON', delivery_enabled = true where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.sql(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at, ticket_type, impetus)
		values ('e-1', 'p-alpha', 'TICKET', 7, 'Export', 'e-1', 'p-alpha', 'REPORTED', now(), now(), 'BUG', 'it broke')`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at, token_value, token_subject)
		values ('p-alpha', 'e-1', 'r', 'refining-e-1', now(), now(), 'room-secret', 'tok-room')`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-gone', 'r', 'l', now())`)
	d := f.connect(daemon.NamedAgentsCapability, &daemontest.Routes{})
	creds := d.NextOf(t, daemon.TypeSessionCredentials)
	if got := credentialKeys(creds); !slices.Equal(got, []string{"front-desk", "desk-agents", "e-1", "agent:ui-builder"}) {
		t.Fatal(got)
	}
	row := f.row()
	if first := creds["credentials"].([]any)[0].(map[string]any); first["token"] != *row.DeliveryTokenValue {
		t.Fatal("while delivery is on, the desk's session runs on the delivery token")
	}
	sessions := d.NextOf(t, daemon.TypeSessions)
	if got := sessionKeys(sessions); fmt.Sprint(got) != fmt.Sprint(map[string]string{"front-desk": "RUNNING", "e-1": "RUNNING",
		"e-gone": "STOPPED", "agent:ui-builder": "RUNNING"}) {
		t.Fatal(got)
	}
	for _, s := range sessions["sessions"].([]any) {
		m := s.(map[string]any)
		if m["key"] == "e-1" {
			e := m["entity"].(map[string]any)
			if e["qualifiedId"] != "alpha-7" || e["title"] != "Export" || e["status"] != "REPORTED" {
				t.Fatal(e)
			}
		}
	}
	// The log names the keys and subjects, never a token.
	for _, secret := range []string{"room-secret", *row.DeliveryTokenValue, *row.SessionTokenValue} {
		if strings.Contains(f.log.String(), secret) {
			t.Fatal("the log holds a token")
		}
	}
}

// A session report records the desk's session, the named agents' and each room's.
func TestASessionReport(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-1', 'r', 'l', now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-2', 'r', 'l', now())`)
	routes := &daemontest.Routes{}
	routes.Set("GET named-agents", 200, agentsListed)
	d := f.connect(daemon.NamedAgentsCapability, routes)
	d.Send(t, map[string]any{"type": "sessionReport", "sessions": []any{
		map[string]any{"key": "front-desk", "state": "RUNNING", "sessionId": "desk-session-7"},
		map[string]any{"key": "agent:ui-builder", "state": "RUNNING", "sessionId": "ui-session-7", "commandId": "ui-cmd-7"},
		map[string]any{"key": "e-1", "state": "FAILED", "detail": "no clone", "commandId": "c-1", "sessionId": "s-1"},
	}})
	waitFor(t, "the report is recorded", func() bool {
		room, err := f.q.GetRefinementByEntity(bg, "e-1")
		return err == nil && room.SessionState != nil && *room.SessionState == "FAILED"
	})
	room, _ := f.q.GetRefinementByEntity(bg, "e-1")
	if *room.SessionDetail != "no clone" || *room.SessionCommandID != "c-1" || *room.SessionID != "s-1" {
		t.Fatal(room)
	}
	other, _ := f.q.GetRefinementByEntity(bg, "e-2")
	if other.SessionState == nil || *other.SessionState != "STOPPED" {
		t.Fatal("a room the report does not name is stopped", other.SessionState)
	}
	if *f.row().SessionID != "desk-session-7" || *f.named("ui-builder").SessionID != "ui-session-7" {
		t.Fatal("the desk's and the agent's sessions are recorded")
	}
	if f.svc.CommandAgent("p-alpha", "ui-cmd-7") != "ui-builder" {
		t.Fatal("the agent's command maps back to it")
	}
	// The same report again moves nothing.
	d.Send(t, map[string]any{"type": "sessionReport", "sessions": []any{
		map[string]any{"key": "e-1", "state": "FAILED", "detail": "no clone", "commandId": "c-1", "sessionId": "s-1"},
	}})
	// The daemon's frames are use: the desk's demand is stamped, and the agent's whose command it is.
	f.sql("update front_desk set last_demand_at = null")
	f.sql("update named_agent set last_demand_at = now() - interval '1 hour'")
	d.Send(t, map[string]any{"type": "agentActivity", "commandId": "ui-cmd-7", "state": "BUSY"})
	waitFor(t, "the use is stamped", func() bool {
		row := f.row()
		agent := f.named("ui-builder")
		return row.LastDemandAt != nil && time.Since(*agent.LastDemandAt) < time.Minute
	})
	// At most once a minute.
	f.sql("update front_desk set last_demand_at = null")
	f.svc.Evidenced("p-alpha", "ui-cmd-7")
	time.Sleep(50 * time.Millisecond)
	if f.row().LastDemandAt != nil {
		t.Fatal("a second stamp within the minute is skipped")
	}
	d.Send(t, map[string]any{"type": "projectChanged", "topic": "COMMANDS"})
	d.Send(t, map[string]any{"type": "projectChanged", "topic": "SOMETHING"})
	// The daemon goes: the agents are read again.
	d.Close()
	waitFor(t, "the daemon is gone", func() bool { _, ok := f.svc.Host.Registry.Lookup("p-alpha"); return !ok })
}

// A session report is written whole or not at all: when one room's write fails, nothing of it stays.
func TestASessionReportIsOneTransaction(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-1', 'r', 'l', now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-2', 'r', 'l', now())`)
	f.sql(`create function refuse_e2() returns trigger language plpgsql as $$ begin raise exception 'refused'; end $$`)
	f.sql(`create trigger refuse_e2 before update on refinement for each row when (new.entity_id = 'e-2') execute function refuse_e2()`)
	t.Cleanup(func() {
		f.sql("drop trigger refuse_e2 on refinement")
		f.sql("drop function refuse_e2()")
	})
	d := f.connect(daemon.NamedAgentsCapability, &daemontest.Routes{})
	d.Send(t, map[string]any{"type": "sessionReport", "sessions": []any{
		map[string]any{"key": "front-desk", "state": "RUNNING", "sessionId": "desk-session-7"},
		map[string]any{"key": "e-1", "state": "FAILED", "detail": "no clone", "commandId": "c-1", "sessionId": "s-1"},
	}})
	waitFor(t, "the report is refused", func() bool {
		return strings.Contains(f.log.String(), "could not record the desk daemon's session report")
	})
	room, _ := f.q.GetRefinementByEntity(bg, "e-1")
	if room.SessionState != nil || room.SessionID != nil {
		t.Fatal("a room written before the failing one is rolled back", room.SessionState)
	}
	if f.row().SessionID != nil {
		t.Fatal("the desk's session is rolled back with the rooms")
	}
}

func TestPins(t *testing.T) {
	f := setup(t)
	got := f.must(200, "GET", "/pins", f.admin, nil)
	if fmt.Sprint(got["pins"]) != "[]" || got["generatedAt"] == nil {
		t.Fatal(got)
	}
	pins := desk.Pins(config.Desk{AgentImageRepo: "registry.qits.x.test/qits/project-agent", AgentImageVersion: "v1",
		RefinementImageRepo: "qits/workspace", RefinementImageVersion: "v2"})
	if fmt.Sprint(pins) != "[{qits/project-agent v1 agent} {qits/workspace v2 refinement}]" {
		t.Fatal(pins)
	}
	// Both launch the same image: ordered by what they launch.
	pins = desk.Pins(config.Desk{AgentImageRepo: "localhost:5000/qits/one", AgentImageVersion: "v1", RefinementImageRepo: "qits/one",
		RefinementImageVersion: "v1"})
	if fmt.Sprint(pins) != "[{qits/one v1 agent} {qits/one v1 refinement}]" {
		t.Fatal(pins)
	}
	pins = desk.Pins(config.Desk{AgentImageRepo: "b/one", AgentImageVersion: "v1", RefinementImageRepo: "a/one", RefinementImageVersion: "v1"})
	if pins[0].Image != "a/one" {
		t.Fatal(pins)
	}
}

func TestDeskTriggerMessages(t *testing.T) {
	f := setup(t)
	for _, limit := range []string{"0", "101", "x", ""} {
		code, body := f.call("GET", "/projects/p-alpha/desk-triggers?limit="+limit, f.admin, nil)
		if code != 400 || body["message"] != "limit must be between 1 and 100, was "+limit {
			t.Fatal(limit, code, body)
		}
	}
	if code, _ := f.call("GET", "/projects/p-nope/desk-triggers", f.admin, nil); code != 404 {
		t.Fatal(code)
	}
	if got := f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil); fmt.Sprint(got["messages"]) != "[]" {
		t.Fatal(got)
	}
	opened := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		id := fmt.Sprintf("16040000-0000-4000-8000-00000000000%d", i+1)
		f.sql(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state) values ($1, 'p-alpha', $2, $2, 'OPEN')`,
			id, opened.Add(time.Duration(i)*time.Hour))
		if i < 2 {
			f.sql(`update desk_trigger_window set state = 'DELIVERED' where id = $1`, id)
		}
	}
	f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, event_id, occurred_at, admitted_at, dropped_at, dropped_reason)
		values ('16040000-0000-4000-8000-000000000011', '16040000-0000-4000-8000-000000000003', 'work-verified', 'alpha-1',
		'16040000-0000-4000-8000-000000000021', $1, $1, $1, 'moved on')`, opened)
	got := f.must(200, "GET", "/projects/p-alpha/desk-triggers?limit=2", f.admin, nil)["messages"].([]any)
	if len(got) != 2 {
		t.Fatal(got)
	}
	newest := got[0].(map[string]any)
	events := newest["events"].([]any)
	if newest["id"] != "16040000-0000-4000-8000-000000000003" || len(events) != 1 ||
		events[0].(map[string]any)["droppedReason"] != "moved on" || fmt.Sprint(got[1].(map[string]any)["events"]) != "[]" {
		t.Fatal(got)
	}
	// An agent reads only its own project's messages, a 403 after the 404 (Java
	// AgentAccess.requireCallerProject, qits-3454).
	agent := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-agent", "project": "p-beta"}, "qits:agent")
	if code, body := f.call("GET", "/projects/p-alpha/desk-triggers", agent, nil); code != 403 ||
		body["message"] != "This token may act only in its own project, and this belongs to another." {
		t.Fatal(code, body)
	}
	if code, _ := f.call("GET", "/projects/p-nope/desk-triggers", agent, nil); code != 404 {
		t.Fatal(code)
	}
	own := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-own", "project": "p-alpha"}, "qits:agent")
	f.must(200, "GET", "/projects/p-alpha/desk-triggers", own, nil)
}

func TestClassifyingADaemonAnswer(t *testing.T) {
	for _, c := range []struct {
		status        int
		body          string
		contract      bool
		wantStatus    int
		verbatim      bool
		reasonContain string
	}{
		{200, `{"x":1}`, false, 200, true, ""},
		{409, `{"reason":"busy"}`, false, 409, true, ""},
		{400, `{"reason":"bad"}`, true, 400, true, ""},
		{404, `{"reason":"no session"}`, true, 404, true, ""},
		{404, `{"message":"No such endpoint"}`, true, 409, false, "too old to serve r;"},
		{404, `{"reason":"no session"}`, false, 409, false, "too old to serve r;"},
		{404, `not json`, true, 409, false, "too old"},
		{200, ``, false, 503, false, "answered 200 with no body;"},
		{500, `{"x":1}`, false, 503, false, "answered 500; it is not ready"},
	} {
		got := desk.Classify("r", c.contract, c.status, c.body)
		if got.Status != c.wantStatus || (got.Verbatim != nil) != c.verbatim || !strings.Contains(got.Message, c.reasonContain) {
			t.Error(c, got)
		}
	}
}

func TestADeskOutOfReachIsNamedByItsProjectsSlug(t *testing.T) {
	f := setup(t)
	if got := f.svc.Unreachable("p-alpha", &daemon.Unreachable{NoTunnel: true}); got.Message != "No front desk daemon is connected for project alpha." {
		t.Fatal(got)
	}
	if got := f.svc.Unreachable("p-alpha", errors.New("reset")); got.Status != 503 || got.Message != "The project's front desk could not be reached." {
		t.Fatal(got)
	}
}

// The desk's address names the project by its slug or its id (qits-4866); the
// daemon is asked at the path its container was told at the start either way.
func TestTheDeskAnswersUnderItsProjectsSlug(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("GET agent-sessions", 200, `{"sessions":[]}`)
	f.connect(daemon.SessionsCapability, routes)
	for name, want := range map[string]int{"alpha": 200, "p-alpha": 200, "beta": 502} {
		req, _ := http.NewRequestWithContext(bg, http.MethodGet, f.env.URL+"/projects/container/"+name+"/agent-sessions", nil)
		req.Header.Set("Authorization", "Bearer "+f.admin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(name, res.StatusCode)
		}
	}
	asked := 0
	for _, took := range routes.Requests() {
		if strings.HasSuffix(took.Path, "/agent-sessions") {
			asked++
			if took.Path != "/projects/container/p-alpha/agent-sessions" {
				t.Fatal(took.Path)
			}
		}
	}
	if asked != 2 {
		t.Fatal(asked)
	}
}

func TestTheImageAndTheSpec(t *testing.T) {
	cfg := config.Desk{AgentImageRepo: "registry.qits.example.test/qits/project-agent", AgentImageVersion: "v1"}
	for _, c := range []struct{ repo, domain, want string }{
		{"registry.qits.example.test/qits/project-agent", "example.test", "registry.qits.example.test/qits/project-agent:v1"},
		{"REGISTRY.QITS.EXAMPLE.TEST/qits/project-agent", "Example.Test.", "registry.qits.example.test/qits/project-agent:v1"},
		{"registry.internal:5000/qits/project-agent", "example.test", "registry.qits.example.test/qits/project-agent:v1"},
		{"ghcr.io/qits/project-agent", "example.test", "registry.qits.example.test/qits/project-agent:v1"},
		{"qits/project-agent", "example.test", "qits/project-agent:v1"},
		{"project-agent", "example.test", "project-agent:v1"},
	} {
		cfg.AgentImageRepo = c.repo
		if got, err := desk.Image(cfg, c.domain); err != nil || got != c.want {
			t.Error(c, got, err)
		}
	}
	for _, domain := range []string{"", "localhost", "a.localhost", "single"} {
		if _, err := desk.Image(cfg, domain); err == nil || !strings.HasPrefix(err.Error(), desk.EdgePlaneUnconfigured) {
			t.Error(domain, err)
		}
		if _, _, _, err := desk.Compose(cfg, domain, store.Project{}, store.FrontDesk{}, nil); err == nil {
			t.Error(domain)
		}
	}
	tok, sub := "secret", "tok-1"
	p := store.Project{ID: "p", Slug: "s", DeliveryEnabled: true, FrontDeskLifecycle: "ON_DEMAND"}
	cfg = config.Desk{AgentImageRepo: "qits/project-agent", AgentImageVersion: "v1", Timezone: "Europe/Berlin", Cpus: "2",
		ConfigurationPath: "/tmp/doc.json"}
	spec, raw, hash, err := desk.Compose(cfg, "example.test", p, store.FrontDesk{TokenValue: &tok, TokenSubject: &sub}, []byte(`{"a":"<b>"}`))
	if err != nil || spec.Env["TZ"] != "Europe/Berlin" || spec.Env["QITS_PROJECTS_DAEMON_DELIVERY"] != "on" ||
		spec.Env["QITS_PROJECTS_DAEMON_LIFECYCLE"] != "ON_DEMAND" ||
		// By the id: the env is in the hash, and another one restarts every desk.
		spec.Env["QITS_PROJECTS_DAEMON_API_BASE_PATH"] != "/projects/container/p/" || spec.Limits.Cpus != "2" || len(hash) != 64 ||
		!strings.Contains(raw, `{\"a\":\"<b>\"}`) {
		t.Fatal(spec.Env, raw, err)
	}
	// The desk sees its own project's session files (qits-4739). The hashed
	// JSON does not name the project: it would roll every held desk.
	if spec.Project != "p" || strings.Contains(raw, `"project":`) {
		t.Fatal(spec.Project, raw)
	}
	// The hash follows the settings, never the trust anchors.
	cfg.TrustAnchors = "anchors"
	_, raw2, hash2, _ := desk.Compose(cfg, "example.test", p, store.FrontDesk{TokenValue: &tok, TokenSubject: &sub}, []byte(`{"a":"<b>"}`))
	if hash2 != hash || raw2 != raw {
		t.Fatal("the trust anchors moved the hash")
	}
}

// A room's entity that changed sends the daemon its sessions again, with
// the entity as it is now (Java RefinementSessions.entityChanged); an
// entity without a room, or of another project, sends nothing.
func TestARoomsEntityChanged(t *testing.T) {
	f := setup(t)
	f.sql(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at, ticket_type, impetus)
		values ('e-1', 'p-alpha', 'TICKET', 7, 'Export', 'e-1', 'p-alpha', 'REPORTED', now(), now(), 'BUG', 'it broke')`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at)
		values ('p-alpha', 'e-1', 'r', 'refining-e-1', now(), now())`)
	d := f.connect(daemon.SessionsCapability, &daemontest.Routes{})
	d.NextOf(t, daemon.TypeSessions)
	f.env.Deps.Desks().EntityChanged(bg, "p-alpha", "e-none")
	f.env.Deps.Desks().EntityChanged(bg, "p-beta", "e-1")
	f.sql("update entity set title = 'Export all', status = 'REFINED' where id = 'e-1'")
	f.env.Deps.Desks().EntityChanged(bg, "p-alpha", "e-1")
	for _, s := range d.NextOf(t, daemon.TypeSessions)["sessions"].([]any) {
		if m := s.(map[string]any); m["key"] == "e-1" {
			if e := m["entity"].(map[string]any); e["title"] != "Export all" || e["status"] != "REFINED" {
				t.Fatal(e)
			}
			return
		}
	}
	t.Fatal("the room's session is not sent")
}

// A desk is told the Go module prefix only where it is not the domain's
// (qits-4830): otherwise its spec, and so its container, stays as it is.
func TestADeskIsToldAnotherModulePrefix(t *testing.T) {
	hash := func(prefix string) (string, map[string]string) {
		spec, _, sum, err := desk.Compose(config.Desk{AgentImageRepo: "registry.qits.example.test/qits/workspace", AgentImageVersion: "1", GoModulePrefix: prefix},
			"Example.Test", store.Project{ID: "p"}, store.FrontDesk{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return sum, spec.Env
	}
	unset, env := hash("")
	if _, ok := env["QITS_GO_MODULE_PREFIX"]; ok {
		t.Error("told without a setting")
	}
	if own, _ := hash("qits.example.test"); own != unset {
		t.Error("the domain's own prefix changes the spec")
	}
	other, env := hash("qits.sources.example")
	if other == unset || env["QITS_GO_MODULE_PREFIX"] != "qits.sources.example" {
		t.Errorf("another prefix: %q", env["QITS_GO_MODULE_PREFIX"])
	}
}
