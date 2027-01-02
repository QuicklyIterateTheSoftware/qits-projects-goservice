package work_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// When a live worker's harness hits WEEKLY > 97% with resets_at - now > 1h and an
// alternative harness in the queue's configured harnesses is signed in and unthrottled,
// queuePass starts a worker transition to it and hands over its open items (qits-5990).
func TestWeeklyQuotaAutoTransitionsToAvailableAlternativeHarness(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	want(t, u.harnesses(), "CLAUDE")
	want(t, u.held(), "worker-1:2")

	// CLAUDE weekly quota > 97% with reset > 1h away; AGY is signed in and unthrottled.
	u.uses("CLAUDE", "", "WEEKLY", 98, 2*time.Hour)
	u.pass()

	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[worker-1]")
	qw := u.workerRow("worker-1")
	want(t, str(qw, "state"), "ENDING")
	want(t, str(qw, "transitionTarget"), "AGY")
	want(t, str(qw, "transitionStatus"), "ENDING")
	want(t, u.count("select count(*) from worker_transition where status = 'ENDING' and target_harness = 'AGY'"), 1)

	// Once worker-1 finishes handover and ends, replacement spawns on AGY and gets both items.
	u.ends("worker-1", "")
	want(t, u.harnesses(), "AGY")
	want(t, u.held(), "worker-2:2")
	for _, id := range q {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "worker-2")
	}
	want(t, u.count("select count(*) from worker_transition where status = 'COMPLETED' and replacement_worker_name = 'worker-2'"), 1)
}

// When all alternative harnesses in the queue's configured harnesses are throttled or
// unavailable, queuePass calls EndWorker without replacement so the worker decommissions
// cleanly and its open items return to the queue (qits-5990).
func TestWeeklyQuotaAutoDecommissionsWithoutReplacementWhenNoAlternativeAvailable(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()

	// CLAUDE weekly > 97% (>1h to reset), and AGY is also throttled by 5h quota.
	u.uses("CLAUDE", "", "WEEKLY", 98.5, 5*time.Hour)
	u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
	u.agyUses("gemini")
	u.pass()

	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[worker-1]")
	qw := u.workerRow("worker-1")
	want(t, str(qw, "state"), "ENDING")
	want(t, str(qw, "transitionTarget"), "")
	want(t, str(qw, "transitionStatus"), "")
	want(t, u.count("select count(*) from worker_transition"), 0)

	// When worker-1 ends, items return cleanly to the queue with no replacement spawned.
	u.ends("worker-1", "")
	want(t, u.harnesses(), "")
	for _, id := range q {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "")
	}
	want(t, u.count("select count(*) from entity where returned_at is not null"), 2)
}

// Alternative harness not in the queue's configured harnesses is NOT chosen (qits-5990).
func TestWeeklyQuotaRespectsConfiguredQueueHarnesses(t *testing.T) {
	// AGY is signed in, but only CLAUDE is configured for the queue.
	u := oneEach(t, "CLAUDE")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	u.tickets("alpha", 2)
	u.pass()
	u.runs()

	u.uses("CLAUDE", "", "WEEKLY", 98, 4*time.Hour)
	u.pass()

	// Ended without replacement (no transition to AGY).
	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[worker-1]")
	want(t, u.count("select count(*) from worker_transition"), 0)
}

// Boundary conditions that must NOT trigger automatic weekly-quota transition/decommission (qits-5990):
// - WEEKLY == 97% (not strictly > 97%)
// - WEEKLY > 97% but resets_at - now <= 1h
// - FIVE_HOUR > 97% (not WEEKLY)
// - Non-active AGY quota group
func TestWeeklyQuotaBoundariesDoNotTrigger(t *testing.T) {
	for name, setup := range map[string]func(u *queued){
		"weekly exactly 97%": func(u *queued) {
			u.uses("CLAUDE", "", "WEEKLY", 97, 3*time.Hour)
		},
		"weekly reset within 1h": func(u *queued) {
			u.uses("CLAUDE", "", "WEEKLY", 99, 55*time.Minute)
		},
		"weekly reset exactly 1h": func(u *queued) {
			u.uses("CLAUDE", "", "WEEKLY", 99, time.Hour)
		},
		"five-hour above 97%": func(u *queued) {
			u.uses("CLAUDE", "", "FIVE_HOUR", 99, 3*time.Hour)
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := oneEach(t, "CLAUDE", "AGY")
			u.sets(m{"perWorker": 2, "newWorkerAt": 0})
			u.tickets("alpha", 2)
			u.pass()
			u.runs()

			setup(u)
			u.pass()

			_, _, ended := u.w.Asked()
			want(t, fmt.Sprint(ended), "[]")
			want(t, u.count("select count(*) from worker_transition"), 0)
		})
	}
}

// Dry mode reports the planned transition/decommission without ending workers or persisting transitions (qits-5990).
func TestWeeklyQuotaDryModeDoesNotMutate(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	u.tickets("alpha", 2)
	u.pass()
	u.runs()

	u.sets(m{"mode": "DRY"})
	u.uses("CLAUDE", "", "WEEKLY", 99, 3*time.Hour)
	u.pass()

	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[]")
	want(t, u.count("select count(*) from worker_transition"), 0)
	actions := u.page()["actions"].([]any)
	found := false
	for _, a := range actions {
		if strings.Contains(str(a.(map[string]any), "text"), "would transition from Claude Code to Antigravity") {
			found = true
		}
	}
	want(t, found, true)
}

// Idle STARTED and WORKING hand-created workers (w.open == 0, within handGrace) on
// WEEKLY > 97% (reset > 1h) are neither transitioned nor ended, get no worker_transition
// row, and receive no queued items, both when an alternative harness is available and
// when all alternatives are throttled (qits-6169).
func TestWeeklyQuotaSkipsIdleWorkers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		running      bool
		altAvailable bool
	}{
		{name: "started with alternative", running: false, altAvailable: true},
		{name: "working with alternative", running: true, altAvailable: true},
		{name: "started without alternative", running: false, altAvailable: false},
		{name: "working without alternative", running: true, altAvailable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := oneEach(t, "CLAUDE", "AGY")
			u.sets(m{"perWorker": 2, "newWorkerAt": 0})
			u.made("by hand")
			if tc.running {
				u.runs()
			}
			u.uses("CLAUDE", "", "WEEKLY", 98.5, 3*time.Hour)
			if !tc.altAvailable {
				u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
				u.agyUses("gemini")
			}
			q := u.tickets("alpha", 1)
			u.pass()

			_, _, ended := u.w.Asked()
			want(t, fmt.Sprint(ended), "[]")
			want(t, u.count("select count(*) from worker_transition"), 0)

			wantState := "STARTED"
			if tc.running {
				wantState = "WORKING"
			}
			qw := u.workerRow("worker-1")
			want(t, str(qw, "state"), wantState)
			want(t, str(qw, "transitionTarget"), "")
			want(t, str(qw, "transitionStatus"), "")

			if tc.running && tc.altAvailable {
				want(t, u.holderOf(q[0]), "worker-2")
				want(t, u.held(), "worker-2:1")
			} else {
				want(t, u.holderOf(q[0]), "")
				want(t, u.held(), "")
			}
		})
	}
}

// Workers holding only closed items (VERIFIED, DONE, DROPPED -> w.open == 0) are skipped
// by weeklyQuota: no worker_transition row is created; a hand-created worker within
// handGrace stays alive, while a queue-created worker is ended only via p.end without
// replacement (qits-6169).
func TestWeeklyQuotaSkipsWorkersWithOnlyClosedItems(t *testing.T) {
	t.Run("hand-created worker stays alive", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.sets(m{"perWorker": 5, "newWorkerAt": 0})
		u.made("by hand")
		q := u.tickets("alpha", 3)
		u.pass()
		u.runs()
		want(t, u.held(), "worker-1:3")

		u.moved("VERIFIED", q[0])
		u.moved("DONE", q[1])
		u.moved("DROPPED", q[2])
		u.uses("CLAUDE", "", "WEEKLY", 99, 4*time.Hour)
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[]")
		want(t, u.count("select count(*) from worker_transition"), 0)
		qw := u.workerRow("worker-1")
		want(t, str(qw, "state"), "WORKING")
		want(t, str(qw, "transitionTarget"), "")
	})

	t.Run("queue-created worker ends via p.end without replacement", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.sets(m{"perWorker": 5, "newWorkerAt": 0})
		q := u.tickets("alpha", 3)
		u.pass()
		u.runs()
		want(t, u.held(), "worker-1:3")

		u.moved("VERIFIED", q[0])
		u.moved("DONE", q[1])
		u.moved("DROPPED", q[2])
		u.uses("CLAUDE", "", "WEEKLY", 99, 4*time.Hour)
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-1]")
		want(t, u.count("select count(*) from worker_transition"), 0)
		qw := u.workerRow("worker-1")
		want(t, str(qw, "state"), "ENDING")
		want(t, str(qw, "transitionTarget"), "")
		want(t, str(qw, "transitionStatus"), "")

		u.ends("worker-1", "")
		want(t, u.harnesses(), "")
	})
}

// Dry mode with an idle worker (w.open == 0) emits no weekly-quota transition or
// decommission action (qits-6169).
func TestWeeklyQuotaDryModeSkipsIdleWorker(t *testing.T) {
	for _, tc := range []struct {
		name         string
		altAvailable bool
	}{
		{name: "alternative available", altAvailable: true},
		{name: "no alternative available", altAvailable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := oneEach(t, "CLAUDE", "AGY")
			u.sets(m{"perWorker": 2, "newWorkerAt": 0})
			u.made("by hand")
			u.runs()

			u.sets(m{"mode": "DRY"})
			u.uses("CLAUDE", "", "WEEKLY", 99, 3*time.Hour)
			if !tc.altAvailable {
				u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
				u.agyUses("gemini")
			}
			u.pass()

			_, _, ended := u.w.Asked()
			want(t, fmt.Sprint(ended), "[]")
			want(t, u.count("select count(*) from worker_transition"), 0)
			qw := u.workerRow("worker-1")
			want(t, str(qw, "state"), "WORKING")
			for _, a := range u.page()["actions"].([]any) {
				text := str(a.(map[string]any), "text")
				if strings.Contains(text, "would transition") || strings.Contains(text, "would be ended") {
					t.Fatalf("unexpected weekly-quota dry-mode action for idle worker: %s", text)
				}
			}
		})
	}
}

// Assigning an open ticket by hand to a previously skipped idle worker causes the next
// queuePass to auto-transition it (with handover) or cleanly decommission it when no
// alternative harness is available (qits-6169).
func TestWeeklyQuotaTriggersAfterManualAssignmentToIdleWorker(t *testing.T) {
	t.Run("transitions with handover when alternative available", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.sets(m{"perWorker": 2, "newWorkerAt": 0})
		u.made("by hand")
		u.runs()

		u.uses("CLAUDE", "", "WEEKLY", 98.5, 3*time.Hour)
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[]")
		want(t, u.count("select count(*) from worker_transition"), 0)

		q := u.tickets("alpha", 1)
		u.hand(q[0], "worker-1")
		u.pass()

		_, _, ended = u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-1]")
		qw := u.workerRow("worker-1")
		want(t, str(qw, "state"), "ENDING")
		want(t, str(qw, "transitionTarget"), "AGY")
		want(t, u.count("select count(*) from worker_transition where status = 'ENDING' and target_harness = 'AGY'"), 1)

		u.ends("worker-1", "")
		want(t, u.harnesses(), "AGY")
		want(t, u.held(), "worker-2:1")
		item := u.must(200, "GET", "/work/"+q[0], u.admin, nil)
		want(t, str(item, "assignee"), "worker-2")
	})

	t.Run("decommissions cleanly when no alternative available", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.sets(m{"perWorker": 2, "newWorkerAt": 0})
		u.made("by hand")
		u.runs()

		u.uses("CLAUDE", "", "WEEKLY", 98.5, 3*time.Hour)
		u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
		u.agyUses("gemini")
		u.pass()
		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[]")
		want(t, u.count("select count(*) from worker_transition"), 0)

		q := u.tickets("alpha", 1)
		u.hand(q[0], "worker-1")
		u.pass()

		_, _, ended = u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-1]")
		qw := u.workerRow("worker-1")
		want(t, str(qw, "state"), "ENDING")
		want(t, str(qw, "transitionTarget"), "")
		want(t, u.count("select count(*) from worker_transition"), 0)

		u.ends("worker-1", "")
		want(t, u.harnesses(), "")
		item := u.must(200, "GET", "/work/"+q[0], u.admin, nil)
		want(t, str(item, "assignee"), "")
		want(t, u.count("select count(*) from entity where returned_at is not null"), 1)
	})
}

// A worker with harnessPinned == true is skipped by automatic weekly-quota sweeps
// (both alternative-available transition and no-alternative decommission), while
// unpinned workers on the same exhausted harness still transition or end (qits-6209).
func TestWeeklyQuotaSkipsPinnedWorkers(t *testing.T) {
	t.Run("live with alternative transitions unpinned and skips pinned", func(t *testing.T) {
		u := oneEach(t, "CLAUDE")
		u.sets(m{"perWorker": 2, "newWorkerAt": 0})
		u.made("pinned")
		u.made("unpinned")
		q := u.tickets("alpha", 4)
		u.pass()
		u.runs()
		want(t, u.harnesses(), "CLAUDE CLAUDE")
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.w.Change("worker-1", func(x *workspaces.Worker) { x.HarnessPinned = true })
		u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
		u.uses("CLAUDE", "", "WEEKLY", 98.5, 3*time.Hour)
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-2]")

		w1 := u.workerRow("worker-1")
		want(t, str(w1, "state"), "WORKING")
		want(t, str(w1, "transitionTarget"), "")
		want(t, str(w1, "transitionStatus"), "")

		w2 := u.workerRow("worker-2")
		want(t, str(w2, "state"), "ENDING")
		want(t, str(w2, "transitionTarget"), "AGY")
		want(t, str(w2, "transitionStatus"), "ENDING")
		want(t, u.count("select count(*) from worker_transition where status = 'ENDING' and target_harness = 'AGY'"), 1)

		// Unpinning worker-1 re-enables weekly-quota transition on the next pass.
		u.w.Change("worker-1", func(x *workspaces.Worker) { x.HarnessPinned = false })
		u.pass()

		_, _, ended = u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-2 worker-1]")
		w1 = u.workerRow("worker-1")
		want(t, str(w1, "state"), "ENDING")
		want(t, str(w1, "transitionTarget"), "AGY")
		want(t, u.count("select count(*) from worker_transition where status = 'ENDING' and target_harness = 'AGY'"), 2)
		want(t, len(q), 4)
	})

	t.Run("live without alternative ends unpinned and skips pinned", func(t *testing.T) {
		u := oneEach(t, "CLAUDE")
		u.sets(m{"perWorker": 2, "newWorkerAt": 0})
		u.made("pinned")
		u.made("unpinned")
		u.tickets("alpha", 4)
		u.pass()
		u.runs()
		want(t, u.held(), "worker-1:2 worker-2:2")

		u.w.Change("worker-1", func(x *workspaces.Worker) { x.HarnessPinned = true })
		u.sets(m{"harnesses": []string{"CLAUDE", "AGY"}})
		u.uses("CLAUDE", "", "WEEKLY", 98.5, 3*time.Hour)
		u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
		u.agyUses("gemini")
		u.pass()

		_, _, ended := u.w.Asked()
		want(t, fmt.Sprint(ended), "[worker-2]")
		want(t, u.count("select count(*) from worker_transition"), 0)
		want(t, str(u.workerRow("worker-1"), "state"), "WORKING")
		want(t, str(u.workerRow("worker-2"), "state"), "ENDING")
	})
}

// Dry mode also skips pinned workers while still reporting planned weekly-quota
// actions for unpinned workers (qits-6209).
func TestWeeklyQuotaDryModeSkipsPinnedWorkers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		altAvailable bool
		wantAction   string
	}{
		{name: "alternative available", altAvailable: true, wantAction: "worker-2 would transition from Claude Code to Antigravity"},
		{name: "no alternative available", altAvailable: false, wantAction: "worker-2 would be ended without replacement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := oneEach(t, "CLAUDE")
			u.sets(m{"perWorker": 2, "newWorkerAt": 0})
			u.made("pinned")
			u.made("unpinned")
			u.tickets("alpha", 4)
			u.pass()
			u.runs()

			u.w.Change("worker-1", func(x *workspaces.Worker) { x.HarnessPinned = true })
			u.sets(m{"mode": "DRY", "harnesses": []string{"CLAUDE", "AGY"}})
			u.uses("CLAUDE", "", "WEEKLY", 99, 3*time.Hour)
			if !tc.altAvailable {
				u.uses("AGY", "gemini", "FIVE_HOUR", 95, 3*time.Hour)
				u.agyUses("gemini")
			}
			u.pass()

			_, _, ended := u.w.Asked()
			want(t, fmt.Sprint(ended), "[]")
			want(t, u.count("select count(*) from worker_transition"), 0)
			want(t, str(u.workerRow("worker-1"), "state"), "WORKING")

			sawUnpinned := false
			for _, a := range u.page()["actions"].([]any) {
				text := str(a.(map[string]any), "text")
				if strings.Contains(text, "worker-1") && (strings.Contains(text, "would transition") || strings.Contains(text, "would be ended")) {
					t.Fatalf("unexpected weekly-quota dry-mode action for pinned worker: %s", text)
				}
				if strings.Contains(text, tc.wantAction) {
					sawUnpinned = true
				}
			}
			want(t, sawUnpinned, true)
		})
	}
}

// Explicit manual transitions remain allowed on a harness-pinned worker and spawn an
// unpinned replacement (qits-6209).
func TestManualTransitionAllowedOnPinnedWorker(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.HarnessPinned = true })

	// Automatic weekly-quota pass leaves the pinned worker untouched.
	u.uses("CLAUDE", "", "WEEKLY", 99, 3*time.Hour)
	u.pass()
	_, _, ended := u.w.Asked()
	want(t, fmt.Sprint(ended), "[]")
	want(t, u.count("select count(*) from worker_transition"), 0)

	// Manual transition succeeds and hands over open items to an unpinned replacement.
	w1ID := u.workerID("worker-1")
	got := u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{
		"harness": "AGY",
		"reason":  "Manual override on pinned worker",
	})
	want(t, str(got, "state"), "ENDING")
	want(t, str(got, "transitionTarget"), "AGY")

	u.ends("worker-1", "")
	want(t, u.harnesses(), "AGY")
	want(t, u.held(), "worker-2:2")
	for _, id := range q {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "worker-2")
	}
	list, err := u.w.Workers(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	want(t, len(list.Workers), 1)
	want(t, list.Workers[0].Name, "worker-2")
	want(t, list.Workers[0].HarnessPinned, false)
}
