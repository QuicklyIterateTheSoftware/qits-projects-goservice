package api_test

import (
	"net/http"
	"net/http/httptest"
	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// known are every role the Java service names; other is one it never
// admits.
var (
	known = []string{api.Admin, api.AdminAgent, api.DeskAdmin, api.Desk, api.Agent, api.System, api.CIRun}
	other = "qits:other"
)

// What moves to qits-release (epic qits-3367) and the githost (epic
// qits-3368) has no route here.
var leftOut = []string{"/repositories", "/release-requests", "/branch-deliveries", "/gc/", "/technical-processes"}

// Every operation has roles the Java service knows, one row, and a path that
// stays in qits-projects.
func TestRoutesAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range api.Routes {
		if len(r.Roles) == 0 {
			t.Errorf("%s: no roles", r.Key())
		}
		for _, role := range r.Roles {
			if !slices.Contains(known, role) {
				t.Errorf("%s: unknown role %q", r.Key(), role)
			}
		}
		if seen[r.Key()] {
			t.Errorf("%s twice", r.Key())
		}
		seen[r.Key()] = true
		if r.Method == "" || !strings.HasPrefix(r.Path, "/projects/api/") {
			t.Errorf("%s: outside /projects/api", r.Key())
		}
		for _, s := range leftOut {
			if strings.Contains(r.Path, s) {
				t.Errorf("%s: %s moves out of qits-projects", r.Key(), s)
			}
		}
	}
}

// served is a server of every operation behind its role check, each answering
// 418.
func served(t *testing.T) (*httptest.Server, *testkit.Idp) {
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	ops := api.Mux(mux)
	gate := api.Gate(idp.Validator(), apicall.Open)
	for _, r := range api.Routes {
		ops.Handle(r.Operation.Pattern, gate(r.Operation, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, idp
}

func ask(t *testing.T, srv *httptest.Server, method, path, bearer string) int {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

var parameter = regexp.MustCompile(`\{[^}]*\}`)

// Every operation checks the caller as its Java controller does: no bearer or
// a bad one 401, a role it does not name 403, each role it names and
// qits:system let in.
func TestEveryRouteChecksItsRoles(t *testing.T) {
	srv, idp := served(t)
	bearers := map[string]string{other: idp.Mint(t, other)}
	for _, role := range known {
		bearers[role] = idp.Mint(t, role)
	}
	for _, r := range api.Routes {
		t.Run(r.Key(), func(t *testing.T) {
			path := parameter.ReplaceAllString(r.Path, "1")
			for _, bearer := range []string{"", "not-a-jwt"} {
				if code := ask(t, srv, r.Method, path, bearer); code != http.StatusUnauthorized {
					t.Errorf("the bearer %q: %d", bearer, code)
				}
			}
			for _, role := range append([]string{other}, known...) {
				want := http.StatusForbidden
				if role == api.System || slices.Contains(r.Roles, role) {
					want = http.StatusTeapot
				}
				if code := ask(t, srv, r.Method, path, bearers[role]); code != want {
					t.Errorf("%s: %d, want %d", role, code, want)
				}
			}
		})
	}
}

// Another method is refused, as JAX-RS does; what moved out of qits-projects
// is not served here; and the loose operation answers only its own path and
// method, while the one it would clash with keeps its own paths.
func TestWhatIsNotServed(t *testing.T) {
	srv, idp := served(t)
	bearer := idp.Mint(t, api.System)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/projects/api/pins", http.StatusMethodNotAllowed},
		{"GET", "/projects/api/repositories", http.StatusNotFound},
		{"GET", "/projects/api/projects/p1/repositories", http.StatusNotFound},
		{"GET", "/projects/api/projects/p1/release-requests", http.StatusNotFound},
		{"GET", "/projects/api/branch-deliveries", http.StatusNotFound},
		{"GET", "/projects/api/work/qits-1/dossier-assets/a1/content", http.StatusTeapot},
		{"GET", "/projects/api/work/qits-1/attachments/a1/content", http.StatusTeapot},
		{"GET", "/projects/api/work/archetypes/TICKET/schemas/create", http.StatusTeapot},
		{"GET", "/projects/api/work/qits-1/dossier-assets/a1/other", http.StatusNotFound},
		{"GET", "/projects/api/work/qits-1/attachments/a1/other", http.StatusNotFound},
		{"GET", "/projects/api/work/qits-1/other/a1/content", http.StatusNotFound},
		{"PUT", "/projects/api/work/qits-1/dossier-assets/a1/content", http.StatusMethodNotAllowed},
		{"PUT", "/projects/api/work/qits-1/attachments/a1/content", http.StatusMethodNotAllowed},
		{"POST", "/projects/api/work/qits-1/dossier/p1/move", http.StatusTeapot},
	} {
		if code := ask(t, srv, c.method, c.path, bearer); code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, code, c.want)
		}
	}
}
