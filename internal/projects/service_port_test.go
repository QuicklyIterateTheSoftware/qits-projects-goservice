package projects_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// A project is found by its id or by its slug; a name that is neither is
// not found, and the slugs of several ids come back in one read that leaves
// out an id naming no project (Java ProjectServiceTest.testCreateAndGet,
// testGetNotFoundThrows).
func TestResolveByIDOrSlug(t *testing.T) {
	env := testkit.Start(t)
	a := create(t, env, "Alpha", "alpha")
	b := create(t, env, "Beta", "beta")
	svc := projects.Service{D: env.Deps}
	ctx := context.Background()
	for _, name := range []string{a.ID, "alpha"} {
		p, ok, err := svc.Resolve(ctx, name)
		if err != nil || !ok || p.ID != a.ID || p.Slug != "alpha" {
			t.Fatalf("resolve %s: %+v %v %v", name, p, ok, err)
		}
	}
	if p, ok, err := svc.Resolve(ctx, "nope"); err != nil || ok || p.ID != "" {
		t.Fatalf("unknown: %+v %v %v", p, ok, err)
	}
	slugs, err := svc.Slugs(ctx, []string{a.ID, b.ID, "nope"})
	if err != nil || !maps.Equal(slugs, map[string]string{a.ID: "alpha", b.ID: "beta"}) {
		t.Fatalf("slugs: %v %v", slugs, err)
	}
	if slugs, err := svc.Slugs(ctx, nil); err != nil || len(slugs) != 0 {
		t.Fatalf("no ids: %v %v", slugs, err)
	}

	// Without a database every read fails rather than answering "not found".
	env.Deps.DB.Close()
	if _, ok, err := svc.Resolve(ctx, "alpha"); err == nil || ok {
		t.Fatalf("resolve without a database: %v %v", ok, err)
	}
	if _, err := svc.Slugs(ctx, []string{a.ID}); err == nil {
		t.Fatal("slugs without a database")
	}
	admin := env.Idp.Person(t, "qits:admin")
	if code, _ := env.Call(t, "GET", base, admin, nil); code != http.StatusInternalServerError {
		t.Fatalf("list without a database: %d", code)
	}
	if code, _ := env.Call(t, "POST", base, admin, body("Gamma", "gamma")); code != http.StatusInternalServerError {
		t.Fatalf("create without a database: %d", code)
	}
}

// A project whose standing agents are absent or not a list answers an empty
// list on the wire, never null.
func TestStandingAgentsOnTheWireAreAList(t *testing.T) {
	if got := projects.Wire(store.Project{}).StandingAgents; got == nil || len(got) != 0 {
		t.Fatalf("absent: %#v", got)
	}
	env := testkit.Start(t)
	p := create(t, env, "Agents", "agents")
	for _, stored := range []string{`{}`, `null`} {
		if _, err := env.Deps.DB.Exec(context.Background(), "update project set standing_agents = $1::jsonb where id = $2", stored, p.ID); err != nil {
			t.Fatal(err)
		}
		code, raw := env.Call(t, "GET", base+"/"+p.ID, env.Idp.Person(t, "qits:admin"), nil)
		if code != 200 || !strings.Contains(string(raw), `"standingAgents":[]`) {
			t.Fatalf("%s: %d %s", stored, code, raw)
		}
	}
}

// Java ProjectServiceTest's slug rules that the create table does not
// already hold.
func TestSlugRules(t *testing.T) {
	env := testkit.Start(t) // no environments configured
	// withNoConfiguredEnvironmentsOnlyTheRoutingSetIsReserved
	if p := create(t, env, "Dev", "dev"); p.Slug != "dev" {
		t.Fatalf("dev: %s", p.Slug)
	}
	// aDerivedReservedSlugTakesTheNextFreeSuffix
	if p := create(t, env, "Docs", ""); p.Slug != "docs-2" {
		t.Fatalf("docs: %s", p.Slug)
	}
	// A derived slug at the length cap is cut to make room for its suffix,
	// without leaving a dash before it.
	long := strings.Repeat("a", 29) + " bcdef"
	first := create(t, env, long, "")
	second := create(t, env, long, "")
	if first.Slug != strings.Repeat("a", 29)+"-b" || second.Slug != strings.Repeat("a", 29)+"-2" {
		t.Fatalf("long: %q %q", first.Slug, second.Slug)
	}
	// theDatabaseRefusesTwoProjectsOnOneSlug: the rule holds below the service too.
	err := store.New(env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "p-dup", Name: "Dup", Slug: "dev"})
	if err == nil || !strings.Contains(err.Error(), "unique") {
		t.Fatalf("duplicate slug: %v", err)
	}
	if _, err := (projects.Service{D: env.Deps}).Get(context.Background(), "p-dup"); err == nil {
		t.Fatal("the duplicate was stored")
	}
}

// readBack is a registrar that reads the project it registers in its own
// connection, as Java's port reads it in a fresh transaction.
type readBack struct {
	env   *testkit.Env
	found []string
	calls int
}

func (r *readBack) RegisterNow(ctx context.Context, id, slug, domain, typ, value string) (string, string, error) {
	r.calls++
	p, err := store.New(r.env.Deps.DB).GetProject(ctx, id)
	if err == nil {
		r.found = append(r.found, p.Slug+" "+domain+" "+typ+" "+value)
	}
	return "REGISTERED", "", nil
}

// Java ProjectCreationHooksTest: a created project registers its domain
// once its row is committed, and a refused create (a half-filled or
// malformed record) registers nothing and stores nothing.
func TestCreationHooks(t *testing.T) {
	reg := &readBack{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Registrar = reg })
	reg.env = env
	create(t, env, "Hooked", "hooked")
	if reg.calls != 1 || len(reg.found) != 1 || reg.found[0] != "hooked example.test.eu A 203.0.113.9" {
		t.Fatalf("registered: %d %v", reg.calls, reg.found)
	}
	admin := env.Idp.Person(t, "qits:admin")
	for slug, dns := range map[string]map[string]string{
		"bad-domain": {"type": "A", "value": "203.0.113.9"},
		"bad-type":   {"domain": "bad.test.eu", "value": "203.0.113.9"},
		"bad-value":  {"domain": "bad.test.eu", "type": "CNAME", "value": "  "},
		"bad-upper":  {"domain": "UPPER.CASE.EU", "type": "A", "value": "203.0.113.9"},
	} {
		code, raw := env.Call(t, "POST", base, admin, map[string]any{"name": "Bad", "slug": slug, "dns": dns})
		if code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", slug, code, raw)
		}
	}
	if reg.calls != 1 {
		t.Fatalf("a refused create registered: %d", reg.calls)
	}
	code, raw := env.Call(t, "GET", base, admin, nil)
	var list struct {
		Entries []json.RawMessage `json:"entries"`
	}
	if _ = json.Unmarshal(raw, &list); code != 200 || len(list.Entries) != 1 {
		t.Fatalf("a refused create stored a project: %d %s", code, raw)
	}
}
