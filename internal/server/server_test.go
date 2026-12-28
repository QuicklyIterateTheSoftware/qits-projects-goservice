package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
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
	item := "/projects/api/work/qits-1/workspaces"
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
	// qits-5425: nobody puts an agent on an item any more.
	for _, method := range []string{"GET", "POST"} {
		if code, body := env.Call(t, method, "/projects/api/work/qits-1/dispatch", env.Idp.Mint(t, api.Admin), nil); code != http.StatusNotFound ||
			strings.Contains(string(body), "Entity not found") {
			t.Fatalf("%s of the dispatch: %d %s", method, code, body)
		}
	}
	if code, _ := env.Call(t, "GET", "/projects/api/no-such-thing", env.Idp.Mint(t, api.Admin), nil); code != http.StatusNotFound {
		t.Fatalf("an unknown route: %d", code)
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
