package desktriggers_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

// taking has the desk take what it is typed: the transcript shows the turn.
func (f *fixture) taking() {
	cmd := "cmd-1"
	at := f.now
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptDelivered, CommandID: &cmd}
	f.p.reading = desktriggers.Reading{TakenAt: &at, KeptCommandID: cmd}
}

// ends has the desk's turn end d later, and say so.
func (f *fixture) ends(d time.Duration) {
	f.t.Helper()
	f.now = f.now.Add(d)
	at := f.now
	f.p.busy, f.p.since = false, &at
	f.on("AgentActivityChanged", map[string]any{"agentId": "a-1", "activity": "IDLE", "projectId": "qits",
		"waitingSince": f.now.Format(time.RFC3339Nano)})
}

// woken makes the pass that was asked for; it fails when none was.
func (f *fixture) woken() {
	f.t.Helper()
	if !f.s.Woken() {
		f.t.Fatal("no pass was asked for")
	}
	f.s.Pass(bg)
}

// moves is one item more that moved to VERIFIED.
func (f *fixture) moves(number int64) {
	f.t.Helper()
	f.on("EntityTransitioned", verified("p1", number, "Fix", "dana"))
}

// The running service types an event into an idle desk by itself: no
// collecting time, and no wait for the sweep, which comes hourly here.
func TestAnIdleDeskHearsOfAnEventAtOnce(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { f.s.Keep(ctx, time.Hour); close(done) }()
	f.moves(7)
	deadline := time.Now().Add(10 * time.Second)
	for f.only("p1").State != desktriggers.Delivered && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if got := f.only("p1"); got.State != desktriggers.Delivered || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
}

// A desk that works hears nothing, however long its turn is; the end of the
// turn sends what collected as one message, grouped by what happened.
func TestABusyDeskHearsAtTheEndOfItsTurn(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	f.p.busy = true
	f.moves(7)
	f.woken()
	f.on("EntityCommented", map[string]any{"commentId": "c-1"}) // no trigger
	if f.s.Woken() {
		t.Fatal("nothing was admitted")
	}
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "label": "ci", "state": "MATCHED", "turn": "Go on."})
	f.woken()
	f.moves(8)
	f.woken()
	f.pass(3 * time.Hour)
	if w := f.only("p1"); w.State != desktriggers.Open || len(f.lines(w.ID)) != 3 || len(f.p.prompts) != 0 {
		t.Fatalf("%+v", w)
	}
	f.taking()
	f.ends(time.Minute)
	f.woken()
	if len(f.p.prompts) != 1 || !strings.Contains(f.p.prompts[0], "Waits you declared:\nGo on.\n\nMoved to VERIFIED:\n- qits-7 (Fix)\n- qits-8 (Fix)") {
		t.Fatal(f.p.prompts)
	}
}

// Only a turn's end asks for a pass: not its begin, nor an agent's that works
// on an item, whose events come by the hundred.
func TestWhatEndsTheCollecting(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	for _, c := range []struct {
		payload any
		want    bool
	}{
		{map[string]any{"agentId": "a", "activity": "IDLE", "waitingSince": "2026-12-08T10:00:00Z"}, true},
		{map[string]any{"agentId": "a", "activity": "BUSY"}, false},
		{map[string]any{"agentId": "a", "activity": "IDLE", "waitingSince": "2026-12-08T10:00:00Z", "workId": "e-1"}, false},
		{map[string]any{"agentId": "a", "activity": "IDLE", "waitingSince": "2026-12-08T10:00:00Z", "workQualifiedId": "qits-1"}, false},
		{"odd", false},
	} {
		f.on("AgentActivityChanged", c.payload)
		if got := f.s.Woken(); got != c.want {
			t.Errorf("%v: %v", c.payload, got)
		}
	}
}

// Nine items at once start one turn: the first goes out, and the rest, which
// come while it is on its way or its turn runs, go together in the next.
func TestNineItemsAtOnceStartOneTurn(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	f.moves(1)
	f.woken()
	// The other eight, each with a pass of its own, as several processes make them.
	var all sync.WaitGroup
	for n := range int64(8) {
		ev := f.frame("EntityTransitioned", verified("p1", n+2, "Fix", "dana"))
		all.Go(func() {
			if err := f.s.OnFrame(bg, ev); err != nil {
				t.Error(err)
			}
			f.s.Pass(bg)
		})
	}
	all.Wait()
	f.s.Pass(bg) // the desk reads idle all this time: it never said busy
	if len(f.p.prompts) != 1 {
		t.Fatalf("%d turns", len(f.p.prompts))
	}
	f.taking()
	f.ends(time.Second)
	f.woken()
	if len(f.p.prompts) != 2 || strings.Count(f.p.prompts[1], "\n- qits-") != 8 {
		t.Fatalf("%d turns: %v", len(f.p.prompts), f.p.prompts)
	}
}

// Between the message and the desk's word that it works, the desk still
// reads idle: what comes then waits for the end of that turn. A desk that
// never says so holds it up for ConfirmWithin, no longer.
func TestAnEventBetweenTheMessageAndBusy(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	before := f.now.Add(-time.Hour)
	f.p.since = &before
	f.taking()
	f.moves(1)
	f.woken()
	f.moves(2)
	f.woken()
	f.pass(time.Second)
	if len(f.p.prompts) != 1 {
		t.Fatal(f.p.prompts)
	}
	f.taking()
	f.ends(time.Second)
	f.woken()
	if len(f.p.prompts) != 2 || !strings.Contains(f.p.prompts[1], "qits-2") {
		t.Fatal(f.p.prompts)
	}
	f.moves(3)
	f.pass(f.s.ConfirmWithin - time.Second)
	if len(f.p.prompts) != 2 {
		t.Fatal(f.p.prompts)
	}
	f.pass(time.Second)
	if len(f.p.prompts) != 3 || !strings.Contains(f.p.prompts[2], "qits-3") {
		t.Fatal(f.p.prompts)
	}
}

// A message that a person's half-typed prompt holds back is waited for, and
// what comes meanwhile waits behind it; the turn it is taken in is the one
// whose end counts, not the person's before it.
func TestAMessageHeldByAHalfTypedPrompt(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	cmd := "cmd-1"
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptQueued, CommandID: &cmd}
	f.p.reading = desktriggers.Reading{Queued: true, KeptCommandID: cmd}
	f.moves(1)
	f.woken()
	f.moves(2)
	f.pass(time.Hour)
	f.ends(time.Minute) // the person's turn
	f.woken()
	if w := f.windows("p1"); len(f.p.prompts) != 1 || w[1].State != desktriggers.Queued || w[0].State != desktriggers.Open {
		t.Fatalf("%+v", w)
	}
	f.now = f.now.Add(time.Second)
	f.taking()
	f.s.Pass(bg)
	if w := f.windows("p1"); len(f.p.prompts) != 1 || w[1].State != desktriggers.Delivered || w[0].State != desktriggers.Open {
		t.Fatalf("%+v", w)
	}
	f.ends(time.Second)
	f.woken()
	if len(f.p.prompts) != 2 || !strings.Contains(f.p.prompts[1], "qits-2") {
		t.Fatal(f.p.prompts)
	}
}

// A desk stopped, or made again, in the middle loses nothing: a message it
// did not take and what comes while it is away go out once it is back,
// however long that takes.
func TestADeskStoppedInTheMiddle(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: "gone"}
	f.moves(1)
	f.woken()
	f.p.busy = true
	f.moves(2)
	f.pass(48 * time.Hour)
	if w := f.windows("p1"); len(f.p.prompts) != 1 || w[1].State != desktriggers.Owed || w[0].State != desktriggers.Open {
		t.Fatalf("%+v", w)
	}
	f.taking()
	f.p.busy = false // a session made anew: no turn of it ended yet
	f.s.Pass(bg)
	f.taking()
	f.ends(time.Second)
	f.woken()
	if len(f.p.prompts) != 3 || !strings.Contains(f.p.prompts[1], "qits-1") || !strings.Contains(f.p.prompts[2], "qits-2") {
		t.Fatal(f.p.prompts)
	}
}

// A window the version before opened, which would have collected for some
// minutes more, goes out like any other.
func TestAWindowOfTheVersionBefore(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	f.moves(1)
	f.exec("update desk_trigger_window set closes_at = $1", f.now.Add(14*time.Minute))
	f.pass(0)
	if len(f.p.prompts) != 1 || f.only("p1").State != desktriggers.Delivered {
		t.Fatal(f.p.prompts)
	}
}

// Two processes, as during a deployment: while one types a message the other
// leaves it alone.
func TestTwoReplicasTypeAMessageOnce(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	desk := &meddlingDesk{prompter: f.p}
	f.s.Prompter = desk
	other := desktriggers.New(f.env.Deps)
	other.Prompter = f.p
	desk.onPrompt = func() {
		desk.onPrompt = nil
		other.Pass(bg)
	}
	f.moves(1)
	f.woken()
	other.Pass(bg)
	if len(f.p.prompts) != 1 || f.only("p1").State != desktriggers.Delivered || f.only("p1").Attempts != 1 {
		t.Fatalf("%v %+v", f.p.prompts, f.only("p1"))
	}
}

// The version before writes the message and then types it with no lock held:
// such a window is left to it for a minute, and taken over when it died.
func TestAMessageTheVersionBeforeIsTyping(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	f.moves(1)
	f.exec("update desk_trigger_window set state = 'OWED', message = 'm', closed_at = $1", f.now)
	f.pass(30 * time.Second)
	if len(f.p.prompts) != 0 {
		t.Fatal(f.p.prompts)
	}
	f.pass(30 * time.Second)
	if len(f.p.prompts) != 1 || f.only("p1").State != desktriggers.Delivered {
		t.Fatal(f.p.prompts)
	}
}

// The desk took the message, but the connection that held the window's lock
// is gone: the answer is kept all the same, and nothing is typed twice.
func TestAnAnswerWhoseTransactionIsGoneIsKept(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	desk := &meddlingDesk{prompter: f.p}
	f.s.Prompter = desk
	desk.onPrompt = f.set(`select pg_terminate_backend(pid) from pg_stat_activity
		where datname = current_database() and state = 'idle in transaction'`)
	f.moves(1)
	f.woken()
	desk.onPrompt = nil
	f.pass(time.Hour)
	if w := f.only("p1"); len(f.p.prompts) != 1 || w.State != desktriggers.Delivered || w.Attempts != 1 {
		t.Fatalf("%v %+v", f.p.prompts, w)
	}
}

// Any number of processes at once type one window once.
func TestManyPassesAtOnceTypeAMessageOnce(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.taking()
	f.moves(1)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() { f.s.Pass(bg) })
	}
	all.Wait()
	if len(f.p.prompts) != 1 || f.only("p1").State != desktriggers.Delivered {
		t.Fatalf("%v %+v", f.p.prompts, f.only("p1"))
	}
}
