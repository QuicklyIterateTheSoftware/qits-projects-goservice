package desk_test

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
)

// With the database gone every API answers 500, and the hooks and the keeper give up quietly.
func TestADatabaseOutage(t *testing.T) {
	f := setup(t, owned)
	f.env.Deps.DB.Close()
	for _, c := range []struct{ method, path string }{
		{"GET", "/projects/p-alpha/agent-container"}, {"POST", "/projects/p-alpha/agent-container/ensure"},
		{"POST", "/projects/p-alpha/agent-container/stop"}, {"DELETE", "/projects/p-alpha/agent-container"},
		{"GET", "/projects/p-alpha/agents"}, {"POST", "/projects/p-alpha/agents/ui-builder/start"},
		{"POST", "/projects/p-alpha/agents/ui-builder/prompt"}, {"GET", "/projects/p-alpha/agents/ui-builder/last-answer"},
		{"POST", "/projects/p-alpha/front-desk/prompt"}, {"GET", "/projects/p-alpha/front-desk/last-answer"},
		{"GET", "/projects/p-alpha/desk-triggers"},
	} {
		if code, _ := f.call(c.method, c.path, f.admin, map[string]any{"text": "x"}); code != 500 {
			t.Error(c, code)
		}
	}
	d := f.env.Deps.Desks()
	d.RoomsChanged(bg, "p-alpha")
	d.ProjectChanged(bg, "p-alpha")
	d.ProjectDeleting(bg, "p-alpha")
	f.svc.Pass(bg)
	f.svc.Roll("p-alpha")
	f.svc.DeliverPending("p-alpha")
	f.svc.ObserveAgents("p-alpha")
	if _, err := f.env.Deps.NamedAgents.Resolve(bg, "p-alpha", "tok-x"); err {
		t.Fatal("nothing resolves")
	}
	if !strings.Contains(f.log.String(), "could not") {
		t.Fatal(f.log.String())
	}
}

// The desk's own token holds its control socket.
func TestTheDeskTokenHoldsTheSocket(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	row := f.row()
	bearer := f.env.Idp.MintClaims(t, map[string]any{"sub": *row.TokenSubject, "project": "p-alpha"}, "qits:agent")
	d := &daemontest.Daemon{Base: f.env.URL, ProjectID: "p-alpha", Bearer: bearer, Capability: daemon.SessionsCapability}
	if code := d.Connect(t); code != 101 {
		t.Fatal(code)
	}
	waitFor(t, "held", func() bool { _, ok := f.svc.Host.Registry.Lookup("p-alpha"); return ok })
	// Removing the desk forgets what the daemon reported; the daemon goes once its lease ends.
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if f.svc.Host.Registry.ProvisionFailure("p-alpha") != "" {
		t.Fatal("nothing reported is kept")
	}
}

func TestADocumentThatCannotBeBuilt(t *testing.T) {
	f := setup(t, owned)
	f.must(200, "PUT", "/agent-mcp-catalog/credentials/env.KEY", f.admin, map[string]any{"value": "v"})
	f.must(200, "PUT", "/agent-mcp-catalog/weather", f.admin, map[string]any{"displayName": "Weather",
		"url": "https://mcp.weather.example.test/sse", "headerName": "Authorization", "credentialKey": "env.KEY", "allowedTools": []any{}})
	f.must(200, "PUT", "/agent-surfaces/project.work", f.admin, map[string]any{"harness": "CLAUDE", "model": "", "effort": "",
		"remoteControl": true, "permissionMode": "SKIP_PERMISSIONS", "activityTracking": true, "systemPrompt": "",
		"initialPrompt": "", "mcpServers": []any{map[string]any{"server": "qits"}}, "externalMcpServers": []any{"weather"}})
	f.sql("delete from agent_mcp_credential")
	got := f.container("POST", "/ensure")
	if got["runtimeStatus"] != "FAILED" || !strings.HasPrefix(got["failureDetail"].(string), "Could not compose the desk: ") ||
		f.leases.Created != 0 || f.row().TokenID != nil {
		t.Fatal(got)
	}
	// No path configured: no document, and the desk is leased.
	f.env.Deps.Config.Desk.ConfigurationPath = ""
	f.sql("update front_desk set failure_detail = null")
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" {
		t.Fatal(got)
	}
	if _, set := f.leases.Spec(f.lease()).Env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION"]; set {
		t.Fatal("no path, no document")
	}
}

func TestARevokeTheIdpRefuses(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	f.tokens.Keep = true
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if !strings.Contains(f.log.String(), "the token reconcile reaps it") {
		t.Fatal(f.log.String())
	}
}

// The idle window: demand older than it no longer wants the desk.
func TestTheIdleWindow(t *testing.T) {
	f := setup(t, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) { d.Config.Desk.IdleTimeout = time.Minute }
	})
	f.container("POST", "/ensure")
	f.sql("update front_desk set last_demand_at = now() - interval '2 minutes'")
	f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
	if f.row().Desired != "STOPPED" {
		t.Fatal("demand past the idle window lets the desk go")
	}
	// A named agent within its window wants it.
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.sql("update front_desk set last_demand_at = null")
	f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
	if f.row().Desired != "RUNNING" {
		t.Fatal("an agent in use wants the desk")
	}
}

// With the desk's tables gone but the projects there, every API that writes them answers 500.
func TestTheDeskTablesGone(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	f.sql("alter table named_agent rename to named_agent_gone")
	for _, c := range []struct{ method, path string }{
		{"POST", "/projects/p-alpha/agents/ui-builder/start"}, {"POST", "/projects/p-alpha/agents/ui-builder/prompt"},
		{"GET", "/projects/p-alpha/agents"},
	} {
		if code, _ := f.call(c.method, c.path, f.admin, map[string]any{"text": "x"}); code != 500 {
			t.Error(c, code)
		}
	}
	f.sql("alter table front_desk rename to front_desk_gone")
	for _, c := range []struct{ method, path string }{
		{"GET", "/projects/p-alpha/agent-container"}, {"POST", "/projects/p-alpha/agent-container/ensure"},
		{"POST", "/projects/p-alpha/agent-container/stop"}, {"POST", "/projects/p-alpha/agents/desk/start"},
	} {
		if code, _ := f.call(c.method, c.path, f.admin, nil); code != 500 {
			t.Error(c, code)
		}
	}
	// Removing what cannot be read is quiet, and says so.
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if !strings.Contains(f.log.String(), "could not remove the front desk") {
		t.Fatal(f.log.String())
	}
	if f.svc.Host.Registry.ProvisionFailure("p-alpha") != "" {
		t.Fatal("nothing")
	}
}
