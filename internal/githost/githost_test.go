package githost_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

type token struct{}

func (token) Token(context.Context) (string, error) { return "t0k", nil }

func fake(t *testing.T, routes map[string]func(http.ResponseWriter, *http.Request)) *githost.Client {
	t.Helper()
	mux := http.NewServeMux()
	for p, h := range routes {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer t0k" {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return githost.New(srv.URL+"/", token{})
}

func answer(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestRepository(t *testing.T) {
	c := fake(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /githost/api/repository-records/r1":      answer(200, `{"repository":{"id":"r1","projectId":"p","name":"a","mainBranch":"trunk"}}`),
		"GET /githost/api/repository-records/r2":      answer(200, `{"repository":{"id":"r2"}}`),
		"GET /githost/api/repository-records/bad":     answer(200, `nope`),
		"GET /githost/api/repository-records/missing": answer(404, `{"error":"no-such-repository"}`),
		"GET /githost/api/repository-records/err":     answer(500, `{"message":"broken"}`),
	})
	ctx := context.Background()
	r, err := c.Repository(ctx, "r1")
	if err != nil || r.ProjectID != "p" || r.Main() != "trunk" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := c.Repository(ctx, "r2"); r.Main() != "main" {
		t.Fatalf("default main: %s", r.Main())
	}
	if _, err := c.Repository(ctx, "missing"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.Repository(ctx, "bad"); err == nil {
		t.Fatal("bad JSON passed")
	}
	if _, err := c.Repository(ctx, "err"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500: %v", err)
	}
}

func TestProjectRepositoriesAndFiles(t *testing.T) {
	c := fake(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /githost/api/projects/p/repositories":   answer(200, `{"repositories":[{"id":"w"}]}`),
		"GET /githost/api/projects/bad/repositories": answer(200, `[`),
		"GET /githost/api/projects/err/repositories": answer(503, ``),
		"GET /githost/api/repositories/w/file": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("path") {
			case "text":
				_, _ = w.Write([]byte(`{"binary":false,"content":"hello"}`))
			case "bin":
				_, _ = w.Write([]byte(`{"binary":true}`))
			case "bad":
				_, _ = w.Write([]byte(`x`))
			case "err":
				w.WriteHeader(500)
			default:
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"no-such-path"}`))
			}
		},
	})
	ctx := context.Background()
	if rs, err := c.ProjectRepositories(ctx, "p"); err != nil || len(rs) != 1 {
		t.Fatalf("%v %v", rs, err)
	}
	for _, p := range []string{"bad", "err"} {
		if _, err := c.ProjectRepositories(ctx, p); err == nil {
			t.Errorf("%s passed", p)
		}
	}
	if s, err := c.File(ctx, "w", "main", "text"); err != nil || s != "hello" {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := c.File(ctx, "w", "main", "gone"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatalf("gone: %v", err)
	}
	for _, p := range []string{"bin", "bad", "err"} {
		if _, err := c.File(ctx, "w", "main", p); err == nil || errors.Is(err, githost.ErrNotFound) {
			t.Errorf("%s: %v", p, err)
		}
	}
	down := githost.New("http://127.0.0.1:1", token{})
	if _, err := down.File(ctx, "w", "main", "x"); err == nil {
		t.Fatal("no githost passed")
	}
	bad := githost.New("http://bad host", token{})
	if _, err := bad.ProjectRepositories(ctx, "p"); err == nil {
		t.Fatal("bad base passed")
	}
}
