package projects_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const base = "/projects/api/projects"

type registrar struct {
	outcome, detail string
	err             error
	calls           int
}

func (r *registrar) RegisterNow(context.Context, string, string, string, string, string) (string, string, error) {
	r.calls++
	return r.outcome, r.detail, r.err
}

type failingRepos struct{ err error }

func (f failingRepos) CreateWrapper(context.Context, string, string, string) (app.RepositoryRow, error) {
	return app.RepositoryRow{}, f.err
}
func (f failingRepos) DeleteProjectRepositories(context.Context, string, string) error { return f.err }
func (f failingRepos) EnsureAgentConfig(context.Context, string, string) (app.RepositoryRow, bool, error) {
	return app.RepositoryRow{}, false, f.err
}

func body(name, slug string) map[string]any {
	b := map[string]any{"name": name, "dns": map[string]string{"domain": "example.test.eu", "type": "A", "value": "203.0.113.9"}}
	if slug != "" {
		b["slug"] = slug
	}
	return b
}

func create(t *testing.T, env *testkit.Env, name, slug string) projects.Project {
	t.Helper()
	code, raw := env.Call(t, "POST", base, env.Idp.Person(t, "qits:admin"), body(name, slug))
	if code != http.StatusOK {
		t.Fatalf("create %s: %d %s", name, code, raw)
	}
	var out projects.CreateResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Project
}

func message(t *testing.T, raw []byte) string {
	t.Helper()
	var m apigen.Refusal
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not an error body: %s", raw)
	}
	return m.Message
}

func TestCreate(t *testing.T) {
	reg := &registrar{outcome: "REGISTERED"}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Registrar = reg })
	code, raw := env.Call(t, "POST", base, env.Idp.Person(t, "qits:admin"), body("Contract project", "contract"))
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	var out projects.CreateResponse
	_ = json.Unmarshal(raw, &out)
	p := out.Project
	if p.Slug != "contract" || p.Name != "Contract project" || p.Dns == nil || p.Dns.Value != "203.0.113.9" ||
		p.FrontDeskLifecycle.String() != "ON_DEMAND" || p.Delivery.Enabled || len(p.Delivery.Approves) != 0 {
		t.Fatalf("project: %+v", p)
	}
	if out.Wrapper.Name != "contract-contract" || out.Wrapper.Archetype.String() != "PROJECT" ||
		out.Wrapper.CloneURL != "https://githost.example.test/git/contract/contract-contract" {
		t.Fatalf("wrapper: %+v", out.Wrapper)
	}
	if reg.calls != 1 {
		t.Fatalf("registrar calls: %d", reg.calls)
	}
	if got := env.Bus.Names(); len(got) != 1 || got[0] != "ProjectCreated" {
		t.Fatalf("events: %v", got)
	}
	var payload map[string]any
	raw, _ = json.Marshal(env.Bus.Events[0].Payload)
	_ = json.Unmarshal(raw, &payload)
	if payload["projectId"] != p.ID || payload["slug"] != "contract" || payload["supportsEnvironments"] != true {
		t.Fatalf("payload: %v", payload)
	}

	// A derived slug skips a taken one.
	if q := create(t, env, "Contract", ""); q.Slug != "contract-2" {
		t.Fatalf("derived: %s", q.Slug)
	}
	if q := create(t, env, "Contract", ""); q.Slug != "contract-3" {
		t.Fatalf("derived: %s", q.Slug)
	}
	// A name with nothing a slug can keep is named after the id.
	if q := create(t, env, "!!!", ""); !strings.HasPrefix(q.Slug, "project-") {
		t.Fatalf("empty derived: %s", q.Slug)
	}
	// A long name is cut.
	if q := create(t, env, strings.Repeat("abc ", 20), ""); len(q.Slug) > 31 || strings.HasSuffix(q.Slug, "-") {
		t.Fatalf("long: %q", q.Slug)
	}
}

func TestCreateRefusals(t *testing.T) {
	reg := &registrar{err: errors.New("down")}
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Registrar = reg
	})
	tok := env.Idp.Person(t, "qits:admin")
	create(t, env, "Taken", "taken") // the registrar failing does not fail the create
	dns := func(domain, typ, value string) map[string]any {
		return map[string]any{"name": "x", "dns": map[string]string{"domain": domain, "type": typ, "value": value}}
	}
	for _, c := range []struct {
		name string
		body any
		code int
		want string
	}{
		{"no name", map[string]any{"dns": map[string]string{}}, 400, "name is required"},
		{"blank name", map[string]any{"name": " "}, 400, "name is required"},
		{"no dns", map[string]any{"name": "x"}, 400, "dns is required"},
		{"half dns", map[string]any{"name": "x", "dns": map[string]string{"domain": "a.b"}}, 400, "dns needs a domain"},
		{"bad domain", dns("Not A Domain", "A", "1.2.3.4"), 400, "Invalid dns domain 'Not A Domain'"},
		{"bad type", dns("a.example.test", "MX", "1.2.3.4"), 400, "dns type is required (one of A, AAAA, CNAME)"},
		{"bad value", dns("a.example.test", "CNAME", "a b"), 400, "Invalid dns value for CNAME record"},
		{"blank value", dns("a.example.test", "A", " "), 400, "Invalid dns value"},
		{"bad slug", body("x", "-bad"), 400, "Invalid project slug '-bad'"},
		{"reserved slug", body("x", "worktrees"), 400, "The slug 'worktrees' is reserved"},
		{"taken slug", body("x", "taken"), 409, "The slug 'taken' already names another project."},
		{"not JSON", "{", 400, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, raw := env.Call(t, "POST", base, tok, c.body)
			if code != c.code || !strings.Contains(message(t, raw), c.want) {
				t.Fatalf("%d %s", code, raw)
			}
		})
	}
	code, _ := env.Call(t, "POST", base, env.Idp.Mint(t, "qits:agent"), body("x", ""))
	if code != http.StatusForbidden {
		t.Fatalf("an agent creates: %d", code)
	}
}

func TestCreateRollsBackWithoutAWrapper(t *testing.T) {
	env := testkit.StartWith(t, func(d *app.Deps) { d.Repositories = failingRepos{err: errors.New("githost down")} })
	code, raw := env.Call(t, "POST", base, env.Idp.Person(t, "qits:admin"), body("Lost", "lost"))
	if code != http.StatusInternalServerError {
		t.Fatalf("%d %s", code, raw)
	}
	if _, err := store.New(env.Deps.DB).GetProjectBySlug(context.Background(), "lost"); err == nil {
		t.Fatal("the project outlived its wrapper")
	}
	if len(env.Bus.Events) != 0 {
		t.Fatalf("events: %v", env.Bus.Names())
	}
}

func TestReadListUpdateDelete(t *testing.T) {
	env := testkit.Start(t)
	admin := env.Idp.Person(t, "qits:admin")
	p := create(t, env, "Beta", "beta")
	create(t, env, "Alpha", "alpha")
	env.Bus.Reset()

	code, raw := env.Call(t, "GET", base+"/"+p.ID, admin, nil)
	if code != 200 || !strings.Contains(string(raw), `"slug":"beta"`) {
		t.Fatalf("get: %d %s", code, raw)
	}
	if code, raw := env.Call(t, "GET", base+"/nope", admin, nil); code != 404 || message(t, raw) != "Project not found: nope" {
		t.Fatalf("get unknown: %d %s", code, raw)
	}
	code, raw = env.Call(t, "GET", base, env.Idp.Mint(t, "qits:agent"), nil)
	var list struct {
		Entries []struct{ Project projects.Project } `json:"entries"`
	}
	_ = json.Unmarshal(raw, &list)
	if code != 200 || len(list.Entries) != 2 || list.Entries[0].Project.Slug != "alpha" {
		t.Fatalf("list: %d %s", code, raw)
	}

	code, raw = env.Call(t, "PUT", base+"/"+p.ID, admin, map[string]any{"name": "Beta two", "description": "Two."})
	if code != 200 || !strings.Contains(string(raw), `"name":"Beta two"`) || !strings.Contains(string(raw), `"description":"Two."`) {
		t.Fatalf("update: %d %s", code, raw)
	}
	code, raw = env.Call(t, "PUT", base+"/"+p.ID, admin, map[string]any{})
	if code != 200 || !strings.Contains(string(raw), `"name":"Beta two"`) {
		t.Fatalf("empty update keeps: %d %s", code, raw)
	}
	if code, raw := env.Call(t, "PUT", base+"/"+p.ID, admin, map[string]any{"name": "  "}); code != 400 || message(t, raw) != "name must not be blank" {
		t.Fatalf("blank: %d %s", code, raw)
	}
	if code, _ := env.Call(t, "PUT", base+"/"+p.ID, admin, "["); code != 400 {
		t.Fatalf("not JSON: %d", code)
	}
	if code, _ := env.Call(t, "PUT", base+"/nope", admin, map[string]any{"name": "x"}); code != 404 {
		t.Fatalf("update unknown: %d", code)
	}
	deskElsewhere := env.Idp.MintClaims(t, map[string]any{"project": "other"}, "qits:desk")
	if code, raw := env.Call(t, "PUT", base+"/"+p.ID, deskElsewhere, map[string]any{"name": "x"}); code != 403 ||
		!strings.Contains(message(t, raw), "only in its own project") {
		t.Fatalf("desk elsewhere: %d %s", code, raw)
	}
	if code, _ := env.Call(t, "PUT", base+"/nope", deskElsewhere, map[string]any{"name": "x"}); code != 404 {
		t.Fatalf("desk on unknown: %d", code)
	}
	deskHere := env.Idp.MintClaims(t, map[string]any{"project": p.ID}, "qits:desk")
	if code, raw := env.Call(t, "PUT", base+"/"+p.ID, deskHere, map[string]any{"name": "Beta three"}); code != 200 {
		t.Fatalf("own desk: %d %s", code, raw)
	}

	if code, raw := env.Call(t, "DELETE", base+"/"+p.ID, admin, nil); code != 200 || strings.TrimSpace(string(raw)) != `{"success":true}` {
		t.Fatalf("delete: %d %s", code, raw)
	}
	if got := env.Bus.Names(); len(got) != 1 || got[0] != "ProjectDeleted" {
		t.Fatalf("events: %v", got)
	}
	if code, _ := env.Call(t, "DELETE", base+"/"+p.ID, admin, nil); code != 404 {
		t.Fatalf("delete again: %d", code)
	}
}

func TestDeleteKeepsTheRowWhenRepositoriesStay(t *testing.T) {
	env := testkit.Start(t)
	p := create(t, env, "Kept", "kept")
	env.Deps.Repositories = failingRepos{err: errors.New("githost down")}
	if code, _ := env.Call(t, "DELETE", base+"/"+p.ID, env.Idp.Person(t, "qits:admin"), nil); code != 500 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := store.New(env.Deps.DB).GetProject(context.Background(), p.ID); err != nil {
		t.Fatalf("the row went: %v", err)
	}
}

type existingRepos struct{ failingRepos }

func (existingRepos) EnsureAgentConfig(context.Context, string, string) (app.RepositoryRow, bool, error) {
	return app.RepositoryRow{Name: "qits-agent-config", Archetype: apigen.RepositoryArchetypeAgentConfig}, false, nil
}

func TestEnsureAgentConfigRepository(t *testing.T) {
	env := testkit.Start(t)
	p := create(t, env, "Agents", "agents")
	admin := env.Idp.Person(t, "qits:admin")
	path := base + "/" + p.ID + "/agent-config-repository"
	code, raw := env.Call(t, "POST", path, admin, nil)
	var row app.RepositoryRow
	if err := json.Unmarshal(raw, &row); err != nil || code != 201 || row.Name != "qits-agent-config" || row.Archetype.String() != "AGENT_CONFIG" ||
		strings.Contains(string(raw), p.ID) || row.CloneURL != "https://githost.example.test/git/agents/qits-agent-config" {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := env.Call(t, "POST", base+"/nope/agent-config-repository", admin, nil); code != 404 {
		t.Fatalf("unknown project: %d", code)
	}
	// qits-3436: every caller but qits:admin, qits:admin-agent and qits:system is bound to its token's
	// project claim — the desk, an agent and the desk's coordinator rights alike.
	for _, roles := range [][]string{{"qits:desk", "qits:agent"}, {"qits:agent"}, {"qits:desk-admin"}} {
		if code, _ := env.Call(t, "POST", path, env.Idp.MintClaims(t, map[string]any{"project": "other"}, roles...), nil); code != 403 {
			t.Fatalf("%v elsewhere: %d", roles, code)
		}
	}
	if code, _ := env.Call(t, "POST", path, env.Idp.Mint(t, "qits:agent"), nil); code != 403 {
		t.Fatalf("agent without a project: %d", code)
	}
	if code, _ := env.Call(t, "POST", base+"/nope/agent-config-repository", env.Idp.MintClaims(t, map[string]any{"project": "other"}, "qits:agent"), nil); code != 404 {
		t.Fatalf("unknown project, bound agent: %d", code)
	}
	if code, _ := env.Call(t, "POST", path, env.Idp.MintClaims(t, map[string]any{"project": p.ID}, "qits:desk", "qits:desk-admin"), nil); code != 201 {
		t.Fatalf("desk at home: %d", code)
	}
	if code, _ := env.Call(t, "POST", path, env.Idp.Mint(t, "qits:desk"), nil); code != 403 {
		t.Fatalf("desk alone: %d", code)
	}
	env.Deps.Repositories = existingRepos{}
	if code, _ := env.Call(t, "POST", path, env.Idp.MintClaims(t, map[string]any{"project": p.ID}, "qits:agent"), nil); code != 200 {
		t.Fatalf("existing: %d", code)
	}
	for _, roles := range [][]string{{"qits:admin-agent"}, {"qits:admin", "qits:desk-admin"}} {
		if code, _ := env.Call(t, "POST", path, env.Idp.MintClaims(t, map[string]any{"project": "other"}, roles...), nil); code != 200 {
			t.Fatalf("%v: %d", roles, code)
		}
	}
	env.Deps.Repositories = failingRepos{err: errors.New("githost down")}
	if code, _ := env.Call(t, "POST", path, admin, nil); code != 500 {
		t.Fatalf("githost down: %d", code)
	}
}

// The configuration repository is a write of the project: an agent whose
// token names no project does not make it (qits-5427).
func TestAgentConfigRepositoryNeedsTheProject(t *testing.T) {
	env := testkit.Start(t)
	if err := store.New(env.Deps.DB).InsertProject(t.Context(), store.InsertProjectParams{ID: "p-x", Name: "x", Slug: "x"}); err != nil {
		t.Fatal(err)
	}
	free := env.Idp.MintClaims(t, map[string]any{"context_kind": "project-agent", "agent_id": "0196a000-0000-7000-8000-0000000000aa"}, "qits:agent")
	if code, raw := env.Call(t, "POST", base+"/p-x/agent-config-repository", free, nil); code != 403 {
		t.Fatalf("%d %s", code, raw)
	}
}
