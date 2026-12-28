package work_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// clock is a settable clock for the deps.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// The agent session's waits (Java AgentWaiting.report): a wait that stays
// past the debounce reads as a block, a named one as what it waits on; an
// old frame or a status that starts no phase changes nothing.
func TestTheAgentsWaits(t *testing.T) {
	f, ws, _ := dispatching(t)
	clk := &clock{now: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	f.env.Deps.Now = clk.Now
	system := f.env.Idp.Mint(t, "qits:system")
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.set(id, "status", "IMPLEMENTING")
	path := "/work/" + q + "/agent-waiting"

	f.refused(400, "waiting is required: true or false.", "POST", path, system, map[string]any{"cause": "x"})
	f.refused(400, "an agent-waiting report must be a JSON object", "POST", path, system, "yes")
	f.refused(404, "Entity not found: nope-9", "POST", "/work/nope-9/agent-waiting", system, map[string]any{"waiting": true})
	if code, _ := f.call("POST", path, f.admin, map[string]any{"waiting": true}); code != 403 {
		t.Fatalf("a person: %d", code)
	}

	signals := len(ws.Signals())
	f.must(204, "POST", path, system, map[string]any{"waiting": true, "cause": " Notification ", "sessionId": "s1"})
	if s := f.must(200, "GET", "/work/"+q, f.admin, nil); s["blocked"] != false || f.row(id, "agent_waiting_cause") != "Notification" {
		t.Fatalf("within the debounce: %v", s)
	}
	clk.add(61 * time.Second)
	if s := f.must(200, "GET", "/work/"+q, f.admin, nil); s["blocked"] != true || s["blockSource"] != "AGENT_WAITING" {
		t.Fatalf("past the debounce: %v", s)
	}
	// The sweep announces the wait that crossed the debounce.
	svc := work.Service{D: f.env.Deps}
	n, next := svc.SweepWaiting(context.Background(), time.Time{}, clk.Now())
	if n != 1 || !next.Equal(clk.Now()) || len(ws.Signals()) <= signals {
		t.Fatalf("sweep: %d %v", n, next)
	}
	if n, again := svc.SweepWaiting(context.Background(), next, next); n != 0 || !again.Equal(next) {
		t.Fatalf("an empty window: %d", n)
	}
	// A frame older than the row's activity is ignored.
	old := clk.Now().Add(-time.Hour).UnixMilli()
	f.must(204, "POST", path, system, map[string]any{"waiting": false, "at": old})
	if f.must(200, "GET", "/work/"+q, f.admin, nil)["blocked"] != true {
		t.Fatal("an old frame cleared the wait")
	}
	// A frame from the future counts as now; waiting=false clears it.
	f.must(204, "POST", path, system, map[string]any{"waiting": false, "at": clk.Now().Add(time.Hour).UnixMilli()})
	if s := f.must(200, "GET", "/work/"+q, f.admin, nil); s["blocked"] != false || f.row(id, "agent_waiting_since") != nil {
		t.Fatalf("cleared: %v", s)
	}
	// A declared wait with no label reads "a declared wait".
	f.must(204, "POST", path, system, map[string]any{"waiting": true, "cause": "Wait"})
	if f.row(id, "agent_waiting_on") != "a declared wait" {
		t.Fatalf("declared: %v", f.row(id, "agent_waiting_on"))
	}
	f.must(204, "POST", path, system, map[string]any{"waiting": true, "cause": "Wait", "waitingOn": "release-request 42"})
	clk.add(2 * time.Minute)
	if s := f.must(200, "GET", "/work/"+q, f.admin, nil); s["blocked"] != false || s["waitingOn"] != "release-request 42" {
		t.Fatalf("named: %v", s)
	}
	// At a status with no phase a named wait is only a label; an unnamed
	// one is ignored.
	f.set(id, "status", "REFINED")
	f.must(204, "POST", path, system, map[string]any{"waiting": true, "waitingOn": "a person"})
	if f.row(id, "agent_waiting_on") != "a person" || f.row(id, "agent_waiting_since") != nil {
		t.Fatalf("label: %v %v", f.row(id, "agent_waiting_on"), f.row(id, "agent_waiting_since"))
	}
	f.must(204, "POST", path, system, map[string]any{"waiting": true, "cause": "x"})
	if f.row(id, "agent_waiting_on") != "a person" {
		t.Fatalf("ignored: %v", f.row(id, "agent_waiting_on"))
	}
	f.set(id, "status", "DONE")
	f.must(204, "POST", path, system, map[string]any{"waiting": false})
	if f.row(id, "agent_waiting_on") != "a person" {
		t.Fatal("a closed item took a frame")
	}
}

// The sweep runs until its context ends, and a database it cannot read
// costs a log line.
func TestTheWaitSweepKeepsGoing(t *testing.T) {
	f, _, _ := dispatching(t)
	svc := work.Service{D: f.env.Deps}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	svc.KeepSweepingWaits(ctx, 5*time.Millisecond)
	f.env.Deps.DB.Close()
	last := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if n, next := svc.SweepWaiting(context.Background(), last, time.Now()); n != 0 || !next.Equal(last) {
		t.Fatalf("no database: %d %v", n, next)
	}
}
