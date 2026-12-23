package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The number of routes per Java controller that stay in qits-projects. A
// route added or lost in a table fails here first.
var wantCounts = map[string]int{
	"DevelopmentGuideController":                                 2,
	"ProjectController":                                          8,
	"ProjectEventsController":                                    1,
	"ProjectWorkWorkspacesController":                            1,
	"WorkWorkspacesController":                                   1,
	"ProjectWorkController":                                      3,
	"WorkArchetypesController":                                   2,
	"WorkAuditController":                                        1,
	"WorkChildrenController":                                     2,
	"WorkCommentController":                                      4,
	"WorkController":                                             9,
	"PitchController":                                            6,
	"IdeaController":                                             7,
	"WorkDossierAssetController":                                 3,
	"WorkDossierController":                                      6,
	"ProjectRefinementsController":                               1,
	"RefinementController":                                       5,
	"RefinementDesignController":                                 5,
	"RefinementEventsController":                                 1,
	"RefinementPromptAttachmentController":                       5,
	"RefinementPromptDraftController":                            3,
	"WorkRefinementController":                                   2,
	"AgentCapabilityController":                                  2,
	"AgentConfigurationController":                               2,
	"AgentMcpCatalogController":                                  7,
	"AgentSurfaceConfigurationController":                        4,
	"AgentContainerController":                                   4,
	"PinsController":                                             1,
	"ProjectAgentsController":                                    4,
	"ProjectDeskTriggersController":                              1,
	"ProjectFrontDeskController":                                 2,
	"WorkAgentWaitingController":                                 1,
	"WorkDispatchController":                                     2,
	"WrapperClosingsController":                                  1,
	"AgentControlSocket, DaemonStreamRoute, ContainerProxyRoute": 3,
}

const wantTotal = 112

// known are every role the Java service names; other is one it never
// admits.
var (
	known = []string{api.Admin, api.AdminAgent, api.DeskAdmin, api.Desk, api.Agent, api.System, api.CIRun}
	other = "qits:other"
)

func TestTablesHoldEveryJavaRoute(t *testing.T) {
	total := 0
	for _, table := range api.Tables {
		want, ok := wantCounts[table.Name]
		if !ok {
			t.Errorf("table %q is not expected", table.Name)
		}
		if len(table.Routes) != want {
			t.Errorf("%s: %d routes, want %d", table.Name, len(table.Routes), want)
		}
		total += len(table.Routes)
	}
	if len(api.Tables) != len(wantCounts) || total != wantTotal {
		t.Errorf("%d tables and %d routes, want %d and %d", len(api.Tables), total, len(wantCounts), wantTotal)
	}
}

var task = regexp.MustCompile(`^qits-(339[0-6]|3873|5036)$`)

// What moves to qits-release (epic qits-3367) and the githost (epic
// qits-3368) has no route here.
var leftOut = []string{"/repositories", "/release-requests", "/branch-deliveries", "/gc/", "/technical-processes"}

// Every route has a feature of the epic, either roles the Java service knows
// or AnyCaller, a pattern no other route has, and a path that stays in
// qits-projects.
func TestRoutesAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, table := range api.Tables {
		for _, r := range table.Routes {
			if !task.MatchString(r.Task) {
				t.Errorf("%s: task %q", r.Pattern(), r.Task)
			}
			if r.AnyCaller == (len(r.Roles) > 0) {
				t.Errorf("%s: any caller %v with roles %v", r.Pattern(), r.AnyCaller, r.Roles)
			}
			for _, role := range r.Roles {
				if !slices.Contains(known, role) {
					t.Errorf("%s: unknown role %q", r.Pattern(), role)
				}
			}
			if seen[r.Pattern()] {
				t.Errorf("%s twice", r.Pattern())
			}
			seen[r.Pattern()] = true
			if !strings.HasPrefix(r.Path, "/projects/") {
				t.Errorf("%s: outside /projects", r.Pattern())
			}
			for _, s := range leftOut {
				if strings.Contains(r.Path, s) {
					t.Errorf("%s: %s moves out of qits-projects", r.Pattern(), s)
				}
			}
		}
	}
}

// path fills a route's parameters; a subtree gets a path below it.
func path(r api.Route) string {
	p := regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(r.Path, "1")
	if strings.HasSuffix(p, "/") {
		p += "1/x"
	}
	return p
}

func method(r api.Route) string {
	if r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}

// Every route checks the caller as its Java controller does: no bearer or a
// bad one 401, a role it does not name 403, each role it names and
// qits:system 501 with a body naming its feature. The dial-back admits
// every valid bearer.
func TestEveryRouteChecksItsRoles(t *testing.T) {
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), nil, api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	bearers := map[string]string{other: idp.Mint(t, other)}
	for _, role := range known {
		bearers[role] = idp.Mint(t, role)
	}
	do := func(t *testing.T, r api.Route, bearer string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method(r), srv.URL+path(r), nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}
	notImplemented := func(t *testing.T, r api.Route, who string, code int, body []byte) {
		t.Helper()
		var p app.Problem
		if code != http.StatusNotImplemented || json.Unmarshal(body, &p) != nil ||
			p.Code != "NOT_IMPLEMENTED" || !strings.Contains(p.Message, r.Task) {
			t.Errorf("%s as %s: %d %s", r.Pattern(), who, code, body)
		}
	}

	for _, table := range api.Tables {
		for _, r := range table.Routes {
			t.Run(r.Pattern(), func(t *testing.T) {
				if code, _ := do(t, r, ""); code != http.StatusUnauthorized {
					t.Errorf("no bearer: %d", code)
				}
				if code, _ := do(t, r, "not-a-jwt"); code != http.StatusUnauthorized {
					t.Errorf("a bad bearer: %d", code)
				}
				for _, role := range append([]string{other}, known...) {
					code, body := do(t, r, bearers[role])
					switch {
					case r.AnyCaller || role == api.System || slices.Contains(r.Roles, role):
						notImplemented(t, r, role, code, body)
					case code != http.StatusForbidden:
						t.Errorf("%s: %d, want 403", role, code)
					}
				}
			})
		}
	}
}

// A route with a method refuses the others, as JAX-RS does.
func TestOtherMethodsAreRefused(t *testing.T) {
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), nil, api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/projects/api/pins", nil)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /pins: %d", res.StatusCode)
	}
}

// What moved out of qits-projects is not served here: 404, not 501.
func TestMovedRoutesAreNotServed(t *testing.T) {
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), nil, api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for _, p := range []string{
		"/projects/api/repositories",
		"/projects/api/projects/p1/repositories",
		"/projects/api/projects/p1/release-requests",
		"/projects/api/branch-deliveries",
	} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+p, nil)
		req.Header.Set("Authorization", "Bearer "+idp.Mint(t, api.System))
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, res.StatusCode)
		}
	}
}

// The loose route answers only its own path and method, and the route it
// would clash with keeps its own paths.
func TestLooseRouteIsStrict(t *testing.T) {
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), nil, api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	bearer := idp.Mint(t, api.Admin)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/projects/api/work/qits-1/dossier-assets/a1/content", http.StatusNotImplemented},
		{"GET", "/projects/api/work/archetypes/TICKET/schemas/create", http.StatusNotImplemented},
		{"GET", "/projects/api/work/qits-1/dossier-assets/a1/other", http.StatusNotFound},
		{"GET", "/projects/api/work/qits-1/other/a1/content", http.StatusNotFound},
		{"PUT", "/projects/api/work/qits-1/dossier-assets/a1/content", http.StatusMethodNotAllowed},
		{"POST", "/projects/api/work/qits-1/dossier/p1/move", http.StatusNotImplemented},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, res.StatusCode, c.want)
		}
	}
}
