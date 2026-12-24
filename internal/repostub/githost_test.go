package repostub_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
)

func adapter(t *testing.T, h http.HandlerFunc) repostub.GithostRepositories {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return repostub.NewGithost(&githost.Client{BaseURL: srv.URL, HTTP: srv.Client()})
}

var _ app.Repositories = repostub.GithostRepositories{}

// The githost's row becomes the Java RepositoryDto: a missing main branch
// is "main", absent optionals are empty, the backup time is carried.
func TestGithostRowsBecomeRepositoryRows(t *testing.T) {
	var gotBody string
	g := adapter(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"r1","name":"demo-demo","backupUrl":"https://up/x.git","mainBranch":"trunk","archetype":"PROJECT",` +
			`"component":"c","projectId":"p1","cloneUrl":"https://githost/git/demo/demo-demo","lastBackup":{"outcome":"OK","at":"2026-12-01T10:00:00Z"}}`))
	})
	row, err := g.CreateWrapper(context.Background(), "p1", "demo", "https://up/x.git")
	if err != nil {
		t.Fatal(err)
	}
	if row.ID != "r1" || row.Name != "demo-demo" || row.MainBranch != "trunk" || row.Archetype.String() != "PROJECT" || row.ProjectID != "p1" ||
		row.CloneURL != "https://githost/git/demo/demo-demo" || row.BackupURL == nil || *row.BackupURL != "https://up/x.git" ||
		row.Component == nil || *row.Component != "c" || string(row.LastBackup) != `"2026-12-01T10:00:00Z"` {
		t.Fatalf("%+v", row)
	}
	if gotBody != `{"slug":"demo","upstream":"https://up/x.git"}` {
		t.Fatalf("sent %s", gotBody)
	}
}

func TestSparseGithostRowsGetDefaults(t *testing.T) {
	g := adapter(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"r2","projectId":"p1","mainBranch":"","lastBackup":{"outcome":"FAILED"}}`))
	})
	row, created, err := g.EnsureAgentConfig(context.Background(), "p1", "demo")
	if err != nil || created {
		t.Fatalf("%v %v", created, err)
	}
	if row.MainBranch != "main" || row.Name != "" || row.Archetype.String() != "AGENT_CONFIG" || row.CloneURL != "" || row.LastBackup != nil {
		t.Fatalf("%+v", row)
	}
}

// A githost refusal reaches the caller as the HTTP error the route answers; a
// transport failure stays a plain error.
func TestGithostRefusalsMapToHTTPErrors(t *testing.T) {
	ctx := context.Background()
	g := adapter(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":"slug taken","code":"SLUG_TAKEN"}`))
	})
	var he *app.HTTPError
	if _, err := g.CreateWrapper(ctx, "p", "s", ""); !errors.As(err, &he) || he.Status != 409 || he.Message != "slug taken" || he.Code != "SLUG_TAKEN" {
		t.Errorf("CreateWrapper: %v", err)
	}
	if _, _, err := g.EnsureAgentConfig(ctx, "p", "s"); !errors.As(err, &he) || he.Status != 409 {
		t.Errorf("EnsureAgentConfig: %v", err)
	}
	if err := g.DeleteProjectRepositories(ctx, "p", "s"); !errors.As(err, &he) || he.Status != 409 {
		t.Errorf("DeleteProjectRepositories: %v", err)
	}
	down := repostub.NewGithost(&githost.Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient})
	if err := down.DeleteProjectRepositories(ctx, "p", "s"); err == nil || errors.As(err, &he) {
		t.Errorf("unreachable: %v", err)
	}
	ok := adapter(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if err := ok.DeleteProjectRepositories(ctx, "p", "s"); err != nil {
		t.Errorf("delete: %v", err)
	}
}
