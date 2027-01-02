package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// signedIn is a container's report of the harnesses: true for one that is signed in.
func (u *queued) signedIn(is map[string]bool) {
	u.t.Helper()
	var list []string
	for h, in := range is {
		list = append(list, fmt.Sprintf(`{"harness":%q,"harnessVersion":"1","models":[],"effortLevels":[],"authDetail":"","probeDetail":"","authenticated":%t}`, h, in))
	}
	var r workspaces.CapabilityReport
	if err := json.Unmarshal([]byte(`{"reportedBy":"d","imageVersion":"1","capabilities":[`+strings.Join(list, ",")+`]}`), &r); err != nil {
		u.t.Fatal(err)
	}
	if _, err := (agentconfig.Service{D: u.env.Deps}).Record(context.Background(), r); err != nil {
		u.t.Fatal(err)
	}
}

// next is the page's nextWorker in one line.
func (u *queued) next() string {
	u.t.Helper()
	n := u.page()["nextWorker"].(map[string]any)
	out := fmt.Sprintf("%v, %v left", n["harness"], n["itemsLeft"])
	for _, x := range n["passedOver"].([]any) {
		out += fmt.Sprintf(", %s: %s", str(x.(map[string]any), "harness"), str(x.(map[string]any), "reason"))
	}
	if why := str(n, "reason"); why != "" {
		out += ". " + why
	}
	return out
}

// harnesses are those of the workers that have not ended, the oldest first.
func (u *queued) harnesses() string {
	u.t.Helper()
	var out []string
	for _, w := range u.must(200, "GET", "/workers", u.admin, nil)["workers"].([]any) {
		out = append(out, str(w.(map[string]any), "harness"))
	}
	return strings.Join(out, " ")
}

// oneEach is a queue whose workers get one item each, one worker after the other.
func oneEach(t *testing.T, harnesses ...string) *queued {
	u := queue(t, apigen.WorkQueueModeOn)
	u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
	u.sets(m{"perWorker": 1, "targetPerWorker": 1, "newWorkerAt": 0, "harnesses": harnesses})
	return u
}

// worked is the life of the present worker: it runs, its item is done, and it ends.
func (u *queued) worked(worker, item string) {
	u.t.Helper()
	u.runs()
	u.moved("VERIFIED", item)
	u.pass()
	u.ends(worker, "")
}

// Without a change every worker is Claude Code, and nobody is asked for ended ones.
func TestWithoutAChoiceEveryWorkerIsClaude(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	want(t, fmt.Sprint(u.page()["settings"].(map[string]any)["harnesses"]), "[CLAUDE]")
	u.tickets("alpha", 11)
	u.pass()
	want(t, u.harnesses(), "CLAUDE")
	want(t, u.next(), "CLAUDE, 5 left")
	want(t, strings.Contains(fmt.Sprint(u.page()["actions"]), "Claude"), false)
	// A setting without the field keeps it, and a list replaces it.
	u.sets(m{"harnesses": []string{"AGY", "CLAUDE"}})
	want(t, fmt.Sprint(u.sets(m{"perWorker": 12})["settings"].(map[string]any)["harnesses"]), "[AGY CLAUDE]")
	want(t, fmt.Sprint(u.sets(m{"perWorker": 11, "harnesses": nil})["settings"].(map[string]any)["harnesses"]), "[AGY CLAUDE]")
	for _, bad := range []any{[]string{}, []string{"AGY", "AGY"}, []string{"GEMINI"}, "AGY"} {
		if code, got := u.call("PATCH", "/work/queue", u.admin, m{"harnesses": bad}); code != 400 {
			t.Error(bad, code, got)
		}
	}
	want(t, u.harnesses(), "CLAUDE") // a living one keeps its own
}

// The harnesses take turns by the worker that was created last, also when that one
// has ended and an older one has not, and a worker made by hand takes its turn too.
func TestTheHarnessesTakeTurns(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	q := u.tickets("alpha", 4)
	want(t, u.next(), "CLAUDE, 0 left") // before the first pass
	u.pass()
	want(t, u.harnesses(), "CLAUDE")
	want(t, u.next(), "AGY, 1 left")
	u.worked("worker-1", q[0])
	u.pass()
	want(t, u.harnesses(), "AGY")
	want(t, strings.Contains(fmt.Sprint(u.page()["actions"]), "worker-2 is created with Antigravity: 0 items are in work"), true)
	u.runs()
	u.after(time.Second)
	u.made("by hand")
	want(t, u.harnesses(), "AGY CLAUDE")
	u.ends("worker-3", "") // made last, and gone before the older one
	u.pass()
	want(t, u.next(), "AGY, 1 left")

	// The last one's harness is not chosen any more: the first is next. At once, not at the next pass.
	u.sets(m{"harnesses": []string{"AGY"}})
	want(t, u.next(), "AGY, 1 left")
	if code, _ := u.call("PATCH", "/work/queue", u.admin, m{"harnesses": []string{"KIMI", "AGY"}}); code != 400 {
		t.Errorf("expected 400 for KIMI harness, got %d", code)
	}
	u.sets(m{"mode": "OFF"})
	want(t, u.next(), "<nil>, 0 left. The queue is off, so it creates no worker.")
}

// One that is not signed in is passed over; when none is, no worker comes, and
// the page says so.
func TestAHarnessThatIsNotSignedInIsPassedOver(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.signedIn(map[string]bool{"CLAUDE": true, "AGY": false})
	q := u.tickets("alpha", 3)
	u.pass()
	want(t, u.next(), "CLAUDE, 1 left, AGY: it is not signed in")
	u.signedIn(map[string]bool{"CLAUDE": false, "AGY": false})
	u.worked("worker-1", q[0])
	u.pass()
	want(t, u.harnesses(), "")
	none := "None of the harnesses chosen for workers is signed in: Antigravity, Claude Code"
	want(t, u.next(), "<nil>, 0 left, AGY: it is not signed in, CLAUDE: it is not signed in. "+none)
	want(t, u.note(), none+". So no further worker is created")
	code, got := u.call("POST", "/workers", u.admin, m{})
	if code != 409 || str(got, "error") != "NO_HARNESS_USABLE" || str(got, "message") != none+"." {
		t.Error(code, got)
	}
	creations, _, _ := u.w.Asked()
	want(t, creations, 1)
	u.signedIn(map[string]bool{"AGY": true})
	u.pass()
	want(t, u.harnesses(), "AGY")
}

// A worker that is due and cannot come has its reason beside its harness; one
// that nothing waits for has none.
func TestWhyTheNextWorkerDoesNotCome(t *testing.T) {
	u := oneEach(t, "AGY")
	u.pass()
	want(t, u.next(), "AGY, 0 left")
	u.w.Set(false, nil, noSpace, false)
	u.tickets("alpha", 1)
	u.pass()
	want(t, u.next(), "AGY, 0 left. No node has a place for another worker: "+noSpace.Message)
	// What else is said of the pass is no reason while enough is in work.
	u = queue(t, apigen.WorkQueueModeOn)
	u.sets(m{"perWorker": 14})
	u.tickets("alpha", 10)
	u.pass()
	u.led.fail(errors.New("down"))
	u.tickets("alpha", 4)
	u.pass()
	want(t, strings.HasPrefix(u.note(), "It is not known which items others work on"), true)
	want(t, u.next(), "CLAUDE, 5 left")
}

// The answer to a creation is lost, and the setting changes before it is asked
// again: the worker keeps its harness, and the turn goes on from it.
func TestALostCreationKeepsItsHarness(t *testing.T) {
	u := oneEach(t, "AGY", "CLAUDE")
	u.tickets("alpha", 2)
	u.w.Set(false, nil, fmt.Errorf("the answer was lost"), true)
	u.pass()
	u.w.Set(false, nil, nil, false)
	u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
	u.runs() // it runs meanwhile, so the next pass creates again, with the stored key first
	u.pass()
	want(t, u.harnesses(), "AGY")
	want(t, u.next(), "CLAUDE, 1 left")
}

// A qits-workspaces from before says no harness: each of its workers is Claude Code.
func TestAnOlderWorkspacesHasClaudeAlone(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.tickets("alpha", 2)
	u.pass()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.Harness = "" })
	u.pass()
	want(t, u.harnesses(), "CLAUDE")
	want(t, u.next(), "AGY, 1 left")
}

// A harness whose worker did not run is passed over for an hour, and the others
// go on; only when each one failed there is a pause for all.
func TestAHarnessThatFailedIsPassedOverForAnHour(t *testing.T) {
	u := oneEach(t, "AGY", "CLAUDE")
	q := u.tickets("alpha", 6)
	fails := func(worker string) {
		t.Helper()
		u.after(neverRan)
		u.pass()
		u.ends(worker, "")
		u.pass()
	}
	u.pass()
	want(t, u.harnesses(), "AGY")
	fails("worker-1")
	want(t, u.harnesses(), "CLAUDE") // at once
	failed := "AGY: its last worker did not run, so it is tried again at "
	want(t, strings.Contains(fmt.Sprint(u.desk(q...)), "creates the next worker with Antigravity an hour later"), true)
	u.worked("worker-2", str(u.page()["items"].([]any)[0].(map[string]any), "qualifiedId"))
	u.pass()
	want(t, u.harnesses(), "CLAUDE") // its run does not speak for the other one
	want(t, strings.HasPrefix(u.next(), "CLAUDE, 1 left, "+failed), true)

	// The other one fails too: the first is tried again when its hour is over, and by hand at once.
	fails("worker-3")
	want(t, u.harnesses(), "")
	want(t, strings.HasPrefix(u.note(), "The last worker that did not run is gone, so the next one is created at "), true)
	want(t, strings.HasPrefix(u.next(), "AGY, 0 left. The last worker that did not run is gone"), true)
	u.after(45 * time.Minute)
	u.pass()
	want(t, u.harnesses(), "")
	u.after(5 * time.Minute)
	u.pass()
	want(t, u.harnesses(), "AGY")
	u.runs()
	u.pass()
	want(t, strings.HasPrefix(u.next(), "AGY, 1 left, CLAUDE: its last worker did not run"), true)
}

func TestAPersonNeedNotWaitForAHarnessThatFailed(t *testing.T) {
	u := oneEach(t, "AGY")
	u.tickets("alpha", 1)
	u.pass()
	u.after(neverRan)
	u.pass()
	u.ends("worker-1", "")
	u.pass()
	want(t, u.harnesses(), "")
	u.sets(m{"newWorkerAt": 0, "perWorker": 2})
	want(t, strings.Split(u.next(), " at ")[0], "AGY, 0 left. The last worker that did not run is gone, so the next one is created")
	u.made("by hand")
	want(t, u.harnesses(), "AGY")
}

// One that was refused after its first run holds back its own harness alone.
func TestARefusedWorkerHoldsBackItsHarnessAlone(t *testing.T) {
	u := oneEach(t, "AGY", "CLAUDE")
	q := u.tickets("alpha", 4)
	u.sets(m{"perWorker": 2, "newWorkerAt": 1})
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[0])
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
	u.pass()
	want(t, strings.Contains(u.harnesses(), "CLAUDE"), true)
	u.runs()
	u.pass()
	want(t, u.next(), "CLAUDE, 2 left, AGY: worker-1 does not start: no credentials")
}

// One that says before its first run that it does not start, as one that is signed out, is not waited for: another
// harness has the next turn at once, and its own not before it ran (qits-5626).
func TestAWorkerThatIsRefusedBeforeItsFirstRunHoldsBackItsHarnessAlone(t *testing.T) {
	u := oneEach(t, "AGY", "CLAUDE")
	q := u.tickets("alpha", 4)
	u.sets(m{"perWorker": 2, "newWorkerAt": 1})
	u.pass()
	u.moved("VERIFIED", q[0])
	want(t, u.harnesses(), "AGY")
	u.pass()
	want(t, u.harnesses(), "AGY") // it is young, so it is waited for
	u.after(3 * time.Minute)
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.StartRefusal = "not signed in" })
	u.pass()
	want(t, u.harnesses(), "AGY CLAUDE")
	u.runs()
	u.pass()
	want(t, strings.Contains(u.next(), "AGY: worker-1 does not start: not signed in"), true)
}

// A worker whose harness is not chosen any more keeps what it has and gets nothing more but by hand, and its free
// places keep no other worker from being created (qits-5626).
func TestAWorkerWhoseHarnessIsNotChosenAnyMoreGetsNothingFromTheQueue(t *testing.T) {
	u := oneEach(t, "AGY")
	u.sets(m{"perWorker": 5, "newWorkerAt": 2})
	q := u.tickets("alpha", 1)
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:1")
	u.sets(m{"harnesses": []string{"CLAUDE"}})
	more := u.tickets("alpha", 7)
	u.pass()
	want(t, u.harnesses(), "AGY CLAUDE")
	want(t, u.held(), "worker-1:1 worker-2:5")
	u.pass()
	want(t, u.held(), "worker-1:1 worker-2:5") // no filling up either
	u.hand(more[6], "worker-1")
	u.pass()
	want(t, u.held(), "worker-1:2 worker-2:5")
	u.moved("VERIFIED", q[0], more[6])
	u.after(11 * time.Minute)
	u.pass()
	want(t, u.held(), "worker-2:5") // no replacement, and it is not kept for one
	want(t, str(u.page()["workers"].([]any)[0].(map[string]any), "state"), "ENDING")
}

// One that has not run yet is not waited for either.
func TestAYoungWorkerWhoseHarnessIsNotChosenHoldsNobodyBack(t *testing.T) {
	u := oneEach(t, "AGY")
	u.tickets("alpha", 1)
	u.sets(m{"perWorker": 3, "newWorkerAt": 1})
	u.pass()
	u.sets(m{"harnesses": []string{"CLAUDE"}})
	u.tickets("alpha", 1)
	u.pass()
	want(t, u.harnesses(), "AGY CLAUDE")
	want(t, u.held(), "worker-1:1 worker-2:1")
}

// While a living worker has items to come, it takes the next ones, and the page says so.
func TestALivingWorkerTakesTheNextItemsFirst(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 3)
	u.pass()
	want(t, u.next(), "CLAUDE, 0 left. worker-1 has 17 of its 20 items to come, so it takes the next ones first.")
	u.tickets("alpha", 7)
	u.pass()
	want(t, u.next(), "CLAUDE, 5 left")
}

// A qits-workspaces that knows no harness makes Claude Code of each: the one that
// was asked for counts as failed, or one worker would follow the other without end.
func TestAWorkerWithAnotherHarnessThanAskedFor(t *testing.T) {
	u := oneEach(t, "AGY")
	u.w.OnlyClaude = true
	u.tickets("alpha", 2)
	u.pass()
	instead := "qits-workspaces created a worker with Claude Code instead"
	want(t, u.harnesses(), "CLAUDE")
	u.after(neverRan)
	u.pass()
	u.ends("worker-1", "")
	for range 4 {
		u.pass()
		u.after(neverRan)
	}
	n, _, _ := u.w.Asked()
	want(t, n, 1)
	want(t, strings.HasPrefix(u.note(), instead+" of Antigravity, so the next one is created at "), true)
	want(t, strings.HasPrefix(u.next(), "AGY, 0 left. "+instead), true)
	u.after(10 * time.Minute)
	u.pass()
	n, _, _ = u.w.Asked()
	want(t, n, 2)

	// Beside another harness it is passed over.
	u.sets(m{"harnesses": []string{"AGY", "CLAUDE"}})
	u.pass()
	want(t, strings.HasPrefix(u.next(), "CLAUDE, 1 left, AGY: "+instead+", so it is tried again at "), true)
}

// While nothing waits, the page names the worker that does not start, and no hour
// that moves with each pass.
func TestTheReasonNamesTheRefusedWorker(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.StartRefusal = "no credentials" })
	for range 2 {
		u.pass()
		want(t, u.next(), "CLAUDE, 0 left. worker-1 does not start, so no further worker is created: no credentials")
		u.after(time.Minute)
	}
}

// Legacy KIMI entries in work_queue_setting.harnesses are filtered on read so
// historical rows never cause 500s.
func TestLegacyKimiQueueSettingsReadCleanly(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	if _, err := u.env.Deps.DB.Exec(t.Context(), `update work_queue_setting set harnesses = '{KIMI,AGY}'`); err != nil {
		t.Fatal(err)
	}
	want(t, fmt.Sprint(u.page()["settings"].(map[string]any)["harnesses"]), "[AGY]")
	if _, err := u.env.Deps.DB.Exec(t.Context(), `update work_queue_setting set harnesses = '{KIMI}'`); err != nil {
		t.Fatal(err)
	}
	want(t, fmt.Sprint(u.page()["settings"].(map[string]any)["harnesses"]), "[CLAUDE]")
}
