package workspaces_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// A turn says what became of it (Java HttpWorkspaceAgentTurns.deliver).
func TestTurn(t *testing.T) {
	var reply func(http.ResponseWriter, *http.Request)
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /workspaces/api/agent-dispatches/delivery": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	for body, want := range map[string]workspaces.Turn{
		`{"agentId":"a","delivered":true,"detail":"d"}`:  {Outcome: workspaces.Delivered, Detail: "d"},
		`{"agentId":"a","launched":true}`:                {Outcome: workspaces.Launched},
		`{"agentId":"a","resumed":true,"launched":true}`: {Outcome: workspaces.Resumed},
		`{"detail":"no agent here"}`:                     {Outcome: workspaces.NoAgent, Detail: "no agent here"},
	} {
		reply = answer(200, body)
		if got := c.Turn(context.Background(), workspaces.Item{ID: "w"}, "x"); got != want {
			t.Fatalf("%s: %+v", body, got)
		}
	}
	for status, body := range map[int]string{200: `{"agentId":"a"}`, 201: `nope`, 500: `down`} {
		reply = answer(status, body)
		if got := c.Turn(context.Background(), workspaces.Item{ID: "w"}, "x"); got.Outcome != workspaces.CouldNot || got.Detail == "" || got.Spoken() {
			t.Fatalf("%d %s: %+v", status, body, got)
		}
	}
	for _, o := range []string{workspaces.Delivered, workspaces.Launched, workspaces.Resumed} {
		if !(workspaces.Turn{Outcome: o}).Spoken() {
			t.Fatal(o)
		}
	}
	if (workspaces.Turn{Outcome: workspaces.NoAgent}).Spoken() {
		t.Fatal("NO_AGENT is not spoken")
	}
}

// An agent's run state, slot and pushed branches are read; a long refusal
// is clipped in the log.
func TestAgentDetails(t *testing.T) {
	long := strings.Repeat("x", 400)
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("workId") == "long" {
				answer(500, long)(w, r)
				return
			}
			answer(200, `{"entries":[{"agent":{"agentId":"a","entityId":"x-1","state":"OBSOLETE",`+
				`"runState":"QUEUED","slot":"QUEUED","branches":[{"repositoryName":"r","repositoryProjectSlug":"x","branch":"ticket/x-1"},`+
				`{"repositoryName":"r","branch":" "},{"branch":"no-repo"},"junk"]}}]}`)(w, r)
		},
	})
	got := c.AgentsFor(context.Background(), byID("w"))
	if len(got) != 1 || *got[0].RunState != "QUEUED" || *got[0].Slot != "QUEUED" || got[0].Active() ||
		len(got[0].Branches) != 2 || got[0].Branches[0] != (workspaces.Branch{Repository: workspaces.Repository{ProjectSlug: "x", Name: "r"}, Branch: "ticket/x-1"}) ||
		got[0].Branches[1] != (workspaces.Branch{Branch: "no-repo"}) {
		t.Fatalf("%+v", got)
	}
	if c.AgentsFor(context.Background(), byID("long")) != nil {
		t.Fatal("a refusal answered agents")
	}
}

// Java Agent.active and Agent.slotOrFallback.
func TestActiveAndSlot(t *testing.T) {
	s := func(v string) *string { return &v }
	row := int64(1)
	for _, c := range []struct {
		a      workspaces.Agent
		active bool
		slot   string
	}{
		{workspaces.Agent{}, true, workspaces.SlotQueued},
		{workspaces.Agent{State: s(""), WorkspaceRowID: &row}, true, workspaces.SlotHeld},
		{workspaces.Agent{State: s("ACTIVE"), WorkspaceRowID: &row, RunState: s("QUEUED")}, true, workspaces.SlotQueued},
		{workspaces.Agent{State: s("REMOVED"), Slot: s("NONE")}, false, "NONE"},
		{workspaces.Agent{Slot: s(" "), WorkspaceRowID: &row, RunState: s("RUNNING")}, true, workspaces.SlotHeld},
	} {
		if c.a.Active() != c.active || c.a.SlotOrFallback() != c.slot {
			t.Fatalf("%+v: %v %s", c.a, c.a.Active(), c.a.SlotOrFallback())
		}
	}
}
