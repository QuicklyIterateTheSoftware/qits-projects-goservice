package work_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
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
