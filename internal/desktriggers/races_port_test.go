package desktriggers_test

import (
	"context"
	"strings"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// meddling is a source whose re-check runs a hook: another sweep or a
// person acting on the window while its lines are checked.
type meddling struct {
	hook func()
	gone bool
}

func (*meddling) ID() string            { return "meddling" }
func (*meddling) Order() int            { return 98 }
func (*meddling) Names() []string       { return nil }
func (*meddling) RequestedByDesk() bool { return false }
func (*meddling) Qualify(context.Context, *store.Queries, string, eventstream.Frame) ([]desktriggers.Trigger, error) {
	return nil, nil
}
func (m *meddling) Resolved(_ context.Context, _ string, lines []store.DeskTriggerEvent) map[string]bool {
	if m.hook != nil {
		m.hook()
	}
	out := map[string]bool{}
	for _, l := range lines {
		out[l.ID] = m.gone
	}
	return out
}
func (*meddling) Render(_ string, lines []store.DeskTriggerEvent) string {
	return "Meddling:\n- " + lines[0].ItemRef
}

// meddlingDesk is the fake desk with a hook run while it is asked.
type meddlingDesk struct {
	*prompter
	onPrompt, onTurn, onSubmit func()
}

func (m *meddlingDesk) Prompt(ctx context.Context, projectID, text string) desktriggers.Outcome {
	if m.onPrompt != nil {
		m.onPrompt()
	}
	return m.prompter.Prompt(ctx, projectID, text)
}

func (m *meddlingDesk) Turn(ctx context.Context, projectID, marker string, commandID *string) desktriggers.Reading {
	if m.onTurn != nil {
		m.onTurn()
	}
	return m.prompter.Turn(ctx, projectID, marker, commandID)
}

func (m *meddlingDesk) Submit(ctx context.Context, projectID string) string {
	if m.onSubmit != nil {
		m.onSubmit()
	}
	return m.prompter.Submit(ctx, projectID)
}

// set runs sql without failing the test from another goroutine.
func (f *fixture) set(sql string, args ...any) func() {
	return func() {
		if _, err := f.env.Deps.DB.Exec(bg, sql, args...); err != nil {
			f.t.Error(err)
		}
	}
}

// A window that changed while its lines were checked (Java
// DeskTriggerSweep: every step re-reads the window under its lock): one
// removed is passed by; one settled elsewhere is neither dropped from,
// closed nor typed.
func TestAWindowThatChangesWhileItIsChecked(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	src := &meddling{}
	f.s.Sources = append(f.s.Sources, src)

	gone := f.admit(src, "p1", "x-01")
	src.hook, src.gone = f.set("delete from desk_trigger_window where id = $1", gone), true
	f.pass(15 * time.Minute)
	if len(f.windows("p1")) != 0 || strings.Contains(f.log.String(), "could not be") {
		t.Fatal(f.log.String())
	}

	settled := f.admit(src, "p1", "x-02")
	src.hook, src.gone = f.set("update desk_trigger_window set state = 'FAILED' where id = $1", settled), false
	f.pass(15 * time.Minute)
	if got := f.window(settled); got.State != desktriggers.Failed || got.ClosedAt != nil || len(f.lines(settled)) != 1 {
		t.Fatalf("a window settled while checked is not closed: %+v", got)
	}

	// Owed, then settled while its retry re-checks it.
	src.hook = nil
	owed := f.admit(src, "p1", "x-03")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409}
	f.pass(15 * time.Minute)
	if f.window(owed).State != desktriggers.Owed || len(f.p.prompts) != 1 {
		t.Fatal("owed")
	}
	src.hook, src.gone = f.set("update desk_trigger_window set state = 'FAILED' where id = $1", owed), true
	f.pass(time.Minute)
	if got := f.window(owed); got.State != desktriggers.Failed || len(f.lines(owed)) != 1 || len(f.p.prompts) != 1 {
		t.Fatalf("a window settled while re-checked is not typed, nor are its lines dropped: %+v", got)
	}
}

// A window settled elsewhere while the desk was asked keeps what it was
// settled to: the prompt's outcome, the turn's reading and the lone Enter
// are not written over it.
func TestAWindowSettledWhileTheDeskIsAsked(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	desk := &meddlingDesk{prompter: f.p}
	f.s.Prompter = desk
	cmd := "cmd-1"
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptDelivered, CommandID: &cmd}

	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w := f.only("p1").ID
	desk.onPrompt = f.set("update desk_trigger_window set state = 'FAILED' where id = $1", w)
	f.pass(15 * time.Minute)
	if got := f.window(w); got.State != desktriggers.Failed || got.Attempts != 0 || len(f.p.turns) != 0 {
		t.Fatalf("%+v", got)
	}

	desk.onPrompt = nil
	put := func(id string) {
		f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, sent_at, command_id)
			values ($1, 'p1', $2, $2, 'SENT', 1, $2, $2, 'cmd-1')`, id, f.now)
	}
	taken := "00000000-0000-4000-8000-0000000000c1"
	put(taken)
	desk.onTurn = f.set("update desk_trigger_window set state = 'DELIVERED' where id = $1", taken)
	f.p.reading = desktriggers.Reading{KeptCommandID: cmd}
	f.pass(2 * time.Minute)
	if got := f.window(taken); got.State != desktriggers.Delivered || got.NudgedAt != nil || f.p.submits != 0 {
		t.Fatalf("%+v", got)
	}

	desk.onTurn = nil
	nudged := "00000000-0000-4000-8000-0000000000c2"
	put(nudged)
	desk.onSubmit = f.set("update desk_trigger_window set nudged_at = $2, last_detail = 'elsewhere' where id = $1", nudged, f.now)
	f.pass(2 * time.Minute)
	if got := f.window(nudged); f.p.submits != 1 || text(got.LastDetail) != "elsewhere" {
		t.Fatalf("the Enter sent elsewhere is the one recorded: %+v", got)
	}
}
