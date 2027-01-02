package work_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// queued is the queue with a fake qits-workspaces beside it.
type queued struct {
	*orphanage
	w    *testkit.Workers
	room *testkit.Leases
	// dead: the running workers show no sign of life.
	dead bool
}

func queue(t *testing.T, mode apigen.WorkQueueMode) *queued {
	o := orphans(t)
	u := &queued{orphanage: o, w: &testkit.Workers{Holders: o.h, Now: o.env.Deps.Now}, room: &testkit.Leases{}}
	u.capacity(3)
	t.Cleanup(work.SetNewFor(0))
	o.env.Deps.Workers, o.env.Deps.Capacity = u.w, u.room
	if mode != apigen.WorkQueueModeOff {
		u.sets(m{"mode": mode.String()})
	}
	return u
}

// sets changes the queue's settings; the page as answered.
func (u *queued) sets(change m) map[string]any {
	u.t.Helper()
	return u.must(200, "PATCH", "/work/queue", u.admin, change)
}

func (u *queued) capacity(grantable int) {
	u.room.Room = &systemleases.Capacity{Grantable: grantable, Targets: []systemleases.TargetCapacity{{Name: "ws", Grantable: grantable}}}
}

func (u *queued) pass() {
	u.t.Helper()
	u.after(30 * time.Second)
	now := u.env.Deps.Now()
	for i := range 20 {
		u.w.Change(fmt.Sprintf("worker-%d", i), func(x *workspaces.Worker) {
			if x.State == workspaces.WorkerWorking && !u.dead {
				x.LastActivityAt = &now
			}
		})
	}
	if err := (work.Service{D: u.env.Deps}).PassQueue(context.Background()); err != nil {
		u.t.Fatal(err)
	}
}

// runs lets every worker that has not run yet run.
func (u *queued) runs() {
	now := u.env.Deps.Now()
	for i := range 20 {
		u.w.Change(fmt.Sprintf("worker-%d", i), func(x *workspaces.Worker) {
			if x.State == workspaces.WorkerStarted {
				x.State, x.RunState, x.WorkingAt = workspaces.WorkerWorking, "RUNNING", &now
			}
		})
	}
}

// tickets files n tickets of the project; their qualified ids.
func (u *queued) tickets(project string, n int) []string {
	out := make([]string, n)
	for i := range out {
		u.after(time.Second)
		out[i] = u.item(project, fmt.Sprintf("%s number %d", project, i), "")
	}
	return out
}

// moved writes the status of the items directly.
func (u *queued) moved(status string, items ...string) {
	u.t.Helper()
	for _, q := range items {
		u.set(u.idOf(map[string]any{"qualifiedId": q}), "status", status)
	}
}

// held says how many open items each worker has, such as "worker-1:10".
func (u *queued) held() string {
	u.t.Helper()
	var s string
	if err := u.env.Deps.DB.QueryRow(context.Background(), `select coalesce(string_agg(assignee || ':' || n, ' ' order by assignee), '') from (
		select assignee, count(*) as n from entity where assignee is not null and archetype in ('EPIC', 'TICKET')
			and status not in ('VERIFIED', 'DONE', 'DROPPED') group by assignee) x`).Scan(&s); err != nil {
		u.t.Fatal(err)
	}
	return s
}

func (u *queued) page() map[string]any {
	u.t.Helper()
	return u.must(200, "GET", "/work/queue", u.admin, nil)
}

func (u *queued) note() string { return str(u.page(), "note") }

// named are the qualified ids of a list of the page.
func (u *queued) named(list string) string {
	var out []string
	for _, e := range u.page()[list].([]any) {
		out = append(out, str(e.(map[string]any), "qualifiedId"))
	}
	return strings.Join(out, " ")
}

func (u *queued) hand(q, worker string) {
	u.t.Helper()
	u.must(200, "PATCH", "/work/"+q+overwrite, u.admin, m{"assigneeType": "AGENT", "assigneeId": testkit.HolderID(worker)})
}

// ends is the end of a worker: qits-workspaces has it ENDED, and its event comes.
func (u *queued) ends(worker, left string) {
	u.t.Helper()
	u.w.Change(worker, func(x *workspaces.Worker) { x.State, x.LeftOver = workspaces.WorkerEnded, left })
	u.removed(worker, "DISCARDED")
}

var noSpace = &workspaces.WorkerRefused{Status: 409, Code: workspaces.NoSpace, Message: "ws has 2 GB free, a worker takes 6 GB."}

// A worker gets ten at once, of every project. The next one comes when five are
// left in work and gets ten too, so there are fifteen at most (the owner's rule of
// 2026-12-27).
func TestTheQueueWorksInBatches(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	a, b := u.tickets("alpha", 7), u.tickets("beta", 25)
	u.env.Bus.Reset()
	u.pass()
	want(t, u.held(), "worker-1:10")
	want(t, u.holderOf(a[0])+u.holderOf(b[2]), "worker-1worker-1")
	want(t, u.named("next"), strings.Join(b[3:], " "))
	want(t, u.page()["open"].(float64), 10)
	want(t, u.note(), "10 items are in work. The next worker comes when 5 or fewer are.")
	got := u.assigned()
	want(t, len(got), 10)
	if got[0]["assigneeId"] != testkit.HolderID("worker-1") || got[0]["claimed"] != true || got[0]["changedBy"] != "qits-projects" {
		t.Fatal(got[0])
	}
	u.runs()
	u.moved("VERIFIED", a[:3]...)
	u.moved("DONE", a[3])
	for range 3 {
		u.pass()
	}
	want(t, u.held(), "worker-1:6")
	want(t, u.note(), "6 items are in work. The next worker comes when 5 or fewer are.")
	n, prompts, _ := u.w.Asked()
	want(t, n, 1)
	want(t, prompts[0], config.DefaultWorkers.Prompt)

	u.moved("VERIFIED", a[4])
	for range 3 {
		u.pass()
		u.runs()
	}
	want(t, u.held(), "worker-1:5 worker-2:10")
	want(t, u.note(), "15 items are in work. The next worker comes when 5 or fewer are.")
	u.moved("VERIFIED", append(a[5:], b[:3]...)...)
	u.moved("VERIFIED", b[3:7]...)
	u.pass()
	u.ends("worker-1", "")
	want(t, u.held(), "worker-2:6")
	u.moved("VERIFIED", b[7])
	u.pass()
	want(t, u.held(), "worker-2:5 worker-3:10")
	// Nothing waits that the number holds back, so nothing is said.
	u.moved("DONE", b[23:]...)
	u.pass()
	want(t, u.note(), "")
}

// A worker with a place gets the next items whatever the number in work: one made
// by hand its ten at once, and one that gave an item back another one for it.
func TestAWorkerIsFilledAtAnyNumber(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	q := u.tickets("alpha", 24)
	u.pass()
	u.made("by hand")
	u.pass()
	want(t, u.held(), "worker-1:10 worker-2:10")
	u.runs()
	u.moved("VERIFIED", q[:8]...)
	u.give(q[8], nil)
	u.pass()
	want(t, u.held(), "worker-1:2 worker-2:10")
	want(t, u.holderOf(q[20]), "worker-1") // not the one it gave back
	want(t, u.holderOf(q[8]), "")
	want(t, u.named("next"), strings.Join(append([]string{q[8]}, q[21:]...), " "))
	n, _, _ := u.w.Asked()
	want(t, n, 2)
}

// The epic's examples: A has finished nine of its ten and got nine more by hand,
// so ten are open and nobody else gets anything (criterion 4).
func TestByHandAWorkerGetsMoreThanItsTen(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	first := u.tickets("alpha", 10)
	u.pass()
	u.runs()
	u.moved("VERIFIED", first[:9]...)
	more := u.tickets("beta", 12)
	for _, q := range more[:9] {
		u.hand(q, "worker-1")
	}
	u.pass()
	want(t, u.held(), "worker-1:10")
	u.hand(more[9], "worker-1")
	u.pass()
	want(t, u.held(), "worker-1:11")
	want(t, u.named("next"), more[10]+" "+more[11])
}

// The order: returned ones, bugs, priority, the oldest; and what never comes.
func TestWhatTheQueueGivesOut(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeDry)
	id := func(q string) string { return u.idOf(map[string]any{"qualifiedId": q}) }
	old := u.item("alpha", "An old bug", "")
	u.after(time.Minute)
	young := u.item("beta", "An urgent bug", "")
	u.set(id(young), "priority", 5)
	epic := str(u.epic("alpha", "An epic"), "qualifiedId")
	u.set(id(epic), "priority", 9)
	u.child(epic, "Its feature", nil)
	back := str(u.epic("beta", "A returned epic"), "qualifiedId")
	u.set(id(back), "returned_at", u.now)

	person, adhoc, developer := u.item("alpha", "Of a person", ""), u.item("alpha", "Of an ad-hoc agent", ""), u.item("alpha", "Of developer", "")
	u.h.AddAgent(workspaces.LiveAgent{Name: "developer", Kind: workspaces.KindStanding})
	u.h.AddAgent(workspaces.LiveAgent{Name: "adhoc-jade", Kind: "ADHOC"})
	u.store(id(person), "dana", "USER", testkit.HolderID("dana"))
	u.store(id(adhoc), "adhoc-jade", "AGENT", testkit.HolderID("adhoc-jade"))
	u.store(id(developer), "developer", "AGENT", testkit.HolderID("developer"))
	blocked, reserved, waits, refined := u.item("alpha", "Blocked", ""), u.item("alpha", "Reserved", ""), u.item("alpha", "Waits", ""), u.item("alpha", "Refined", "")
	u.set(id(blocked), "blocked", true)
	u.must(200, "PATCH", "/work/"+reserved, u.admin, m{"tags": []string{"RESERVED_FOR_HUMAN"}})
	u.must(200, "PATCH", "/work/"+waits, u.admin, m{"needs": []m{{"item": old, "status": "DONE"}}})
	u.moved("REFINED", refined)
	room, own := u.item("alpha", "In a room", ""), u.item("alpha", "Has its own agent", "")
	if _, err := u.env.Deps.DB.Exec(t.Context(), `insert into refinement (entity_id, project_id, repository_id, label, created_at)
		values ($1, 'p-alpha', 'repo-a', 'refining-x', now())`, id(room)); err != nil {
		t.Fatal(err)
	}
	u.h.AddAgent(workspaces.LiveAgent{EntityID: own, Kind: workspaces.KindWork})

	u.env.Bus.Reset()
	u.pass()
	var said []string
	page := u.page()
	for _, a := range page["actions"].([]any) {
		said = append(said, str(a.(map[string]any), "text"))
	}
	want(t, strings.Join(said, "\n"), "A new worker is created: 1 item is in work, and no worker has a free place.\n"+
		back+" (A returned epic) is assigned to the new worker.\n"+young+" (An urgent bug) is assigned to the new worker.\n"+
		old+" (An old bug) is assigned to the new worker.\n"+epic+" (An epic) is assigned to the new worker.")
	want(t, u.named("heldUp"), room+" "+own)
	// developer's item counts, the others' do not.
	want(t, u.named("items"), strings.Join([]string{developer, back, young, old, epic}, " "))

	// The dry mode did nothing of it.
	want(t, str(page, "mode"), "DRY")
	want(t, u.held(), "adhoc-jade:1 dana:1 developer:1")
	n, _, _ := u.w.Asked()
	want(t, n, 0)
	want(t, len(u.env.Bus.Snapshot()), 0)
}

// Off, there is no pass, and the page says so.
func TestTheQueueIsOff(t *testing.T) {
	for _, turned := range []bool{false, true} {
		u := queue(t, apigen.WorkQueueModeOff)
		if turned {
			u.sets(m{"mode": "ON"})
			u.sets(m{"mode": "OFF"})
		}
		u.tickets("alpha", 2)
		u.pass()
		want(t, u.held(), "")
		page := u.page()
		want(t, str(page, "mode"), "OFF")
		want(t, page["passedAt"], nil)
		want(t, len(page["next"].([]any)), 0)
		n, _, _ := u.w.Asked()
		want(t, n, 0)
	}
}

// The first status and the prompt are those of project.yml, the numbers are set by
// hand and count from the next pass on; a lower one takes nothing away.
func TestTheQueuesSettings(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.exec(`update work_queue set settings = '{"startAt": "READY_FOR_DEV", "prompt": "Go."}'`)
	u.sets(m{"perWorker": 3, "targetPerWorker": 3, "newWorkerAt": 0})
	q := u.tickets("alpha", 12)
	u.moved("READY_FOR_DEV", q[1:]...)
	u.pass()
	want(t, u.held(), "worker-1:3")
	n, prompts, _ := u.w.Asked()
	want(t, n, 1)
	want(t, prompts[0], "Go.")
	u.sets(m{"perWorker": 6})
	u.pass()
	want(t, u.held(), "worker-1:6")
	u.sets(m{"perWorker": 2})
	u.pass()
	want(t, u.held(), "worker-1:6")
	u.runs()
	u.sets(m{"perWorker": 7, "newWorkerAt": 6})
	u.sets(m{"perWorker": 8})
	u.moved("VERIFIED", q[1])
	u.pass()
	want(t, u.held(), "worker-1:7")
	u.moved("VERIFIED", q[2])
	u.pass()
	want(t, u.held(), "worker-1:6 worker-2:3")
	want(t, u.holderOf(q[0]), "")
}

// A worker that gave an item back gets another one, and the item goes to
// another worker when its need is met (criterion 2).
func TestAReturnedItemGoesToAnotherWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 9})
	q := u.tickets("alpha", 10)
	u.pass()
	u.runs()
	need, other := u.item("beta", "Needed", ""), u.item("beta", "Another", "")
	u.moved("REFINED", need)
	u.must(200, "PATCH", "/work/"+q[0], u.admin, m{"needs": []m{{"item": need, "status": "DONE"}}})
	u.give(q[0], nil)
	u.pass()
	want(t, u.holderOf(other), "worker-1") // its place is free again
	want(t, u.held(), "worker-1:10")
	n, _, _ := u.w.Asked()
	want(t, n, 1)

	u.moved("DONE", need)
	u.moved("VERIFIED", q[1])
	late := u.item("beta", "Late", "")
	u.pass()
	want(t, u.holderOf(q[0]), "worker-2")
	want(t, u.holderOf(late), "worker-2")
}

// With two workers that have a place, the item goes to the one that did not give
// it back, though it is the younger one.
func TestAReturnedItemAvoidsWhoGaveItBack(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 9})
	q := u.tickets("alpha", 11)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0])
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:9 worker-2:1")
	u.give(q[1], nil) // worker-1 has a place now, and so has worker-2
	u.pass()
	want(t, u.holderOf(q[1]), "worker-2")
}

// An item that comes back again and again is left alone after the third time
// within a day, and the desk hears it once.
func TestAnItemDoesNotGoRoundForEver(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "Round and round", "")
	for range 3 {
		u.pass()
		u.runs()
		want(t, u.holderOf(q), "worker-1")
		u.give(q, nil)
	}
	for range 3 {
		u.pass()
		want(t, u.holderOf(q), "")
	}
	want(t, u.named("heldUp"), q)
	var told int
	for _, c := range u.must(200, "GET", "/work/"+q+"/comments", u.admin, nil)["entries"].([]any) {
		if body := str(c.(map[string]any)["comment"].(map[string]any), "body"); strings.HasPrefix(body, "@desk It was left to nobody 3 times within a day") {
			told++
		}
	}
	want(t, told, 1)
	// By hand it can be assigned all the same, and a day later the queue does.
	u.hand(q, "worker-1")
	u.give(q, nil)
	u.after(25 * time.Hour)
	u.pass()
	want(t, u.held() != "", true)
}

// A worker ends when its ten are done; on an empty queue the last healthy worker
// below perWorker stays alive past idleGrace and takes the next item without
// spawning a new worker, then ends once it reaches perWorker (qits-6078).
func TestWhenAWorkerEnds(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	q := u.tickets("alpha", 11)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[:9]...)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, len(ended), 0)
	want(t, u.held(), "worker-1:1 worker-2:1")
	u.runs()
	u.moved("VERIFIED", q[9:]...)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1") // had ten; worker-2 has 1 of 10
	u.ends("worker-1", "")
	u.after(11 * time.Minute)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1") // worker-2 stays warm past idleGrace
	// The next item goes to warm worker-2 without spawning worker-3.
	b := u.tickets("beta", 1)
	u.pass()
	want(t, u.held(), "worker-2:1")
	creations, _, _ := u.w.Asked()
	want(t, creations, 2)
	// Once worker-2 reaches perWorker with none open, it ends immediately.
	u.moved("VERIFIED", b...)
	more := u.tickets("beta", 8)
	u.pass()
	want(t, u.held(), "worker-2:8")
	u.moved("VERIFIED", more...)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1 worker-2")
	// An ending worker gets nothing.
	u.tickets("beta", 1)
	u.pass()
	want(t, u.held(), "worker-3:1")
}

// The items of an ended worker go to another one, before all others; what it
// left behind is on their threads; the event may come twice (criterion 9).
func TestTheItemsOfAnEndedWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[1])
	bug := u.item("alpha", "Urgent", "")
	u.set(u.idOf(map[string]any{"qualifiedId": bug}), "priority", 9)
	u.ends("worker-1", "2 commits on ticket/x that @desk never saw")
	want(t, u.holderOf(q[0]), "")
	u.removed("worker-1", "DISCARDED")
	entries := u.must(200, "GET", "/work/"+q[0]+"/comments", u.admin, nil)["entries"].([]any)
	want(t, len(entries), 1)
	want(t, str(entries[0].(map[string]any)["comment"].(map[string]any), "body"),
		"The worker worker-1 was ended by force. What it left behind, on any of its items: 2 commits on ticket/x that @ desk never saw")
	u.pass()
	want(t, u.held(), "worker-2:2")
	want(t, u.assigned()[len(u.assigned())-2]["qualifiedId"], any(q[0]))

	// An item that leaves VERIFIED after its worker's end (criterion 10).
	want(t, u.holderOf(q[1]), "worker-1")
	u.moved("IMPLEMENTING", q[1])
	u.pass()
	want(t, u.holderOf(q[1]), "worker-2")
}

// Another agent that is gone stays the holder: its items are orphaned.
func TestTheQueueLeavesOrphansAlone(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.h.AddAgents("bot")
	q := u.item("alpha", "One", "bot")
	u.h.SetAgentState("bot", "REMOVED")
	u.pass()
	want(t, u.holderOf(q), "bot")
}

// Without room there is one try; then the worker created last is filled up to
// five, also beyond its ten, and the next try comes with another capacity or
// after an hour (criterion 12).
func TestNoRoomForAnotherWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	q := u.tickets("alpha", 20)
	u.pass()
	u.runs()
	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.moved("VERIFIED", q[:7]...)
	for range 4 {
		u.pass()
	}
	want(t, u.held(), "worker-1:5")
	n, _, _ := u.w.Asked()
	want(t, n, 2)
	want(t, u.note(), "No node has a place for another worker: "+noSpace.Message)
	u.capacity(1)
	u.pass()
	u.pass()
	n, _, _ = u.w.Asked()
	want(t, n, 3)
	u.after(time.Hour)
	u.w.Set(false, nil, nil, false)
	u.pass()
	want(t, u.held(), "worker-1:5 worker-2:8")
	want(t, u.note(), "")

	// A worker without an open item ends instead of being filled.
	u.runs()
	u.w.Set(false, nil, noSpace, false)
	u.moved("VERIFIED", q[7:12]...)
	u.moved("VERIFIED", q[12:14]...)
	u.pass()
	want(t, u.held(), "worker-2:6")
	_, _, ended := u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
}

// With no room for a new worker and no eligible lingering older worker (<5 open),
// only the newest eligible worker gets refilled up to five and stops; older workers
// get nothing and note names the newest (qits-5783).
func TestOnlyTheNewestWorkerIsRefilledWithoutRoom(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 16, "targetPerWorker": 16, "newWorkerAt": 12, "maxWorkerWorkspaces": 4})
	q := u.tickets("alpha", 60)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0:11]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[16:27]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[32:46]...)
	want(t, u.held(), "worker-1:5 worker-2:5 worker-3:2")

	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	beforeTop := str(u.page()["actions"].([]any)[0].(map[string]any), "text")
	u.pass()

	want(t, u.held(), "worker-1:5 worker-2:5 worker-3:5")
	wantNote := "No node has a place for another worker: " + strings.TrimSuffix(noSpace.Message, ".") + ". Only worker-3 gets more, so that the older ones can end"
	want(t, u.note(), wantNote)

	actions := u.page()["actions"].([]any)
	want(t, str(actions[3].(map[string]any), "text"), beforeTop)
	for _, a := range actions[:3] {
		text := str(a.(map[string]any), "text")
		if !strings.Contains(text, "worker-3") || strings.Contains(text, "worker-1") || strings.Contains(text, "worker-2") {
			t.Fatalf("unexpected refill action: %q", text)
		}
	}

	// Once the newest worker already has 5 open items, another pass still gives nothing to older workers.
	u.sets(m{"newWorkerAt": 15})
	u.pass()
	want(t, u.held(), "worker-1:5 worker-2:5 worker-3:5")
	want(t, u.note(), wantNote)
}

// Older workers with >=5 open items receive no refills while draining, end at 0
// open items, and once capacity returns a newly created worker becomes the newest
// for future refills (qits-5783).
func TestOlderWorkersDrainAndEndWithoutRoom(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 16, "targetPerWorker": 16, "newWorkerAt": 12, "maxWorkerWorkspaces": 4})
	q := u.tickets("alpha", 80)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0:10]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[16:27]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[32:47]...)
	want(t, u.held(), "worker-1:6 worker-2:5 worker-3:1")

	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.pass()
	want(t, u.held(), "worker-1:6 worker-2:5 worker-3:5")

	// Older worker-1 finishes one item (still 5 open), worker-3 finishes three; only worker-3 refills.
	u.moved("VERIFIED", q[10], q[47], q[48], q[49])
	u.pass()
	want(t, u.held(), "worker-1:5 worker-2:5 worker-3:5")

	// worker-1 finishes its remaining items and ends.
	u.moved("VERIFIED", q[11:16]...)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	u.ends("worker-1", "")

	// worker-2 finishes its items and ends too.
	u.moved("VERIFIED", q[27:32]...)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1 worker-2")
	u.ends("worker-2", "")

	// Capacity returns with worker-3 at 5 open: worker-4 is created.
	u.capacity(1)
	u.w.Set(false, nil, nil, false)
	u.pass()
	u.runs()
	want(t, u.held(), "worker-3:5 worker-4:16")

	// Room runs out again: now worker-4 is the newest and gets refills while worker-3 (5 open) drains.
	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.moved("VERIFIED", q[55:69]...)
	want(t, u.held(), "worker-3:5 worker-4:2")
	u.pass()
	want(t, u.held(), "worker-3:5 worker-4:5")
	want(t, u.note(), "No node has a place for another worker: "+strings.TrimSuffix(noSpace.Message, ".")+". Only worker-4 gets more, so that the older ones can end")
}

// When no new worker can be created due to harness refusal and the newest worker
// cannot take items, refill falls back to the next newest eligible worker and gives
// nothing to older workers before it (qits-5783).
func TestRefillFallsBackWhenNewestCannotTakeItems(t *testing.T) {
	for name, disable := range map[string]func(u *queued){
		"ending": func(u *queued) {
			u.w.Change("worker-3", func(x *workspaces.Worker) { x.State = workspaces.WorkerEnding })
			u.signedIn(map[string]bool{"CLAUDE": false, "AGY": true})
		},
		"stopped": func(u *queued) {
			u.w.Change("worker-3", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
			u.signedIn(map[string]bool{"CLAUDE": false, "AGY": true})
		},
		"quota-waiting": func(u *queued) {
			u.atLimit("worker-3", 20*time.Hour)
			u.signedIn(map[string]bool{"CLAUDE": false, "AGY": true})
		},
		"held harness": func(u *queued) {
			u.uses("AGY", "gemini", "WEEKLY", 95, 20*time.Hour)
			u.agyUses("gemini")
			u.signedIn(map[string]bool{"CLAUDE": false, "AGY": true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
			u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
			q := u.tickets("alpha", 45)
			u.pass()
			u.runs()
			u.moved("VERIFIED", q[0:9]...)
			u.pass()
			u.runs()
			u.moved("VERIFIED", q[10:19]...)
			if name == "held harness" {
				u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
			}
			u.pass()
			u.runs()
			u.moved("VERIFIED", q[20:29]...)
			want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1")

			disable(u)
			beforeActions := len(u.page()["actions"].([]any))
			u.pass()

			want(t, u.held(), "worker-1:1 worker-2:5 worker-3:1")
			if !strings.HasSuffix(u.note(), ". Only worker-2 gets more, so that the older ones can end") {
				t.Fatalf("unexpected note: %q", u.note())
			}
			actions := u.page()["actions"].([]any)
			added := len(actions) - beforeActions
			want(t, added, 4)
			for _, a := range actions[:added] {
				text := str(a.(map[string]any), "text")
				if !strings.Contains(text, "worker-2") || strings.Contains(text, "worker-1") || strings.Contains(text, "worker-3") {
					t.Fatalf("unexpected refill action: %q", text)
				}
			}
		})
	}
}

// An older worker that is still below perWorker keeps receiving items via assign,
// while refill still gives extra items only to the newest worker when no older
// worker is lingering below 5 open items (qits-5783).
func TestOlderWorkerBelowPerWorkerStillAssigns(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 6, "maxWorkerWorkspaces": 4})
	q := u.tickets("alpha", 25)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0:5]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[10:19]...)
	// worker-1 gives back 2 items so its had drops to 8 (< 10) with 3 open; worker-2 has had=10 with 1 open.
	u.give(q[5], nil)
	u.give(q[6], nil)
	want(t, u.held(), "worker-1:3 worker-2:1")

	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.pass()
	// assign fills worker-1's 2 free places (up to had=10, open=5); refill then fills only worker-2 to 5.
	want(t, u.held(), "worker-1:5 worker-2:5")
	want(t, u.note(), "No node has a place for another worker: "+strings.TrimSuffix(noSpace.Message, ".")+". Only worker-2 gets more, so that the older ones can end")
}

// When capacity blocks spawning a new worker and an older worker holds <5 open
// items, the queue cleanly hands over and ends the oldest eligible older worker
// instead of refilling the newest, waits without ending a second worker while it
// is ENDING, and assigns its returned items to the newly spawned worker once
// capacity returns (qits-5889).
func TestLingeringWorkerHandedOverOnCapacityRefusal(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
	q := u.tickets("alpha", 45)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0:8]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[10:18]...)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[20:29]...)
	want(t, u.held(), "worker-1:2 worker-2:2 worker-3:1")

	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.pass()

	// Oldest lingering worker (worker-1) is ended orderly; worker-3 is not refilled.
	want(t, u.held(), "worker-1:2 worker-2:2 worker-3:1")
	_, _, ended := u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, fmt.Sprint(u.w.Forced), "[false]")
	want(t, u.note(), "No node has a place for another worker: "+strings.TrimSuffix(noSpace.Message, ".")+". worker-1 is ending to free capacity")

	// While worker-1 is ENDING, a subsequent pass neither ends worker-2 nor refills worker-3.
	u.pass()
	want(t, u.held(), "worker-1:2 worker-2:2 worker-3:1")
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, u.note(), "No node has a place for another worker: "+strings.TrimSuffix(noSpace.Message, ".")+". worker-1 is already ending to free capacity")

	// Once worker-1 finishes handover and ends, its items return and go to the newly spawned worker-4.
	u.ends("worker-1", "")
	u.capacity(1)
	u.w.Set(false, nil, nil, false)
	u.pass()
	want(t, u.held(), "worker-2:2 worker-3:1 worker-4:10")
	want(t, u.holderOf(q[8]), "worker-4")
	want(t, u.holderOf(q[9]), "worker-4")
}

// Edge cases for lingering-worker handover on capacity refusal (qits-5889):
// capacity available, only one worker, skipping quota-waiting/transitioning
// workers, fallback to refill when none eligible, EndWorker error retry, dry
// mode, and non-capacity harness refusal.
func TestLingeringWorkerHandoverEdgeCases(t *testing.T) {
	t.Run("capacity available does not hand over", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:18]...)
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:2 worker-2:2 worker-3:10")
	})

	t.Run("only one worker refills instead of handing over", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 15)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		want(t, u.held(), "worker-1:2")

		u.w.Set(false, nil, noSpace, false)
		u.capacity(0)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:5")
	})

	t.Run("skips quota-waiting and transitioning older workers", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "newWorkerAt": 6, "maxWorkerWorkspaces": 5})
		q := u.tickets("alpha", 55)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:18]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[20:29]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[30:39]...)
		want(t, u.held(), "worker-1:2 worker-2:2 worker-3:1 worker-4:1")

		// worker-1 is quota-waiting; worker-2 has an active transition row.
		u.atLimit("worker-1", 20*time.Hour)
		if _, err := u.env.Deps.DB.Exec(t.Context(), `insert into worker_transition
			(source_worker_id, source_harness, target_harness, status, requested_by, requested_by_name, reason, request_key, created_at, updated_at)
			values ($1, 'CLAUDE', 'AGY', 'ENDING', 'admin', 'Admin', 'switch', 'req-1', now(), now())`,
			u.workerID("worker-2")); err != nil {
			t.Fatal(err)
		}

		u.w.Set(false, nil, noSpace, false)
		u.capacity(0)
		u.pass()

		// worker-3 is the oldest eligible lingering worker; worker-4 is not refilled.
		_, _, ended := u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-3")
		want(t, fmt.Sprint(u.w.Forced), "[false]")
		want(t, u.held(), "worker-1:2 worker-2:2 worker-3:1 worker-4:1")
		want(t, u.note(), "No node has a place for another worker: "+strings.TrimSuffix(noSpace.Message, ".")+". worker-3 is ending to free capacity")
	})

	t.Run("all older workers ineligible falls back to refill", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		want(t, u.held(), "worker-1:2 worker-2:1")

		u.atLimit("worker-1", 20*time.Hour)
		u.w.Set(false, nil, noSpace, false)
		u.capacity(0)
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:2 worker-2:5")
	})

	t.Run("EndWorker error retries without refilling", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:18]...)
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.w.Set(false, nil, noSpace, false)
		u.w.EndErr = errors.New("temporary failure")
		u.capacity(0)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.w.EndErr = nil
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1")
		want(t, u.held(), "worker-1:2 worker-2:2")
	})

	t.Run("dry mode reports handover without calling EndWorker or refilling", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 4})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:18]...)
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.capacity(0)
		u.sets(m{"mode": "DRY"})
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:2 worker-2:2")
		want(t, u.note(), "No node has a place for another worker: the capacity is used up. worker-1 would be ended to free capacity")

		page := u.page()
		w1 := page["workers"].([]any)[0].(map[string]any)
		want(t, str(w1, "name"), "worker-1")
		want(t, str(w1, "state"), workspaces.WorkerWorking)
		want(t, str(w1, "note"), "the queue would end it")
		actions := page["actions"].([]any)
		want(t, len(actions), 1)
		if text := str(actions[0].(map[string]any), "text"); !strings.HasPrefix(text, "worker-1 would be ended to free capacity.") {
			t.Fatalf("unexpected dry action: %q", text)
		}
	})

	t.Run("harness refusal refills without handing over lingering worker", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:18]...)
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.signedIn(map[string]bool{"CLAUDE": false})
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, u.held(), "worker-1:2 worker-2:5")
	})
}

// A lost answer, or a restart before it, makes no second worker.
func TestALostAnswerMakesNoSecondWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 9})
	u.tickets("alpha", 12)
	// Until an answer comes, each pass asks for the same worker.
	u.w.Set(false, nil, errors.New("connection reset"), false)
	u.pass()
	u.w.Set(false, nil, errors.New("connection reset"), true)
	u.pass()
	keys := u.w.Keys()
	want(t, keys[0], keys[1])
	want(t, u.held(), "")
	want(t, u.note(), "No further worker was created: connection reset")
	u.w.Set(false, nil, nil, false)
	u.pass()
	want(t, u.held(), "worker-1:10")
	// Its key is used up: the next worker is a new one.
	u.runs()
	u.moved("VERIFIED", "alpha-1", "alpha-2")
	u.pass()
	want(t, u.held(), "worker-1:8 worker-2:2")
}

// A stopped worker, and one that does not start, get nothing; the latter is
// not joined by another one.
func TestAWorkerThatDoesNotRunGetsNothing(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
	u.tickets("alpha", 1)
	u.pass()
	want(t, u.held(), "worker-1:1 worker-2:1")
	u.w.Change("worker-2", func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
	u.tickets("alpha", 1)
	u.pass()
	want(t, u.held(), "worker-1:1 worker-2:1")
	want(t, u.note(), "worker-2 was created and has not run yet, so no further worker is created. It does not start: no credentials")
}

// Unknown is not none: without the workers or the agents a pass does nothing.
func TestAPassThatCannotRead(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.w.Set(false, errors.New("down"), nil, false)
	u.pass()
	want(t, strings.HasSuffix(u.note(), "so nothing was done: down"), true)
	u.w.Set(false, nil, nil, false)
	u.h.Fail(nil, errors.New("down"))
	u.pass()
	want(t, u.held(), "")
	u.h.Fail(nil, nil)
	u.w.Set(true, nil, nil, false)
	u.pass()
	n, _, _ := u.w.Asked()
	want(t, n, 0)
	want(t, u.note(), "Creating workers is switched off in qits-workspaces")
}

// Passes at the same time assign ten, once each, and make one worker.
func TestTwoReplicasOfTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 14)
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if err := (work.Service{D: u.env.Deps}).PassQueue(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	want(t, u.held(), "worker-1:10")
	want(t, len(u.assigned()), 10)
	n, _, _ := u.w.Asked()
	want(t, n, 1)
}

// A pass that lost its turn, as when its lock's connection broke, writes
// nothing more.
func TestAPassThatLostItsTurnStops(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.w.OnCreate = func() {
		if _, err := u.env.Deps.DB.Exec(context.Background(), "update work_queue set pass = pass + 1"); err != nil {
			t.Error(err)
		}
	}
	u.pass()
	want(t, u.held(), "")
	u.w.OnCreate = nil
	u.pass()
	want(t, u.held(), "worker-1:1")
}

// Somebody who takes items while the pass runs wins.
func TestAPersonIsFasterThanTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 3)
	u.w.OnCreate = func() { u.give(q[0], "dana") }
	u.pass()
	want(t, u.held(), "dana:1 worker-1:2")
	want(t, u.holderOf(q[0]), "dana")

	u = queue(t, apigen.WorkQueueModeOn)
	q = u.tickets("alpha", 12)
	u.h.AddAgent(workspaces.LiveAgent{Name: "developer", Kind: workspaces.KindStanding})
	u.w.OnCreate = func() {
		for _, x := range q[:9] {
			u.hand(x, "developer")
		}
	}
	u.pass()
	want(t, u.held(), "developer:9 worker-1:3")
	n, _, _ := u.w.Asked()
	want(t, n, 1)
}

// The holds that the version before did not write are made good, and an item
// that was created with a holder has one.
func TestTheHoldsOfAnOlderVersion(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 9})
	q := u.tickets("alpha", 11)
	u.pass()
	u.runs()
	if _, err := u.env.Deps.DB.Exec(t.Context(), "delete from item_hold"); err != nil {
		t.Fatal(err)
	}
	u.moved("VERIFIED", q[0])
	u.pass()
	want(t, u.held(), "worker-1:9 worker-2:1")
}

// A worker schedules the REFINED item it holds while the project qits sets
// start_refined, and no other (epic qits-5410).
func TestAWorkerSchedulesWhatItHolds(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 2)
	u.h.AddAgent(workspaces.LiveAgent{Name: "w", AgentID: testkit.HolderID("agent w"), Kind: workspaces.KindWorker})
	for _, x := range q {
		u.must(200, "PATCH", "/work/"+x, u.admin, m{"acceptanceCriteria": []string{"It works."}})
	}
	u.moved("REFINED", q...)
	u.fixture.give(u.idOf(map[string]any{"qualifiedId": q[0]}), "w")
	tok := u.freeWorker("w")
	code, got := u.call("POST", "/work/"+q[0]+"/status", tok, m{"target": "READY_FOR_DEV"})
	if code != 409 || !strings.Contains(str(got, "message"), "a worker schedules only under front_desk.delivery.start_refined of the project qits") {
		t.Fatal(code, got)
	}
	if _, err := u.env.Deps.DB.Exec(t.Context(), `insert into project (id, name, slug, delivery_start_refined) values ('p-qits', 'qits', 'qits', true)`); err != nil {
		t.Fatal(err)
	}
	u.must(200, "POST", "/work/"+q[0]+"/status", tok, m{"target": "READY_FOR_DEV"})
	if code, got := u.call("POST", "/work/"+q[1]+"/status", tok, m{"target": "READY_FOR_DEV"}); code/100 != 4 {
		t.Fatal(code, got)
	}
}

// While the list of workers cannot be read, the end of an agent takes its items
// back all the same: of every agent with the queue off, and of one that was
// started for an item with it on.
func TestAnAgentsEndDoesNotHangOnTheWorkers(t *testing.T) {
	for mode, workID := range map[apigen.WorkQueueMode]string{apigen.WorkQueueModeOff: "", apigen.WorkQueueModeOn: "alpha-1"} {
		u := queue(t, mode)
		u.h.AddAgents("bot")
		q := u.item("alpha", "One", "bot")
		u.w.Set(false, errors.New("down"), nil, false)
		u.offerTo(work.EndedAgentsConsumer, "AgentRemoved", m{"agentId": testkit.HolderID("bot"), "reason": "DISCARDED", "workId": workID})
		want(t, u.holderOf(q), "")
	}
}

// heldUp is why the queue leaves the item alone; "" when it does not say so.
func (u *queued) heldUp(q string) string {
	u.t.Helper()
	for _, e := range u.page()["heldUp"].([]any) {
		if e := e.(map[string]any); str(e, "qualifiedId") == q {
			return str(e, "note")
		}
	}
	return ""
}

// desk are the comments to @desk on the items.
func (u *queued) desk(items ...string) []string {
	u.t.Helper()
	var out []string
	for _, q := range items {
		for _, body := range u.said(q) {
			if strings.HasPrefix(body, "@desk ") {
				out = append(out, body)
			}
		}
	}
	return out
}

// Unassigned items in IMPLEMENTING, IMPLEMENTED, and VERIFYING enter the queue
// normally regardless of who held them before, without any note, and do not
// wait for the REPORTED newFor cooldown (qits-6178).
func TestUnassignedInProgressItemsAreQueued(t *testing.T) {
	for _, status := range []string{"IMPLEMENTING", "IMPLEMENTED", "VERIFYING"} {
		t.Run(status, func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			u.sets(m{"perWorker": 1, "newWorkerAt": 0})
			busy := u.item("alpha", "Busy", "")
			u.pass()
			want(t, u.holderOf(busy), "worker-1")

			u.h.AddAgent(workspaces.LiveAgent{Name: "adhoc-x", Kind: "ADHOC"})
			never := u.item("alpha", "Never assigned", "")
			byUser := u.item("alpha", "Held by user", "")
			userAfterAgent := u.item("alpha", "User took over", "")
			agentReturned := u.item("alpha", "Agent returned", "")
			agentNoReturn := u.item("alpha", "Agent without return mark", "")

			u.give(byUser, "dana")
			u.give(byUser, nil)

			u.hand(userAfterAgent, "adhoc-x")
			u.give(userAfterAgent, nil)
			u.give(userAfterAgent, "dana")
			u.give(userAfterAgent, nil)

			u.hand(agentReturned, "adhoc-x")
			u.give(agentReturned, nil)

			u.hand(agentNoReturn, "adhoc-x")
			u.give(agentNoReturn, nil)
			u.set(u.idOf(m{"qualifiedId": agentNoReturn}), "returned_at", nil)

			all := []string{never, byUser, userAfterAgent, agentReturned, agentNoReturn}
			u.moved(status, all...)

			// While worker-1 is full, all five sit in queue.next with nil note and none in heldUp.
			u.pass()
			want(t, u.named("heldUp"), "")
			notes := map[string]any{}
			for _, e := range u.page()["next"].([]any) {
				row := e.(map[string]any)
				notes[str(row, "qualifiedId")] = row["note"]
			}
			want(t, len(notes), len(all))
			for _, q := range all {
				if note, ok := notes[q]; !ok || note != nil {
					t.Errorf("%s (%s): expected in next with nil note, got ok=%v note=%v", q, status, ok, note)
				}
			}

			// Once worker-1 has room, all five are assigned.
			u.sets(m{"perWorker": 6})
			u.pass()
			for _, q := range all {
				want(t, u.holderOf(q), "worker-1")
			}
		})
	}

	t.Run("no newFor cooldown past REPORTED", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		t.Cleanup(work.SetNewFor(5 * time.Minute))
		reported := u.item("alpha", "Fresh reported", "")
		impl := u.item("alpha", "Fresh implementing", "")
		impled := u.item("alpha", "Fresh implemented", "")
		verif := u.item("alpha", "Fresh verifying", "")
		u.moved("IMPLEMENTING", impl)
		u.moved("IMPLEMENTED", impled)
		u.moved("VERIFYING", verif)

		u.pass()
		want(t, u.holderOf(reported), "")
		want(t, strings.HasPrefix(u.heldUp(reported), "it is new: until "), true)
		want(t, u.holderOf(impl), "worker-1")
		want(t, u.holderOf(impled), "worker-1")
		want(t, u.holderOf(verif), "worker-1")
		want(t, u.heldUp(impl)+u.heldUp(impled)+u.heldUp(verif), "")
	})
}

// Other queue guards still exclude or hold back in-progress items (qits-6178).
func TestInProgressItemsKeepOtherQueueGuards(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	id := func(q string) string { return u.idOf(m{"qualifiedId": q}) }

	dep := u.item("alpha", "Dependency", "")
	u.moved("REFINED", dep)

	userHeld := u.item("alpha", "User held", "")
	u.store(id(userHeld), "dana", "USER", testkit.HolderID("dana"))
	u.moved("IMPLEMENTING", userHeld)

	blocked := u.item("alpha", "Blocked", "")
	u.set(id(blocked), "blocked", true)
	u.moved("IMPLEMENTING", blocked)

	unmetNeed := u.item("alpha", "Unmet need", "")
	u.must(200, "PATCH", "/work/"+unmetNeed, u.admin, m{"needs": []m{{"item": dep, "status": "DONE"}}})
	u.moved("IMPLEMENTED", unmetNeed)

	reserved := u.item("alpha", "Reserved", "")
	u.must(200, "PATCH", "/work/"+reserved, u.admin, m{"tags": []string{"RESERVED_FOR_HUMAN"}})
	u.moved("VERIFYING", reserved)

	condition := u.item("alpha", "Condition", "")
	u.must(200, "PATCH", "/work/"+condition, u.admin, m{"tags": []string{"CONDITION"}})
	u.moved("IMPLEMENTING", condition)

	extBranch := u.item("alpha", "External branch", "")
	u.moved("IMPLEMENTING", extBranch)
	u.led.at("external/"+extBranch, "PUSHED")

	standing := u.item("alpha", "Standing agent", "")
	u.moved("IMPLEMENTED", standing)
	u.h.AddAgent(workspaces.LiveAgent{EntityID: standing, Kind: workspaces.KindWork})

	u.pass()
	want(t, u.holderOf(userHeld), "dana")
	for _, q := range []string{blocked, unmetNeed, reserved, condition, extBranch, standing} {
		want(t, u.holderOf(q), "")
	}
	want(t, u.named("next"), "")
	want(t, u.heldUp(extBranch), "others work on it, on the branch external/"+extBranch+" in beta-b, so it is left to them")
	want(t, u.heldUp(standing), "an agent of its own stands on it")

	// Return-loop throttle (returnsMost) still holds back an in-progress item.
	loop := u.item("alpha", "Return loop", "")
	u.moved("VERIFYING", loop)
	for range 3 {
		u.pass()
		u.runs()
		want(t, u.holderOf(loop), "worker-1")
		u.give(loop, nil)
	}
	u.pass()
	want(t, u.holderOf(loop), "")
	want(t, strings.HasPrefix(u.heldUp(loop), "it was left to nobody 3 times within a day"), true)
}

// Unassigned IMPLEMENTING, IMPLEMENTED, and VERIFYING items sort in queue.next
// by the standard order (returned -> BUG -> priority desc -> oldest created_at)
// alongside READY_FOR_DEV and REPORTED items, with nil notes (qits-6178).
func TestInProgressItemsFollowStandardQueueOrdering(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 1, "newWorkerAt": 0})
	id := func(q string) string { return u.idOf(m{"qualifiedId": q}) }

	busy := u.item("alpha", "Busy", "")
	u.pass()
	want(t, u.holderOf(busy), "worker-1")

	u.after(time.Minute)
	bugOld := u.item("alpha", "Old implementing bug", "")
	u.moved("IMPLEMENTING", bugOld)

	u.after(time.Minute)
	epicOld := str(u.epic("alpha", "Old reported epic"), "qualifiedId")
	u.set(id(epicOld), "priority", 2)

	u.after(time.Minute)
	bugNew := u.item("alpha", "New ready bug", "")
	u.moved("READY_FOR_DEV", bugNew)

	u.after(time.Minute)
	bugHigh := u.item("alpha", "High verifying bug", "")
	u.set(id(bugHigh), "priority", 5)
	u.moved("VERIFYING", bugHigh)

	u.after(time.Minute)
	epicNew := str(u.epic("alpha", "New implemented epic"), "qualifiedId")
	u.set(id(epicNew), "priority", 2)
	u.moved("IMPLEMENTED", epicNew)

	u.after(time.Minute)
	epicHigh := str(u.epic("alpha", "High implementing epic"), "qualifiedId")
	u.set(id(epicHigh), "priority", 9)
	u.moved("IMPLEMENTING", epicHigh)

	u.after(time.Minute)
	retEpic := str(u.epic("alpha", "Returned implemented epic"), "qualifiedId")
	u.set(id(retEpic), "priority", 1)
	u.set(id(retEpic), "returned_at", u.now)
	u.moved("IMPLEMENTED", retEpic)

	u.pass()
	want(t, u.named("heldUp"), "")
	want(t, u.named("next"), strings.Join([]string{retEpic, bugHigh, bugOld, bugNew, epicHigh, epicOld, epicNew}, " "))
	for _, e := range u.page()["next"].([]any) {
		row := e.(map[string]any)
		if row["note"] != nil {
			t.Errorf("%s: expected nil note, got %v", str(row, "qualifiedId"), row["note"])
		}
	}
}

// A new worker that never runs is ended by the queue, its items come back and
// that does not count for them, the desk hears it once, and no worker follows
// until an hour later (check 2 and 5).
func TestAWorkerThatNeverRuns(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10, "newWorkerAt": 9})
	q := u.tickets("alpha", 12)
	u.pass()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
	made := u.now
	u.pass()
	want(t, u.held(), "worker-1:10")
	want(t, len(u.desk(q...)), 0)
	u.after(neverRan)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	told := u.desk(q...)
	want(t, len(told), 1)
	if !strings.Contains(told[0], "The worker worker-1 holds 10 open items (alpha-1, ") ||
		!strings.Contains(told[0], ": it has not run since it was created at "+made.Format("2006-01-02T15:04:05Z")+", and does not start: no credentials. The queue ends it") {
		t.Fatal(told[0])
	}
	u.ends("worker-1", "")
	for range 5 {
		u.pass()
	}
	n, _, _ := u.w.Asked()
	want(t, n, 1)
	want(t, strings.HasPrefix(u.note(), "The last worker that did not run is gone, so the next one is created at "), true)

	// Three more of them: the desk does not hear it again, and no item is locked out.
	for i := 2; i <= 4; i++ {
		u.after(time.Hour)
		u.pass()
		want(t, u.held(), fmt.Sprintf("worker-%d:10", i))
		u.after(neverRan)
		u.pass()
		u.ends(fmt.Sprintf("worker-%d", i), "")
		u.pass()
	}
	want(t, len(u.desk(q...)), 1)
	want(t, u.named("heldUp"), "")

	// One that runs ends the pause: then the next comes at once, and its failure is news.
	u.after(time.Hour)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0])
	u.pass()
	want(t, u.held(), "worker-5:9 worker-6:2")
	u.after(neverRan)
	u.pass()
	want(t, len(u.desk(q...)), 2)
}

const neverRan = 11 * time.Minute

// The end of a worker that never ran cannot be asked for: it gets nothing more
// all the same, and the desk hears it once.
func TestAWorkerThatNeverRunsGetsNoMore(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 1)
	u.pass()
	u.w.EndErr = errors.New("down")
	u.after(neverRan)
	late := u.item("alpha", "Late", "")
	for range 3 {
		u.pass()
	}
	want(t, u.holderOf(late), "")
	want(t, len(u.desk(q...)), 1)
}

// A worker that is stopped or refused, or shows no sign of life, is named to the
// desk once, on the page too, and is not ended while it holds items (check 2).
func TestAWorkerThatDoesNotWork(t *testing.T) {
	for name, c := range map[string]struct {
		change func(x *workspaces.Worker)
		after  time.Duration
		why    string
	}{
		"stopped": {func(x *workspaces.Worker) { x.RunState = "STOPPED" }, 6 * time.Minute, "it is stopped"},
		"refused": {func(x *workspaces.Worker) { x.StartRefusal = "no credentials" }, 6 * time.Minute, "it does not start: no credentials"},
		"silent":  {func(*workspaces.Worker) {}, 31 * time.Minute, "it has shown no sign of life since 2026-12-23T09:00:3"},
		"in a turn": {func(x *workspaces.Worker) { x.Activity = "BUSY" }, 61 * time.Minute,
			"it has shown no sign of life since 2026-12-23T09:00:3"},
	} {
		t.Run(name, func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			q := u.item("alpha", "One", "")
			u.pass()
			u.runs()
			u.dead = true
			u.w.Change("worker-1", c.change)
			u.pass()
			u.after(c.after - 3*time.Minute)
			u.pass()
			want(t, len(u.desk(q)), 0)
			u.after(3 * time.Minute)
			u.pass()
			u.after(c.after) // since the first reading of its tokens
			for range 3 {
				u.pass()
			}
			told := u.desk(q)
			want(t, len(told), 1)
			if !strings.Contains(told[0], "The worker worker-1 holds 1 open items (alpha-1) and does not work on them: "+c.why) {
				t.Fatal(told[0])
			}
			if !strings.Contains(u.note(), "worker-1: "+c.why) {
				t.Fatal(u.note())
			}
			_, _, ended := u.w.Asked()
			want(t, len(ended), 0)
			// It gets nothing more.
			late := u.item("alpha", "Late", "")
			u.pass()
			want(t, u.holderOf(late) == "worker-1", false)
		})
	}
}

// The signs of life: a turn, a push, a comment of the worker's, and an item it
// just got. The age of the item is none.
func TestTheSignsOfLife(t *testing.T) {
	for name, live := range map[string]func(u *queued, q string, at time.Time){
		"a turn": func(u *queued, _ string, at time.Time) {
			u.w.Change("worker-1", func(x *workspaces.Worker) { x.LastActivityAt = &at })
		},
		"a push": func(u *queued, _ string, at time.Time) {
			u.h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("worker-1"), Name: "worker-1", Kind: workspaces.KindWorker,
				Branches: []workspaces.AgentBranch{{}, {PushedAt: &at}}})
		},
		"a comment": func(u *queued, q string, at time.Time) {
			u.exec(`insert into entity_comment (id, entity_id, author, body, created_at, updated_at) values (gen_random_uuid()::text, $1, $2, 'x', $3, $3)`,
				u.idOf(m{"qualifiedId": q}), testkit.HolderID("worker-1"), at)
		},
		"a move": func(u *queued, q string, at time.Time) {
			u.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at)
				values (gen_random_uuid()::text, 'TICKET', $1, $1, 'UPDATE', $2, $3)`,
				u.idOf(m{"qualifiedId": q}), "workspace-"+testkit.HolderID("worker-1")[:18], at)
		},
		"a new item": func(u *queued, _ string, _ time.Time) { u.hand(u.item("alpha", "New", ""), "worker-1") },
	} {
		t.Run(name, func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			q := u.item("alpha", "One", "")
			u.pass()
			u.runs()
			u.dead = true
			u.after(5 * time.Hour)
			live(u, q, u.now)
			u.after(28 * time.Minute)
			u.pass()
			want(t, u.note(), "")
			want(t, len(u.desk(q)), 0)
			want(t, u.w.TokensRead, 0)
			u.after(3 * time.Minute)
			u.pass()
			u.silence()
			want(t, len(u.desk(q)), 1)
		})
	}
}

func (u *queued) exec(sql string, args ...any) {
	u.t.Helper()
	if _, err := u.env.Deps.DB.Exec(context.Background(), sql, args...); err != nil {
		u.t.Fatal(err)
	}
}

// A worker that was refused after its first run is followed by no other one
// (check 5).
func TestNoWorkerAfterARefusedOne(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	for i := range 5 {
		u.tickets("alpha", 1)
		u.pass()
		u.runs()
		u.w.Change(fmt.Sprintf("worker-%d", i+1), func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
	}
	n, _, _ := u.w.Asked()
	want(t, n, 1)
	want(t, strings.HasPrefix(u.note(), "worker-1 does not start, so no further worker is created: no credentials"), true)
	// Without an open item it is ended, and another one may come.
	u.moved("VERIFIED", "alpha-1")
	u.after(6 * time.Minute)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, u.held(), "worker-2:4")
}

// The REFINED item of an ended worker goes to another one that may schedule it,
// else it is shown; so are those that take all places (check 3).
func TestTheRefinedItemsOfWorkers(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 12)
	u.pass()
	u.runs()
	u.moved("REFINED", q[:10]...)
	fresh := u.item("alpha", "Nobody's REFINED one", "")
	u.moved("REFINED", fresh)
	u.pass()
	want(t, u.note(), "10 of the 10 items in work are refined, and the workers may not schedule them: a person or an admin agent does")
	u.ends("worker-1", "")
	u.pass()
	want(t, u.held(), "worker-2:2")
	want(t, strings.HasPrefix(u.heldUp(q[0]), "it is refined, and the workers may not schedule it"), true)
	want(t, u.heldUp(fresh), "")

	u.exec(`insert into project (id, name, slug, delivery_start_refined) values ('p-qits', 'qits', 'qits', true)`)
	u.runs()
	u.pass()
	want(t, u.held(), "worker-2:10")
	want(t, u.holderOf(q[0]), "worker-2")
	want(t, u.holderOf(fresh), "")
	want(t, u.note(), "10 items are in work. The next worker comes when 5 or fewer are.")
}

// Waits whose need was met are no going round, also when the next holder
// replaced the needs; three returns with nothing met are (check 4).
func TestWaitsThatWereMetDoNotCount(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "Waits for three things", "")
	old := u.item("beta", "Met long ago", "dana")
	u.after(time.Second)
	// moved writes no history, so this does.
	u.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at, snapshot)
		values (gen_random_uuid()::text, 'TICKET', $1, $1, 'UPDATE', 'x', $2, '{"status":"DONE"}')`, u.idOf(m{"qualifiedId": old}), u.now)
	u.moved("DONE", old)
	for i := range 4 {
		u.pass()
		u.runs()
		want(t, u.holderOf(q) != "", true)
		u.after(time.Hour)
		needs := []m{{"item": old, "status": "DONE"}}
		n := u.item("beta", fmt.Sprintf("need %d", i), "dana")
		u.must(200, "PATCH", "/work/"+q, u.admin, m{"needs": append(needs, m{"item": n, "status": "DONE"})})
		u.give(q, nil)
		u.after(time.Minute)
		u.pass()
		want(t, u.holderOf(q), "")
		u.moved("DONE", n)
	}
	// Nothing is met any more; then a need of another kind is. Far enough on that
	// it is not the cap that holds the item.
	u.after(23 * time.Hour)
	u.pass()
	u.runs()
	u.must(200, "PATCH", "/work/"+q, u.admin, m{"needs": []m{{"item": old, "status": "DONE"}}})
	u.after(time.Minute)
	for range 2 {
		u.give(q, nil)
		u.pass()
		u.runs()
	}
	u.give(q, nil)
	u.pass()
	want(t, u.holderOf(q), "")
	want(t, strings.HasPrefix(u.heldUp(q), "it was left to nobody 3 times within a day and none of its needs was met since"), true)
	u.exec(`insert into work_need_outside (entity_id, key, kind, due_at, state, created_at, changed_at) values ($1, 'd', 'DATE', $2, 'MET', $2, $2)`,
		u.idOf(m{"qualifiedId": q}), u.now)
	u.pass()
	want(t, u.holderOf(q) != "", true)
}

// The author of a new item has some minutes, also after an edit of their own;
// nobody else's write prolongs it (check 6).
func TestANewItemWaitsForItsAuthor(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	t.Cleanup(work.SetNewFor(5 * time.Minute))
	q := u.item("alpha", "New", "")
	u.pass()
	want(t, u.holderOf(q), "")
	want(t, strings.HasPrefix(u.heldUp(q), "it is new: until 2026-12-23T09:05:00Z "), true)
	u.after(3 * time.Minute)
	u.must(200, "PATCH", "/work/"+q, u.admin, m{"title": "Newer"})
	u.after(2 * time.Minute)
	u.pass()
	want(t, u.holderOf(q), "")
	u.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at)
		values (gen_random_uuid()::text, 'TICKET', $1, $1, 'UPDATE', 'somebody else', $2)`, u.idOf(m{"qualifiedId": q}), u.now)
	u.after(3 * time.Minute)
	u.pass()
	want(t, u.holderOf(q), "worker-1")
	// One that came back does not wait again.
	u.must(200, "PATCH", "/work/"+q, u.admin, m{"title": "Newest"})
	u.give(q, nil)
	u.pass()
	want(t, u.holderOf(q), "worker-1")
}

// The dry mode names the trouble and does nothing about it.
func TestTheDryModeOnlyNamesTheTrouble(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 1)
	u.pass()
	u.sets(m{"mode": "DRY"})
	u.after(neverRan)
	u.pass()
	u.pass()
	want(t, strings.Contains(u.note(), "worker-1: it has not run since"), true)
	want(t, len(u.desk(q...)), 0)
	_, _, ended := u.w.Asked()
	want(t, len(ended), 0)
}

// A worker with an open wait is not silent, however long it takes; one whose
// wait is over is.
func TestAWorkerThatWaitsIsNotSilent(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "One", "")
	u.pass()
	u.runs()
	u.dead = true
	waits := func(state string) {
		if state == "" {
			u.h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("worker-1"), Name: "worker-1", Kind: workspaces.KindWorker,
				Waits: []workspaces.AgentWait{{State: "MATCHED"}}})
			return
		}
		u.h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("worker-1"), Name: "worker-1", Kind: workspaces.KindWorker,
			Waits: []workspaces.AgentWait{{State: "TIMED_OUT"}, {State: "OPEN", Label: "newer", CreatedAt: u.now.Add(time.Hour)},
				{State: state, Label: "the release", CreatedAt: u.now},
				{State: "OPEN", Label: "newest", CreatedAt: u.now.Add(2 * time.Hour)}}})
	}
	since := u.now
	waits("OPEN")
	u.after(5 * time.Hour)
	u.pass()
	want(t, len(u.desk(q)), 0)
	want(t, u.note(), "")
	row := u.page()["workers"].([]any)[0].(map[string]any)
	want(t, str(row, "waitsFor")+" "+str(row, "waitsSince"), "the release "+since.Format("2006-01-02T15:04:05Z"))
	// Met: its turn comes in some seconds, so one pass that sees neither says nothing.
	waits("")
	u.pass()
	want(t, len(u.desk(q)), 0)
	want(t, u.note(), "")
	u.pass() // its tokens were read only once, and none is a first reading too
	want(t, u.note(), "")
	u.silence()
	want(t, len(u.desk(q)), 1)
	want(t, strings.HasSuffix(u.desk(q)[0], " Take the steps of your brief for an agent that does not go on."), true)
}

// silence lets half an hour go by after the first reading of the tokens, and makes
// the two passes that must see it.
func (u *queued) silence() {
	u.t.Helper()
	u.after(30 * time.Minute)
	u.pass()
	u.pass()
}

// The tokens a worker used are read only when it would be called silent. The first
// reading has nothing to be compared with, a rise is a sign of life, also within
// one long turn, and a failed read is no silence.
func TestTheUseOfTokensIsASignOfLife(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "One", "")
	u.pass()
	u.runs()
	u.pass()
	want(t, u.w.TokensRead, 0)
	u.dead = true
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.Activity = "BUSY" })
	u.w.Tokens = map[string]int64{"worker-1": 100}
	u.after(59 * time.Minute)
	u.pass()
	want(t, u.w.TokensRead, 0)
	u.after(time.Minute)
	for range 3 { // no answer
		u.w.TokensErr = errors.New("down")
		u.pass()
		u.after(2 * time.Hour)
	}
	want(t, u.w.TokensRead, 3)
	want(t, u.note(), "")
	u.w.TokensErr = nil
	u.pass() // the first reading
	u.pass()
	want(t, u.note(), "")
	var rose time.Time
	for i := range 10 { // one long turn
		u.after(50 * time.Minute)
		u.w.Tokens = map[string]int64{"worker-1": int64(101 + i)}
		u.pass()
		want(t, u.note(), "")
		rose = u.now
	}
	// A failed read loses nothing of what is known.
	u.after(50 * time.Minute)
	u.w.TokensErr = errors.New("down")
	u.pass()
	u.w.TokensErr = nil
	want(t, len(u.desk(q)), 0)
	u.after(9 * time.Minute)
	u.pass()
	want(t, len(u.desk(q)), 0)
	u.pass()
	u.pass()
	want(t, len(u.desk(q)), 1)
	// The last rise was seen with the tenth pass.
	want(t, strings.Contains(u.desk(q)[0], "no sign of life since "+rose.UTC().Format("2006-01-02T15:04:05Z")+": no turn, no use of tokens"), true)

	// Now a failed read is no news either: the desk does not hear it again, and the
	// worker gets nothing.
	late := u.item("alpha", "Late", "")
	u.w.TokensErr = errors.New("down")
	u.pass()
	want(t, u.holderOf(late) == "worker-1", false)
	want(t, strings.Contains(u.note(), "worker-1: it showed no sign of life when that could last be read"), true)
	u.w.TokensErr = nil
	u.pass()
	u.pass()
	want(t, len(u.desk(q)), 1)
	// It goes on after all.
	u.w.Tokens = map[string]int64{"worker-1": 200}
	u.pass()
	want(t, strings.Contains(u.note(), "worker-1"), false)
}

// A worker that does not start and is ended by force: the next comes an hour
// later, or once another one runs, and no item is locked out.
func TestAfterRefusedWorkersThatWereForced(t *testing.T) {
	for name, ran := range map[string]bool{"it never ran": false, "it ran before": true} {
		t.Run(name, func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			u.tickets("alpha", 2)
			for i := 1; i <= 5; i++ {
				u.pass()
				worker := fmt.Sprintf("worker-%d", i)
				want(t, u.held(), worker+":2")
				if ran {
					u.runs()
					u.pass()
				}
				u.w.Change(worker, func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
				u.pass()
				u.ends(worker, "")
				u.pass()
				u.after(50 * time.Minute)
				u.pass()
				n, _, _ := u.w.Asked()
				want(t, n, i)
				want(t, strings.HasPrefix(u.note(), "The last worker that did not run is gone, so the next one is created at "), true)
				u.after(10 * time.Minute)
			}
			want(t, u.named("heldUp"), "")
		})
	}
}

// One that somebody ends right after it was made is no failure: no pause.
func TestAYoungWorkerThatIsEndedMakesNoPause(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	for i := 1; i <= 4; i++ {
		u.pass()
		want(t, u.held(), fmt.Sprintf("worker-%d:1", i))
		u.ends(fmt.Sprintf("worker-%d", i), "")
	}
}

// Six times within a day is the most, also when a need was met each time; the
// desk hears it once.
func TestTheCapOfReturns(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "Comes back", "")
	for i := range 6 {
		u.pass()
		u.runs()
		want(t, u.holderOf(q) != "", true)
		n := u.item("beta", fmt.Sprintf("need %d", i), "dana")
		u.must(200, "PATCH", "/work/"+q, u.admin, m{"needs": []m{{"item": n, "status": "DONE"}}})
		u.give(q, nil)
		u.after(time.Minute)
		u.pass()
		u.moved("DONE", n)
		want(t, len(u.desk(q)), 0)
	}
	for range 3 {
		u.pass()
	}
	want(t, u.holderOf(q), "")
	want(t, strings.HasPrefix(u.heldUp(q), "it was left to nobody 6 times within a day, though a need of it was met in between, so the queue leaves it alone until "), true)
	want(t, len(u.desk(q)), 1)
	u.after(25 * time.Hour)
	u.pass()
	want(t, u.holderOf(q) != "", true)
}

// The same when a pass sees it ENDING first, by an orderly end or by force: its
// returns say nothing of the items, and there is no pause.
func TestAWorkerThatIsEndedBeforeItsFirstRun(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	for i := 1; i <= 4; i++ {
		u.pass()
		worker := fmt.Sprintf("worker-%d", i)
		want(t, u.held(), worker+":1")
		u.w.Change(worker, func(x *workspaces.Worker) { x.State = workspaces.WorkerEnding })
		u.after(neverRan)
		u.pass()
		u.ends(worker, "")
	}
	want(t, u.named("heldUp"), "")
}

// How many workers may share a workspace goes with each creation, and a refused
// one is tried again when there may be a place beside another worker.
func TestWorkersThatShareAWorkspace(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
	u.sets(m{"workersPerWorkspace": 3})
	u.tickets("alpha", 2)
	u.w.Set(false, nil, noSpace, false)
	for range 3 {
		u.pass()
	}
	want(t, fmt.Sprint(u.w.PerWorkspace), "[1 3]")
	u.w.Set(false, nil, nil, false)
	u.made("by hand")
	want(t, fmt.Sprint(u.w.PerWorkspace), "[1 3 3]")
	u.w.Set(false, nil, noSpace, false)
	u.runs()
	u.w.Change("worker-2", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
	u.pass()
	u.pass()
	want(t, fmt.Sprint(u.w.PerWorkspace), "[1 3 3 3]")
}

// The trial leaves the last warm below-threshold idle worker unmarked, while
// marking surplus idle workers and workers at perWorker as "the queue would end it"
// without changing their state (qits-6078).
func TestTheTrialSaysWhichWorkerItWouldEnd(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0])
	u.sets(m{"mode": "DRY"})
	u.after(neverRan)
	u.pass()
	w1 := u.workerRow("worker-1")
	want(t, w1["note"], nil)
	want(t, str(w1, "state"), workspaces.WorkerWorking)
	_, _, ended := u.w.Asked()
	want(t, len(ended), 0)

	// A second idle worker past handGrace makes worker-1 (higher had, older) surplus.
	u.made("surplus")
	u.runs()
	u.after(65 * time.Minute)
	u.pass()
	w1, w2 := u.workerRow("worker-1"), u.workerRow("worker-2")
	want(t, str(w1, "note"), "the queue would end it")
	want(t, str(w1, "state"), workspaces.WorkerWorking)
	want(t, w2["note"], nil)
	want(t, str(w2, "state"), workspaces.WorkerWorking)
	_, _, ended = u.w.Asked()
	want(t, len(ended), 0)

	// At had >= targetPerWorker, worker-1 is still marked would-end in Phase 1 while worker-2 (had 0 < 1) stays warm.
	u.sets(m{"perWorker": 1, "targetPerWorker": 1, "newWorkerAt": 0})
	u.pass()
	w1, w2 = u.workerRow("worker-1"), u.workerRow("worker-2")
	want(t, str(w1, "note"), "the queue would end it")
	want(t, str(w1, "state"), workspaces.WorkerWorking)
	want(t, w2["note"], nil)
	want(t, str(w2, "state"), workspaces.WorkerWorking)
	_, _, ended = u.w.Asked()
	want(t, len(ended), 0)
}

// Empty-queue warm-worker preservation, surplus trimming, tie-breaking, draining
// interaction, mandatory ends, and Phase 1 error deduplication (qits-6078).
func TestWarmWorkerKeptOnEmptyQueue(t *testing.T) {
	t.Run("perWorker 1 keeps zero-had worker warm then ends immediately at threshold", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"perWorker": 1, "targetPerWorker": 1, "newWorkerAt": 0})
		u.made("w1")
		u.runs()
		u.after(65 * time.Minute)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, str(u.workerRow("worker-1"), "state"), workspaces.WorkerWorking)

		// Empty queue: finishes 1 item -> had == 1 >= 1 -> ends immediately.
		q := u.tickets("alpha", 1)
		u.pass()
		want(t, u.held(), "worker-1:1")
		u.moved("VERIFIED", q[0])
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1")
		u.ends("worker-1", "")

		// Non-empty queue: finishes 1 item -> ends immediately while next item goes to worker-3.
		q2 := u.tickets("alpha", 2)
		u.pass()
		u.runs()
		want(t, u.held(), "worker-2:1")
		u.moved("VERIFIED", q2[0])
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1 worker-2")
		want(t, u.held(), "worker-3:1")
	})

	t.Run("surplus idle workers trim by lowest had then newest", func(t *testing.T) {
		// Lowest had wins even when another worker is newer.
		u := queue(t, apigen.WorkQueueModeOn)
		u.made("w1")
		u.after(time.Minute)
		u.made("w2")
		u.after(time.Minute)
		u.made("w3")
		u.runs()
		q := u.tickets("alpha", 6)
		for _, id := range q[:3] {
			u.hand(id, "worker-1")
		}
		u.hand(q[3], "worker-2")
		for _, id := range q[4:] {
			u.hand(id, "worker-3")
		}
		u.moved("VERIFIED", q...)
		u.after(65 * time.Minute)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1 worker-3")
		want(t, str(u.workerRow("worker-2"), "state"), workspaces.WorkerWorking)

		// Equal had: newest CreatedAt wins.
		u2 := queue(t, apigen.WorkQueueModeOn)
		u2.made("w1")
		u2.after(time.Minute)
		u2.made("w2")
		u2.after(time.Minute)
		u2.made("w3")
		u2.runs()
		q2 := u2.tickets("alpha", 3)
		u2.hand(q2[0], "worker-1")
		u2.hand(q2[1], "worker-2")
		u2.hand(q2[2], "worker-3")
		u2.moved("VERIFIED", q2...)
		u2.after(65 * time.Minute)
		u2.pass()
		_, _, ended = u2.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1 worker-2")
		want(t, str(u2.workerRow("worker-3"), "state"), workspaces.WorkerWorking)
	})

	t.Run("surplus prefers unheld harness over short-held harness", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.sets(m{"perWorker": 5, "newWorkerAt": 1})
		u.made("w1") // CLAUDE
		u.after(time.Minute)
		u.made("w2") // AGY
		want(t, u.harnesses(), "CLAUDE AGY")
		u.runs()
		q := u.tickets("alpha", 2)
		u.hand(q[0], "worker-1")
		u.hand(q[1], "worker-1")
		u.moved("VERIFIED", q...)
		u.after(65 * time.Minute)
		// AGY is short-held (<= 1h); even though worker-2 is newer with lower had (0 < 2),
		// unheld worker-1 is kept and short-held worker-2 ends.
		u.uses("AGY", "gemini", "FIVE_HOUR", 95, 45*time.Minute)
		u.agyUses("gemini")
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-2")
		want(t, str(u.workerRow("worker-1"), "state"), workspaces.WorkerWorking)

		// When sole remaining worker has a short hold (<= 1h), it stays warm.
		u.ends("worker-2", "")
		u.uses("CLAUDE", "", "FIVE_HOUR", 95, 45*time.Minute)
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-2")
		want(t, str(u.workerRow("worker-1"), "state"), workspaces.WorkerWorking)
	})

	t.Run("draining worker at perWorker keeps idle worker warm while active below-threshold covers slot", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"perWorker": 2, "targetPerWorker": 2, "newWorkerAt": 1})
		q := u.tickets("alpha", 3)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0])
		u.pass()
		u.runs()
		want(t, u.held(), "worker-1:1 worker-2:1")
		u.moved("VERIFIED", q[2])
		// worker-1 is draining (open=1, had=2 >= 2); worker-2 is idle below threshold (open=0, had=1 < 2).
		u.after(11 * time.Minute)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, str(u.workerRow("worker-2"), "state"), workspaces.WorkerWorking)

		// Raising perWorker to 3 makes active worker-1 warm-eligible (had=2 < 3), so idle worker-2 ends.
		u.sets(m{"perWorker": 3})
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-2")
	})

	t.Run("unhealthy active worker does not cover warm slot", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.made("w1")
		u.after(time.Minute)
		u.made("w2")
		u.runs()
		q := u.tickets("alpha", 1)
		u.hand(q[0], "worker-1")
		u.after(65 * time.Minute)
		u.w.Change("worker-1", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, len(ended), 0)
		want(t, str(u.workerRow("worker-2"), "state"), workspaces.WorkerWorking)
	})

	t.Run("mandatory ends and pre-trouble unhealthy idle workers end even when last", func(t *testing.T) {
		for name, c := range map[string]struct {
			setup      func(u *queued)
			wantReason string
		}{
			"unchosen harness": {
				setup: func(u *queued) {
					u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
					u.sets(m{"harnesses": []string{"AGY"}})
				},
				wantReason: "It has no open item and gets none, as Claude Code is not among the harnesses chosen for workers.",
			},
			"long-held harness": {
				setup: func(u *queued) {
					u.uses("CLAUDE", "", "WEEKLY", 95, 3*time.Hour)
				},
				wantReason: "It has no open item and gets none for now. Claude Code is held back:",
			},
			"pre-trouble stopped": {
				setup: func(u *queued) {
					u.w.Change("worker-1", func(x *workspaces.Worker) { x.RunState = "STOPPED" })
				},
				wantReason: "It has no open item, and nothing in the queue can start.",
			},
			"pre-trouble refused": {
				setup: func(u *queued) {
					u.w.Change("worker-1", func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
				},
				wantReason: "It has no open item, and nothing in the queue can start.",
			},
			"waiting for quota": {
				setup: func(u *queued) {
					u.atLimit("worker-1", 20*time.Hour)
				},
				wantReason: "It has no open item, and nothing in the queue can start.",
			},
		} {
			t.Run(name, func(t *testing.T) {
				u := queue(t, apigen.WorkQueueModeOn)
				q := u.tickets("alpha", 1)
				u.pass()
				u.runs()
				u.moved("VERIFIED", q[0])
				u.after(11 * time.Minute)
				c.setup(u)
				u.pass()
				_, _, ended := u.w.Asked()
				want(t, strings.Join(ended, " "), "worker-1")
				want(t, len(u.w.Reasons), 1)
				if !strings.HasPrefix(u.w.Reasons[0], c.wantReason) {
					t.Fatalf("got reason %q, want prefix %q", u.w.Reasons[0], c.wantReason)
				}
			})
		}

		t.Run("trouble neverRan", func(t *testing.T) {
			u := queue(t, apigen.WorkQueueModeOn)
			u.made("w1")
			u.after(neverRan)
			u.pass()
			_, _, ended := u.w.Asked()
			want(t, strings.Join(ended, " "), "worker-1")
			if !strings.Contains(u.w.Reasons[0], "It has not run since") {
				t.Fatalf("unexpected reason: %q", u.w.Reasons[0])
			}
		})
	})

	t.Run("phase 1 EndWorker error does not double-end in phase 2", func(t *testing.T) {
		for name, c := range map[string]struct {
			setup      func(u *queued)
			wantPrefix string
		}{
			"at perWorker": {
				setup: func(u *queued) {
					u.sets(m{"perWorker": 1, "targetPerWorker": 1, "newWorkerAt": 0})
				},
				wantPrefix: "It has had its 1 item, and none is open.",
			},
			"unchosen harness": {
				setup: func(u *queued) {
					u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
					u.sets(m{"harnesses": []string{"AGY"}})
				},
				wantPrefix: "It has no open item and gets none, as Claude Code is not among the harnesses chosen for workers.",
			},
			"long-held harness": {
				setup: func(u *queued) {
					u.uses("CLAUDE", "", "WEEKLY", 95, 3*time.Hour)
				},
				wantPrefix: "It has no open item and gets none for now. Claude Code is held back:",
			},
		} {
			t.Run(name, func(t *testing.T) {
				u := queue(t, apigen.WorkQueueModeOn)
				q := u.tickets("alpha", 1)
				u.pass()
				u.runs()
				u.moved("VERIFIED", q[0])
				u.after(11 * time.Minute)
				c.setup(u)
				var calls []string
				u.w.OnEnd = func(_, reason string) { calls = append(calls, reason) }
				u.w.EndErr = errors.New("temporary failure")
				u.pass()
				want(t, len(calls), 1)
				if !strings.HasPrefix(calls[0], c.wantPrefix) {
					t.Fatalf("got reason %q, want prefix %q", calls[0], c.wantPrefix)
				}
			})
		}
	})
}

// While items wait for the next worker and the same ones are in work for twelve
// hours, the desk hears it once, on the thread of the oldest that waits, and again
// only after something moved.
func TestTheDeskHearsThatNothingMoves(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	q := u.tickets("alpha", 13)
	u.set(u.idOf(m{"qualifiedId": q[12]}), "priority", 5)
	u.set(u.idOf(m{"qualifiedId": q[11]}), "priority", 4)
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:10")
	want(t, u.named("next"), "alpha-9 alpha-10 alpha-11")
	u.set(u.idOf(m{"qualifiedId": q[9]}), "priority", 3)
	u.after(still12 - 5*time.Minute)
	u.pass()
	want(t, len(u.desk(q...)), 0)
	want(t, u.note(), "10 items are in work. The next worker comes when 5 or fewer are.")
	u.after(5 * time.Minute)
	for range 3 {
		u.pass()
	}
	want(t, u.named("next"), "alpha-10 alpha-9 alpha-11")
	want(t, len(u.desk(q...)), 1)
	said := u.desk(q[8])[0]
	for _, part := range []string{"wait (3)", "10 items are in work. The next worker comes when 5 or fewer are. Look", "gets up to 10 items at once"} {
		if !strings.Contains(said, part) {
			t.Errorf("%q is not in %q", part, said)
		}
	}
	if note := u.note(); !strings.HasPrefix(note, "10 items are in work. The next worker comes when 5 or fewer are. Nothing was given out or finished since 2") {
		t.Error(note)
	}
	u.after(still12)
	u.pass()
	want(t, len(u.desk(q...)), 1)

	u.moved("VERIFIED", q[0])
	u.pass()
	want(t, u.note(), "9 items are in work. The next worker comes when 5 or fewer are.")
	u.after(still12 + time.Minute)
	u.pass()
	want(t, len(u.desk(q...)), 2)

	// The time in which the queue was off does not count, nor one with nothing that waits.
	u.moved("VERIFIED", q[1])
	u.pass()
	u.sets(m{"mode": "DRY"})
	u.after(still12 + time.Minute)
	u.pass()
	want(t, strings.Contains(u.note(), "Nothing was given out"), false)
	u.sets(m{"mode": "ON"})
	u.pass()
	want(t, len(u.desk(q...)), 2)
	u.moved("DONE", q[8:11]...)
	u.after(still12 + time.Minute)
	u.pass()
	want(t, len(u.desk(q...)), 2)
	want(t, u.note(), "")
}

const still12 = 12 * time.Hour

// The desk hears the reason too when few are in work and no worker can be made.
func TestTheDeskHearsWhyNoWorkerIsMade(t *testing.T) {
	for why, stop := range map[string]func(u *queued){
		"0 items are in work. No node has a place for another worker: " + noSpace.Message: func(u *queued) { u.w.Set(false, nil, noSpace, false) },
		"0 items are in work. Creating workers is switched off in qits-workspaces":        func(u *queued) { u.w.Set(true, nil, nil, false) },
	} {
		u := queue(t, apigen.WorkQueueModeOn)
		q := u.tickets("alpha", 2)
		stop(u)
		u.pass()
		u.after(still12 - 5*time.Minute)
		u.pass()
		want(t, len(u.desk(q...)), 0)
		u.after(5 * time.Minute)
		for range 3 {
			u.pass()
		}
		want(t, len(u.desk(q...)), 1)
		if said := u.desk(q[0])[0]; !strings.Contains(said, why) || strings.Contains(said, "workers create") {
			t.Error(said)
		}
		want(t, strings.Contains(u.note(), "Nothing was given out or finished since"), true)
	}
}

// The twelve hours begin when something starts to wait, and a change of the
// setting brings no second word.
func TestTheWaitBeginsWithTheFirstThatWaits(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"targetPerWorker": 10})
	q := u.tickets("alpha", 10)
	u.pass()
	u.runs()
	u.after(still12 + time.Hour)
	u.pass()
	late := u.item("alpha", "Late", "")
	u.after(time.Hour)
	u.pass()
	want(t, len(u.desk(late)), 0)
	u.after(still12)
	u.pass()
	want(t, len(u.desk(late)), 1)

	u.sets(m{"newWorkerAt": 4})
	u.pass()
	u.after(still12 + time.Hour)
	u.pass()
	u.sets(m{"mode": "OFF"})
	u.sets(m{"mode": "ON"})
	u.pass()
	u.after(still12 + time.Hour)
	u.pass()
	want(t, len(u.desk(late)), 1)
	u.moved("VERIFIED", q[0])
	u.pass()
	u.after(still12 + time.Hour)
	u.pass()
	want(t, len(u.desk(late)), 2)
}

// When all that waited is gone, others that wait later are news, though the same
// items are in work.
func TestTheDeskHearsOfOthersThatWait(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 1, "targetPerWorker": 1, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	want(t, u.note(), "1 item is in work. The next worker comes when none is.")
	want(t, str(u.page()["workers"].([]any)[0].(map[string]any), "note"), "it has had its 1 item")
	u.after(still12 + time.Hour)
	u.pass()
	want(t, len(u.desk(q[1])), 1)
	u.moved("DONE", q[1])
	u.pass()
	late := u.item("alpha", "Late", "")
	u.after(time.Hour)
	u.pass()
	want(t, len(u.desk(late)), 0)
	u.after(still12)
	u.pass()
	want(t, len(u.desk(late)), 1)
}

// An item with an open branch external/<id> or external/<id>-…, in any
// project's repository, is of whoever works on it: it is never given out,
// whatever its status (qits-5552). A live, withdrawn, or given-up branch does
// not hold it (qits-6130).
func TestTheQueueLeavesWorkOfOthersAlone(t *testing.T) {
	for _, status := range []string{"REPORTED", "REFINED", "READY_FOR_DEV", "IMPLEMENTING"} {
		for _, tc := range []struct{ branch, open, clear string }{
			{"external/alpha-1", "PUSHED", "LIVE"},
			{"external/alpha-1-sign-in", "RELEASED", "WITHDRAWN"},
		} {
			u := queue(t, apigen.WorkQueueModeOn)
			u.exec(`insert into project (id, name, slug, delivery_start_refined) values ('p-qits', 'qits', 'qits', true)`)
			q := u.item("alpha", "Of others", "")
			if status != "REPORTED" {
				u.moved(status, q)
			}
			if status == "REFINED" || status == "IMPLEMENTING" { // only one that an agent had can start
				u.h.AddAgent(workspaces.LiveAgent{Name: "red-fox-2", Kind: workspaces.KindWork})
				u.give(q, "red-fox-2")
				u.give(q, nil)
			}
			u.led.at(tc.branch, tc.open) // in a repository of beta
			u.pass()
			if u.held() != "" || u.named("next") != "" || u.heldUp(q) != "others work on it, on the branch "+tc.branch+" in beta-b, so it is left to them" {
				t.Errorf("%s, %s %s: %q %q %q", status, tc.branch, tc.open, u.held(), u.named("next"), u.heldUp(q))
			}
			// Once it is live or withdrawn the item is given out, so nothing else held it.
			u.led.at(tc.branch, tc.clear)
			u.after(11 * time.Minute)
			u.pass()
			want(t, u.held(), "worker-1:1")
		}
	}
	// An already-LIVE external branch does not hold the item initially either.
	for _, branch := range []string{"external/alpha-1", "external/alpha-1-sign-in"} {
		u := queue(t, apigen.WorkQueueModeOn)
		q := u.item("alpha", "Already live", "")
		u.led.at(branch, "LIVE")
		u.pass()
		want(t, u.heldUp(q), "")
		want(t, u.held(), "worker-1:1")
	}
}

// When an item has both a live and an open external branch, the open one still
// holds it up and is the one named in the note.
func TestMixedLiveAndOpenExternalBranchesHoldItemUp(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.item("alpha", "Mixed", "")
	u.led.at("external/alpha-1", "LIVE")
	u.led.at("external/alpha-1-followup", "PUSHED")
	u.pass()
	want(t, u.held(), "")
	want(t, u.named("next"), "")
	want(t, u.heldUp(q), "others work on it, on the branch external/alpha-1-followup in beta-b, so it is left to them")
	u.led.at("external/alpha-1-followup", "LIVE")
	u.after(11 * time.Minute)
	u.pass()
	want(t, u.heldUp(q), "")
	want(t, u.held(), "worker-1:1")
}

// Before assigning an item, give() re-checks qits-release uncached: a LIVE
// external branch does not block assignment, while an open one does.
func TestGiveRecheckIgnoresLiveExternalBranch(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.sets(m{"perWorker": 1, "newWorkerAt": 0})
	late := u.tickets("alpha", 2)
	u.pass()
	u.led.asked()
	// Both are cached as clear; now add a LIVE branch on late[0] and an open one on late[1].
	u.led.at("external/"+late[0], "LIVE")
	u.led.at("external/"+late[1], "PUSHED")
	u.sets(m{"perWorker": 10})
	u.pass()
	want(t, u.led.asked(), "external/"+late[0]+", external/"+late[1])
	want(t, u.held(), "worker-1:2")
	want(t, u.holderOf(late[0]), "worker-1")
	want(t, u.heldUp(late[0]), "")
	want(t, u.holderOf(late[1]), "")
	want(t, u.heldUp(late[1]), "others work on it, on the branch external/"+late[1]+" in beta-b, so it is left to them")
}

// The number of an item is no beginning of a longer one, in either direction.
func TestTheBranchOfALongerNumberIsOfAnotherItem(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 12)
	u.led.at("external/alpha-10-pact", "PUSHED")
	u.led.at("external/alpha-2", "PUSHED")
	u.led.at("ticket/alpha-3", "PUSHED")
	u.pass()
	want(t, u.named("heldUp"), "alpha-2 alpha-10")
	want(t, u.held(), "worker-1:10")
	want(t, u.holderOf(q[0])+u.holderOf(q[2])+u.holderOf(q[11]), "worker-1worker-1worker-1")
}

// An answer counts for ten minutes, but before an item is given out it is asked
// again. After three without an answer nothing is given out and no worker is made
// or ended.
func TestTheQueueAsksWhetherOthersWorkOnAnItem(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.sets(m{"perWorker": 1, "newWorkerAt": 0})
	late := u.tickets("alpha", 2)
	u.pass()
	u.led.asked()
	for range 3 {
		u.pass()
	}
	want(t, u.led.asked(), "")
	u.led.at("external/"+late[0], "PUSHED")
	u.sets(m{"perWorker": 10})
	u.pass()
	want(t, u.held(), "worker-1:2")
	want(t, u.holderOf(late[0]), "")
	want(t, strings.HasPrefix(u.heldUp(late[0]), "others work on it"), true)

	u.moved("VERIFIED", "alpha-1", late[1])
	u.led.fail(errors.New("down"))
	fresh := u.tickets("alpha", 3)
	u.led.asked()
	u.after(neverRan)
	u.pass()
	want(t, u.led.asked(), "external/"+late[0]+", external/"+fresh[0]+", external/"+fresh[1]) // the third is the last
	want(t, u.held(), "")
	want(t, u.note(), "It is not known which items others work on, so nothing is given out. That could not be read 3 times, last for "+fresh[1]+": qits-release: down")
	n, _, ended := u.w.Asked()
	want(t, n, 1)
	want(t, len(ended), 0)
	u.led.fail(nil)
	u.pass()
	want(t, u.held(), "worker-1:3")
	want(t, u.holderOf(fresh[0]), "worker-1")
	want(t, u.note(), "")
}

// Nor does the trial say that it would give something out.
func TestTheTrialKnowsNothingOfOthersWithoutAnAnswer(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeDry)
	u.made("by hand")
	u.tickets("alpha", 4)
	u.led.fail(errors.New("down"))
	u.pass()
	want(t, len(u.page()["actions"].([]any)), 0)
	want(t, strings.HasPrefix(u.note(), "It is not known which items others work on"), true)
}

// One item without an answer is left alone, for as long as that lasts, and the
// others are given out; nor does one that hangs hold the pass.
func TestAnItemWithoutAnAnswerHoldsNoOther(t *testing.T) {
	for name, set := range map[string]func(l *ledger, families map[string]bool){
		"it fails": func(l *ledger, families map[string]bool) { l.failing = families },
		"it hangs": func(l *ledger, families map[string]bool) { l.hanging = families },
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(work.SetOthersWithin(20 * time.Millisecond))
			u := queue(t, apigen.WorkQueueModeOn)
			q := u.tickets("alpha", 5)
			set(u.led, map[string]bool{"external/" + q[0]: true, "external/" + q[2]: true})
			began := time.Now()
			for range 3 {
				u.pass()
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Error(took)
			}
			want(t, u.held(), "worker-1:3")
			want(t, u.holderOf(q[0])+u.holderOf(q[2]), "")
			want(t, u.named("heldUp"), q[0]+" "+q[2])
			want(t, u.heldUp(q[0]), "it is not known whether others work on it")
			want(t, u.note(), "")
			// It may start any moment, so an idle worker is not ended meanwhile.
			u.runs()
			u.moved("VERIFIED", q[1], q[3], q[4])
			u.after(neverRan)
			u.pass()
			_, _, ended := u.w.Asked()
			want(t, len(ended), 0)
			set(u.led, nil)
			u.pass()
			want(t, u.held(), "worker-1:2")
		})
	}
}

// All four impossible-need kinds (withdrawn RR, withdrawn/dropped branch,
// OBSOLETE issue, DROPPED item needed at non-DROPPED status) release the queue
// hold and ?unassigned=true while keeping wire unmetNeeds intact; a remaining
// OPEN need still holds the item.
func TestImpossibleNeedsReleaseQueueHold(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	id := func(q string) string { return u.idOf(m{"qualifiedId": q}) }

	rrItem := u.item("alpha", "Withdrawn RR", "")
	branchItem := u.item("alpha", "Dropped branch", "")
	issueItem := u.item("alpha", "Obsolete issue", "")
	droppedDepItem := u.item("alpha", "Dropped dep", "")
	stillHeld := u.item("alpha", "Impossible plus open", "")
	openDep := u.item("alpha", "Still open", "dana")

	// 1. Withdrawn RR (work_need_outside IMPOSSIBLE)
	u.exec(`insert into work_need_outside (entity_id, key, kind, release_request, state, current_status, reason, created_at, changed_at)
		values ($1, 'release-request a-rr-1', 'RELEASE_REQUEST', 'a-rr-1', 'IMPOSSIBLE', 'WITHDRAWN', 'release request a-rr-1 was withdrawn', $2, $2)`,
		id(rrItem), u.now)
	// 2. Dropped/withdrawn branch (work_need_outside IMPOSSIBLE)
	u.exec(`insert into work_need_outside (entity_id, key, kind, project_id, project_slug, repository_id, repository, branch, state, current_status, reason, created_at, changed_at)
		values ($1, 'branch ticket/x in repo-a', 'BRANCH', $2, 'alpha', 'repo-a', 'repo-a', 'ticket/x', 'IMPOSSIBLE', 'WITHDRAWN', 'branch ticket/x was withdrawn', $3, $3)`,
		id(branchItem), u.alpha, u.now)
	// 3. OBSOLETE issue
	desk := u.env.Idp.MintClaims(t, m{"project": u.alpha}, "qits:desk")
	iss := str(u.must(201, "POST", "/work", desk, m{"archetype": "ISSUE", "title": "Ask", "description": "d", "project": "alpha"}), "qualifiedId")
	u.must(200, "PATCH", "/work/"+issueItem, u.admin, needing(item(iss, "RESOLVED")))
	u.must(200, "POST", "/work/"+iss+"/status", u.admin, m{"target": "OBSOLETE", "reason": "No longer needed."})
	// 4. DROPPED ticket needed at DONE
	dep := u.item("alpha", "Will drop", "dana")
	u.must(200, "PATCH", "/work/"+droppedDepItem, u.admin, needing(item(dep, "DONE")))
	u.must(200, "PATCH", "/work/"+stillHeld, u.admin, needing(item(dep, "DONE"), item(openDep, "DONE")))
	u.must(200, "POST", "/work/"+dep+"/status", u.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})

	// Wire unmetNeeds stays intact (!met) for all of them.
	for _, q := range []string{rrItem, branchItem, issueItem, droppedDepItem} {
		want(t, u.read(q)["unmetNeeds"], any(float64(1)))
	}
	want(t, u.read(stillHeld)["unmetNeeds"], any(float64(2)))

	// ?unassigned=true includes all four impossible-only items, and excludes stillHeld.
	var takeable []string
	for _, raw := range u.must(200, "GET", "/projects/alpha/work?unassigned=true", u.admin, nil)["entities"].([]any) {
		takeable = append(takeable, str(raw.(m), "qualifiedId"))
	}
	for _, q := range []string{rrItem, branchItem, issueItem, droppedDepItem} {
		if !strings.Contains(strings.Join(takeable, " "), q) {
			t.Errorf("%s should be takeable in ?unassigned=true, got %v", q, takeable)
		}
	}
	if strings.Contains(strings.Join(takeable, " "), stillHeld) {
		t.Errorf("%s has an OPEN need and must not be in ?unassigned=true, got %v", stillHeld, takeable)
	}

	// Queue assigns all four impossible-only items, and holds stillHeld back.
	u.pass()
	for _, q := range []string{rrItem, branchItem, issueItem, droppedDepItem} {
		want(t, u.holderOf(q) != "", true)
	}
	want(t, u.holderOf(stillHeld), "")
}

// A need transitioning to IMPOSSIBLE after an item was returned counts as
// progress against the returnsMost hold, for both item needs and outside needs.
func TestImpossibleNeedCountsAsProgressAgainstReturnsMost(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	id := func(q string) string { return u.idOf(m{"qualifiedId": q}) }

	// Case 1: item need becomes IMPOSSIBLE (needed ticket moved to DROPPED).
	q1 := u.item("alpha", "Item need drops", "")
	dep := u.item("beta", "Will drop", "dana")
	for range 3 {
		u.pass()
		u.runs()
		want(t, u.holderOf(q1) != "", true)
		u.give(q1, nil)
	}
	u.must(200, "PATCH", "/work/"+q1, u.admin, needing(item(dep, "DONE")))
	u.after(time.Minute)
	// Still held by open dep; drop dep after return so at_return was REPORTED and present is DROPPED.
	u.exec(`insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at, snapshot)
		values (gen_random_uuid()::text, 'TICKET', $1, $1, 'UPDATE', 'x', $2, '{"status":"REPORTED"}')`, id(dep), u.now.Add(-2*time.Minute))
	u.must(200, "POST", "/work/"+dep+"/status", u.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	u.pass()
	want(t, u.holderOf(q1) != "", true)

	// Case 2: outside need becomes IMPOSSIBLE after return.
	q2 := u.item("alpha", "Outside need withdrawn", "")
	for range 3 {
		u.pass()
		u.runs()
		want(t, u.holderOf(q2) != "", true)
		u.give(q2, nil)
	}
	u.pass()
	want(t, u.holderOf(q2), "")
	want(t, strings.HasPrefix(u.heldUp(q2), "it was left to nobody 3 times within a day"), true)
	u.after(time.Minute)
	u.exec(`insert into work_need_outside (entity_id, key, kind, release_request, state, current_status, reason, created_at, changed_at)
		values ($1, 'release-request a-rr-9', 'RELEASE_REQUEST', 'a-rr-9', 'IMPOSSIBLE', 'WITHDRAWN', 'withdrawn', $2, $2)`,
		id(q2), u.now)
	u.pass()
	want(t, u.holderOf(q2) != "", true)
}

// maxWorkerWorkspaces caps parallel active worker workspaces (default 2), counting
// STARTED, WORKING and ENDING workspaces until ENDED, setting note and
// nextWorker.reason in both ON and DRY modes without refilling or handing over
// lingering workers, and preserving existing latest-worker assignment (qits-6150).
func TestMaxWorkerWorkspacesCap(t *testing.T) {
	nextReason := func(u *queued) string {
		t.Helper()
		return str(u.page()["nextWorker"].(map[string]any), "reason")
	}

	t.Run("default cap 2 blocks third workspace, counts ENDING until ENDED, and skips refill/handover", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 35)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...) // worker-1: 2 open
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...) // worker-2: 1 open; total 3 <= newWorkerAt(5)
		want(t, u.held(), "worker-1:2 worker-2:1")

		// 2 of 2 workspaces active -> blocked; no worker-3, no handover of worker-1, no refill of worker-2.
		u.pass()
		want(t, u.held(), "worker-1:2 worker-2:1")
		creations, _, ended := u.w.Asked()
		want(t, creations, 2)
		want(t, len(ended), 0)
		wantMsg := "2 of 2 worker workspaces are active, so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)

		// Finish worker-1 so it enters ENDING: its workspace still counts as active until ENDED.
		u.moved("VERIFIED", q[8:10]...)
		u.pass()
		_, _, ended = u.w.Asked()
		want(t, strings.Join(ended, " "), "worker-1")
		want(t, u.held(), "worker-2:1")
		creations, _, _ = u.w.Asked()
		want(t, creations, 2)
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)

		// Once worker-1 is ENDED, active workspaces drops to 1 -> worker-3 spawns.
		u.ends("worker-1", "")
		u.pass()
		want(t, u.held(), "worker-2:1 worker-3:10")
		creations, _, _ = u.w.Asked()
		want(t, creations, 3)
	})

	t.Run("limit 1 uses singular message and respects perWorker without refill", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 1})
		q := u.tickets("alpha", 15)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...) // worker-1: 2 open, had=10
		u.pass()
		want(t, u.held(), "worker-1:2")
		creations, _, ended := u.w.Asked()
		want(t, creations, 1)
		want(t, len(ended), 0)
		wantMsg := "1 of 1 worker workspace is active, so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)
	})

	t.Run("lowering limit below active count blocks until drained", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 3})
		q := u.tickets("alpha", 40)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:9]...) // worker-1: 1 open
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...) // worker-2: 1 open
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[20:29]...) // worker-3: 1 open
		want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1")

		// Lower cap to 1 while 3 workspaces are active.
		u.sets(m{"maxWorkerWorkspaces": 1})
		u.pass()
		want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1")
		wantMsg := "3 worker workspaces are active (limit 1), so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)

		// Drain worker-1 -> still 2 active > limit 1.
		u.moved("VERIFIED", q[9])
		u.pass()
		u.ends("worker-1", "")
		u.pass()
		wantMsg = "2 worker workspaces are active (limit 1), so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)

		// Drain worker-2 -> 1 active == limit 1 -> singular message.
		u.moved("VERIFIED", q[19])
		u.pass()
		u.ends("worker-2", "")
		u.pass()
		wantMsg = "1 of 1 worker workspace is active, so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)

		// Drain worker-3 -> 0 active < limit 1 -> worker-4 spawns.
		u.moved("VERIFIED", q[29])
		u.pass()
		u.ends("worker-3", "")
		u.pass()
		want(t, u.held(), "worker-4:10")
	})

	t.Run("dry mode reports cap in note and nextWorker.reason without spawning", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		u.sets(m{"mode": "DRY"})
		u.pass()
		wantMsg := "2 of 2 worker workspaces are active, so no further worker workspace is created"
		want(t, u.note(), wantMsg)
		want(t, nextReason(u), wantMsg)
		want(t, len(u.page()["actions"].([]any)), 0)
		creations, _, ended := u.w.Asked()
		want(t, creations, 2)
		want(t, len(ended), 0)
	})

	t.Run("latest worker with free places still receives new items while cap is reached", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 12)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...) // worker-1: 2 open, had=10
		u.pass()                       // worker-2 spawns and takes q[10], q[11] (had=2 < 10)
		u.runs()
		want(t, u.held(), "worker-1:2 worker-2:2")

		// Adding 3 more tickets assigns them to worker-2 (latest worker with free places) even though 2 of 2 workspaces are active.
		more := u.tickets("beta", 3)
		u.pass()
		want(t, u.held(), "worker-1:2 worker-2:5")
		for _, id := range more {
			want(t, u.holderOf(id), "worker-2")
		}
		creations, _, _ := u.w.Asked()
		want(t, creations, 2)
	})
}

// When workersPerWorkspace > 1 and active workspaces equal maxWorkerWorkspaces,
// a new worker may still be spawned if an existing workspace has room and at least
// one non-ending, non-refused worker; otherwise creation is blocked (qits-6150).
func TestMaxWorkerWorkspacesSharedWorkspace(t *testing.T) {
	t.Run("allows joining non-ending shared workspace at limit and blocks once full", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "workersPerWorkspace": 2, "maxWorkerWorkspaces": 2})
		q := u.tickets("alpha", 55)

		// worker-1 on ws 1.
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:9]...)
		// worker-2 joins ws 1 (1 workspace active, full 2/2).
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		// worker-3 spawns on ws 2 (2 workspaces active, ws 2 has 1/2 -> joinable).
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[20:29]...)
		want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1")

		// active == 2 == limit, but ws 2 has room (1 < 2) and worker-3 is WORKING -> worker-4 joins ws 2.
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[30:39]...)
		want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1 worker-4:1")
		creations, _, _ := u.w.Asked()
		want(t, creations, 4)

		// Now both ws 1 (2/2) and ws 2 (2/2) are full -> worker-5 is blocked.
		u.pass()
		want(t, u.held(), "worker-1:1 worker-2:1 worker-3:1 worker-4:1")
		creations, _, _ = u.w.Asked()
		want(t, creations, 4)
		want(t, u.note(), "2 of 2 worker workspaces are active, so no further worker workspace is created")
	})

	t.Run("blocks at limit when only workspace with room is ending or start-refused", func(t *testing.T) {
		for _, mode := range []string{"ending", "refused"} {
			t.Run(mode, func(t *testing.T) {
				u := queue(t, apigen.WorkQueueModeOn)
				u.sets(m{"targetPerWorker": 10, "workersPerWorkspace": 2, "maxWorkerWorkspaces": 2})
				if mode == "refused" {
					u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
					u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
				}
				q := u.tickets("alpha", 40)
				u.pass()
				u.runs()
				u.moved("VERIFIED", q[0:9]...)
				u.pass()
				u.runs()
				u.moved("VERIFIED", q[10:19]...)
				u.pass()
				u.runs()
				u.moved("VERIFIED", q[20:29]...)
				// ws 1 has worker-1 & worker-2 (full 2/2); ws 2 has worker-3 (1/2).
				if mode == "ending" {
					u.w.Change("worker-3", func(x *workspaces.Worker) { x.State = workspaces.WorkerEnding })
				} else {
					// worker-3 is CLAUDE (with StartRefusal); next turn is AGY, so StartRefusal doesn't trip
					// the same-harness refusal guard in create(), letting activeWorkerWorkspaces evaluate canJoin.
					u.w.Change("worker-3", func(x *workspaces.Worker) { x.StartRefusal = "container crashed" })
				}
				u.pass()
				creations, _, _ := u.w.Asked()
				want(t, creations, 3)
				want(t, u.note(), "2 of 2 worker workspaces are active, so no further worker workspace is created")
			})
		}
	})

	t.Run("blocks when active exceeds limit even if a shared workspace has room", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "maxWorkerWorkspaces": 3})
		q := u.tickets("alpha", 40)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:9]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[20:29]...)
		// 3 distinct workspaces (1 worker each). Lower limit to 2 and enable sharing: active(3) > limit(2) still blocks.
		u.sets(m{"workersPerWorkspace": 2, "maxWorkerWorkspaces": 2})
		u.pass()
		creations, _, _ := u.w.Asked()
		want(t, creations, 3)
		want(t, u.note(), "3 worker workspaces are active (limit 2), so no further worker workspace is created")
	})
}

// Workers without a workspaceId (pending placement) each count as 1 distinct active
// workspace and cannot be joined (qits-6150).
func TestMaxWorkerWorkspacesPendingUnplaced(t *testing.T) {
	t.Run("unplaced worker counts toward limit", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:8]...)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		u.w.Change("worker-2", func(x *workspaces.Worker) { x.WorkspaceID = nil })
		u.pass()
		creations, _, _ := u.w.Asked()
		want(t, creations, 2)
		want(t, u.note(), "2 of 2 worker workspaces are active, so no further worker workspace is created")
	})

	t.Run("two unplaced workers cannot be joined even with workersPerWorkspace > 1", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "workersPerWorkspace": 2, "maxWorkerWorkspaces": 2})
		q := u.tickets("alpha", 30)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:9]...)
		u.w.Change("worker-1", func(x *workspaces.Worker) { x.WorkspaceID = nil })
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		u.w.Change("worker-2", func(x *workspaces.Worker) { x.WorkspaceID = nil })
		u.pass()
		creations, _, _ := u.w.Asked()
		want(t, creations, 2)
		want(t, u.note(), "2 of 2 worker workspaces are active, so no further worker workspace is created")
	})

	t.Run("placed workspace with room can still be joined alongside an unplaced worker", func(t *testing.T) {
		u := queue(t, apigen.WorkQueueModeOn)
		u.sets(m{"targetPerWorker": 10, "workersPerWorkspace": 2, "maxWorkerWorkspaces": 2})
		q := u.tickets("alpha", 35)
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[0:9]...)
		// Make worker-1 unplaced so worker-2 allocates ws 1 (1/2) on its own.
		u.w.Change("worker-1", func(x *workspaces.Worker) { x.WorkspaceID = nil })
		u.pass()
		u.runs()
		u.moved("VERIFIED", q[10:19]...)
		// Now active = 1 (ws 1 with worker-2) + 1 (unplaced worker-1) = 2, and ws 1 has room (1/2) -> worker-3 joins ws 1.
		u.pass()
		creations, _, _ := u.w.Asked()
		want(t, creations, 3)
	})
}

// Default split thresholds (perWorker=10, targetPerWorker=20): a worker starts
// with up to perWorker open items, gets topped up as items finish until its
// lifetime total reaches targetPerWorker, then drains and retires at
// targetPerWorker while the next worker spawns once open drops to newWorkerAt
// (qits-6222).
func TestWorkerTopUpAndLifetimeTarget(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	q := u.tickets("alpha", 35)

	// Pass 1: worker-1 gets its initial perWorker (10) items; still below targetPerWorker (20).
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:10")
	w1 := u.workerRow("worker-1")
	want(t, w1["open"].(float64), float64(10))
	want(t, w1["had"].(float64), float64(10))
	want(t, w1["note"], nil)

	// Finishing 4 items drops open to 6; next pass tops worker-1 back up to 10 open (had=14) without spawning worker-2.
	u.moved("VERIFIED", q[0:4]...)
	u.pass()
	want(t, u.held(), "worker-1:10")
	w1 = u.workerRow("worker-1")
	want(t, w1["open"].(float64), float64(10))
	want(t, w1["had"].(float64), float64(14))
	want(t, w1["note"], nil)
	creations, _, _ := u.w.Asked()
	want(t, creations, 1)

	// Finishing 8 more items drops open to 2; next pass tops worker-1 up with only 6 more (to reach targetPerWorker=20).
	u.moved("VERIFIED", q[4:12]...)
	u.pass()
	want(t, u.held(), "worker-1:8")
	w1 = u.workerRow("worker-1")
	want(t, w1["open"].(float64), float64(8))
	want(t, w1["had"].(float64), float64(20))
	want(t, str(w1, "note"), "it has had its 20 items")
	creations, _, _ = u.w.Asked()
	want(t, creations, 1)

	// Finishing 3 more drops open to 5 (<= newWorkerAt=5); worker-1 gets no more (at targetPerWorker=20), so worker-2 spawns and takes 10.
	u.moved("VERIFIED", q[12:15]...)
	u.pass()
	want(t, u.held(), "worker-1:5 worker-2:10")
	creations, _, ended := u.w.Asked()
	want(t, creations, 2)
	want(t, len(ended), 0)

	// Finishing worker-1's remaining 5 items retires worker-1 with targetPerWorker in its reason.
	u.moved("VERIFIED", q[15:20]...)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, u.w.Reasons[0], "It has had its 20 items, and none is open.")
}

// Warm-worker eligibility, idle retirement, and comesNext all follow
// targetPerWorker rather than perWorker (qits-6222).
func TestTargetPerWorkerWarmEligibilityAndComesNext(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 2, "targetPerWorker": 4, "newWorkerAt": 1})
	q := u.tickets("alpha", 2)

	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:2")
	// At open == perWorker (2 > newWorkerAt 1), comesNext reports itemsLeft without saying it takes next ones first.
	want(t, u.next(), "CLAUDE, 1 left")
	want(t, u.workerRow("worker-1")["note"], nil)

	// Finish 1 item (open=1 <= newWorkerAt=1, open < perWorker=2, had=2 < targetPerWorker=4): comesNext reports remaining target items.
	u.moved("VERIFIED", q[0])
	u.pass()
	want(t, u.next(), "CLAUDE, 0 left. worker-1 has 2 of its 4 items to come, so it takes the next ones first.")

	// Finish the 2nd item (open=0, had=2 == perWorker < targetPerWorker=4): worker-1 stays warm past idleGrace.
	u.moved("VERIFIED", q[1])
	u.after(11 * time.Minute)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, len(ended), 0)
	want(t, str(u.workerRow("worker-1"), "state"), workspaces.WorkerWorking)

	// New items go to warm worker-1 until had == targetPerWorker (4), then idle worker-1 retires immediately.
	more := u.tickets("beta", 2)
	u.pass()
	want(t, u.held(), "worker-1:2")
	creations, _, _ := u.w.Asked()
	want(t, creations, 1)
	want(t, str(u.workerRow("worker-1"), "note"), "it has had its 4 items")

	u.moved("VERIFIED", more...)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, u.w.Reasons[0], "It has had its 4 items, and none is open.")
}

// When no new worker can be created (capacity refusal), overflow refill still
// assigns beyond targetPerWorker up to refillTo (5) open items (qits-6222).
func TestRefillOverflowsPastTargetPerWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 3, "targetPerWorker": 6, "newWorkerAt": 2})
	q := u.tickets("alpha", 15)

	// worker-1 takes 3, finishes 3, tops up with 3 more -> had=6 == targetPerWorker.
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:3")
	u.moved("VERIFIED", q[0:3]...)
	u.pass()
	want(t, u.held(), "worker-1:3")
	want(t, u.workerRow("worker-1")["had"].(float64), float64(6))
	want(t, str(u.workerRow("worker-1"), "note"), "it has had its 6 items")

	// Drop open to 1 (<= newWorkerAt=2) while capacity is exhausted -> refill tops worker-1 up to 5 open (had=10 > targetPerWorker=6).
	u.moved("VERIFIED", q[3:5]...)
	u.w.Set(false, nil, noSpace, false)
	u.capacity(0)
	u.pass()
	want(t, u.held(), "worker-1:5")
	w1 := u.workerRow("worker-1")
	want(t, w1["open"].(float64), float64(5))
	want(t, w1["had"].(float64), float64(10))
	want(t, str(w1, "note"), "it has had its 6 items")
}
