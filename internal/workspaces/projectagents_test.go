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
	got, err := c.ProjectAgents(ctx, "p-1")
	if err != nil || len(got) != 1 || got[0].Name != "desk" || *got[0].TokenSubject != "tok-desk-delivery-contract" || !got[0].MessageUnheard ||
		got[0].Activity != nil || method != "GET" || path != "/workspaces/api/projects/p-1/agents" {
		t.Fatalf("%s %s: %+v %v", method, path, got, err)
	}
	// Wanting nobody says so with an empty list, never with null.
	if _, err := c.WantProjectAgents(ctx, "p-1", workspaces.ProjectAgents{ProjectSlug: "x", RepositoryID: "r"}); err != nil ||
		method != "PUT" || body != `{"projectSlug":"x","repositoryId":"r","agents":[]}` {
		t.Fatalf("%s %s %v", method, body, err)
	}
	answer = `{"agentId":"a1","sessionId":"d1","text":"Nothing waits for you.","at":"2026-01-01T00:00:00Z"}`
	said, err := c.ProjectAgentAnswer(ctx, "p-1", "desk")
	if err != nil || *said.Text != "Nothing waits for you." || path != "/workspaces/api/projects/p-1/agents/desk/last-answer" {
		t.Fatalf("%s: %+v %v", path, said, err)
	}
	if err := c.PromptProjectAgent(ctx, "a1", "Look."); err != nil || path != "/workspaces/api/agents/a1/prompt" || body != `{"text":"Look."}` {
		t.Fatalf("%s %s %v", path, body, err)
	}
	status, answer = http.StatusConflict, `{"message":"removed"}`
	var refused *workspaces.Refused
	if err := c.PromptProjectAgent(ctx, "a1", "Look."); !errors.As(err, &refused) || refused.Status != http.StatusConflict {
		t.Fatalf("%v", err)
	}
}
