package work_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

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
}

func queue(t *testing.T, mode config.QueueMode) *queued {
	o := orphans(t)
	u := &queued{orphanage: o, w: &testkit.Workers{Holders: o.h, Now: o.env.Deps.Now}, room: &testkit.Leases{}}
	u.capacity(3)
	o.env.Deps.Workers, o.env.Deps.Capacity, o.env.Deps.Config.Queue = u.w, u.room, mode
	return u
}

func (u *queued) capacity(grantable int) {
	u.room.Room = &systemleases.Capacity{Grantable: grantable, Targets: []systemleases.TargetCapacity{{Name: "ws", Grantable: grantable}}}
}

func (u *queued) pass() {
	u.t.Helper()
	u.after(30 * time.Second)
	if err := (work.Service{D: u.env.Deps}).PassQueue(context.Background()); err != nil {
		u.t.Fatal(err)
	}
}

// runs lets every worker that has not run yet run.
func (u *queued) runs() {
	for i := range 20 {
		u.w.Change(fmt.Sprintf("worker-%d", i), func(x *workspaces.Worker) {
			if x.State == workspaces.WorkerStarted {
				x.State, x.RunState = workspaces.WorkerWorking, "RUNNING"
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

// Ten are in work while there are more, of every project; the eleventh waits
// until one of them is VERIFIED (criteria 1, 3, 17 and 18).
func TestTheQueueKeepsTenItemsInWork(t *testing.T) {
	u := queue(t, config.QueueOn)
	a, b := u.tickets("alpha", 7), u.tickets("beta", 7)
	u.env.Bus.Reset()
	u.pass()
	want(t, u.held(), "worker-1:10")
	want(t, u.holderOf(a[0])+u.holderOf(b[2]), "worker-1worker-1")
	want(t, u.named("next"), strings.Join(b[3:], " "))
	want(t, u.page()["open"].(float64), 10)
	got := u.assigned()
	want(t, len(got), 10)
	if got[0]["assigneeId"] != testkit.HolderID("worker-1") || got[0]["claimed"] != true || got[0]["changedBy"] != "qits-projects" {
		t.Fatal(got[0])
	}
	for range 3 {
		u.pass()
	}
	n, prompts, _ := u.w.Asked()
	want(t, n, 1)
	want(t, prompts[0], config.DefaultWorkers.Prompt)
	want(t, u.note(), "")

	// The worker has had its ten, so the next two make a second one.
	u.runs()
	u.moved("VERIFIED", a[0])
	u.moved("DONE", a[1])
	u.pass()
	want(t, u.held(), "worker-1:8 worker-2:2")
	want(t, u.holderOf(a[0]), "worker-1")
	// It has a free place, so there is no third.
	u.runs()
	u.moved("VERIFIED", a[2])
	u.pass()
	want(t, u.held(), "worker-1:7 worker-2:3")
}

// The epic's examples: A has finished nine of its ten and got nine more by hand,
// so ten are open and nobody else gets anything (criterion 4).
func TestByHandAWorkerGetsMoreThanItsTen(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueDry)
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
	want(t, strings.Join(said, "\n"), "A new worker is created: 1 items are in work, and no worker has a free place.\n"+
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
	for _, mode := range []config.QueueMode{"", config.QueueOff} {
		u := queue(t, mode)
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

// The first status and the numbers are those of project.yml (criteria 15, 17).
func TestTheQueuesSettings(t *testing.T) {
	u := queue(t, config.QueueOn)
	if _, err := u.env.Deps.DB.Exec(t.Context(),
		`update work_queue set settings = '{"open": 3, "perWorker": 2, "startAt": "READY_FOR_DEV", "prompt": "Go."}'`); err != nil {
		t.Fatal(err)
	}
	q := u.tickets("alpha", 5)
	u.moved("READY_FOR_DEV", q[1:]...)
	u.pass()
	want(t, u.held(), "worker-1:2")
	u.pass() // the first one has not run yet
	n, prompts, _ := u.w.Asked()
	want(t, n, 1)
	want(t, prompts[0], "Go.")
	want(t, u.note(), "worker-1 was created and has not run yet, so no further worker is created")
	u.runs()
	u.pass()
	want(t, u.held(), "worker-1:2 worker-2:1")
	want(t, u.holderOf(q[0]), "")
}

// A worker that gave an item back gets another one, and the item goes to
// another worker when its need is met (criterion 2).
func TestAReturnedItemGoesToAnotherWorker(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	want(t, u.named("next"), late)
}

// With two workers that have a place, the item goes to the one that did not give
// it back, though it is the younger one.
func TestAReturnedItemAvoidsWhoGaveItBack(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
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

// A worker ends when its ten are done, or when there is nothing for it; not
// while it has an open item, and not when it was just made (criterion 5).
func TestWhenAWorkerEnds(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	want(t, strings.Join(ended, " "), "worker-1") // had ten; worker-2 is new
	u.after(11 * time.Minute)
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
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
	u.h.AddAgents("bot")
	q := u.item("alpha", "One", "bot")
	u.h.SetAgentState("bot", "REMOVED")
	u.pass()
	want(t, u.holderOf(q), "bot")
}

// Without room there is one try; then the workers are filled up to five, also
// beyond their ten, and the next try comes with another capacity or after an
// hour (criterion 12).
func TestNoRoomForAnotherWorker(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	want(t, u.held(), "worker-1:5 worker-2:5")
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

// A lost answer, or a restart before it, makes no second worker.
func TestALostAnswerMakesNoSecondWorker(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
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
	want(t, u.note(), "qits-workspaces creates no workers now (QITS_WORKSPACES_WORKERS_ENABLED)")
}

// Passes at the same time assign ten, once each, and make one worker.
func TestTwoReplicasOfTheQueue(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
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

// Somebody who takes an item, or fills up the ten, while the pass runs wins.
func TestAPersonIsFasterThanTheQueue(t *testing.T) {
	u := queue(t, config.QueueOn)
	q := u.tickets("alpha", 3)
	u.w.OnCreate = func() { u.give(q[0], "dana") }
	u.pass()
	want(t, u.held(), "dana:1 worker-1:2")
	want(t, u.holderOf(q[0]), "dana")

	u = queue(t, config.QueueOn)
	q = u.tickets("alpha", 12)
	u.h.AddAgent(workspaces.LiveAgent{Name: "developer", Kind: workspaces.KindStanding})
	u.w.OnCreate = func() {
		for _, x := range q[:9] {
			u.hand(x, "developer")
		}
	}
	u.pass()
	want(t, u.held(), "developer:9 worker-1:1")
	n, _, _ := u.w.Asked()
	want(t, n, 1)
}

// The holds that the version before did not write are made good, and an item
// that was created with a holder has one.
func TestTheHoldsOfAnOlderVersion(t *testing.T) {
	u := queue(t, config.QueueOn)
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
	u := queue(t, config.QueueOn)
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
	for mode, workID := range map[config.QueueMode]string{config.QueueOff: "", config.QueueOn: "alpha-1"} {
		u := queue(t, mode)
		u.h.AddAgents("bot")
		q := u.item("alpha", "One", "bot")
		u.w.Set(false, errors.New("down"), nil, false)
		u.offerTo(work.EndedAgentsConsumer, "AgentRemoved", m{"agentId": testkit.HolderID("bot"), "reason": "DISCARDED", "workId": workID})
		want(t, u.holderOf(q), "")
	}
}
