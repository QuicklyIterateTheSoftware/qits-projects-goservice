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
	onPrompt, onTurn func()
}

func (m *meddlingDesk) Prompt(ctx context.Context, projectID, text string) desktriggers.Outcome {
	if m.onPrompt != nil {
		m.onPrompt()
	}
	return m.prompter.Prompt(ctx, projectID, text)
}

func (m *meddlingDesk) Turn(ctx context.Context, projectID string) desktriggers.Reading {
	if m.onTurn != nil {
		m.onTurn()
	}
	return m.prompter.Turn(ctx, projectID)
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
	f.project("p1", "qits")
	src := &meddling{}
	f.s.Sources = append(f.s.Sources, src)

	gone := f.admit(src, "p1", "x-01")
	src.hook, src.gone = f.set("delete from desk_trigger_window where id = $1", gone), true
	f.pass(15 * time.Minute)
	if len(f.windows("p1")) != 0 || strings.Contains(f.log.String(), "tried again next pass") {
		t.Fatal(f.log.String())
	}

	settled := f.admit(src, "p1", "x-02")
	src.hook, src.gone = f.set("update desk_trigger_window set state = 'FAILED' where id = $1", settled), false
	f.pass(15 * time.Minute)
	if got := f.window(settled); got.State != desktriggers.Failed || len(f.p.prompts) != 0 || len(f.lines(settled)) != 1 {
		t.Fatalf("a window settled while checked is not typed: %+v", got)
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
// settled to: the reading is not written over it. While it is typed it is locked (TestTwoReplicasTypeAMessageOnce).
func TestAWindowSettledWhileTheDeskIsAsked(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	desk := &meddlingDesk{prompter: f.p}
	f.s.Prompter = desk
	id := "00000000-0000-4000-8000-0000000000c1"
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, state, attempts, closed_at, accepted_at)
		values ($1, 'p1', $2, 'QUEUED', 1, $2, $2)`, id, f.now)
	desk.onTurn = f.set("update desk_trigger_window set state = 'FAILED' where id = $1", id)
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(2 * time.Minute)
	if got := f.window(id); got.State != desktriggers.Failed || got.ConfirmedAt != nil || f.p.turns != 1 {
		t.Fatalf("%+v", got)
	}
}
