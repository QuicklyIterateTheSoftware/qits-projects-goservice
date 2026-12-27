package desk_test

import (
	"errors"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const roomName = "refinement-alpha-7"

// aRoom is a live project with a room for alpha-7, whose agent runs and has
// been idle for as long as the room was not asked for.
func aRoom(t *testing.T, status string, asked time.Duration) (*fixture, *live) {
	t.Helper()
	f, l := moved(t)
	l.sessions = map[string]string{roomName: "its-session"}
	f.room("e-1", 7, status)
	f.svc.Pass(bg)
	if a, ok := f.agentOf(l); !ok || a.State != desk.Running {
		t.Fatalf("a room just opened has %+v", a)
	}
	f.sql("update refinement set last_demand_at = $1", ago(asked))
	l.activity, l.idle = "WAITING", ago(asked)
	return f, l
}

// agentOf is the room's agent in the last statement, which always wants the desk.
func (f *fixture) agentOf(l *live) (workspaces.ProjectAgent, bool) {
	f.t.Helper()
	got, _ := l.last()
	if got["desk"].State != desk.Running {
		f.t.Fatalf("the desk is stated %+v", got["desk"])
	}
	a, ok := got[roomName]
	return a, ok
}

// passed is the room's agent after a pass.
func (f *fixture) passed(l *live) (workspaces.ProjectAgent, bool) {
	f.t.Helper()
	f.svc.Pass(bg)
	return f.agentOf(l)
}

func (f *fixture) roomRow() store.Refinement {
	f.t.Helper()
	r, err := f.q.GetRefinementByEntity(bg, "e-1")
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) status(to string) { f.sql("update entity set status = $1 where id = 'e-1'", to) }

func (f *fixture) readySince(at *time.Time) { f.sql("update refinement set ready_since = $1", at) }

// ask opens the room's session again, as its Start does.
func (f *fixture) ask() {
	f.t.Helper()
	f.must(200, "POST", "/refinements/alpha-7/ensure", f.admin, nil)
}

func TestARoomsAgentGoesAnHourAfterItsItemIsReady(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 30*time.Minute)
	if a, ok := f.passed(l); !ok || a.State != desk.Running {
		t.Fatalf("just ready: %+v", a)
	}
	since := f.roomRow().ReadySince
	if since == nil {
		t.Fatal("the pass did not keep since when")
	}
	// A move on does not begin the hour anew.
	f.status("IMPLEMENTING")
	f.svc.Pass(bg)
	if got := f.roomRow().ReadySince; got == nil || !got.Equal(*since) {
		t.Fatalf("ready since %v, then %v", since, got)
	}
	f.readySince(ago(59 * time.Minute))
	if a, ok := f.passed(l); !ok || a.State != desk.Running {
		t.Fatalf("within the hour: %+v", a)
	}
	f.readySince(ago(61 * time.Minute))
	if a, ok := f.passed(l); ok {
		t.Fatalf("after the hour: %+v", a)
	}
	if r := f.roomRow(); r.LastDemandAt != nil || r.SessionID == nil || *r.SessionID != "its-session" {
		t.Fatalf("the room is %+v", r)
	}
	list := f.must(200, "GET", "/projects/p-alpha/refinements", f.admin, nil)["refinements"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["runtimeStatus"] != "STOPPED" || list[0].(map[string]any)["agentId"] != nil {
		t.Fatalf("the rooms are %v", list)
	}
	if a, ok := f.passed(l); ok {
		t.Fatalf("it came back by itself: %+v", a)
	}
}

// Rooms that are there when this goes live have no ready_since, however long
// their items are ready: each has its hour from the first pass.
func TestARoomFromBeforeHasItsHourFromTheFirstPass(t *testing.T) {
	for _, status := range []string{"READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED"} {
		f, l := aRoom(t, status, 3*time.Hour)
		f.readySince(nil)
		f.sql("update entity set updated_at = now() - interval '9 days'")
		if a, ok := f.passed(l); !ok || a.State != desk.Running {
			t.Fatalf("%s: %+v", status, a)
		}
		if s := f.roomRow().ReadySince; s == nil || time.Since(*s) > time.Minute {
			t.Fatalf("%s since %v", status, s)
		}
	}
}

func TestAnAgentThatIsNotDoneIsNotRemoved(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 6*time.Hour)
	f.readySince(ago(2 * time.Hour))
	kept := func(why string) {
		t.Helper()
		if a, ok := f.passed(l); !ok || a.State != desk.Running {
			t.Fatalf("%s: %+v", why, a)
		}
	}
	l.activity, l.idle = "BUSY", nil
	kept("a turn runs")
	l.activity, l.idle = "BUSY", ago(5*time.Hour)
	kept("background work")
	l.activity, l.idle = "WAITING", nil
	kept("it asks in the middle of a turn")
	l.activity, l.idle, l.unheard = "IDLE", ago(5*time.Hour), true
	kept("an unheard message")
	// A turn just ended: whoever reads the answer is not cut off.
	l.activity, l.unheard, l.idle = "WAITING", false, ago(9*time.Minute)
	kept("between two turns")
	l.idle = ago(11 * time.Minute)
	if a, ok := f.passed(l); ok {
		t.Fatalf("done: %+v", a)
	}
}

// The agent of a room whose container was replaced is idle and does not say since when.
func TestAReplacedContainerDoesNotKeepARoomsAgent(t *testing.T) {
	for name, c := range map[string]struct {
		ready, asked, active time.Duration
		kept                 bool
	}{
		"past its hour":                         {61 * time.Minute, 3 * time.Hour, 50 * time.Minute, false},
		"within its hour":                       {59 * time.Minute, 3 * time.Hour, 50 * time.Minute, true},
		"past its hour, a turn just ended":      {61 * time.Minute, 3 * time.Hour, 5 * time.Minute, true},
		"past its hour, opened just now":        {61 * time.Minute, time.Minute, 3 * time.Hour, true},
		"opened after its hour, within another": {5 * time.Hour, 2 * time.Hour, 59 * time.Minute, true},
		"opened after its hour, past another":   {5 * time.Hour, 2 * time.Hour, 61 * time.Minute, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := aRoom(t, "READY_FOR_DEV", c.active)
			f.readySince(ago(time.Minute))
			f.replaced(l)
			f.sql("update refinement set last_demand_at = $1", ago(c.asked))
			f.readySince(ago(c.ready))
			if a, ok := f.passed(l); ok != c.kept {
				t.Fatalf("kept %v: %+v", ok, a)
			}
			if !c.kept {
				return
			}
			// It may ask something in its turn: that is no idle agent.
			l.activity = "WAITING"
			f.sql("update refinement set last_demand_at = now() - interval '3 hours'")
			f.readySince(ago(5 * time.Hour))
			f.sql("update runner_agent set last_active_at = now() - interval '9 hours'")
			if a, ok := f.passed(l); !ok || a.State != desk.Running {
				t.Fatalf("it asks: %+v", a)
			}
		})
	}
}

func TestARoomOpenedJustBeforeItsHourIsNotCutOff(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 9*time.Minute)
	f.readySince(ago(61 * time.Minute))
	l.idle = ago(3 * time.Hour)
	if a, ok := f.passed(l); !ok || a.State != desk.Running {
		t.Fatalf("%+v", a)
	}
	f.sql("update refinement set last_demand_at = $1", ago(11*time.Minute))
	if a, ok := f.passed(l); ok {
		t.Fatalf("%+v", a)
	}
}

// A room long stopped when its hour ends is started once more only to hear a message.
func TestAStoppedRoomHearsItsMessageFirst(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 9*time.Hour)
	if a, ok := f.passed(l); !ok || a.State != desk.Stopped {
		t.Fatalf("idle for nine hours: %+v", a)
	}
	f.readySince(ago(2 * time.Hour))
	l.unheard = true
	if a, ok := f.passed(l); !ok || a.State != desk.Running {
		t.Fatalf("%+v", a)
	}
	l.unheard = false
	if a, ok := f.passed(l); ok {
		t.Fatalf("%+v", a)
	}
}

// A room that was stopped by hand stays stopped; its message is not lost.
func TestAStoppedRoomWithAnUnheardMessageIsKept(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", time.Hour)
	f.readySince(ago(2 * time.Hour))
	l.unheard = true
	f.must(200, "POST", "/refinements/alpha-7/stop", f.admin, nil)
	if a, ok := f.passed(l); !ok || a.State != desk.Stopped {
		t.Fatalf("%+v %v", a, ok)
	}
	l.unheard = false
	if a, ok := f.passed(l); ok {
		t.Fatalf("%+v", a)
	}
}

func TestNoRoomsAgentIsRemovedUnread(t *testing.T) {
	r := &unread{live: &live{}}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.room("e-1", 7, "READY_FOR_DEV")
	f.svc.Pass(bg)
	f.readySince(ago(2 * time.Hour))
	f.sql("update refinement set last_demand_at = $1", ago(3*time.Hour))
	r.idle, r.readErr = ago(2*time.Hour), errors.New("not reachable")
	_, before := r.last()
	f.svc.Pass(bg)
	if got, n := r.last(); n != before || f.roomRow().LastDemandAt == nil {
		t.Fatalf("stated %+v", got)
	}
	// Read, but the statement does not arrive: it is made again.
	r.readErr = nil
	r.set(errors.New("not reachable"))
	f.svc.Pass(bg)
	if f.roomRow().LastDemandAt == nil {
		t.Fatal("forgotten though the agent is still there")
	}
	r.set(nil)
	if a, ok := f.passed(r.live); ok {
		t.Fatalf("%+v", a)
	}
}

func TestMovingAnItemBack(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 30*time.Minute)
	f.readySince(ago(50 * time.Minute))
	f.status("REFINED")
	if a, ok := f.passed(l); !ok || a.State != desk.Running || f.roomRow().ReadySince != nil {
		t.Fatalf("back within the hour: %+v %+v", a, f.roomRow())
	}
	f.status("READY_FOR_DEV")
	f.svc.Pass(bg)
	if s := f.roomRow().ReadySince; s == nil || time.Since(*s) > time.Minute {
		t.Fatalf("ready again since %v", s)
	}
	f.readySince(ago(61 * time.Minute))
	if a, ok := f.passed(l); ok {
		t.Fatalf("after the hour: %+v", a)
	}
	// Back later, it gets an agent when somebody opens the room.
	f.status("REPORTED")
	if a, ok := f.passed(l); ok {
		t.Fatalf("it got one by itself: %+v", a)
	}
	f.ask()
	if a, ok := f.agentOf(l); !ok || a.State != desk.Running || a.SessionID != "its-session" {
		t.Fatalf("opened: %+v", a)
	}
}

func TestARoomOpenedAfterItsHour(t *testing.T) {
	f, l := aRoom(t, "IMPLEMENTING", 3*time.Hour)
	f.readySince(ago(5 * time.Hour))
	if a, ok := f.passed(l); ok {
		t.Fatalf("%+v", a)
	}
	f.ask()
	if a, ok := f.agentOf(l); !ok || a.State != desk.Running || a.SessionID != "its-session" {
		t.Fatalf("opened: %+v", a)
	}
	for _, c := range []struct {
		asked, idle time.Duration
		there       bool
	}{{59 * time.Minute, 2 * time.Hour, true}, {2 * time.Hour, 59 * time.Minute, true}, {2 * time.Hour, 61 * time.Minute, false}} {
		f.sql("update refinement set last_demand_at = $1", ago(c.asked))
		l.idle = ago(c.idle)
		if a, ok := f.passed(l); ok != c.there {
			t.Fatalf("%+v: %+v", c, a)
		}
	}
}

// The desk of a project that wants it only for its room keeps running while
// the room's agent works, and stops with it.
func TestADeskOnDemandFollowsItsRoom(t *testing.T) {
	f, l := aRoom(t, "READY_FOR_DEV", 6*time.Hour)
	f.sql("update project set front_desk_lifecycle = 'ON_DEMAND', delivery_enabled = false")
	f.readySince(ago(2 * time.Hour))
	l.activity, l.idle = "BUSY", nil
	f.svc.Pass(bg)
	if got, _ := l.last(); got[roomName].State != desk.Running || f.desired() != desk.Running {
		t.Fatalf("%+v", got)
	}
	l.activity, l.idle = "IDLE", ago(11*time.Minute)
	f.svc.Pass(bg)
	if got, _ := l.last(); len(got) != 0 || f.desired() != desk.Stopped {
		t.Fatalf("%s: %+v", f.desired(), got)
	}
}
