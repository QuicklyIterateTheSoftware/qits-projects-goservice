package githost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteOperations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/githost/api/projects/p1/wrapper-repository":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["slug"] != "demo" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"bad slug","code":"bad-slug"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"r1","name":"demo-demo","mainBranch":"main","archetype":"PROJECT","projectId":"p1","cloneUrl":"https://githost/git/demo/demo-demo"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/githost/api/projects/demo/agent-config-repository":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"r2","name":"qits-agent-config","mainBranch":"main","archetype":"AGENT_CONFIG","projectId":"p1","cloneUrl":"https://githost/git/demo/qits-agent-config"}`))
		case r.Method == http.MethodDelete && (r.URL.Path == "/githost/api/projects/demo/repositories" || r.URL.Path == "/githost/api/projects/nope/repositories"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["confirm"] != "demo" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"confirm mismatch","code":"confirmation-mismatch"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"deleted":["r1","r2"]}`))
		case r.Method == http.MethodGet && r.URL.RequestURI() == "/githost/api/repositories/demo-demo/branches?project=demo":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"branches":[{"name":"main","sha":"aaa"},{"name":"ticket/qits-1","sha":"bbb"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	rec, err := c.CreateWrapper(ctx, "p1", "demo", "")
	if err != nil || rec.Name == nil || *rec.Name != "demo-demo" {
		t.Fatalf("CreateWrapper = %+v, %v", rec, err)
	}
	if _, err := c.CreateWrapper(ctx, "p1", "wrong", ""); err == nil {
		t.Fatal("expected error for wrong slug")
	} else {
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusBadRequest || se.Code != "bad-slug" {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	ac, created, err := c.EnsureAgentConfig(ctx, "demo")
	if err != nil || created || ac.Name == nil || *ac.Name != "qits-agent-config" {
		t.Fatalf("EnsureAgentConfig = %+v, %v, %v", ac, created, err)
	}

	if err := c.DeleteProjectRepositories(ctx, "p1", "demo"); err != nil {
		t.Fatalf("DeleteProjectRepositories: %v", err)
	}
	if err := c.DeleteProjectRepositories(ctx, "p1", "nope"); err == nil {
		t.Fatal("expected error on confirm mismatch")
	}

	branches, err := c.ListBranches(ctx, "demo", "demo-demo")
	if err != nil || len(branches) != 2 || branches[1].Name != "ticket/qits-1" {
		t.Fatalf("ListBranches = %+v, %v", branches, err)
	}
}
