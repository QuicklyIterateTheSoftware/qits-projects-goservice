package desk_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// racing is the fake idp with a hook that runs before each commission: a
// second caller storing its token first.
type racing struct {
	*testkit.Tokens
	before func(kind string)
}

func (r *racing) Commission(ctx context.Context, kind, contextID string, claims map[string]string, refs []string) (idptokens.Issued, error) {
	if r.before != nil {
		r.before(kind)
	}
	return r.Tokens.Commission(ctx, kind, contextID, claims, refs)
}

// Java FrontDesk: a desk holds one session token, one delivery token and
// each named agent one token of its own. A token minted while another
// caller stored one first is revoked, and the first one stays.
func TestATokenMintedTwiceIsRevoked(t *testing.T) {
	f := setup(t)
	r := &racing{Tokens: f.tokens}
	f.env.Deps.Tokens = r
	exec := func(sql string) {
		if _, err := f.env.Deps.DB.Exec(bg, sql); err != nil {
			t.Error(err)
		}
	}
	r.before = func(kind string) {
		switch kind {
		case "desk-session":
			exec("update front_desk set session_token_id = 'first-session', session_token_value = 'v', session_token_subject = 's'")
		case "desk-delivery":
			exec("update front_desk set delivery_token_id = 'first-delivery', delivery_token_value = 'v', delivery_token_subject = 's'")
		case "named-agent":
			exec("update named_agent set token_id = 'first-agent', token_value = 'v', token_subject = 's'")
		}
	}
	f.sql("update project set delivery_enabled = true where id = 'p-alpha'")
	f.container("POST", "/ensure")
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	row := f.row()
	if *row.SessionTokenID != "first-session" || *row.DeliveryTokenID != "first-delivery" || *f.named("ui-builder").TokenID != "first-agent" {
		t.Fatalf("%+v", row)
	}
	for _, kind := range []string{"desk-session", "desk-delivery", "named-agent"} {
		if !slices.ContainsFunc(f.tokens.Deleted, func(id string) bool { return strings.HasPrefix(id, "id-"+kind+"-") }) {
			t.Errorf("the %s token minted second is revoked: %v", kind, f.tokens.Deleted)
		}
	}
	// Turning delivery off revokes the delivery token the desk holds, the first one.
	f.sql("update project set delivery_enabled = false where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	if !slices.Contains(f.tokens.Deleted, "first-delivery") || f.row().DeliveryTokenID != nil {
		t.Fatal(f.tokens.Deleted)
	}
}

// Java NamedAgentHost.prompt and deliverPending, the daemon connected but
// not answering: the prompt is a 503 and nothing is held; a prompt already
// held stays held.
func TestADaemonThatDoesNotAnswerItsAgents(t *testing.T) {
	f := setup(t)
	f.must(202, "POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Held."})
	f.svc.Host.Timeout = 200 * time.Millisecond
	d := &daemontest.Daemon{Base: f.env.URL, ProjectID: "p-alpha", Bearer: f.env.Idp.Mint(t, "qits:system"),
		Capability: daemon.NamedAgentsCapability, NoDialBack: true}
	if code := d.Connect(t); code != 101 {
		t.Fatal(code)
	}
	waitFor(t, "held", func() bool { _, ok := f.svc.Host.Registry.Lookup("p-alpha"); return ok })
	f.svc.DeliverPending("p-alpha")
	if p := f.named("ui-builder").PendingPrompt; p == nil || *p != "Held." {
		t.Fatal("a prompt the daemon did not answer stays held")
	}
	f.sql("update named_agent set pending_prompt = null")
	code, body := f.call("POST", "/projects/p-alpha/agents/ui-builder/prompt", f.admin, map[string]any{"text": "Now."})
	if code != 503 || body["reason"] != "The project's front desk could not be reached." || f.named("ui-builder").PendingPrompt != nil {
		t.Fatal(code, body)
	}
}

// A listing of the daemon's agents that cannot be read is no listing: the
// agents read from their rows.
func TestAGarbledAgentListing(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("GET named-agents", 200, "not json")
	f.connect(daemon.NamedAgentsCapability, routes)
	got := f.agents()
	if got["ui-builder"]["state"] != "STOPPED" || got["ui-builder"]["sessionId"] != nil {
		t.Fatal(got)
	}
}

// A turn answer that names no time is a turn not taken yet.
func TestATurnAnswerWithoutTimes(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.Set("POST front-desk/turn", 200, `{"queued":false,"takenAt":7}`)
	f.connect(daemon.SessionsCapability, routes)
	r := desk.Prompter{S: f.svc}.Turn(bg, "p-alpha", "m", nil)
	if r.TakenAt != nil || r.LastPromptAt != nil || r.Queued || r.KeptCommandID != "" {
		t.Fatalf("%+v", r)
	}
}
