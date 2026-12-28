package work_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// uses reports a limit of a harness's provider now, with its reset in so long.
func (u *queued) uses(harness, group, window string, used float64, resets time.Duration) {
	at := u.env.Deps.Now().Add(resets)
	x := workspaces.ProviderQuota{Harness: harness, Group: group, Window: window, UsedPercent: used, ResetsAt: &at, ReportedAt: u.env.Deps.Now()}
	for i, q := range u.w.Quota.Quotas {
		if q.Harness == harness && q.Group == group && q.Window == window {
			u.w.Quota.Quotas[i] = x
			return
		}
	}
	u.w.Quota.Quotas = append(u.w.Quota.Quotas, x)
}

func (u *queued) agyUses(group string) {
	u.w.Quota.Harnesses = append(u.w.Quota.Harnesses[:0], struct {
		Harness string  `json:"harness"`
		Group   *string `json:"group"`
	}{"AGY", &group})
}

// at is a worker that stopped at a limit now; a zero resets for an unknown reset.
func (u *queued) atLimit(worker string, resets time.Duration) {
	q := &workspaces.WaitsForQuota{Since: u.env.Deps.Now(), Window: "WEEKLY"}
	if resets != 0 {
		at := u.env.Deps.Now().Add(resets)
		q.Until = &at
	}
	u.w.Change(worker, func(x *workspaces.Worker) { x.WaitsForQuota, x.Activity = q, "IDLE" })
}

func (u *queued) workerRow(name string) map[string]any {
	u.t.Helper()
	for _, w := range u.page()["workers"].([]any) {
		if w := w.(map[string]any); str(w, "name") == name {
			return w
		}
	}
	u.t.Fatalf("no worker %s", name)
	return nil
}

// A harness whose quota runs low is passed over with the reason, its workers finish what they have, and it gets
// work again when the hold is over (criteria of qits-5720).
func TestAHarnessWhoseQuotaRunsLowIsHeldBack(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 1})
	q := u.tickets("alpha", 8)
	u.pass()
	want(t, u.held(), "worker-1:2")
	u.runs()
	u.uses("CLAUDE", "", "WEEKLY", 91, 30*time.Hour)
	u.moved("VERIFIED", q[0])
	u.sets(m{"perWorker": 3}) // it had a place
	u.pass()
	want(t, u.held(), "worker-1:1 worker-2:3")
	want(t, u.harnesses(), "CLAUDE AGY")
	why := "it has used 91% of its weekly limit, so it gets no new work until "
	want(t, strings.HasPrefix(u.next(), "AGY, 3 left, CLAUDE: "+why), true)
	want(t, strings.HasPrefix(str(u.workerRow("worker-1"), "note"), "Claude Code is held back: "+why), true)
	shown := u.page()["quotas"].([]any)[0].(map[string]any)
	if len(u.page()["quotas"].([]any)) != 1 || shown["usedPercent"].(float64) != 91 || shown["counts"] != true || shown["heldUntil"] != shown["resetsAt"] ||
		!strings.HasPrefix(str(shown, "heldBecause"), why) {
		t.Fatal(shown)
	}

	// Without an open item it ends, as the hold lasts.
	u.moved("VERIFIED", q[1])
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[worker-1]")
	u.ends("worker-1", "")

	// Both are held: no worker comes, and each one's reason is said, also by hand.
	u.uses("AGY", "gemini", "FIVE_HOUR", 80, 4*time.Hour)
	u.agyUses("gemini")
	u.runs()
	u.moved("VERIFIED", q[2], q[3])
	u.pass()
	want(t, u.held(), "worker-2:1")
	note := u.note()
	if !strings.HasPrefix(note, "None of the harnesses chosen for workers can be used. ") || !strings.Contains(note, "Claude Code: "+why) ||
		!strings.Contains(note, "Antigravity: it has used 80% of its 5-hour limit") {
		t.Fatal(note)
	}
	code, got := u.call("POST", "/workers", u.admin, m{})
	if code != 409 || str(got, "error") != "NO_HARNESS_USABLE" || !strings.Contains(str(got, "message"), why) {
		t.Fatal(code, got)
	}
	// The reset, or a share below the elapsed one, frees it.
	u.uses("CLAUDE", "", "WEEKLY", 91, -time.Second)
	u.pass()
	want(t, u.harnesses(), "AGY CLAUDE")
}

// A short hold ends nobody, nor does a long one a worker that was just made by hand.
func TestAnIdleWorkerOfAHeldHarness(t *testing.T) {
	for name, c := range map[string]struct {
		resets time.Duration
		byHand bool
		ended  string
	}{"short": {50 * time.Minute, false, "[]"}, "long": {3 * time.Hour, false, "[worker-1]"}, "long, by hand": {3 * time.Hour, true, "[]"}} {
		u := oneEach(t, "CLAUDE")
		u.sets(m{"perWorker": 2, "newWorkerAt": 0})
		if c.byHand {
			u.made("by hand")
		}
		q := u.tickets("alpha", 1)
		u.pass()
		u.runs()
		u.tickets("alpha", 2)
		u.moved("VERIFIED", q[0])
		u.uses("CLAUDE", "", "WEEKLY", 95, c.resets)
		u.pass()
		if _, _, ended := u.w.Asked(); fmt.Sprint(ended) != c.ended {
			t.Errorf("%s: ended %v", name, ended)
		}
	}
}

// Of Antigravity only the group that its workers use counts: that of the model that is set, else of the one they said.
func TestOnlyTheGroupOfItsWorkersHoldsAntigravityBack(t *testing.T) {
	u := oneEach(t, "AGY")
	u.uses("AGY", "3p", "WEEKLY", 100, 50*time.Hour)
	free := func(is bool) {
		t.Helper()
		if got := !strings.HasPrefix(u.next(), "<nil>"); got != is {
			t.Fatalf("free: %v, %s", got, u.next())
		}
		if x := u.page()["quotas"].([]any)[0].(map[string]any); x["counts"] != !is || (x["heldUntil"] == nil) != is {
			t.Fatal(x)
		}
	}
	free(true) // not known
	u.agyUses("gemini")
	free(true)
	u.agyUses("3p")
	free(false)
	set := func(harness, model string) {
		t.Helper()
		u.exec(`delete from agent_surface_configuration where surface_key = 'project.agent'`)
		u.must(200, "PUT", "/agent-surfaces/project.agent", u.admin, m{"harness": harness, "model": model, "effort": "", "initialPrompt": "x", "permissionMode": "SKIP_PERMISSIONS", "mcpServers": []any{}})
	}
	set("AGY", "Gemini-4-neon")
	free(true)
	set("AGY", "claude-sonnet")
	u.agyUses("gemini")
	free(false)
	set("CLAUDE", "gemini-x") // the model is another harness's
	free(true)
}

// Off, and before the first pass, the quota is read at the request; without an answer the queue works as before.
func TestTheQuotaWithoutAPassAndWithoutAnAnswer(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOff)
	u.uses("CLAUDE", "", "FIVE_HOUR", 95, time.Hour)
	want(t, len(u.page()["quotas"].([]any)), 1)
	u.w.QuotasErr = errors.New("qits-workspaces refused the quotas with 404")
	want(t, len(u.page()["quotas"].([]any)), 0)
	u.sets(m{"mode": "ON"})
	u.tickets("alpha", 1)
	u.pass()
	want(t, u.held(), "worker-1:1")
	want(t, len(u.page()["quotas"].([]any)), 0)
}

// A value without a reset time is over one window length after its report, and the answer says so too.
func TestAValueWithoutAResetIsOverForTheReadersToo(t *testing.T) {
	for name, c := range map[string]struct {
		window    string
		ago, over time.Duration
	}{
		"5 hours, not yet":  {"FIVE_HOUR", 5*time.Hour - time.Minute, 0},
		"5 hours, over":     {"FIVE_HOUR", 5*time.Hour + time.Minute, 5 * time.Hour},
		"the week, not yet": {"WEEKLY", 6 * 24 * time.Hour, 0},
		"the week, over":    {"WEEKLY", 8 * 24 * time.Hour, 7 * 24 * time.Hour},
	} {
		u := queue(t, apigen.WorkQueueModeOff)
		reported := u.env.Deps.Now().Add(-c.ago)
		u.w.Quota.Quotas = []workspaces.ProviderQuota{{Harness: "CLAUDE", Window: c.window, UsedPercent: 95, ReportedAt: reported}}
		x := u.page()["quotas"].([]any)[0].(map[string]any)
		if over := c.over > 0; (x["resetsAt"] != nil) != over || (x["heldUntil"] == nil) != over {
			t.Errorf("%s: %v", name, x)
		} else if at, err := time.Parse(time.RFC3339, str(x, "resetsAt")); over && (err != nil || at.Sub(reported.Add(c.over)).Abs() > time.Second) {
			t.Errorf("%s: %v %v", name, x, err)
		}
	}
}

// One worker waits for the reset with ten items: the other harness gets the next worker at once, nobody calls the
// waiting one silent, and it goes on with what it has (criteria of qits-5721).
func TestAWorkerThatWaitsForQuotaDoesNotStopTheQueue(t *testing.T) {
	u := queue(t, apigen.WorkQueueModeOn)
	u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
	u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
	q := u.tickets("alpha", 25)
	u.pass()
	u.runs()
	want(t, u.held(), "worker-1:10")
	u.dead = true
	u.atLimit("worker-1", 20*time.Hour)
	u.uses("CLAUDE", "", "WEEKLY", 100, 20*time.Hour)
	reset := u.env.Deps.Now().Add(20 * time.Hour)
	u.pass()
	want(t, u.held(), "worker-1:10 worker-2:10")
	u.runs()
	want(t, u.harnesses(), "CLAUDE AGY")
	row := u.workerRow("worker-1")
	for _, w := range u.must(200, "GET", "/workers", u.admin, nil)["workers"].([]any) {
		w := w.(map[string]any)
		if at, waits := w["waitsForQuota"].(map[string]any); waits != (str(w, "name") == "worker-1") || waits && (at["window"] != "WEEKLY" || at["until"] == nil) {
			t.Fatal(w)
		}
	}
	label := "the reset of the weekly limit at " + reset.UTC().Format("2006-01-02 15:04") + " UTC"
	if str(row, "waitsFor") != label || row["waitsSince"] == nil {
		t.Fatal(row)
	}
	want(t, u.page()["open"].(float64), 20) // on the page they stay in work
	want(t, u.note(), "10 items are in work. The next worker comes when 5 or fewer are.")
	want(t, strings.HasPrefix(u.next(), "AGY, 5 left"), true)
	u.sets(m{"newWorkerAt": 4}) // the page before the next pass counts alike
	want(t, strings.HasPrefix(u.next(), "AGY, 6 left"), true)

	u.after(10 * time.Hour)
	u.pass() // its use of tokens is noted
	u.after(10*time.Hour + 50*time.Minute)
	u.w.Change("worker-2", func(x *workspaces.Worker) { now := u.env.Deps.Now(); x.LastActivityAt = &now })
	u.pass()
	u.pass()
	want(t, strings.Contains(strings.Join(u.desk(q...), "\n"), "worker-1"), false)
	u.after(15 * time.Minute)
	u.pass()
	u.pass() // an hour after the reset it is late
	if note := u.note(); !strings.Contains(note, "worker-1") || !strings.Contains(note, "it has shown no sign of life") {
		t.Fatal(note)
	}

	u.w.Change("worker-1", func(x *workspaces.Worker) { now := u.env.Deps.Now(); x.WaitsForQuota, x.LastActivityAt = nil, &now })
	u.w.Quota.Quotas = nil
	u.pass()
	want(t, u.workerRow("worker-1")["waitsFor"], nil)
	want(t, strings.Contains(u.note(), "worker-1"), false)
	want(t, u.held(), "worker-1:10 worker-2:10")
}

// With an unknown reset it has twelve hours; and one that never ran stops no other one.
func TestAWorkerAtALimitWithoutAReset(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.tickets("alpha", 3)
	u.pass()
	u.dead = true
	u.atLimit("worker-1", 0)
	u.pass()
	want(t, u.harnesses(), "CLAUDE AGY")
	want(t, str(u.workerRow("worker-1"), "waitsFor"), "the reset of the weekly limit, whose time is not known")
	u.runs()
	u.w.Change("worker-2", func(x *workspaces.Worker) { x.State = workspaces.WorkerEnded })
	u.after(11 * time.Hour)
	u.pass()
	u.pass()
	want(t, strings.Contains(u.note(), "worker-1"), false)
	u.after(time.Hour)
	u.pass()
	u.pass()
	want(t, strings.Contains(u.note(), "worker-1: it has shown no sign of life"), true)
}
