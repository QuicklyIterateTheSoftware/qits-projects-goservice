package workspaces_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestLiveAgents(t *testing.T) {
	f := &fake{}
	reply := answer(200, `{"agents":[{"agentId":"a1","state":"ACTIVE","workId":"w1","entityId":"alpha-b-7"},`+
		`{"agentId":"a2","state":"ACTIVE","kind":"STANDING","name":"developer","projectSlug":"alpha-b"}]}`)
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	got, err := c.LiveAgents(t.Context(), "alpha-b")
	if err != nil || len(got) != 2 || got[0].DisplayName() != "alpha-b-7" || got[1].DisplayName() != "developer" {
		t.Fatalf("%+v %v", got, err)
	}
	if want := "/workspaces/api/agents?projectId=alpha-b&state=ACTIVE "; f.seen[0] != want {
		t.Fatalf("asked %q", f.seen[0])
	}
	if _, err := c.LiveAgents(t.Context(), ""); err != nil || f.seen[1] != "/workspaces/api/agents?state=ACTIVE " {
		t.Fatalf("all projects: asked %q %v", f.seen[1], err)
	}
	for _, a := range got {
		if !a.Of("alpha-b") || a.Of("alpha") {
			t.Errorf("the project of %+v", a)
		}
	}
	if (workspaces.LiveAgent{}).Of("") {
		t.Error("an agent of no project")
	}
	reply = answer(200, `nope`)
	if _, err := c.LiveAgents(t.Context(), "x"); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatal(err)
	}
	reply = answer(200, `{}`)
	if _, err := c.LiveAgents(t.Context(), "x"); err == nil || !strings.Contains(err.Error(), "no list") {
		t.Fatal(err)
	}
	reply = answer(200, `{"agents":[]}`)
	if got, err := c.LiveAgents(t.Context(), "x"); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	reply = answer(503, `down`)
	if _, err := c.LiveAgents(t.Context(), "x"); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatal(err)
	}
}

func TestAgentByID(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents/a1":    answer(200, `{"agentId":"A1","state":"REMOVED","entityId":"alpha-7"}`),
		"GET /workspaces/api/agents/gone":  answer(404, `{"message":"Agent not found: gone"}`),
		"GET /workspaces/api/agents/lost":  answer(404, `404 page not found`),
		"GET /workspaces/api/agents/other": answer(200, `{"agentId":"a1"}`),
		"GET /workspaces/api/agents/junk":  answer(200, `nope`),
		"GET /workspaces/api/agents/down":  answer(503, `down`),
	})
	if got, err := c.AgentByID(t.Context(), "a1"); err != nil || !got.Removed() || got.DisplayName() != "alpha-7" {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := c.AgentByID(t.Context(), "gone"); err != nil || got != nil {
		t.Fatalf("%+v %v", got, err)
	}
	for _, id := range []string{"other", "junk", "down", "lost"} {
		if got, err := c.AgentByID(t.Context(), id); err == nil || got != nil {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
}

func TestAgentBranches(t *testing.T) {
	f := &fake{}
	reply := answer(200, `{"agents":[{"agentId":"a1","state":"ACTIVE","wrapperBranch":"ticket/a-1","branches":[{"repositoryId":"r","branch":"ticket/a-1-fix"},`+
		`{"branch":"ticket/a-2","pushedAt":"2026-12-02T00:00:00Z"},{"branch":"ticket/a-3","pushedAt":"2026-12-01T00:00:00Z"},{"branch":"ticket/a-4","pushedAt":null}]},`+
		`{"agentId":"a2","state":"ACTIVE","kind":"STANDING","wrapperBranch":null}]}`)
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err := c.AgentBranches(t.Context(), since)
	if err != nil || len(got) != 4 || !got["ticket/a-1"] || !got["ticket/a-1-fix"] || !got["ticket/a-2"] || !got["ticket/a-4"] || f.seen[0] != "/workspaces/api/agents?state=ACTIVE " {
		t.Fatalf("%v %v, asked %q", got, err, f.seen)
	}
	for _, r := range []func(http.ResponseWriter, *http.Request){answer(200, `{}`), answer(200, `nope`), answer(503, `down`)} {
		reply = r
		if got, err := c.AgentBranches(t.Context(), since); err == nil {
			t.Errorf("no error, but %v", got)
		}
	}
}
