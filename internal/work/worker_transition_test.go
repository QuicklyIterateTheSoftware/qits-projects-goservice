package work_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func (u *queued) workerID(name string) string {
	u.t.Helper()
	for _, w := range u.must(200, "GET", workers, u.admin, nil)["workers"].([]any) {
		row := w.(map[string]any)
		if str(row, "name") == name {
			return str(row, "id")
		}
	}
	u.t.Fatalf("no worker named %s", name)
	return ""
}

// Manual worker harness transition: ends source worker cleanly (force=false),
// exposes active transition state on GET /workers and GET /work/queue, spawns
// replacement on target harness once source ends, and transfers open items
// directly to the replacement while keeping closed items on the old worker (qits-5988).
func TestManualWorkerTransitionHandsOverOpenItems(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 3, "newWorkerAt": 1})
	q := u.tickets("alpha", 3)
	u.pass()
	u.runs()
	u.moved("VERIFIED", q[2])
	want(t, u.held(), "worker-1:2")
	w1ID := u.workerID("worker-1")
	u.w.Asked() // reset counters

	// Start transition from CLAUDE -> AGY.
	got := u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{
		"harness": "AGY",
		"reason":  "Switch to Antigravity",
	})
	want(t, str(got, "state"), "ENDING")
	want(t, str(got, "transitionTarget"), "AGY")
	want(t, str(got, "transitionTargetId"), "harness:AGY")
	want(t, str(got, "transitionTargetLabel"), "Antigravity")
	want(t, str(got, "transitionTargetKind"), "HARNESS")
	want(t, str(got, "transitionStatus"), "ENDING")
	want(t, len(got["openItems"].([]any)), 2)

	// Old worker was ended first (freeing capacity before spawning replacement).
	created, _, ended := u.w.Asked()
	want(t, created, 1) // only the original worker-1 so far
	want(t, fmt.Sprint(ended), "[worker-1]")

	// GET /workers and GET /work/queue both expose the active transition.
	list := u.must(200, "GET", workers, u.admin, nil)["workers"].([]any)
	want(t, len(list), 1)
	wRow := list[0].(map[string]any)
	want(t, str(wRow, "transitionTarget"), "AGY")
	want(t, str(wRow, "transitionTargetId"), "harness:AGY")
	want(t, str(wRow, "transitionTargetLabel"), "Antigravity")
	want(t, str(wRow, "transitionTargetKind"), "HARNESS")
	want(t, str(wRow, "transitionStatus"), "ENDING")

	u.pass()
	qw := u.workerRow("worker-1")
	want(t, str(qw, "transitionTarget"), "AGY")
	want(t, str(qw, "transitionTargetId"), "harness:AGY")
	want(t, str(qw, "transitionTargetLabel"), "Antigravity")
	want(t, str(qw, "transitionTargetKind"), "HARNESS")
	want(t, str(qw, "transitionStatus"), "ENDING")
	want(t, strings.Contains(str(qw, "note"), "transitioning to Antigravity"), true)

	// Source worker finishes handover and ends -> AgentRemoved triggers replacement spawn
	// and direct assignment of open items.
	u.ends("worker-1", "")

	created, _, _ = u.w.Asked()
	want(t, created, 2) // replacement worker-2 created after worker-1 ended
	want(t, u.harnesses(), "AGY")
	want(t, u.held(), "worker-2:2")

	// Open items were transferred directly (not returned to queue); closed item stayed on worker-1.
	for _, id := range q[:2] {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "worker-2")
	}
	closed := u.must(200, "GET", "/work/"+q[2], u.admin, nil)
	want(t, str(closed, "assignee"), "worker-1")

	// Transition row is marked COMPLETED with replacement worker details.
	want(t, u.count("select count(*) from worker_transition where status = 'COMPLETED' and replacement_worker_name = 'worker-2'"), 1)
	want(t, u.count("select count(*) from entity where returned_at is not null"), 0)
}

// If spawning the replacement worker fails (e.g. no capacity), captured open items
// fall back cleanly to the front of the queue (ReturnedAt set) and the transition
// records FAILED with the reason (qits-5988).
func TestWorkerTransitionFallbackReturnsItemsToQueueOnSpawnFailure(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	w1ID := u.workerID("worker-1")

	u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY"})

	// Replacement spawn fails with NO_SPACE_AVAILABLE.
	u.w.Set(false, nil, noSpace, false)
	u.ends("worker-1", "")

	want(t, u.harnesses(), "")
	for _, id := range q {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "")
	}
	want(t, u.count("select count(*) from entity where returned_at is not null"), 2)
	want(t, u.count("select count(*) from worker_transition where status = 'FAILED' and failure_reason like '%NO_SPACE_AVAILABLE%'"), 1)
}

// If AgentRemoved is missed, the next queuePass completes the transition once the
// source worker is no longer live (qits-5988).
func TestWorkerTransitionSelfHealsInQueuePassWhenEventMissed(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.sets(m{"perWorker": 2, "newWorkerAt": 0})
	q := u.tickets("alpha", 2)
	u.pass()
	u.runs()
	w1ID := u.workerID("worker-1")

	u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY"})

	// Source worker becomes ENDED in qits-workspaces without emitting AgentRemoved.
	u.w.Change("worker-1", func(x *workspaces.Worker) { x.State = workspaces.WorkerEnded })
	u.pass()

	want(t, u.harnesses(), "AGY")
	want(t, u.held(), "worker-2:2")
	for _, id := range q {
		item := u.must(200, "GET", "/work/"+id, u.admin, nil)
		want(t, str(item, "assignee"), "worker-2")
	}
	want(t, u.count("select count(*) from worker_transition where status = 'COMPLETED'"), 1)
}

// Validation and authorization rules for POST /projects/api/workers/{workerId}/transition (qits-5988).
func TestWorkerTransitionValidationAndAuth(t *testing.T) {
	u := oneEach(t, "CLAUDE", "AGY")
	u.platformProject()
	u.tickets("alpha", 1)
	u.pass()
	u.runs()
	w1ID := u.workerID("worker-1")

	// Non-keepers get 403.
	for _, tok := range []string{
		u.freeWorker("w"),
		u.env.Idp.MintClaims(t, m{"project": "p-alpha"}, "qits:agent", "qits:desk", "qits:desk-admin"),
	} {
		code, _ := u.call("POST", workers+"/"+w1ID+"/transition", tok, m{"harness": "AGY"})
		want(t, code, http.StatusForbidden)
	}

	// Missing target and harness -> 400.
	code, _ := u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{})
	want(t, code, http.StatusBadRequest)

	// Both target and harness -> 400.
	code, _ = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"target": "harness:AGY", "harness": "AGY"})
	want(t, code, http.StatusBadRequest)

	// Invalid target formats -> 400.
	for _, bad := range []string{"AGY", "bearer:ADMIN", "harness:KIMI", "harness:"} {
		code, _ = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"target": bad})
		want(t, code, http.StatusBadRequest)
	}

	// Reason too long -> 400.
	code, _ = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY", "reason": strings.Repeat("x", 501)})
	want(t, code, http.StatusBadRequest)

	// Unknown or invalid worker ID -> 404.
	code, _ = u.call("POST", workers+"/not-a-uuid/transition", u.admin, m{"harness": "AGY"})
	want(t, code, http.StatusNotFound)
	code, _ = u.call("POST", workers+"/"+testkit.HolderID("missing")+"/transition", u.admin, m{"harness": "AGY"})
	want(t, code, http.StatusNotFound)

	// Same harness -> 409 SAME_HARNESS.
	code, got := u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "CLAUDE"})
	want(t, code, http.StatusConflict)
	want(t, str(got, "error"), "SAME_HARNESS")

	// Unknown harness (retired KIMI) -> 400.
	code, _ = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "KIMI"})
	want(t, code, http.StatusBadRequest)

	// Target harness signed out -> 409 NO_HARNESS_USABLE.
	u.signedIn(map[string]bool{"CLAUDE": true, "AGY": false})
	code, got = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY"})
	want(t, code, http.StatusConflict)
	want(t, str(got, "error"), "NO_HARNESS_USABLE")
	u.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})

	// Start valid transition -> second request rejected with 409 WORKER_ALREADY_ENDING.
	u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY"})
	code, got = u.call("POST", workers+"/"+w1ID+"/transition", u.admin, m{"harness": "AGY"})
	want(t, code, http.StatusConflict)
	want(t, str(got, "error"), "WORKER_ALREADY_ENDING")
}

// POST /projects/api/workers/{workerId}/transition accepts logical target ids and
// honors requestedBy only when called by qits:system (qits-6221).
func TestWorkerTransitionByTargetAndRequestedBy(t *testing.T) {
	t.Run("system forwards requestedBy", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.tickets("alpha", 1)
		u.pass()
		u.runs()
		w1ID := u.workerID("worker-1")

		sys := u.env.Idp.Mint(t, "qits:system")
		got := u.must(200, "POST", workers+"/"+w1ID+"/transition", sys, m{
			"target":      "harness:AGY",
			"reason":      "Unified transition",
			"requestedBy": "alice",
		})
		want(t, str(got, "transitionTarget"), "AGY")
		want(t, str(got, "transitionTargetId"), "harness:AGY")
		want(t, str(got, "transitionTargetLabel"), "Antigravity")
		want(t, str(got, "transitionTargetKind"), "HARNESS")
		want(t, u.count("select count(*) from worker_transition where source_worker_id = '"+w1ID+"' and requested_by = 'alice' and requested_by_name = 'alice'"), 1)
	})

	t.Run("non-system ignores requestedBy", func(t *testing.T) {
		u := oneEach(t, "CLAUDE", "AGY")
		u.tickets("alpha", 1)
		u.pass()
		u.runs()
		w1ID := u.workerID("worker-1")

		got := u.must(200, "POST", workers+"/"+w1ID+"/transition", u.admin, m{
			"target":      "harness:AGY",
			"requestedBy": "spoofed",
		})
		want(t, str(got, "transitionTargetId"), "harness:AGY")
		want(t, u.count("select count(*) from worker_transition where source_worker_id = '"+w1ID+"' and requested_by = 'spoofed'"), 0)
	})
}
