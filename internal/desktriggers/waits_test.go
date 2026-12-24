package desktriggers_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

// gathering is a fixture whose idle desk takes what it is typed, and whose
// lines stay back for a wait as in the running service.
func gathering(t *testing.T) *fixture {
	f := setup(t)
	f.project("p1", "qits")
	f.s.Gather = desktriggers.DefaultGather
	f.taking()
	return f
}

// move is an event, not read yet, by which the items move to VERIFIED now.
func (f *fixture) move(numbers ...int64) eventstream.Frame {
	var all []map[string]any
	for _, n := range numbers {
		all = append(all, verified("p1", n, "Fix", "dana")["entities"].([]map[string]any)...)
	}
	return f.frame("EntityTransitioned", map[string]any{"transitionedAt": f.now.Format(time.RFC3339Nano), "entities": all})
}

// matched is the desk's wait id that the event closed.
func (f *fixture) matched(id string, by eventstream.Frame) eventstream.Frame {
	return f.frame("DeskWaitClosed", map[string]any{"waitId": id, "projectId": "p1", "label": id, "state": "MATCHED",
		"eventName": by.Name, "matchedEventId": by.ID, "turn": "Turn of " + id + "."})
}

// reads has the service read the events, d later.
func (f *fixture) reads(d time.Duration, events ...eventstream.Frame) {
	f.t.Helper()
	f.now = f.now.Add(d)
	for _, e := range events {
		if err := f.s.OnFrame(bg, e); err != nil {
			f.t.Fatal(err)
		}
	}
}

// typed fails unless the desk got as many messages, the last one with every
// text of has and, after a "!", none of it.
func (f *fixture) typed(n int, has ...string) {
	f.t.Helper()
	if len(f.p.prompts) != n {
		f.t.Fatalf("%d messages, not %d: %q", len(f.p.prompts), n, f.p.prompts)
	}
	for _, h := range has {
		not := strings.HasPrefix(h, "!")
		if strings.Contains(f.p.prompts[n-1], strings.TrimPrefix(h, "!")) == not {
			f.t.Fatalf("%q in %q", h, f.p.prompts[n-1])
		}
	}
}

// The line stays back for the wait, and both are one message the moment the
// wait is there; also when another process reads it, as after a restart.
func TestALineAndTheWaitThatMatchedItsEventAreOneMessage(t *testing.T) {
	for _, restart := range []bool{false, true} {
		f := gathering(t)
		x := f.move(7)
		f.reads(8*time.Second, x)
		f.woken()
		f.typed(0)
		if restart {
			f.s = desktriggers.New(f.env.Deps)
			f.s.Prompter = f.p
			f.s.Pass(bg)
			f.typed(0)
		}
		f.reads(9*time.Second, f.matched("w-1", x))
		f.woken()
		f.typed(1, "Waits you declared:\nTurn of w-1.\n\nMoved to VERIFIED:\n- qits-7 (Fix)")
		f.taking()
		f.ends(time.Minute)
		f.pass(time.Hour)
		f.typed(1)
		if len(f.windows("p1")) != 1 {
			t.Fatal("a second window")
		}
	}
}

// Without a wait the line goes out 19 s after its event: the pass says when
// that is, and so does the first one of a process that has just started.
func TestALineNoWaitMatchesGoesOutInTime(t *testing.T) {
	f := gathering(t)
	f.reads(0, f.move(7))
	f.now = f.now.Add(8 * time.Second)
	if left := f.s.Pass(bg); left != 11*time.Second {
		t.Fatal(left)
	}
	f.s = desktriggers.New(f.env.Deps)
	f.s.Prompter = f.p
	if left := f.s.Pass(bg); left != 11*time.Second {
		t.Fatal(left)
	}
	f.pass(11*time.Second - time.Microsecond)
	f.typed(0)
	f.now = f.now.Add(time.Microsecond)
	if left := f.s.Pass(bg); left != 0 {
		t.Fatal(left)
	}
	f.typed(1, "qits-7")
}

// The running service makes the pass at which a line is due by itself; the
// one test here on the real clock, for 50 ms of it.
func TestTheServiceComesBackForALineItLeft(t *testing.T) {
	f := gathering(t)
	desk := &meddlingDesk{prompter: f.p}
	f.s.Prompter = desk
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	desk.onPrompt = cancel
	f.env.Deps.Now = time.Now
	f.s.Gather = 50 * time.Millisecond
	f.now = time.Now()
	f.reads(0, f.move(7))
	f.s.Woken() // no signal but the pass's own
	done := make(chan struct{})
	go func() { f.s.Keep(ctx, time.Hour); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("no pass came")
	}
	f.typed(1, "qits-7")
}

// After an outage the event is old and the wait's stands right behind it: the
// line stays back long enough for that one to be read.
func TestAnOldEventStaysBackForTheNextOne(t *testing.T) {
	f := gathering(t)
	x, y := f.move(7), f.move(8)
	f.reads(time.Hour, x)
	f.woken()
	f.typed(0)
	f.reads(0, f.matched("w-1", x))
	f.woken()
	f.typed(1, "Turn of w-1.", "qits-7")
	f.taking()
	f.ends(time.Second)
	f.reads(0, y)
	f.pass(3 * time.Second)
	f.typed(2, "qits-8")
}

// A wait that was told before the line came leaves the line out: it stands
// dropped beside the wait, opens no window and starts no turn. One that never
// reached the desk leaves out nothing.
func TestALineAfterItsWaitWasToldIsLeftOut(t *testing.T) {
	f := gathering(t)
	x, y := f.move(7), f.move(8)
	f.reads(time.Second, f.matched("w-1", x))
	f.woken()
	f.typed(1, "Turn of w-1.")
	f.taking()
	f.ends(time.Second)
	f.woken()
	f.reads(0, x, x)
	if f.s.Woken() {
		t.Fatal("nothing is to be sent")
	}
	f.pass(time.Hour)
	f.typed(1)
	w := f.only("p1")
	all, err := f.q().ListDeskTriggerEvents(bg, []string{w.ID})
	if err != nil || len(all) != 2 || len(f.lines(w.ID)) != 1 {
		t.Fatalf("%v %+v", err, all)
	}
	for _, l := range all {
		if l.Source == "work-verified" && (text(l.DroppedReason) != "wait" || l.DroppedAt == nil || l.ItemRef != "qits-7") {
			t.Fatalf("%+v", l)
		}
	}

	f.taking()
	f.reads(0, f.matched("w-2", y))
	f.woken()
	f.typed(2, "Turn of w-2.")
	f.exec("update desk_trigger_window set state = 'FAILED' where message like '%w-2%'")
	f.taking()
	f.ends(time.Second)
	f.reads(0, y)
	f.pass(time.Minute)
	f.typed(3, "qits-8")
}

// In the same moment, the wait first: one message.
func TestTheWaitFirstInTheSameMoment(t *testing.T) {
	f := gathering(t)
	x := f.move(7)
	f.reads(time.Second, f.matched("w-1", x), x)
	f.woken()
	f.typed(1, "Turn of w-1.", "qits-7")
}

// A wait that comes after its line went out is told all the same.
func TestAWaitAfterItsLineIsStillTold(t *testing.T) {
	f := gathering(t)
	x := f.move(7)
	f.reads(5*time.Second, x)
	f.pass(14 * time.Second)
	f.typed(1, "qits-7")
	f.taking()
	f.ends(time.Second)
	f.reads(time.Second, f.matched("w-1", x))
	f.woken()
	f.typed(2, "Turn of w-1.", "!qits-7")
}

// A wait that another event of the same item matched goes at once and takes
// nothing with it.
func TestAWaitOfAnotherEventOfTheItem(t *testing.T) {
	f := gathering(t)
	before := f.move(7)
	x := f.move(7)
	f.reads(5*time.Second, x)
	f.woken()
	f.reads(time.Second, f.matched("w-1", before))
	f.woken()
	f.typed(1, "Turn of w-1.", "!qits-7")
	f.taking()
	f.ends(time.Second)
	f.woken()
	f.typed(1)
	f.pass(12 * time.Second)
	f.typed(2, "qits-7")
}

// Of two events the matched one goes with its wait, and a comment goes at
// once; the other line has its own time.
func TestOnlyTheMatchedLineGoesWithItsWait(t *testing.T) {
	f := gathering(t)
	x, y := f.move(7), f.move(8)
	f.reads(5*time.Second, x, y)
	f.on("EntityCommented", map[string]any{"commentId": "c-1", "projectId": "p1", "number": 9, "archetype": "TICKET",
		"title": "Ask", "mentions": []string{"desk"}, "commentedAt": f.now.Format(time.RFC3339Nano)})
	f.woken()
	f.typed(1, "qits-9", "!qits-7", "!qits-8")
	f.taking()
	f.ends(3 * time.Second)
	f.reads(time.Second, f.matched("w-1", x))
	f.woken()
	f.typed(2, "Turn of w-1.", "qits-7", "!qits-8")
	f.taking()
	f.ends(time.Second)
	f.woken()
	f.typed(2)
	f.pass(9 * time.Second)
	f.typed(3, "qits-8", "!qits-7")
}

// An event that moved several items: the wait may be about one of them, so
// the lines of all are told, whichever comes first.
func TestAnEventOfSeveralItemsLosesNone(t *testing.T) {
	f := gathering(t)
	x, y := f.move(1, 2), f.move(3, 4)
	f.reads(time.Second, x, f.matched("w-1", x))
	f.woken()
	f.typed(1, "Turn of w-1.", "qits-1", "qits-2")
	f.taking()
	f.ends(time.Second)
	f.reads(0, f.matched("w-2", y))
	f.woken()
	f.typed(2, "Turn of w-2.")
	f.taking()
	f.ends(time.Second)
	f.reads(0, y)
	f.woken()
	f.typed(3, "qits-3", "qits-4")
}

// A desk that works gathers as before; a line that came just before its turn
// ended still has its time.
func TestABusyDeskGetsLineAndWaitTogether(t *testing.T) {
	f := gathering(t)
	f.p.busy = true
	x, y := f.move(7), f.move(8)
	f.reads(5*time.Second, x)
	f.woken()
	f.reads(5*time.Second, f.matched("w-1", x))
	f.woken()
	f.reads(0, y)
	f.woken()
	f.typed(0)
	f.ends(time.Second)
	f.woken()
	f.typed(1, "Turn of w-1.", "qits-7", "!qits-8")
	f.taking()
	f.ends(time.Minute)
	f.woken()
	f.typed(2, "qits-8")
}

// What is no wait of this desk matches nothing: an agent's wait, another
// project's desk, a wait that broke or ran out.
func TestWaitsThatAreNotTheDesks(t *testing.T) {
	f := gathering(t)
	f.project("p2", "other")
	x := f.move(7)
	f.reads(time.Second, x)
	for name, payload := range map[string]map[string]any{
		"AgentWaitClosed": {"agentId": "a-1", "waitId": "w-1", "projectId": "p1", "state": "MATCHED", "matchedEventId": x.ID},
		"DeskWaitClosed":  {"waitId": "w-2", "projectId": "p2", "label": "l", "state": "MATCHED", "matchedEventId": x.ID},
	} {
		f.on(name, payload)
	}
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-3", "projectId": "p2", "label": "by event " + x.ID, "state": "TIMED_OUT"})
	f.p.busy = true
	f.s.Pass(bg)
	f.p.busy = false
	f.pass(17 * time.Second)
	for _, w := range f.windows("p1") {
		if w.State != desktriggers.Open {
			t.Fatalf("%+v", w)
		}
	}
	f.pass(time.Second)
	f.typed(len(f.p.prompts), "qits-7")
}

// Two processes at once, as during a deployment: each line goes out once,
// with its wait or in its own time.
func TestTwoReplicasGatherAsOne(t *testing.T) {
	f := gathering(t)
	other := desktriggers.New(f.env.Deps)
	other.Prompter = f.p
	both := func() {
		var all sync.WaitGroup
		for range 4 {
			all.Go(func() { f.s.Pass(bg) })
			all.Go(func() { other.Pass(bg) })
		}
		all.Wait()
	}
	x, y := f.move(7), f.move(8)
	f.reads(5*time.Second, x, y)
	both()
	f.typed(0)
	if err := other.OnFrame(bg, f.matched("w-1", x)); err != nil {
		t.Fatal(err)
	}
	both()
	f.typed(1, "Turn of w-1.", "qits-7", "!qits-8")
	f.taking()
	f.ends(time.Second)
	both()
	f.typed(1)
	f.now = f.now.Add(13 * time.Second)
	both()
	f.typed(2, "qits-8", "!qits-7")
	if n := len(f.windows("p1")); n != 2 {
		t.Fatalf("%d windows", n)
	}
}
