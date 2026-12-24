package desk_test

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// With the database gone every API answers 500, and the hooks and the keeper give up quietly.
func TestADatabaseOutage(t *testing.T) {
	f := setup(t, elsewhere(&runner{}))
	f.env.Deps.DB.Close()
	for _, c := range []struct{ method, path string }{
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
	f.svc.ObserveAgents("p-alpha")
	if _, err := f.env.Deps.NamedAgents.Resolve(bg, "p-alpha", "tok-x"); err {
		t.Fatal("nothing resolves")
	}
	if !strings.Contains(f.log.String(), "could not") {
		t.Fatal(f.log.String())
	}
}

func TestARevokeTheIdpRefuses(t *testing.T) {
	f := setup(t)
	f.ensure()
	f.tokens.Keep = true
	f.sql("update front_desk set session_token_id = 'old'")
	f.env.Deps.Desks().ProjectDeleting(bg, "p-alpha")
	if !strings.Contains(f.log.String(), "the token reconcile reaps it") {
		t.Fatal(f.log.String())
	}
}

// The idle window: demand older than it no longer wants the desk.
func TestTheIdleWindow(t *testing.T) {
	f := setup(t, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) { d.Config.Desk.IdleTimeout = time.Minute }
	})
	f.ensure()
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
	f := setup(t, elsewhere(&runner{}))
	f.ensure()
	f.sql("alter table named_agent rename to named_agent_gone")
	for _, c := range []struct{ method, path string }{
		{"POST", "/projects/p-alpha/agents/ui-builder/start"}, {"POST", "/projects/p-alpha/agents/ui-builder/prompt"},
	} {
		if code, _ := f.call(c.method, c.path, f.admin, map[string]any{"text": "x"}); code != 500 {
			t.Error(c, code)
		}
	}
	f.sql("alter table front_desk rename to front_desk_gone")
	if code, _ := f.call("POST", "/projects/p-alpha/agents/desk/start", f.admin, nil); code != 500 {
		t.Error(code)
	}
	// Removing what cannot be read is quiet, and says so.
	f.env.Deps.Desks().ProjectDeleting(bg, "p-alpha")
	if !strings.Contains(f.log.String(), "could not remove the front desk") {
		t.Fatal(f.log.String())
	}
}
