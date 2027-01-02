package work_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const workers = "/workers"

// Without a setting ten are in work and the queue is off; each change is kept
// with who and when (qits-5552, criteria 1 and 4).
func TestTheQueueIsSetByHand(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	set := func() map[string]any { return u.page()["settings"].(map[string]any) }
	want(t, str(u.page(), "mode"), "OFF")
	want(t, set()["newWorkerAt"].(float64), 5)
	want(t, set()["workersPerWorkspace"].(float64), 1)
	want(t, set()["maxWorkerWorkspaces"].(float64), 2)
	want(t, set()["perWorker"].(float64), 10)
	want(t, set()["targetPerWorker"].(float64), 20)
	want(t, set()["changedBy"], nil)
	want(t, set()["changedAt"], nil)

	got := u.sets(m{"mode": "DRY", "perWorker": 12, "newWorkerAt": 0})
	want(t, str(got, "mode"), "DRY")
	want(t, got["settings"].(map[string]any)["maxWorkerWorkspaces"].(float64), 2)
	want(t, got["settings"].(map[string]any)["targetPerWorker"].(float64), 20)
	u.after(time.Hour)
	got = u.sets(m{"workersPerWorkspace": 2})["settings"].(map[string]any)
	want(t, got["perWorker"].(float64), 12)
	want(t, got["targetPerWorker"].(float64), 20)
	want(t, got["newWorkerAt"].(float64), 0)
	want(t, got["workersPerWorkspace"].(float64), 2)
	want(t, got["maxWorkerWorkspaces"].(float64), 2)
	want(t, str(got, "changedAt"), "2026-12-23T10:00:00Z")
	want(t, str(got, "changedBy") != "", true)
	want(t, str(u.page(), "mode"), "DRY")
	u.sets(m{"newWorkerAt": 0}) // changes nothing
	want(t, u.count("select count(*) from work_queue_setting"), 2)

	// Setting targetPerWorker persists, partial PATCH preserves it, and raising perWorker
	// without targetPerWorker auto-clamps targetPerWorker up to perWorker (qits-6222).
	got = u.sets(m{"targetPerWorker": 15})["settings"].(map[string]any)
	want(t, got["targetPerWorker"].(float64), 15)
	got = u.sets(m{"perWorker": 25})["settings"].(map[string]any)
	want(t, got["perWorker"].(float64), 25)
	want(t, got["targetPerWorker"].(float64), 25) // auto-clamped from 15 to 25
	got = u.sets(m{"perWorker": 12})["settings"].(map[string]any)
	want(t, got["perWorker"].(float64), 12)
	want(t, got["targetPerWorker"].(float64), 25) // lowering perWorker keeps targetPerWorker
	got = u.sets(m{"targetPerWorker": 100})["settings"].(map[string]any)
	want(t, got["targetPerWorker"].(float64), 100)
	want(t, u.count("select count(*) from work_queue_setting"), 6)

	// Setting maxWorkerWorkspaces persists and partial PATCH omitting it preserves the value (qits-6150).
	got = u.sets(m{"maxWorkerWorkspaces": 1})["settings"].(map[string]any)
	want(t, got["maxWorkerWorkspaces"].(float64), 1)
	got = u.sets(m{"maxWorkerWorkspaces": 50})["settings"].(map[string]any)
	want(t, got["maxWorkerWorkspaces"].(float64), 50)
	got = u.sets(m{"workersPerWorkspace": 3})["settings"].(map[string]any)
	want(t, got["maxWorkerWorkspaces"].(float64), 50)
	want(t, got["targetPerWorker"].(float64), 100)
	want(t, set()["maxWorkerWorkspaces"].(float64), 50)
	want(t, u.count("select count(*) from work_queue_setting"), 9)

	for body, why := range map[string]m{"Nothing to set": {}, "perWorker must be from 1 to 50": {"perWorker": 0}, "from 1 to 50": {"perWorker": 51},
		"targetPerWorker must be from 1 to 100": {"targetPerWorker": 0}, "from 1 to 100": {"targetPerWorker": 101},
		"targetPerWorker (11) must be at least perWorker (12): ": {"targetPerWorker": 11},
		"targetPerWorker (10) must be at least perWorker (15): ": {"perWorker": 15, "targetPerWorker": 10},
		"newWorkerAt must be from 0 to 49":                       {"newWorkerAt": 50}, "from 0 to 49": {"newWorkerAt": -1}, "newWorkerAt (12) must be lower than perWorker (12): ": {"newWorkerAt": 12},
		"workersPerWorkspace must be from 1 to 10": {"workersPerWorkspace": 11},
		"maxWorkerWorkspaces must be from 1 to 50": {"maxWorkerWorkspaces": 0}, "must be from 1 to 50": {"maxWorkerWorkspaces": 51}, "": {"mode": "MAYBE"}} {
		if code, got := u.call("PATCH", "/work/queue", u.admin, why); code != 400 || !strings.Contains(str(got, "message"), body) {
			t.Fatal(code, got)
		}
	}
	want(t, u.count("select count(*) from work_queue_setting"), 9)
}

// Who may change the queue and its workers; everybody else may look (criterion 5).
func TestWhoSetsTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	u.platformProject()
	worker := testkit.HolderID("nobody")
	doors := map[string]m{"PATCH /work/queue": {"perWorker": 9}, "POST /workers": {}, "POST /workers/" + worker + "/end": {}}
	for name, c := range map[string]struct {
		token string
		may   bool
	}{
		"an admin":             {u.admin, true},
		"an admin agent":       {u.env.Idp.MintClaims(t, m{}, "qits:admin-agent"), true},
		"the platform's desk":  {u.platformDesk(), true},
		"its desk, claimless":  {u.claimlessDesk(), true},
		"another desk":         {u.env.Idp.MintClaims(t, m{"project": "p-alpha"}, "qits:agent", "qits:desk", "qits:desk-admin"), false},
		"a desk without admin": {u.env.Idp.MintClaims(t, m{"project": "p-alpha"}, "qits:agent", "qits:desk"), false},
		"an agent":             {u.freeWorker("w"), false},
	} {
		for door, body := range doors {
			method, path, _ := strings.Cut(door, " ")
			code, got := u.call(method, path, c.token, body)
			if (code != http.StatusForbidden) != c.may {
				t.Fatal(name, door, code, got)
			}
		}
		u.must(200, "GET", "/work/queue", c.token, nil)
		u.must(200, "GET", workers, c.token, nil)
	}
}

// OFF is off at once: a pass that runs gives nothing more.
func TestOffStopsThePassThatRuns(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 3)
	u.w.OnCreate = func() { u.sets(m{"mode": "OFF"}) }
	u.pass()
	want(t, u.held(), "")
	u.pass()
	want(t, u.held(), "")
}

func (u *queued) made(key string) map[string]any {
	u.t.Helper()
	return u.must(200, "POST", workers, u.admin, m{"requestKey": key})
}

// A worker made by hand: with the queue off, beside one that has not run, once
// for each key, and it is not idle for an hour.
func TestAWorkerMadeByHand(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	one := u.made("a")
	want(t, str(one, "name")+" "+str(one, "state"), "worker-1 STARTED")
	want(t, str(one, "createdBy") != "", true)
	want(t, len(one["openItems"].([]any)), 0)
	want(t, str(u.made("a"), "name"), "worker-1")
	want(t, str(u.made("b"), "name"), "worker-2")
	want(t, u.count("select count(*) from worker_by_hand where action = 'CREATE'"), 2)

	u.runs()
	u.sets(m{"mode": "ON"})
	u.after(50 * time.Minute)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, len(ended), 0)
	u.after(15 * time.Minute)
	u.pass()
	_, _, ended = u.w.Asked()
	want(t, strings.Join(ended, " "), "worker-1")
	want(t, str(u.workerRow("worker-2"), "state"), workspaces.WorkerWorking)
}

// What qits-workspaces refuses is handed through with its name.
func TestAWorkerThatIsRefused(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	for _, c := range []struct {
		err  error
		code int
		name string
	}{
		{noSpace, 409, "NO_SPACE_AVAILABLE"},
		{&workspaces.WorkerRefused{Status: 409, Code: workspaces.WorkersOff, Message: "off"}, 409, "WORKERS_OFF"},
		{&workspaces.WorkerRefused{Status: 503, Code: "CAPACITY_UNKNOWN", Message: "unknown"}, 503, "CAPACITY_UNKNOWN"},
		{&workspaces.WorkerRefused{Status: 403, Message: "no"}, 503, ""},
		{errors.New("connection reset"), 503, ""},
	} {
		u.w.Set(false, nil, c.err, false)
		code, got := u.call("POST", workers, u.admin, m{})
		if code != c.code || str(got, "error") != c.name || str(got, "message") == "" {
			t.Fatal(c, code, got)
		}
	}
	u.w.Set(true, nil, nil, false)
	want(t, u.must(200, "GET", workers, u.admin, nil)["enabled"], false)
	u.w.Set(false, errors.New("down"), nil, false)
	if code, got := u.call("GET", workers, u.admin, nil); code != 503 {
		t.Fatal(code, got)
	}
	want(t, u.count("select count(*) from worker_by_hand"), 0)
}

// An orderly end by hand names the items it releases, keeps them until the
// worker is gone, and gives it nothing more; force ends it at once, and what it
// left is on its items, also with the queue off.
func TestAWorkerEndedByHand(t *testing.T) {
	for _, mode := range []apigen.WorkQueueMode{apigen.WorkQueueModeOff, apigen.WorkQueueModeOn} {
		u := queue(t, mode)
		id := str(u.made("a"), "id")
		u.runs()
		q := u.tickets("alpha", 3)
		u.hand(q[0], "worker-1")
		u.hand(q[1], "worker-1")
		u.moved("VERIFIED", q[1])
		names := func(w map[string]any) string {
			var out []string
			for _, x := range w["openItems"].([]any) {
				out = append(out, str(x.(map[string]any), "qualifiedId"))
			}
			return strings.Join(out, " ")
		}
		listed := u.must(200, "GET", workers, u.admin, nil)["workers"].([]any)[0].(map[string]any)
		want(t, names(listed), q[0])

		got := u.must(200, "POST", workers+"/"+strings.ToUpper(id)+"/end", u.admin, m{"reason": "Not needed."})
		want(t, str(got, "state"), "ENDING")
		want(t, names(got), q[0])
		want(t, str(got, "endingBy") != "", true)
		want(t, strings.HasPrefix(u.w.Reasons[0], "Ended by hand by ") && strings.HasSuffix(u.w.Reasons[0], ". Not needed."), true)
		want(t, u.holderOf(q[0]), "worker-1")
		u.pass()
		want(t, u.holderOf(q[2]) == "worker-1", false)

		got = u.must(200, "POST", workers+"/"+id+"/end", u.admin, m{"force": true})
		want(t, str(got, "state")+fmt.Sprint(u.w.Forced), "ENDING[false true]") // ENDED comes with a later look
		want(t, names(got), q[0])
		u.ends("worker-1", "2 commits")
		want(t, u.holderOf(q[0]), "")
		want(t, u.isReturned(q[0]), true)
		want(t, strings.Contains(strings.Join(u.said(q[0]), " "), "What it left behind, on any of its items: 2 commits"), true)
	}
}

// An end that is refused leaves no trace, and one that got no answer does.
func TestTheEndOfNoWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	for _, id := range []string{"nonsense", testkit.HolderID("nobody")} {
		if code, got := u.call("POST", workers+"/"+id+"/end", u.admin, m{}); code != 404 {
			t.Fatal(code, got)
		}
	}
	want(t, u.count("select count(*) from worker_by_hand"), 0)
	id := str(u.made("a"), "id")
	u.w.EndErr = errors.New("timeout")
	if code, got := u.call("POST", workers+"/"+id+"/end", u.admin, m{}); code != 503 {
		t.Fatal(code, got)
	}
	want(t, u.count("select count(*) from worker_by_hand where action = 'END'"), 1)
	if code, got := u.call("POST", workers+"/"+id+"/end", u.admin, m{"reason": strings.Repeat("x", 501)}); code != 400 {
		t.Fatal(code, got)
	}
}

// The end asked for while a pass runs, after it read the workers: the pass gives
// that worker nothing.
func TestAnEndDuringAPass(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	id := str(u.made("a"), "id")
	u.runs()
	u.w.EndErr = errors.New("still under way")
	q := u.tickets("alpha", 1)
	if code, _ := u.call("POST", workers+"/"+id+"/end", u.admin, m{}); code != 503 {
		t.Fatal(code)
	}
	u.pass()
	want(t, u.holderOf(q[0]), "")
	// It never came to that end, so the worker goes on.
	u.after(time.Minute)
	u.pass()
	want(t, u.holderOf(q[0]), "worker-1")
}

// The texts that speak of the queue reflect work_queue_setting dynamically
// without any boot pass or DB surface write (qits-5423, qits-6154).
func TestTheTextsFollowTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	texts := agentconfig.Service{D: u.env.Deps}
	follows := func(on bool) {
		t.Helper()
		for _, key := range []string{agentdefaults.ProjectDelivery, agentdefaults.GuideKey("desk")} {
			c, err := texts.Surface(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			want(t, c.SystemPrompt == agentdefaults.ShippedForQueue(key, on).SystemPrompt, true)
			want(t, c.Shipped, true)
		}
	}
	follows(false)
	u.sets(m{"mode": "ON"})
	follows(true)
	u.sets(m{"mode": "OFF"})
	follows(false)
	u.exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('ON', 10, 5, 1, 'x', 'x', now())`)
	follows(true)
	u.exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('OFF', 10, 5, 1, 'x', 'x', now())`)
	follows(false)
}

// GET /work/loads counts open epics and tickets per holder across all projects,
// excluding VERIFIED, DONE and DROPPED items as well as features, tasks and issues (qits-5414).
func TestWorkLoadsAcrossProjects(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	a := u.tickets("alpha", 3)
	b := u.tickets("beta", 2)
	u.w.Holders.AddUser("alice")
	aliceID := testkit.HolderID("alice")
	w1 := u.made("w1")
	w1ID := str(w1, "id")

	// Assign a[0] (open) and a[1] (will be VERIFIED) and b[0] (open, second project) to worker-1.
	u.must(200, "PATCH", "/work/"+a[0], u.admin, m{"assigneeType": "AGENT", "assigneeId": w1ID})
	u.must(200, "PATCH", "/work/"+a[1], u.admin, m{"assigneeType": "AGENT", "assigneeId": w1ID})
	u.must(200, "PATCH", "/work/"+b[0], u.admin, m{"assigneeType": "AGENT", "assigneeId": w1ID})
	// Assign b[1] (open) to user alice.
	u.must(200, "PATCH", "/work/"+b[1], u.admin, m{"assigneeType": "USER", "assigneeId": aliceID})
	// Move a[1] to VERIFIED and a[2] to DROPPED (assigned to alice first).
	u.must(200, "PATCH", "/work/"+a[2], u.admin, m{"assigneeType": "USER", "assigneeId": aliceID})
	u.exec(`update entity set status = 'VERIFIED' where number = 2 and project_id = (select id from project where slug = 'alpha')`)
	u.exec(`update entity set status = 'DROPPED' where number = 3 and project_id = (select id from project where slug = 'alpha')`)

	got := u.must(200, "GET", "/work/loads", u.admin, nil)
	want(t, got["perWorker"].(float64), float64(10))
	want(t, got["targetPerWorker"].(float64), float64(20))
	byID := map[string]float64{}
	for _, raw := range got["holders"].([]any) {
		h := raw.(m)
		byID[str(h, "assigneeType")+":"+str(h, "assigneeId")] = h["openItems"].(float64)
	}
	want(t, byID["AGENT:"+w1ID], float64(2))
	want(t, byID["USER:"+aliceID], float64(1))
	want(t, len(byID), 2)

	// Changing perWorker and targetPerWorker updates the limits returned by /work/loads.
	u.sets(m{"perWorker": 15, "targetPerWorker": 30})
	got = u.must(200, "GET", "/work/loads", u.admin, nil)
	want(t, got["perWorker"].(float64), float64(15))
	want(t, got["targetPerWorker"].(float64), float64(30))
}

// POST /workers with item creates a worker and assigns the item to it in one call;
// if the item cannot be assigned (before or during creation), no worker is left behind (qits-5414).
func TestCreateWorkerWithItem(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	q := u.tickets("alpha", 3)
	u.w.Holders.AddUser("alice")
	aliceID := testkit.HolderID("alice")

	// Creating a worker with an unassigned item assigns it in one call.
	created := u.must(200, "POST", workers, u.admin, m{"requestKey": "with-item", "item": q[0], "expectedAssigneeId": ""})
	want(t, str(created, "name"), "worker-1")
	want(t, u.holderOf(q[0]), "worker-1")
	openItems := created["openItems"].([]any)
	want(t, len(openItems), 1)
	want(t, str(openItems[0].(m), "qualifiedId"), q[0])

	// Refused before creation when the item is already held and overwriteAssignee is not set.
	if code, got := u.call("POST", workers, u.admin, m{"item": q[0]}); code != 409 || str(got, "error") != "ASSIGNEE_HELD" {
		t.Fatal(code, got)
	}
	want(t, len(u.must(200, "GET", workers, u.admin, nil)["workers"].([]any)), 1)

	// Refused before creation when expectedAssigneeId does not match.
	if code, got := u.call("POST", workers, u.admin, m{"item": q[0], "expectedAssigneeId": aliceID}); code != 409 || str(got, "error") != "ASSIGNEE_CHANGED" {
		t.Fatal(code, got)
	}
	want(t, len(u.must(200, "GET", workers, u.admin, nil)["workers"].([]any)), 1)

	// Handing over a held item succeeds when expectedAssigneeId matches.
	created2 := u.must(200, "POST", workers, u.admin, m{"item": q[0], "expectedAssigneeId": str(created, "id"), "overwriteAssignee": true})
	want(t, str(created2, "name"), "worker-2")
	want(t, u.holderOf(q[0]), "worker-2")

	// Race condition: someone takes q[1] while CreateWorker is in flight -> worker is ended by force, no worker left behind.
	u.w.OnCreate = func() {
		u.w.OnCreate = nil
		u.must(200, "PATCH", "/work/"+q[1], u.admin, m{"assigneeType": "USER", "assigneeId": aliceID})
	}
	if code, got := u.call("POST", workers, u.admin, m{"item": q[1], "expectedAssigneeId": ""}); code != 409 || str(got, "error") != "ASSIGNEE_CHANGED" {
		t.Fatal(code, got)
	}
	want(t, u.holderOf(q[1]), "alice")
	want(t, len(u.w.Forced), 1)
	want(t, u.w.Forced[0], true)

	// Unknown item -> 404, no extra worker created.
	if code, _ := u.call("POST", workers, u.admin, m{"item": "alpha-999"}); code != 404 {
		t.Fatal(code)
	}
	// Expectation without item -> 400.
	if code, _ := u.call("POST", workers, u.admin, m{"overwriteAssignee": true}); code != 400 {
		t.Fatal(code)
	}
}

// qits-5866: both queue-created and hand-created workers pass perWorker, and
// GET /workers exposes the memory and OOM fields from qits-workspaces.
func TestWorkerMemoryAndPerWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 15, "newWorkerAt": 5})
	u.tickets("alpha", 1)
	u.pass()
	u.made("hand-key")
	want(t, len(u.w.PerWorker), 2)
	want(t, u.w.PerWorker[0], 15)
	want(t, u.w.PerWorker[1], 15)

	oomAt := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	mem, target, initial, oomMem, grantMem := int32(8192), int32(6144), int32(10240), int32(4096), int32(8192)
	grantItem := "alpha-1"
	oomKills := int64(2)
	u.w.Change("worker-1", func(x *workspaces.Worker) {
		x.MemoryMb, x.MemoryTargetMb, x.InitialMemoryMb = &mem, &target, &initial
		x.OomKills, x.LastOomMemoryMb, x.LastOomAt = &oomKills, &oomMem, &oomAt
		x.MemoryGrantMb, x.MemoryGrantItem = &grantMem, &grantItem
	})
	listed := u.must(200, "GET", workers, u.admin, nil)["workers"].([]any)
	w1 := listed[0].(map[string]any)
	want(t, w1["memoryMb"].(float64), float64(8192))
	want(t, w1["memoryTargetMb"].(float64), float64(6144))
	want(t, w1["initialMemoryMb"].(float64), float64(10240))
	want(t, w1["oomKills"].(float64), float64(2))
	want(t, w1["lastOomMemoryMb"].(float64), float64(4096))
	want(t, w1["lastOomAt"].(string), "2026-12-29T12:00:00Z")
	want(t, w1["memoryGrantMb"].(float64), float64(8192))
	want(t, w1["memoryGrantItem"].(string), "alpha-1")
}
