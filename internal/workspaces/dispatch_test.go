package workspaces_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// A dispatch sends Java's body, key order included, with the item by its
// qualified id and the repository by its project and name, and reads the agent
// it made; each failure is a DispatchError naming the branch.
func TestDispatch(t *testing.T) {
	f := &fake{}
	reply := answer(200, `{"agent":{"agentId":"a1","repositoryId":"r1","workspaceRowId":41},"fresh":true,`+
		`"agentLaunch":"SCHEDULED","agentIdentity":"ws-agent-41"}`)
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /workspaces/api/agent-dispatches": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	ctx := context.Background()
	wrapper := workspaces.Wrapper{ProjectSlug: "qits", Name: "qits-qits"}
	s := workspaces.Subject{WorkID: "w1", QualifiedID: "qits-7", Title: "T \"q\"", Status: "IMPLEMENTING", Archetype: "TICKET"}
	got, err := c.Dispatch(ctx, wrapper, "ticket/qits-7", s, "go")
	if err != nil || got.AgentID != "a1" || *got.WorkspaceRowID != 41 || !got.Fresh ||
		*got.AgentLaunch != "SCHEDULED" {
		t.Fatalf("%+v %v", got, err)
	}
	want := `{"projectSlug":"qits","repositoryName":"qits-qits","wrapperBranch":"ticket/qits-7","workId":"qits-7","entityId":"qits-7",` +
		`"entityTitle":"T \"q\"","entityStatus":"IMPLEMENTING","entityBlocked":false,"ticketId":"qits-7","instruction":"go"}`
	if !strings.HasSuffix(f.seen[0], want) {
		t.Fatalf("sent %s", f.seen[0])
	}
	// An epic names epicId; empty fields are left out. Without a qualified id
	// the item goes by its id.
	if _, err := c.Dispatch(ctx, wrapper, "epic/qits-8", workspaces.Subject{WorkID: "w2", Archetype: "EPIC", Blocked: true}, "i"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(f.seen[1], `{"projectSlug":"qits","repositoryName":"qits-qits","wrapperBranch":"epic/qits-8","workId":"w2","entityBlocked":true,"epicId":"w2","instruction":"i"}`) {
		t.Fatalf("sent %s", f.seen[1])
	}
	// No launch: nil.
	reply = answer(200, `{"agent":{"agentId":"a2"}}`)
	if got, err := c.Dispatch(ctx, wrapper, "b", workspaces.Subject{}, "i"); err != nil || got.AgentID != "a2" ||
		got.AgentLaunch != nil || got.WorkspaceRowID != nil || got.Fresh {
		t.Fatalf("%+v %v", got, err)
	}
	for body, reason := range map[string]string{
		`nope`:                      "unreadable",
		`{"agent":{}}`:              "no agent id",
		`{"agent":{"agentId":" "}}`: "no agent id",
	} {
		reply = answer(200, body)
		_, err := c.Dispatch(ctx, wrapper, "ticket/x", workspaces.Subject{}, "i")
		var de *workspaces.DispatchError
		if !errors.As(err, &de) || !strings.HasPrefix(de.Error(), "Could not dispatch an agent onto ticket/x: ") ||
			!strings.Contains(de.Message, reason) {
			t.Fatalf("%s: %v", body, err)
		}
	}
	// A name that finds no repository makes no agent, as an id that found none.
	reply = answer(404, `{"message":"Repository not found: qits/qits-qits"}`)
	var gone *workspaces.DispatchError
	if _, err := c.Dispatch(ctx, wrapper, "ticket/x", s, "i"); !errors.As(err, &gone) || !strings.Contains(gone.Message, "answered 404") {
		t.Fatalf("no such repository: %v", err)
	}
	reply = answer(409, `busy`)
	if _, err := c.Dispatch(ctx, wrapper, "ticket/x", workspaces.Subject{}, "i"); err == nil ||
		err.Error() != "Could not dispatch an agent onto ticket/x: qits-workspaces answered 409: busy" {
		t.Fatalf("refused: %v", err)
	}
	far := workspaces.New("http://127.0.0.1:1", token{}, slog.New(slog.DiscardHandler))
	if _, err := far.Dispatch(ctx, wrapper, "ticket/x", workspaces.Subject{}, "i"); err == nil ||
		!strings.Contains(err.Error(), "could not reach qits-workspaces") {
		t.Fatalf("unreachable: %v", err)
	}
}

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
