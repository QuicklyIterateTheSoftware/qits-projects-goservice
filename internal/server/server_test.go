package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/server"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

// probe answers a health probe's status code and body status.
func probe(t *testing.T, env *testkit.Env, name string) (int, string) {
	t.Helper()
	code, body := env.Call(t, "GET", "/projects/q/health/"+name, "", nil)
	var r health.Response
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("%s: %s", name, body)
	}
	return code, r.Status
}

// The probes and the OpenAPI document answer without a bearer.
func TestHealthAndOpenAPI(t *testing.T) {
	env := testkit.Start(t)
	for _, name := range []string{"live", "ready", "started"} {
		if code, status := probe(t, env, name); code != http.StatusOK || status != health.Up {
			t.Fatalf("%s: %d %s", name, code, status)
		}
	}
	code, body := env.Call(t, "GET", "/projects/q/openapi", "", nil)
	if code != http.StatusOK || !strings.Contains(string(body), "listProjects") {
		t.Fatalf("openapi: %d", code)
	}
	if code, _ := env.Call(t, "GET", "/projects/q/nothing", "", nil); code != http.StatusNotFound {
		t.Fatalf("an unknown /q path: %d", code)
	}
	if code, _ := env.Call(t, "GET", "/q/health/live", "", nil); code != http.StatusNotFound {
		t.Fatalf("health outside /projects: %d", code)
	}
}

// Without its database the service is not ready, but it is still live and
// started: the orchestrator waits instead of restarting it.
func TestReadinessFollowsTheDatabase(t *testing.T) {
	env := testkit.Start(t)
	env.Deps.DB.Close()
	if code, status := probe(t, env, "ready"); code != http.StatusServiceUnavailable || status != health.Down {
		t.Fatalf("ready: %d %s", code, status)
	}
	for _, name := range []string{"live", "started"} {
		if code, status := probe(t, env, name); code != http.StatusOK || status != health.Up {
			t.Fatalf("%s: %d %s", name, code, status)
		}
	}
}

// Every route checks its caller first, then answers.
func TestRoutes(t *testing.T) {
	env := testkit.Start(t)
	item := "/projects/api/work/qits-1/dispatch"
	if code, _ := env.Call(t, "GET", item, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
	if code, _ := env.Call(t, "GET", item, env.Idp.Mint(t, api.CIRun), nil); code != http.StatusForbidden {
		t.Fatalf("a wrong role: %d", code)
	}
	if code, body := env.Call(t, "GET", item, env.Idp.Mint(t, api.Admin), nil); code != http.StatusNotFound {
		t.Fatalf("an item nobody has: %d %s", code, body)
	}
	code, body := env.Call(t, "GET", "/projects/api/projects", env.Idp.Mint(t, api.Admin), nil)
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"entries":[]}` {
		t.Fatalf("an implemented route: %d %s", code, body)
	}
	if code, _ := env.Call(t, "GET", "/projects/api/no-such-thing", env.Idp.Mint(t, api.Admin), nil); code != http.StatusNotFound {
		t.Fatalf("an unknown route: %d", code)
	}
}

// Since qits-3396 every route of the table has its handler: none answers
// 501 any more.
func TestEveryRouteIsServed(t *testing.T) {
	env := testkit.Start(t)
	handlers := server.Handlers(env.Deps)
	for _, table := range api.Tables {
		for _, r := range table.Routes {
			if handlers[r.Key()] == nil {
				t.Errorf("%s has no handler, so it answers 501", r.Key())
			}
		}
	}
}

// Each implemented handler is a route of the table: a handler under a key
// no route has would never be served.
func TestEveryHandlerIsARoute(t *testing.T) {
	env := testkit.Start(t)
	routes := map[string]bool{}
	for _, table := range api.Tables {
		for _, r := range table.Routes {
			routes[r.Key()] = true
		}
	}
	handlers := server.Handlers(env.Deps)
	if len(handlers) == 0 {
		t.Fatal("no handlers")
	}
	for key := range handlers {
		if !routes[key] {
			t.Errorf("%s is not a route", key)
		}
	}
}

// Register puts the same routes on another mux as the server has.
func TestRegisterOnAnotherMux(t *testing.T) {
	env := testkit.Start(t)
	mux := http.NewServeMux()
	env.Register(mux)
	for _, path := range []string{"/projects/q/health/started", "/projects/q/openapi", "/projects/api/projects"} {
		if _, pattern := mux.Handler(mustRequest(t, path)); pattern == "" {
			t.Errorf("%s is not registered", path)
		}
	}
}

func mustRequest(t *testing.T, path string) *http.Request {
	t.Helper()
	r, err := http.NewRequest("GET", "http://localhost"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
