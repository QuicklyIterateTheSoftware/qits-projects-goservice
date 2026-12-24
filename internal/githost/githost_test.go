package githost_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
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
		"GET /githost/api/repository-records/00000000-0000-4000-8000-000000000001": answer(200, `{"repository":{"id":"r1","projectSlug":"p","name":"a","mainBranch":"trunk"}}`),
		"GET /githost/api/repository-records/00000000-0000-4000-8000-000000000002": answer(200, `{"repository":{"id":"r2"}}`),
		"GET /githost/api/repository-records/00000000-0000-4000-8000-000000000003": answer(200, `nope`),
		"GET /githost/api/repository-records/00000000-0000-4000-8000-000000000004": answer(404, `{"error":"no-such-repository"}`),
		"GET /githost/api/repository-records/00000000-0000-4000-8000-000000000005": answer(500, `{"message":"broken"}`),
	})
	ctx := context.Background()
	r, err := c.Repository(ctx, "00000000-0000-4000-8000-000000000001")
	if err != nil || r.ProjectSlug != "p" || r.Main() != "trunk" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := c.Repository(ctx, "00000000-0000-4000-8000-000000000002"); r.Main() != "main" {
		t.Fatalf("default main: %s", r.Main())
	}
	if _, err := c.Repository(ctx, "00000000-0000-4000-8000-000000000004"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.Repository(ctx, "00000000-0000-4000-8000-000000000003"); err == nil {
		t.Fatal("bad JSON passed")
	}
	if _, err := c.Repository(ctx, "00000000-0000-4000-8000-000000000005"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500: %v", err)
	}
}

func TestProjectRepositoriesAndFiles(t *testing.T) {
	c := fake(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /githost/api/projects/p/repositories":   answer(200, `{"repositories":[{"id":"w"}]}`),
		"GET /githost/api/projects/bad/repositories": answer(200, `[`),
		"GET /githost/api/projects/err/repositories": answer(503, ``),
		// A slug the githost does not know, or one of nothing.
		"GET /githost/api/projects/none/repositories": answer(200, `{"repositories":[],"entries":[],"wrapper":null}`),
		"GET /githost/api/repositories/w/file": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("project") != "p" {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"ambiguous-repository"}`))
				return
			}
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
	for _, p := range []string{"bad", "err", "none", ""} {
		if _, err := c.ProjectRepositories(ctx, p); err == nil {
			t.Errorf("%s passed", p)
		}
	}
	if s, err := c.File(ctx, "p", "w", "main", "text"); err != nil || s != "hello" {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := c.File(ctx, "p", "w", "main", "gone"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatalf("gone: %v", err)
	}
	for _, p := range []string{"bin", "bad", "err"} {
		if _, err := c.File(ctx, "p", "w", "main", p); err == nil || errors.Is(err, githost.ErrNotFound) {
			t.Errorf("%s: %v", p, err)
		}
	}
	down := githost.New("http://127.0.0.1:1", token{})
	if _, err := down.File(ctx, "p", "w", "main", "x"); err == nil {
		t.Fatal("no githost passed")
	}
	bad := githost.New("http://bad host", token{})
	if _, err := bad.ProjectRepositories(ctx, "p"); err == nil {
		t.Fatal("bad base passed")
	}
}

// A repository's name never goes out without its project; an id does, and
// takes none.
func TestARepositoryIsNamedWithItsProject(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"branches":[],"binary":false,"content":""}`))
	}))
	t.Cleanup(srv.Close)
	c, ctx := githost.New(srv.URL, token{}), context.Background()
	for _, named := range [][2]string{{"one", "api"}, {"two", "api"}, {"one", id}, {"", id}} {
		if _, err := c.ListBranches(ctx, named[0], named[1]); err != nil {
			t.Error(named, err)
		}
	}
	if _, err := c.File(ctx, "one", "api", "main", "a b"); err != nil {
		t.Error(err)
	}
	const at = "/githost/api/repositories/"
	if want := []string{at + "api/branches?project=one", at + "api/branches?project=two", at + id + "/branches", at + id + "/branches",
		at + "api/file?path=a+b&project=one&rev=main"}; !slices.Equal(seen, want) {
		t.Errorf("asked %v, want %v", seen, want)
	}
	seen = nil
	for name, call := range map[string]func() error{
		"branches, no project": func() error { _, err := c.ListBranches(ctx, "", "api"); return err },
		"branches, no name":    func() error { _, err := c.ListBranches(ctx, "one", ""); return err },
		"a file, no project":   func() error { _, err := c.File(ctx, "", "api", "main", "p"); return err },
		"a row by its name":    func() error { _, err := c.Repository(ctx, "api"); return err },
	} {
		if err := call(); err == nil || errors.Is(err, githost.ErrNotFound) || len(seen) != 0 {
			t.Errorf("%s: %v, asked %v", name, err, seen)
		}
	}
}

// The wrapper is found by its name; one that has no name is not known to be
// missing.
func TestWrapper(t *testing.T) {
	name, other, archetype := "one-one", "api", "PROJECT"
	service := "SERVICE"
	for what, c := range map[string]struct {
		rows    []githost.Repository
		id      string
		unclear bool
	}{
		"named":                {rows: []githost.Repository{{ID: "a", Name: &other}, {ID: "w", Name: &name}}, id: "w"},
		"named, with nameless": {rows: []githost.Repository{{ID: "a", Archetype: &archetype}, {ID: "w", Name: &name}}, id: "w"},
		"none":                 {rows: []githost.Repository{{ID: "a", Name: &other, Archetype: &service}, {ID: "b", Archetype: &service}, {ID: "c"}}},
		"nameless":             {rows: []githost.Repository{{ID: "a", Name: &other}, {ID: "w", Archetype: &archetype}}, unclear: true},
	} {
		r, found, err := githost.Wrapper(c.rows, "one")
		if r.ID != c.id || (err != nil) != c.unclear || found != (c.id != "") {
			t.Errorf("%s: %+v %v %v", what, r, found, err)
		}
	}
}
