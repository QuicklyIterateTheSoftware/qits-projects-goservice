package desktriggers_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// slotted is a fixture whose project qits has a dispatch, one running
// VERIFIED item (qits-5, its agent holding a workspace) and room for
// one more.
func slotted(t *testing.T) (*fixture, *testkit.Workspaces, *testkit.Leases) {
	f := setup(t)
	f.project("p1", "qits")
	f.item("e-run", 5, "VERIFIED", false)
	f.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at, snapshot) values
		('a1', 'TICKET', 'e-run', 'e-run', 'UPDATE', 'dana', $1, '{"status":"VERIFIED"}'),
		('a2', 'TICKET', 'e-run', 'e-run', 'UPDATE', 'dana', $2, '{"status":"VERIFIED"}'),
		('a3', 'TICKET', 'e-run', 'e-run', 'UPDATE', 'dana', $3, '{"status":"IMPLEMENTING"}')`,
		f.now.Add(-30*time.Minute), f.now.Add(-time.Hour-5*time.Minute), f.now.Add(-2*time.Hour))
	ws := f.env.Deps.Workspaces.(*testkit.Workspaces)
	held, run := "HELD", "e-run"
	ws.Agents = []workspaces.Agent{{AgentID: "agent-run", Item: run, Slot: &held}}
	f.env.Deps.Dispatch = ws
	room := &testkit.Leases{Room: &systemleases.Capacity{Grantable: 1}}
	f.env.Deps.Capacity = room
	return f, ws, room
}

// item makes a ticket of p1 with an assignee.
func (f *fixture) item(id string, number int64, status string, blocked bool) {
	f.t.Helper()
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, assignee, blocked,
		created_at, updated_at) values ($1, 'p1', 'TICKET', $2, 'T', $1, 'p1', $3, 'bot', $4, now(), now())`,
		id, number, status, blocked)
}

// capacity-opened: an agent that is done, or removed for a reason that
// frees its slot, raises a line when the project then has room and
// nothing waits (Java CapacityOpenedSource.qualify).
func TestCapacityOpened(t *testing.T) {
	f, _, room := slotted(t)
	f.item("e-1", 4, "IMPLEMENTING", false)
	f.item("e-2", 6, "DROPPED", false)
	f.item("e-3", 7, "IMPLEMENTING", true)
	f.exec(`update entity set assignee = null where id = 'e-3'`)
	f.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at, snapshot) values
		('d1', 'TICKET', 'e-2', 'e-2', 'UPDATE', 'erin', now(), '{"status":"DROPPED"}')`)
	left := func(agent, work, reason, by string) map[string]any {
		return map[string]any{"agentId": agent, "workId": work, "reason": reason, "discardedBy": by}
	}
	f.on("AgentObsolete", left("agent-0123456789", "e-1", "", ""))
	f.on("AgentObsolete", left("agent-0123456789", "e-1", "", "")) // once an agent
	f.on("AgentObsolete", left("agent-b", "e-2", "", ""))
	f.on("AgentRemoved", left("agent-c", "e-1", "DISCARDED", "frank"))
	f.on("AgentRemoved", left("agent-d", "e-1", "IDLE", "")) // frees nothing
	f.item("e-5", 9, "IMPLEMENTING", false)
	f.exec(`update entity set assignee = null where id = 'e-5'`)
	f.on("AgentRemoved", left("agent-l", "e-5", "DISCARDED", "frank"))    // taken off its item already
	f.on("AgentRemoved", left("agent-m", "e-5", "UNKNOWN_TO_DAEMON", "")) // nobody's item
	f.on("AgentObsolete", left("agent-e", "e-3", "", ""))                 // blocked
	f.on("AgentObsolete", left("agent-f", "unknown", "", ""))             // no item
	f.on("AgentObsolete", left("", "e-1", "", ""))                        // no agent
	other := f.frame("AgentObsolete", left("agent-g", "e-1", "", ""))
	other.Publisher = "someone"
	if err := f.s.OnFrame(bg, other); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(f.said("p1"), "\n")
	want := "capacity-opened qits-4 (its agent is done; running 1, free 1 of 2) agent agent-01 agent-0123456789\n" +
		"capacity-opened qits-4 (its agent was removed (DISCARDED); running 1, free 1 of 2) frank agent-c\n" +
		"capacity-opened qits-6 (its agent is done; running 1, free 1 of 2) erin agent-b\n" +
		"capacity-opened qits-9 (its agent was removed (DISCARDED); running 1, free 1 of 2) frank agent-l"
	if got != want || !strings.Contains(f.log.String(), `not by qits-workspaces`) {
		t.Fatal(got)
	}
	// No room, room unknown, an item waiting, delivery off: no line.
	room.Room.Grantable = 0
	f.on("AgentObsolete", left("agent-h", "e-1", "", ""))
	room.Room = nil
	f.on("AgentObsolete", left("agent-i", "e-1", "", ""))
	room.Room = &systemleases.Capacity{Grantable: 1}
	f.item("e-4", 8, "IMPLEMENTING", false)
	queued, wait := "QUEUED", "e-4"
	ws := f.env.Deps.Workspaces.(*testkit.Workspaces)
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-w", Item: wait, Slot: &queued})
	f.on("AgentObsolete", left("agent-j", "e-1", "", ""))
	ws.Agents = ws.Agents[:1]
	f.exec("update project set delivery_enabled = false where id = 'p1'")
	f.on("AgentObsolete", left("agent-k", "e-1", "", ""))
	if n := len(f.said("p1")); n != 4 {
		t.Fatal(f.said("p1"))
	}
}

// Its lines drop once the slots are known and closed; an unknown reading
// keeps them. The Slots section ends the message (Java
// VerifiedSlotHolders.section).
func TestASlotThatClosesAgain(t *testing.T) {
	f, _, room := slotted(t)
	f.item("e-1", 4, "IMPLEMENTING", false)
	f.on("AgentObsolete", map[string]any{"agentId": "agent-1", "workId": "e-1"})
	w := f.only("p1")
	room.Room = nil
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 503}
	f.pass(time.Minute)
	if len(f.lines(w.ID)) != 1 {
		t.Fatal("an unknown reading keeps the line")
	}
	room.Room = &systemleases.Capacity{Grantable: 1}
	f.pass(14 * time.Minute)
	got := text(f.window(w.ID).Message)
	if !strings.HasSuffix(got, "A slot opened. Your brief says what may get an agent of its own:\n- qits-4 (its agent is done; running 1, free 1 of 2)\n\n"+
		"Slots: running 1, free 1 of 2, 1 VERIFIED waiting to ship\n- qits-5 (VERIFIED 1h 20m)") {
		t.Fatal(got)
	}
	room.Room.Grantable = 0
	f.pass(time.Minute)
	if got := f.window(w.ID); len(f.lines(w.ID)) != 0 || got.State != "REDUNDANT" {
		t.Fatalf("%+v", got)
	}
}

// The Slots section's other forms, and when it is left out.
func TestTheSlotsSection(t *testing.T) {
	f, ws, room := slotted(t)
	f.item("e-4", 8, "IMPLEMENTING", false)
	queued, wait := "QUEUED", "e-4"
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-w", Item: wait, Slot: &queued})
	room.Room = nil
	section := func() string {
		f.t.Helper()
		f.on("EntityTransitioned", verified("p1", 9, "Fix", "dana"))
		w := f.windows("p1")[0]
		f.pass(15 * time.Minute)
		m := text(f.window(w.ID).Message)
		f.exec("delete from desk_trigger_event")
		f.exec("delete from desk_trigger_window")
		if i := strings.Index(m, "Slots: "); i >= 0 {
			return m[i:]
		}
		return ""
	}
	if got := section(); got != "Slots: running 1 (the targets' workspace capacity could not be read), 1 waiting for a"+
		" workspace, 1 VERIFIED waiting to ship\n- qits-5 (VERIFIED 1h 20m)" {
		t.Fatal(got)
	}
	ws.Agents = ws.Agents[1:]
	if got := section(); got != "Slots: running 0 (the targets' workspace capacity could not be read), 1 waiting for a workspace" {
		t.Fatal(got)
	}
	f.env.Deps.Dispatch = nil
	if got := section(); got != "" || !strings.Contains(f.log.String(), "no dispatch to read") {
		t.Fatal(got)
	}
	f.env.Deps.Dispatch = ws
	f.exec("update project set delivery_enabled = false where id = 'p1'")
	f.on("DeskWaitClosed", map[string]any{"waitId": "w1", "projectId": "p1", "label": "l", "state": "MATCHED"})
	f.pass(15 * time.Minute)
	if m := text(f.windows("p1")[0].Message); strings.Contains(m, "Slots:") {
		t.Fatal(m)
	}
}

// qits-5423: with the queue on, no desk is told to fill a slot.
func TestTheQueueFillsTheSlots(t *testing.T) {
	f, _, _ := slotted(t)
	f.item("e-1", 4, "IMPLEMENTING", false)
	f.exec("insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('ON', 10, 5, 1, 'x', 'x', now())")
	f.on("AgentObsolete", map[string]any{"agentId": "agent-1", "workId": "e-1"})
	if got := f.windows("p1"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := f.s.Slots("p1"); got != "" {
		t.Fatal(got)
	}
}

// The reading's failures leave the section out with a warning.
func TestASlotsReadingThatFails(t *testing.T) {
	f, _, _ := slotted(t)
	wy := ids.New().String()
	if got := f.s.Slots(ids.New().String()); got != "" || !strings.Contains(f.log.String(), "it or its project could not be read") {
		t.Fatal(got)
	}
	f.exec(`insert into desk_trigger_window (id, project_id, state, opened_at) values ($1, 'p1', 'OPEN', now())`, wy)
	f.exec(`update audit_entry set snapshot = 'not json'`)
	f.env.Deps.Workspaces.(*testkit.Workspaces).Agents = nil
	if got := f.s.Slots(wy); got != "Slots: running 0, free 1 of 1" {
		t.Fatal(got)
	}
	f.env.Deps.Capacity = &testkit.Leases{Err: errors.New("down")}
	if got := f.s.Slots(wy); got != "Slots: running 0 (the targets' workspace capacity could not be read)" {
		t.Fatal(got)
	}
}

// The section breaks the targets' WORKSPACE leases down as the dispatch
// refusal does (qits-4235): an item-less agent and a lease nobody here
// knows are other, a yielded agent on a blocked item is yielded.
func TestTheSlotsSectionBreaksTheLeasesDown(t *testing.T) {
	f, ws, room := slotted(t)
	wy := ids.New().String()
	f.exec(`insert into desk_trigger_window (id, project_id, state, opened_at) values ($1, 'p1', 'OPEN', now())`, wy)
	f.exec(`update entity set status = 'IMPLEMENTING' where id = 'e-run'`)
	room.Room = &systemleases.Capacity{Held: 3}
	held := "HELD"
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-loose", Slot: &held})
	if got := f.s.Slots(wy); got != "Slots: running 1, other 2, free 0 of 3" {
		t.Fatal(got)
	}
	f.item("e-ask", 6, "IMPLEMENTING", true)
	ask, yielded := "e-ask", "YIELDED"
	ws.Agents = append(ws.Agents, workspaces.Agent{AgentID: "agent-ask", Item: ask, Slot: &held, RunState: &yielded})
	if got := f.s.Slots(wy); got != "Slots: running 1, yielded 1, other 1, free 0 of 3" {
		t.Fatal(got)
	}
}

func TestHuman(t *testing.T) {
	for d, want := range map[time.Duration]string{-time.Minute: "0m", 59 * time.Minute: "59m", 61 * time.Minute: "1h 1m"} {
		if got := desktriggers.Human(d); got != want {
			t.Error(d, got)
		}
	}
}
