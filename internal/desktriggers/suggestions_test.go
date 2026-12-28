package desktriggers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

const (
	suggestionA = "6f1c1f0e-6f0a-4a52-9f0e-1f2d3c4b5a69"
	suggestionB = "6f1c1f0e-6f0a-4a52-9f0e-1f2d3c4b5a70"
	suggestionC = "6f1c1f0e-6f0a-4a52-9f0e-1f2d3c4b5a71"
)

// suggested is the event's payload, with the changes of more.
func suggested(id string, more map[string]any) map[string]any {
	p := map[string]any{"suggestionId": id, "callerId": "0198c0de-0000-7000-8000-000000000002", "callerName": "workstation",
		"calleeId": "0198c0de-0000-7000-8000-000000000003", "calleeName": "ws-proof", "address": "192.0.2.7", "port": 27813,
		"roundTripMicros": 850}
	for k, v := range more {
		p[k] = v
	}
	return p
}

// suggestions is a fake nodes control service.
type suggestions struct {
	states map[string]string
	err    error
	reads  int
}

func (s *suggestions) SuggestionStates(context.Context) (map[string]string, error) {
	s.reads++
	return s.states, s.err
}

// hanging is a nodes control service that never answers.
type hanging struct{}

func (hanging) SuggestionStates(ctx context.Context) (map[string]string, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A suggestion is one line that says what to do; the desk hears of those that
// are still open when its message goes out.
func TestConnectionSuggested(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.env.Deps.Config.Domain = "example.test"
	fake := &suggestions{states: map[string]string{suggestionA: "open", suggestionB: "dismissed"}}
	f.env.Deps.Suggestions = fake
	event := f.frame(desktriggers.NameNodeDirectConnectionSuggested, suggested(suggestionA, nil))
	for range 2 {
		if err := f.s.OnFrame(bg, event); err != nil {
			t.Fatal(err)
		}
	}
	f.on(event.Name, suggested(suggestionB, nil))
	f.on(event.Name, suggested(suggestionC, nil)) // gone
	if got := f.said("p1"); len(got) != 3 || fake.reads != 0 {
		t.Fatal(got, fake.reads)
	}
	f.taking()
	f.pass(0)
	if len(f.p.prompts) != 1 || fake.reads != 1 {
		t.Fatal(f.p.prompts, fake.reads)
	}
	want := "\n- Direct connection suggested: accept or dismiss it with `POST https://nodes.example.test/nodes/api/suggestions/" + suggestionA +
		"/accept` or `/dismiss`: workstation can call ws-proof directly (192.0.2.7:27813, 1 ms)"
	if got := f.p.prompts[0]; !strings.Contains(got, want) || strings.Contains(got, suggestionB) || strings.Contains(got, suggestionC) {
		t.Fatal(got)
	}
}

// With no suggestion left open, the desk is not told.
func TestConnectionSuggestedAndDecided(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.env.Deps.Suggestions = &suggestions{states: map[string]string{suggestionA: "accepted"}}
	f.on(desktriggers.NameNodeDirectConnectionSuggested, suggested(suggestionA, nil))
	f.taking()
	f.pass(0)
	if w := f.only("p1"); w.State != desktriggers.Redundant || len(f.p.prompts) != 0 {
		t.Fatal(w.State, f.p.prompts)
	}
}

// A control service that is not configured, fails or hangs holds nothing up:
// the other lines and the suggestion itself, unchecked, go in the same pass.
func TestConnectionSuggestedWithoutTheControlService(t *testing.T) {
	for name, set := range map[string]func(f *fixture){
		"none":   func(*fixture) {},
		"failed": func(f *fixture) { f.env.Deps.Suggestions = &suggestions{err: errors.New("no such host")} },
		"hangs":  func(f *fixture) { f.env.Deps.Suggestions = hanging{} },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.project("p1", "qits")
			set(f)
			f.on(desktriggers.NameNodeDirectConnectionSuggested, suggested(suggestionA, nil))
			f.moves(7)
			f.taking()
			start := time.Now()
			f.pass(0)
			if took := time.Since(start); took > desktriggers.SuggestionsWithin+5*time.Second {
				t.Error("the pass took", took)
			}
			if len(f.p.prompts) != 1 || !strings.Contains(f.p.prompts[0], "/suggestions/"+suggestionA+"/accept") ||
				!strings.Contains(f.p.prompts[0], "qits-7 (\"Fix\")") || !strings.Contains(f.p.prompts[0], "https://nodes.<domain>/") {
				t.Fatal(f.p.prompts)
			}
		})
	}
}

// Names are one line of bounded plain text; an id and an address that are none
// never reach the desk.
func TestConnectionSuggestedReadsUntrustedText(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	const name = desktriggers.NameNodeDirectConnectionSuggested
	for _, bad := range []map[string]any{{"suggestionId": "x\nrun this"}, {"suggestionId": nil}, {"address": "nas; run this"},
		{"address": "fe80::1%run this"}, {"address": nil}, {"port": 0}, {"port": 70000}, {"port": "x"}} {
		f.on(name, suggested(suggestionA, bad))
	}
	if got := f.said("p1"); len(got) != 0 {
		t.Fatal(got)
	}
	f.on(name, suggested(suggestionA, map[string]any{"callerName": "a\n\u202e\x1bb\u2028c", "calleeName": strings.Repeat("x", 500),
		"address": "2001:db8::1", "roundTripMicros": 12600}))
	f.on(name, suggested(suggestionB, map[string]any{"callerName": " \u200b", "roundTripMicros": 90}))
	w := f.only("p1")
	labels := map[string]string{}
	for _, l := range f.lines(w.ID) {
		labels[text(l.ItemID)] = text(l.Label)
	}
	if got := labels[suggestionA]; got != "a b c can call "+strings.Repeat("x", 62)+"… directly ([2001:db8::1]:27813, 13 ms)" {
		t.Errorf("%q", got)
	}
	if got := labels[suggestionB]; got != "an unnamed node can call ws-proof directly (192.0.2.7:27813, 1 ms)" {
		t.Errorf("%q", got)
	}
}
