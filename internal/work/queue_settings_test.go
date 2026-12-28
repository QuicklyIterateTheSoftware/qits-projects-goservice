package work_test

import (
	"fmt"
	"errors"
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
	want(t, set()["perWorker"].(float64), 10)
	want(t, set()["changedBy"], nil)
	want(t, set()["changedAt"], nil)

	got := u.sets(m{"mode": "DRY", "perWorker": 12, "newWorkerAt": 0})
	want(t, str(got, "mode"), "DRY")
	u.after(time.Hour)
	got = u.sets(m{"workersPerWorkspace": 2})["settings"].(map[string]any)
	want(t, got["perWorker"].(float64), 12)
	want(t, got["newWorkerAt"].(float64), 0)
	want(t, got["workersPerWorkspace"].(float64), 2)
	want(t, str(got, "changedAt"), "2026-12-23T10:00:00Z")
	want(t, str(got, "changedBy") != "", true)
	want(t, str(u.page(), "mode"), "DRY")
	u.sets(m{"newWorkerAt": 0}) // changes nothing
	want(t, u.count("select count(*) from work_queue_setting"), 2)

	for body, why := range map[string]m{"Nothing to set": {}, "perWorker must be from 1 to 50": {"perWorker": 0}, "from 1 to 50": {"perWorker": 51},
		"newWorkerAt must be from 0 to 49": {"newWorkerAt": 50}, "from 0 to 49": {"newWorkerAt": -1}, "newWorkerAt (12) must be lower than perWorker (12): ": {"newWorkerAt": 12},
		"workersPerWorkspace must be from 1 to 10": {"workersPerWorkspace": 11}, "": {"mode": "MAYBE"}} {
		if code, got := u.call("PATCH", "/work/queue", u.admin, why); code != 400 || !strings.Contains(str(got, "message"), body) {
			t.Fatal(code, got)
		}
	}
	want(t, u.count("select count(*) from work_queue_setting"), 2)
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
	want(t, strings.Join(ended, " "), "worker-1 worker-2")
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

// The texts that speak of the queue follow a change at once, and a pass repairs
// what a change could not write, also with the queue off (qits-5423).
func TestTheTextsFollowTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	texts := agentconfig.Service{D: u.env.Deps}
	texts.Boot(t.Context())
	follows := func(on bool) {
		t.Helper()
		for _, r := range agentdefaults.QueueRollouts(on) {
			c, err := texts.Surface(t.Context(), r.Surface)
			if err != nil {
				t.Fatal(err)
			}
			want(t, c.SystemPrompt == r.Current, true)
		}
	}
	follows(false)
	u.sets(m{"mode": "ON"})
	follows(true)
	u.sets(m{"mode": "OFF"})
	follows(false)
	u.exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('ON', 10, 5, 1, 'x', 'x', now())`)
	u.pass()
	follows(true)
	u.exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('OFF', 10, 5, 1, 'x', 'x', now())`)
	u.pass()
	follows(false)
}
