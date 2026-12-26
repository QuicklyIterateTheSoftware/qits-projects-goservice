package projects_test

import (
	"encoding/json"
	"net/http"
	"slices"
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
	delivery := func(claims map[string]any, roles ...string) string {
		claims["context_kind"] = "desk-delivery"
		return env.Idp.MintClaims(t, claims, roles...)
	}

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
	// The desk without a project claim is known without that project (qits-5426).
	create(delivery(map[string]any{}, desk...), "early")
	platform, other := create(admin, "qits"), create(admin, "acme")
	create(delivery(map[string]any{}, desk...), "claimless")
	create(delivery(map[string]any{"project": " "}, desk...), "blank")
	refused("another project's desk-delivery", delivery(map[string]any{"project": other}, desk...))
	refused("a desk of every project", delivery(map[string]any{"project": "*"}, desk...))
	refused("a desk whose project is a list", delivery(map[string]any{"project": []string{platform}}, desk...))
	refused("a desk of another kind without a project", env.Idp.MintClaims(t, map[string]any{"context_kind": "desk-session"}, desk...))
	refused("a desk-admin without a project", delivery(map[string]any{}, "qits:agent", "qits:desk-admin"))
	refused("another project's desk", token(other, desk...))
	refused("a desk without a project", token("", desk...))
	refused("a desk-admin of the platform's project", token(platform, "qits:agent", "qits:desk-admin"))
	refused("an agent of the platform's project", token(platform, "qits:agent"))

	made := create(token(platform, desk...), "nodes")
	if code, raw := env.Call(t, "DELETE", base+"/"+made, token(platform, desk...), nil); code != http.StatusForbidden {
		t.Fatalf("the desk deletes a project: %d %s", code, raw)
	}
}

// An ad-hoc admin agent's token creates a project, of whatever project the
// agent is; the same token without qits:admin-agent, an ordinary agent's,
// creates none (qits-5065).
func TestAnAdminAgentCreatesAProject(t *testing.T) {
	env := testkit.Start(t)
	const base, sub = "/projects/api/projects", "tok-agent-fox"
	admin := env.Idp.Person(t, "qits:admin")
	slugs := func() []string {
		t.Helper()
		code, raw := env.Call(t, "GET", base, admin, nil)
		var list struct {
			Entries []struct{ Project struct{ Slug string } }
		}
		if err := json.Unmarshal(raw, &list); code != http.StatusOK || err != nil {
			t.Fatalf("the projects: %d %s %v", code, raw, err)
		}
		out := []string{}
		for _, e := range list.Entries {
			out = append(out, e.Project.Slug)
		}
		return out
	}
	create := func(bearer, name string) (int, []byte) {
		t.Helper()
		return env.Call(t, "POST", base, bearer, map[string]any{"name": name, "slug": name,
			"dns": map[string]string{"domain": name + ".test.eu", "type": "A", "value": "203.0.113.9"}})
	}
	if code, raw := create(admin, "acme"); code != http.StatusOK {
		t.Fatalf("the agent's own project: %d %s", code, raw)
	}
	_, raw := env.Call(t, "GET", base, admin, nil)
	_, rest, _ := strings.Cut(string(raw), `"id":"`)
	own, _, _ := strings.Cut(rest, `"`)
	agent := func(kind string, more ...string) string {
		return env.Idp.MintClaims(t, map[string]any{"sub": sub, "context_kind": kind, "project": own},
			append([]string{"qits:agent", "clients/" + sub}, more...)...)
	}

	for _, kind := range []string{"workspace", "workspace-admin"} { // the role decides, not the kind
		if code, raw := create(agent(kind), "nodes"); code != http.StatusForbidden {
			t.Errorf("%s without qits:admin-agent: %d %s", kind, code, raw)
		}
	}
	if got := slugs(); !slices.Equal(got, []string{"acme"}) {
		t.Fatalf("after the refusals: %v", got)
	}
	code, raw := create(agent("workspace-admin", "qits:admin-agent"), "nodes")
	if code != http.StatusOK {
		t.Fatalf("the admin agent: %d %s", code, raw)
	}
	if got := slugs(); len(got) != 2 || !slices.Contains(got, "nodes") {
		t.Errorf("the projects afterwards: %v", got)
	}
}
