package workspaces_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestTheProjectAgentsCalls(t *testing.T) {
	var method, path, body, answer string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		method, path, body = r.Method, r.URL.Path, string(raw)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c := &workspaces.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	// The answers are qits-workspaces' recorded ones, golden-masters/a-project-with-a-running-desk.
	answer = `[{"agentId":"a1","name":"desk","surface":"project.work","runState":"RUNNING","sessionId":"d1","commandId":"a3",
		"tokenSubject":"tok-desk-delivery-contract","workspaceRowId":1,"activity":null,"waitingSince":null,"messageUnheard":true,"startRefusal":null}]`
	got, err := c.ProjectAgents(ctx, "x")
	if err != nil || len(got) != 1 || got[0].Name != "desk" || *got[0].TokenSubject != "tok-desk-delivery-contract" || !got[0].MessageUnheard ||
		*got[0].WorkspaceRowID != 1 || got[0].Activity != nil || method != "GET" || path != "/workspaces/api/projects/x/agents" {
		t.Fatalf("%s %s: %+v %v", method, path, got, err)
	}
	// Wanting nobody says so with an empty list, never with null.
	if _, err := c.WantProjectAgents(ctx, "x", workspaces.ProjectAgents{ProjectSlug: "x", RepositoryName: "x-x"}); err != nil ||
		method != "PUT" || body != `{"projectSlug":"x","repositoryName":"x-x","agents":[]}` {
		t.Fatalf("%s %s %v", method, body, err)
	}
	answer = `{"agentId":"a1","sessionId":"d1","text":"Nothing waits for you.","at":"2026-01-01T00:00:00Z"}`
	said, err := c.ProjectAgentAnswer(ctx, "x", "desk")
	if err != nil || *said.Text != "Nothing waits for you." || path != "/workspaces/api/projects/x/agents/desk/last-answer" {
		t.Fatalf("%s: %+v %v", path, said, err)
	}
	if err := c.PromptProjectAgent(ctx, "a1", "Look."); err != nil || path != "/workspaces/api/agents/a1/prompt" || body != `{"text":"Look."}` {
		t.Fatalf("%s %s %v", path, body, err)
	}
	// qits-workspaces' recorded answer, golden-masters/a-workspace-slot-with-its-daemon-connected.
	answer = `{"agents":["CLAUDE","KIMI"],"defaultAgent":"CLAUDE","imageVersion":"contract","reportedBy":"qits-workspace-daemon",
		"capabilities":[{"harness":"CLAUDE","harnessVersion":"2.1.0","models":["opus"],"modelsEnumerated":false,"effortSupported":true,
		"effortLevels":["low"],"authenticated":true,"authDetail":"Signed in.","probeFailed":false,"probeDetail":""}]}`
	if can, err := c.WorkspaceHarnesses(ctx, 7); err != nil || method != "GET" || path != "/workspaces/container/7/agents/available" ||
		can.ImageVersion != "contract" || len(can.Capabilities) != 1 || *can.Capabilities[0].Harness != "CLAUDE" || !*can.Capabilities[0].Authenticated {
		t.Fatalf("%s: %+v %v", path, can, err)
	}
	status, answer = http.StatusConflict, `{"message":"removed"}`
	var refused *workspaces.Refused
	if err := c.PromptProjectAgent(ctx, "a1", "Look."); !errors.As(err, &refused) || refused.Status != http.StatusConflict {
		t.Fatalf("%v", err)
	}
}
