package projects_test

import (
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The platform's delivery desk creates a project and deletes none; another
// project's desk, a desk while the platform's project is unknown, a
// desk-admin and a plain agent create none (qits-5058).
func TestThePlatformsDeskCreatesAProject(t *testing.T) {
	env := testkit.Start(t)
	const base = "/projects/api/projects"
	body := func(name string) map[string]any {
		return map[string]any{"name": name, "slug": name, "dns": map[string]string{"domain": name + ".test.eu", "type": "A", "value": "203.0.113.9"}}
	}
	token := func(project string, roles ...string) string {
		return env.Idp.MintClaims(t, map[string]any{"project": project}, roles...)
	}
	desk := []string{"qits:agent", "qits:desk", "qits:desk-admin"}
	refused := func(who, bearer string) {
		t.Helper()
		if code, raw := env.Call(t, "POST", base, bearer, body("nope")); code != http.StatusForbidden {
			t.Errorf("%s: %d %s", who, code, raw)
		}
	}
	refused("a desk while there is no platform project", token("p", desk...))

	admin := env.Idp.Person(t, "qits:admin")
	create := func(bearer, name string) string {
		t.Helper()
		code, raw := env.Call(t, "POST", base, bearer, body(name))
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		_, rest, _ := strings.Cut(string(raw), `"id":"`)
		id, _, _ := strings.Cut(rest, `"`)
		return id
	}
	platform, other := create(admin, "qits"), create(admin, "acme")
	refused("another project's desk", token(other, desk...))
	refused("a desk without a project", token("", desk...))
	refused("a desk-admin of the platform's project", token(platform, "qits:agent", "qits:desk-admin"))
	refused("an agent of the platform's project", token(platform, "qits:agent"))

	made := create(token(platform, desk...), "nodes")
	if code, raw := env.Call(t, "DELETE", base+"/"+made, token(platform, desk...), nil); code != http.StatusForbidden {
		t.Fatalf("the desk deletes a project: %d %s", code, raw)
	}
}
