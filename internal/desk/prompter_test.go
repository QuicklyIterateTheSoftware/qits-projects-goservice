package desk_test

import (
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

// The desk trigger sweep's prompt (Java FrontDeskPrompter.prompt): typed,
// queued, refused, malformed, or no daemon at all.
func TestTheTriggerPrompt(t *testing.T) {
	f := setup(t)
	p := desk.Prompter{S: f.svc}
	if o := p.Prompt(bg, "p-alpha", "x"); o.Kind != desktriggers.PromptUnreachable ||
		o.Detail != "No front desk daemon is connected for project p-alpha." {
		t.Fatalf("%+v", o)
	}
	routes := &daemontest.Routes{}
	f.connect(daemon.SessionsCapability, routes)
	for _, c := range []struct {
		status int
		body   string
		want   desktriggers.Outcome
	}{
		{200, `{"commandId":"c1","delivered":true}`, desktriggers.Outcome{Kind: desktriggers.PromptDelivered}},
		{200, `{"commandId":"c1","queued":true,"position":3}`, desktriggers.Outcome{Kind: desktriggers.PromptQueued}},
		{200, `{"queued":false}`, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 503,
			Detail: "The project's front desk answered 200 but neither delivered nor queued the prompt."}},
		{400, `{"reason":"too long"}`, desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Status: 400, Detail: "too long"}},
		{409, `{"message":"busy"}`, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409, Detail: "busy"}},
		{429, `{"reason":{"n":1}}`, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 429, Detail: `{"n":1}`}},
		{404, `{"other":1}`, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409,
			Detail: "The project's front desk runs a daemon too old to serve front-desk/prompt; it is rolled onto the current one once it is quiet."}},
		{500, ``, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 503,
			Detail: "The project's front desk answered 500 with no body; it is not ready to take this yet."}},
		{409, `[1]`, desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409, Detail: `[1]`}},
	} {
		routes.Set("POST front-desk/prompt", c.status, c.body)
		o := p.Prompt(bg, "p-alpha", "hello")
		if o.Kind != c.want.Kind || o.Status != c.want.Status || o.Detail != c.want.Detail {
			t.Errorf("%d %s: %+v", c.status, c.body, o)
		}
		if o.Kind == desktriggers.PromptQueued && (*o.CommandID != "c1" || *o.Position != 3) {
			t.Errorf("%+v", o)
		}
	}
	if got := routes.Requests(); !strings.Contains(got[len(got)-1].Body, `"text":"hello"`) {
		t.Fatal(got)
	}
	// Broken off after a 2xx the desk may have it; after a 5xx it does not.
	routes.SetCut("POST front-desk/prompt", 200, `{"commandId":`)
	if o := p.Prompt(bg, "p-alpha", "hello"); o.Kind != desktriggers.PromptUnread || o.Status != 200 {
		t.Fatalf("%+v", o)
	}
	routes.SetCut("POST front-desk/prompt", 503, `{"reason":`)
	if o := p.Prompt(bg, "p-alpha", "hello"); o.Kind != desktriggers.PromptUnreachable ||
		o.Detail != "The project's front desk could not be reached." {
		t.Fatalf("%+v", o)
	}
}

// A desk this service leases is idle by its daemon's own word, which also asks
// for the triggers' next pass; one with no daemon is not.
func TestTheDesksOwnWordThatItIsIdle(t *testing.T) {
	f := setup(t)
	var ended atomic.Int32
	f.svc.OnIdle = func() { ended.Add(1) }
	p := desk.Prompter{S: f.svc}
	if r := p.Rest(bg, "p-alpha"); r.Idle {
		t.Fatalf("%+v", r)
	}
	routes := &daemontest.Routes{}
	d := f.connect(daemon.SessionsCapability, routes)
	if r := p.Rest(bg, "p-alpha"); r.Idle {
		t.Fatalf("no session of the desk yet: %+v", r)
	}
	routes.Set("GET front-desk/last-answer", 200, deskAnswer)
	say := func(state string) {
		t.Helper()
		d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "desk-session-1", "state": state})
		waitFor(t, state, func() bool { return f.svc.Host.Registry.Activity("p-alpha") == state })
	}
	say("BUSY")
	if r := p.Rest(bg, "p-alpha"); r.Idle || ended.Load() != 0 {
		t.Fatalf("%+v", r)
	}
	say("IDLE")
	waitFor(t, "the end of the turn", func() bool { return ended.Load() == 1 })
	if r := p.Rest(bg, "p-alpha"); !r.Idle || r.Since == nil {
		t.Fatalf("%+v", r)
	}
}

// The sweep over the wire: a prompt whose answer broke off is looked for in
// the transcript and not typed a second time (qits-4770).
func TestATriggerWhoseAnswerBreaksOffIsTypedOnce(t *testing.T) {
	f := setup(t)
	routes := &daemontest.Routes{}
	routes.SetCut("POST front-desk/prompt", 200, `{"commandId":`)
	routes.Set("GET front-desk/last-answer", 200, deskAnswer)
	f.connect(daemon.SessionsCapability, routes)
	const w = "00000000-0000-4000-8000-0000000000e1"
	f.sql(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, closed_at)
		values ('` + w + `', 'p-alpha', now(), now(), 'OWED', now())`)
	f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, label, event_id, occurred_at, admitted_at)
		values (gen_random_uuid(), '` + w + `', 'wait', 'w-1', 'Go on.', gen_random_uuid(), now(), now())`)
	s := desktriggers.New(f.env.Deps)
	s.Prompter = desk.Prompter{S: f.svc}
	s.Pass(bg)
	routes.Set("POST front-desk/turn", 200, `{"takenAt":"2026-12-08T10:00:00Z","queued":false,"keptCommandId":"c2"}`)
	s.Pass(bg)
	s.Pass(bg)
	var asked []string
	for _, r := range routes.Requests() {
		if _, route, ok := strings.Cut(r.Path, "/front-desk/"); ok && r.Method == "POST" {
			asked = append(asked, route)
		}
	}
	got, err := f.q.GetDeskTriggerWindow(bg, w)
	if err != nil || got.State != desktriggers.Delivered || strings.Join(asked, " ") != "prompt turn" {
		t.Fatalf("%v %+v %v", asked, got, err)
	}
}

// Turn (Java FrontDeskPrompter.turn): the reading, a daemon too old, a 404
// that answers, and answers that say nothing usable.
func TestTheTriggerTurn(t *testing.T) {
	f := setup(t)
	p := desk.Prompter{S: f.svc}
	if r := p.Turn(bg, "p-alpha", "m", nil); r.Kind != desktriggers.TurnUnknown || !strings.Contains(r.Detail, "No front desk daemon") {
		t.Fatalf("%+v", r)
	}
	routes := &daemontest.Routes{}
	f.connect(daemon.SessionsCapability, routes)
	if r := p.Turn(bg, "p-alpha", "m", nil); r.Kind != desktriggers.TurnTooOld {
		t.Fatalf("%+v", r)
	}
	routes.Set("POST front-desk/turn", 404, `{"reason":"no command"}`)
	if r := p.Turn(bg, "p-alpha", "m", nil); r.Kind != desktriggers.TurnAnswered || r.TakenAt != nil {
		t.Fatalf("%+v", r)
	}
	routes.Set("POST front-desk/turn", 200, `{"takenAt":"2026-12-08T10:00:00Z","queued":true,"idleSince":"2026-12-08T09:55:00Z","lastPromptAt":"bad","keptCommandId":"c2"}`)
	cmd := "c1"
	r := p.Turn(bg, "p-alpha", "desk trigger w", &cmd)
	if r.Kind != desktriggers.TurnAnswered || !r.TakenAt.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) || !r.Queued ||
		r.LastPromptAt != nil || r.KeptCommandID != "c2" || r.IdleSince == nil || !r.IdleSince.Equal(time.Date(2026, 12, 8, 9, 55, 0, 0, time.UTC)) {
		t.Fatalf("%+v", r)
	}
	took := routes.Requests()
	if body := took[len(took)-1].Body; body != `{"commandId":"c1","marker":"desk trigger w"}` {
		t.Fatal(body)
	}
	for _, c := range []struct {
		status int
		body   string
	}{{503, `{"reason":"x"}`}, {200, `nope`}, {200, `null`}} {
		routes.Set("POST front-desk/turn", c.status, c.body)
		if r := p.Turn(bg, "p-alpha", "m", nil); r.Kind != desktriggers.TurnUnknown ||
			r.Detail != "The project's front desk answered "+strconv.Itoa(c.status)+" to front-desk/turn." {
			t.Errorf("%+v", r)
		}
	}
}

// Submit (Java FrontDeskPrompter.submit): written, refused, too old, or no
// daemon.
func TestTheTriggerSubmit(t *testing.T) {
	f := setup(t)
	p := desk.Prompter{S: f.svc}
	if got := p.Submit(bg, "p-alpha"); !strings.Contains(got, "No front desk daemon") {
		t.Fatal(got)
	}
	routes := &daemontest.Routes{}
	f.connect(daemon.SessionsCapability, routes)
	if got := p.Submit(bg, "p-alpha"); got != "The project's front desk runs a daemon too old to serve front-desk/submit." {
		t.Fatal(got)
	}
	for body, want := range map[string]string{
		`{"submitted":true}`:       "",
		`{"submitted":false}`:      "The project's front desk answered 200 to front-desk/submit: {\"submitted\":false}",
		`{"reason":"no terminal"}`: "The project's front desk answered 200 to front-desk/submit: no terminal",
		`nope`:                     "The project's front desk answered 200 to front-desk/submit",
	} {
		routes.Set("POST front-desk/submit", 200, body)
		if got := p.Submit(bg, "p-alpha"); got != want {
			t.Errorf("%s: %q", body, got)
		}
	}
}
