package server_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// Every route below a project takes its slug and its name, and answers and
// refuses as for its id.
func TestAProjectNamedBySlugOrName(t *testing.T) {
	env := testkit.Start(t)
	q := store.New(env.Deps.DB)
	for id, names := range map[string][2]string{"p-1": {"alpha", "The first"}, "p-2": {"beta", "Twin"}, "p-3": {"gamma", "Twin"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: id, Slug: names[0], Name: names[1]}); err != nil {
			t.Fatal(err)
		}
	}
	claims := func(project string) map[string]any {
		return map[string]any{"sub": "tok-" + project, "project": project}
	}
	callers := map[string]string{
		"admin":       env.Idp.Person(t, api.Admin),
		"own agent":   env.Idp.MintClaims(t, claims("p-1"), api.Agent),
		"other agent": env.Idp.MintClaims(t, claims("p-2"), api.Agent),
		"other desk":  env.Idp.MintClaims(t, claims("p-2"), api.Desk, api.DeskAdmin),
		"slug claim":  env.Idp.MintClaims(t, claims("alpha"), api.Desk, api.DeskAdmin),
	}
	routes, refused := 0, 0
	for _, table := range api.Tables {
		for _, route := range table.Routes {
			rest, ok := strings.CutPrefix(route.Path, "/projects/api/projects/{")
			if !ok || strings.HasSuffix(route.Path, "/events") {
				continue // a stream never ends
			}
			routes++
			_, rest, _ = strings.Cut(rest, "}")
			ask := func(named, bearer string) (int, string) {
				code, raw := env.Call(t, route.Method, "/projects/api/projects/"+named+strings.Replace(rest, "{name}", "ui-builder", 1),
					bearer, map[string]any{"text": "x"})
				return code, string(raw)
			}
			for who, bearer := range callers {
				if route.Method != http.MethodGet && !strings.HasPrefix(who, "other") && who != "slug claim" {
					continue // a write changes what the next one answers
				}
				code, body := ask("p-1", bearer)
				if code == http.StatusForbidden {
					refused++
				}
				for _, named := range []string{"alpha", "The%20first"} {
					if c, b := ask(named, bearer); c != code || b != body {
						t.Errorf("%s %s of %s as %s: %d %s, by id %d %s", route.Method, route.Path, named, who, c, b, code, body)
					}
				}
			}
			if code, body := ask("Twin", callers["admin"]); code != http.StatusConflict || !strings.Contains(body, "beta, gamma") {
				t.Errorf("%s %s of an ambiguous name: %d %s", route.Method, route.Path, code, body)
			}
			for _, odd := range []string{"..%2Fp-1", "%2E%2E", "a%00b", "a%0Ab", "%FF"} {
				if code, _ := ask(odd, callers["admin"]); code != http.StatusNotFound {
					t.Errorf("%s %s of %s: %d", route.Method, route.Path, odd, code)
				}
			}
			if code, body := ask("nobody", callers["admin"]); !strings.Contains(route.Path, "/agent-container") &&
				(code != http.StatusNotFound || !strings.Contains(body, "nobody")) {
				t.Errorf("%s %s of nobody's name: %d %s", route.Method, route.Path, code, body)
			}
		}
	}
	if routes < 20 || refused < 20 {
		t.Fatalf("%d routes, %d refusals", routes, refused)
	}
}
