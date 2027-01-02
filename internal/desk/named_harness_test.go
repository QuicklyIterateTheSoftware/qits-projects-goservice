package desk_test

import (
	"net/http"
	"testing"
)

// PUT /projects/api/projects/{projectId}/agents/{name}/harness persists the chosen
// harness for desk (front_desk.next_harness) and refiner / legacy ui-builder
// (named_agent.harness), does not trigger a competing EndSession or reconcile, and
// subsequent reconciles emit the persisted harness so transitions are never reverted (qits-6221).
func TestSetNamedAgentHarnessPersistsAndPreservesAcrossReconcile(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	f.svc.Pass(bg)

	// Start refiner so it is stated in wantedAgents.
	f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	f.svc.Pass(bg)

	got, beforeCalls := r.last()
	if got["refiner"].Harness != "" || got["desk"].Harness != "" {
		t.Fatalf("initial harnesses should be empty, got desk=%q refiner=%q", got["desk"].Harness, got["refiner"].Harness)
	}

	// Persist AGY for refiner without triggering reconcileAndApply.
	resp := f.must(200, "PUT", "/projects/qits/agents/refiner/harness", f.admin, map[string]any{"harness": "AGY"})
	if resp["name"] != "refiner" || resp["harness"] != "AGY" {
		t.Fatalf("set refiner harness response: %+v", resp)
	}
	if _, calls := r.last(); calls != beforeCalls {
		t.Fatalf("setNamedAgentHarness must not trigger reconcile immediately (before=%d after=%d)", beforeCalls, calls)
	}

	// Subsequent reconcile emits refiner with Harness=AGY.
	f.svc.Pass(bg)
	got, afterRefinerPass := r.last()
	if got["refiner"].Harness != "AGY" {
		t.Fatalf("expected refiner harness AGY in wantedAgents, got %+v", got["refiner"])
	}

	// Legacy ui-builder alias maps to canonical refiner.
	resp = f.must(200, "PUT", "/projects/p-qits/agents/ui-builder/harness", f.admin, map[string]any{"harness": "CLAUDE"})
	if resp["name"] != "refiner" || resp["harness"] != "CLAUDE" {
		t.Fatalf("set ui-builder alias harness response: %+v", resp)
	}
	f.svc.Pass(bg)
	got, _ = r.last()
	if got["refiner"].Harness != "CLAUDE" {
		t.Fatalf("expected refiner harness CLAUDE after alias update, got %+v", got["refiner"])
	}

	// Persist AGY for desk: updates front_desk.next_harness without scheduling EndSession or reconciling.
	_, beforeDeskCall := r.last()
	resp = f.must(200, "PUT", "/projects/p-qits/agents/desk/harness", f.admin, map[string]any{"harness": "AGY"})
	if resp["name"] != "desk" || resp["harness"] != "AGY" {
		t.Fatalf("set desk harness response: %+v", resp)
	}
	if _, calls := r.last(); calls != beforeDeskCall || calls == afterRefinerPass-1 {
		t.Fatalf("setNamedAgentHarness for desk must not trigger reconcile immediately (before=%d after=%d)", beforeDeskCall, calls)
	}
	row := f.row()
	if row.NextHarness == nil || *row.NextHarness != "AGY" {
		t.Fatalf("expected front_desk.next_harness=AGY, got %v", row.NextHarness)
	}
	if row.EndSessionAskedAt != nil {
		t.Fatalf("setNamedAgentHarness for desk must not schedule EndSession, got %v", row.EndSessionAskedAt)
	}

	// Subsequent reconcile emits desk with Harness=AGY and no EndSession.
	f.svc.Pass(bg)
	got, _ = r.last()
	if got["desk"].Harness != "AGY" || got["desk"].EndSession != nil {
		t.Fatalf("expected desk harness AGY without EndSession, got %+v", got["desk"])
	}
}

// Authorization and validation checks for PUT /projects/api/projects/{projectId}/agents/{name}/harness (qits-6221).
func TestSetNamedAgentHarnessAuthAndValidation(t *testing.T) {
	f := setup(t)
	f.ensure()
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")

	allowed := []struct {
		label string
		token string
	}{
		{"admin", f.admin},
		{"admin-agent", f.env.Idp.Mint(t, "qits:admin-agent")},
		{"system", f.env.Idp.Mint(t, "qits:system")},
		{"desk-admin-own-project", f.deskToken("p-qits")},
	}
	for _, tc := range allowed {
		resp := f.must(200, "PUT", "/projects/p-qits/agents/refiner/harness", tc.token, map[string]any{"harness": "AGY"})
		if resp["name"] != "refiner" || resp["harness"] != "AGY" {
			t.Fatalf("%s: unexpected response %+v", tc.label, resp)
		}
	}

	forbidden := []struct {
		label string
		token string
	}{
		{"desk-admin-other-project", f.deskToken("p-beta")},
		{"bare-desk", f.env.Idp.MintClaims(t, map[string]any{"project": "p-qits"}, "qits:desk")},
		{"agent", f.env.Idp.Mint(t, "qits:agent")},
	}
	for _, tc := range forbidden {
		code, _ := f.call("PUT", "/projects/p-qits/agents/refiner/harness", tc.token, map[string]any{"harness": "CLAUDE"})
		if code != http.StatusForbidden {
			t.Fatalf("%s: want 403, got %d", tc.label, code)
		}
	}

	// Unknown agent -> 404.
	if code, _ := f.call("PUT", "/projects/p-qits/agents/nobody/harness", f.admin, map[string]any{"harness": "AGY"}); code != http.StatusNotFound {
		t.Fatalf("unknown agent: want 404, got %d", code)
	}
	// Unknown project -> 404.
	if code, _ := f.call("PUT", "/projects/p-nope/agents/refiner/harness", f.admin, map[string]any{"harness": "AGY"}); code != http.StatusNotFound {
		t.Fatalf("unknown project: want 404, got %d", code)
	}
	// Missing or invalid harness -> 400.
	for _, body := range []any{map[string]any{}, map[string]any{"harness": "KIMI"}, map[string]any{"harness": ""}} {
		if code, _ := f.call("PUT", "/projects/p-qits/agents/refiner/harness", f.admin, body); code != http.StatusBadRequest {
			t.Fatalf("body %v: want 400, got %d", body, code)
		}
	}
}
