package ideas_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

type fixture struct {
	t      *testing.T
	env    *testkit.Env
	admin  string
	desk   string
	agent  string
	beta   string
	reader string
}

// setup is a running service with the projects alpha and beta.
func setup(t *testing.T) *fixture {
	t.Helper()
	env := testkit.Start(t)
	q := store.New(env.Deps.DB)
	for _, p := range [][2]string{{"p-alpha", "alpha"}, {"p-beta", "beta"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: p[0], Name: p[1], Slug: p[1]}); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{t: t, env: env, admin: env.Idp.Person(t, "qits:admin"),
		desk:   env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:desk"),
		beta:   env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:desk"),
		agent:  env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:agent"),
		reader: env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")}
}

func (f *fixture) raw(want int, method, path, bearer string, body any) []byte {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if code != want {
		f.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, code, raw)
	}
	return raw
}

func (f *fixture) must(want int, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	var out map[string]any
	_ = json.Unmarshal(f.raw(want, method, path, bearer, body), &out)
	return out
}

func (f *fixture) refused(want int, message, method, path, bearer string, body any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var m apigen.Refusal
	_ = json.Unmarshal(raw, &m)
	if code != want || m.Message != message {
		f.t.Fatalf("%s %s: want %d %q, got %d %s", method, path, want, message, code, raw)
	}
}

// name is the logical id of the idea with id, as every text names it.
func (f *fixture) name(id string) string {
	f.t.Helper()
	return f.must(200, "GET", "/ideas/"+id, f.admin, nil)["qualifiedId"].(string)
}

func (f *fixture) idea(title string, extra ...string) string {
	f.t.Helper()
	b := map[string]any{"project": "alpha", "title": title}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i]] = extra[i+1]
	}
	return f.id(f.must(201, "POST", "/ideas", f.admin, b))
}

// id is the row's id of the idea an answer names; the answers have the logical id alone.
func (f *fixture) id(idea map[string]any) string {
	f.t.Helper()
	var id string
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select i.id from idea i join project p on p.id = i.project_id where p.slug || '-i-' || i.number = $1",
		idea["qualifiedId"]).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// workID is id for a work item.
func (f *fixture) workID(item map[string]any) string {
	f.t.Helper()
	var id string
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select e.id from entity e join project p on p.id = e.project_id where p.slug || '-' || e.number = $1",
		item["qualifiedId"]).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) ids(list []any) []string {
	f.t.Helper()
	var out []string
	for _, i := range list {
		out = append(out, f.id(i.(map[string]any)))
	}
	return out
}

func keys(raw []byte) string {
	var out []string
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	_, _ = dec.Token()
	for dec.More() {
		k, _ := dec.Token()
		out = append(out, k.(string))
		var skip json.RawMessage
		_ = dec.Decode(&skip)
	}
	return strings.Join(out, ",")
}

func TestCreateAndRead(t *testing.T) {
	f := setup(t)
	raw := f.raw(201, "POST", "/ideas", f.desk, map[string]any{"projectId": "p-alpha", "title": "Faster builds",
		"description": "  Cache the dependencies.\n\n\nShare it.  "})
	if keys(raw) != "qualifiedId,projectSlug,title,description,enabledByQualifiedId,status,archived,archiveReason,archivedAt,priority,createdAt,updatedAt" {
		t.Fatal(keys(raw))
	}
	var made map[string]any
	_ = json.Unmarshal(raw, &made)
	id := f.id(made)
	if made["projectSlug"] != "alpha" || made["status"] != "PLANNED" || made["description"] != "Cache the dependencies.\n\n\nShare it." {
		t.Fatalf("%s", raw)
	}
	if got := f.env.Bus.Names(); len(got) != 1 || got[0] != "IdeaCreated" {
		t.Fatal(got)
	}
	enabled := f.idea("Share the cache", "enabledBy", id, "description", " ")
	raw = f.raw(200, "GET", "/ideas/"+id, f.agent, nil)
	if keys(raw) != "qualifiedId,projectSlug,title,description,enabledByQualifiedId,enabledByIdea,status,archived,archiveReason,archivedAt,priority,createdAt,updatedAt,inspired,enables" {
		t.Fatal(keys(raw))
	}
	d := f.must(200, "GET", "/ideas/"+id, f.agent, nil)
	if d["enabledByIdea"] != nil || len(d["inspired"].([]any)) != 0 || f.ids(d["enables"].([]any))[0] != enabled {
		t.Fatalf("%v", d)
	}
	d = f.must(200, "GET", "/ideas/"+enabled, f.agent, nil)
	if d["description"] != nil || d["enabledByIdea"].(map[string]any)["title"] != "Faster builds" {
		t.Fatalf("%v", d)
	}
	f.refused(404, "Idea not found: nope", "GET", "/ideas/nope", f.agent, nil)
}

func TestCreateRefusals(t *testing.T) {
	f := setup(t)
	first := f.idea("Faster builds")
	second := f.idea("Shared cache", "enabledBy", first)
	other := f.id(f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "beta", "title": "Elsewhere"}))
	long := strings.Repeat("a", 601)
	for _, c := range []struct {
		body   any
		status int
		msg    string
	}{
		{`[1]`, 400, "an idea create must be a JSON object"},
		{`{"title":{"a":1}}`, 400, "an idea create must be a JSON object"},
		{`{"title":"x"}`, 400, "project is required: its id or its slug"},
		{nil, 400, "project is required: its id or its slug"},
		{map[string]any{"project": "gamma", "title": "x"}, 404, "Project not found: gamma"},
		{map[string]any{"project": "alpha"}, 400, "title is required"},
		{map[string]any{"project": "alpha", "title": "a\nb"}, 400, "title contains a line break; one title is one line"},
		{map[string]any{"project": "alpha", "title": "x", "description": long}, 400, "description has 601 characters; at most 600 keeps an idea short"},
		{map[string]any{"project": "alpha", "title": "x", "description": "a\n\nb\n \nc\n\n\td\n\ne"}, 400,
			"description has 5 paragraphs; at most 3 (a paragraph is a block separated by a blank line)"},
		{map[string]any{"project": "alpha", "title": "x", "enabledBy": " "}, 400, "enabledBy must not be blank; null clears it"},
		{map[string]any{"project": "alpha", "title": "x", "enabledBy": "nope"}, 400, "enabledBy names no idea: nope"},
		{map[string]any{"project": "alpha", "title": "x", "enabledBy": other}, 400, "enabledBy must name an idea of the same project: " + other + " is another project's"},
		{map[string]any{"project": "alpha", "title": "x", "enabledBy": second}, 400, "enabledBy is one layer deep: idea " + second + " is itself enabled by " + f.name(first)},
	} {
		f.refused(c.status, c.msg, "POST", "/ideas", f.admin, c.body)
	}
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/ideas", f.beta, map[string]any{"project": "alpha", "title": "x"})
	if code, _ := f.env.Call(t, "POST", api+"/ideas", f.agent, map[string]any{"project": "alpha", "title": "x"}); code != 403 {
		t.Fatal(code)
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	a, b, c := f.idea("A"), f.idea("B"), f.idea("C")
	f.must(200, "PATCH", "/ideas/"+c, f.admin, map[string]any{"priority": 5})
	f.must(200, "PATCH", "/ideas/"+b, f.admin, map[string]any{"priority": 1})
	f.must(200, "POST", "/ideas/"+a+"/archive", f.admin, map[string]any{"reason": "no"})
	list := f.must(200, "GET", "/ideas?project=alpha", f.agent, nil)["ideas"].([]any)
	if got := f.ids(list); fmt.Sprint(got) != fmt.Sprint([]string{c, b}) {
		t.Fatal(got)
	}
	list = f.must(200, "GET", "/ideas?project=p-alpha&archived=TRUE&status=planned", f.agent, nil)["ideas"].([]any)
	if got := f.ids(list); fmt.Sprint(got) != fmt.Sprint([]string{c, b, a}) {
		t.Fatal(got)
	}
	if l := f.must(200, "GET", "/ideas?project=alpha&status=DONE", f.agent, nil)["ideas"].([]any); len(l) != 0 {
		t.Fatal(l)
	}
	// Omitting project returns all projects' ideas.
	list = f.must(200, "GET", "/ideas", f.agent, nil)["ideas"].([]any)
	if got := f.ids(list); fmt.Sprint(got) != fmt.Sprint([]string{c, b}) {
		t.Fatal(got)
	}
	f.refused(400, "project must not be blank", "GET", "/ideas?project=", f.agent, nil)
	f.refused(400, "project must not be blank", "GET", "/ideas?project=%20", f.agent, nil)
	f.refused(400, "Unknown idea status: x (PLANNED, QUEUED or DONE)", "GET", "/ideas?project=alpha&status=x", f.agent, nil)
	f.refused(404, "Project not found: gamma", "GET", "/ideas?project=gamma", f.agent, nil)
}

func TestListAcrossProjects(t *testing.T) {
	// No projects exist: answers {"ideas":[]}, never null.
	t.Run("no projects", func(t *testing.T) {
		env := testkit.Start(t)
		admin := env.Idp.Person(t, "qits:admin")
		code, raw := env.Call(t, "GET", api+"/ideas", admin, nil)
		if code != 200 || strings.TrimSpace(string(raw)) != `{"ideas":[]}` {
			t.Fatalf("want 200 {\"ideas\":[]}, got %d %s", code, raw)
		}
	})

	f := setup(t)
	q := store.New(f.env.Deps.DB)
	if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: "p-gamma", Name: "Gamma Project", Slug: "gamma"}); err != nil {
		t.Fatal(err)
	}

	ideaIn := func(project, title string, extra ...string) string {
		t.Helper()
		b := map[string]any{"project": project, "title": title}
		for i := 0; i+1 < len(extra); i += 2 {
			b[extra[i]] = extra[i+1]
		}
		return f.id(f.must(201, "POST", "/ideas", f.admin, b))
	}

	// Seed ideas across alpha, beta, and gamma with priorities, enablers, archive, and status.
	a1 := ideaIn("alpha", "Alpha base")
	a2 := ideaIn("alpha", "Alpha child", "enabledBy", a1)
	aArch := ideaIn("alpha", "Alpha archived")
	b1 := ideaIn("beta", "Beta base")
	b2 := ideaIn("beta", "Beta child", "enabledBy", b1)
	g1 := ideaIn("gamma", "Gamma top")

	f.must(200, "PATCH", "/ideas/"+b1, f.admin, map[string]any{"priority": 10})
	f.must(200, "PATCH", "/ideas/"+a2, f.admin, map[string]any{"priority": 5})
	f.must(200, "PATCH", "/ideas/"+g1, f.admin, map[string]any{"priority": 1})
	f.must(200, "POST", "/ideas/"+aArch+"/archive", f.admin, map[string]any{"reason": "later"})
	// Inspire an epic on b1 so b1 becomes QUEUED while the rest stay PLANNED.
	f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Beta epic", "project": "beta", "inspiredBy": b1})

	// Leftover idea of a deleted project must never appear.
	if _, err := f.env.Deps.DB.Exec(context.Background(),
		`insert into idea (id, project_id, number, title, status, archived, created_at, updated_at) values ('i-gone', 'p-gone', 1, 'Ghost', 'PLANNED', false, now(), now())`); err != nil {
		t.Fatal(err)
	}

	// Omitted project: all active ideas across alpha, beta, gamma in rank order (priority desc, null last, oldest first).
	allRows := f.must(200, "GET", "/ideas", f.agent, nil)["ideas"].([]any)
	if got := f.ids(allRows); fmt.Sprint(got) != fmt.Sprint([]string{b1, a2, g1, a1, b2}) {
		t.Fatalf("all projects: got %v", got)
	}
	// Each row carries its own projectSlug, qualifiedId, and per-project enabledByQualifiedId.
	byQID := map[string]map[string]any{}
	for _, r := range allRows {
		m := r.(map[string]any)
		byQID[m["qualifiedId"].(string)] = m
	}
	if byQID["alpha-i-2"]["projectSlug"] != "alpha" || byQID["alpha-i-2"]["enabledByQualifiedId"] != "alpha-i-1" {
		t.Fatalf("alpha-i-2: %v", byQID["alpha-i-2"])
	}
	if byQID["beta-i-2"]["projectSlug"] != "beta" || byQID["beta-i-2"]["enabledByQualifiedId"] != "beta-i-1" {
		t.Fatalf("beta-i-2: %v", byQID["beta-i-2"])
	}
	if byQID["gamma-i-1"]["projectSlug"] != "gamma" || byQID["gamma-i-1"]["enabledByQualifiedId"] != nil {
		t.Fatalf("gamma-i-1: %v", byQID["gamma-i-1"])
	}

	// Single project by slug, id, and name.
	for _, query := range []string{"?project=gamma", "?project=p-gamma", "?project=Gamma+Project"} {
		list := f.must(200, "GET", "/ideas"+query, f.agent, nil)["ideas"].([]any)
		if got := f.ids(list); fmt.Sprint(got) != fmt.Sprint([]string{g1}) {
			t.Fatalf("%s: got %v", query, got)
		}
	}

	// Repeated project narrows to those projects regardless of order; duplicates deduplicated.
	for _, query := range []string{
		"?project=alpha&project=beta",
		"?project=beta&project=alpha",
		"?project=alpha&project=p-alpha&project=%20alpha&project=beta&project=p-beta",
	} {
		list := f.must(200, "GET", "/ideas"+query, f.agent, nil)["ideas"].([]any)
		if got := f.ids(list); fmt.Sprint(got) != fmt.Sprint([]string{b1, a2, a1, b2}) {
			t.Fatalf("%s: got %v", query, got)
		}
	}

	// archived=true and status= across multiple projects.
	withArch := f.must(200, "GET", "/ideas?project=alpha&project=beta&archived=true", f.agent, nil)["ideas"].([]any)
	if got := f.ids(withArch); fmt.Sprint(got) != fmt.Sprint([]string{b1, a2, a1, aArch, b2}) {
		t.Fatalf("archived=true: got %v", got)
	}
	queued := f.must(200, "GET", "/ideas?status=queued", f.agent, nil)["ideas"].([]any)
	if got := f.ids(queued); fmt.Sprint(got) != fmt.Sprint([]string{b1}) {
		t.Fatalf("status=queued: got %v", got)
	}
	planned := f.must(200, "GET", "/ideas?project=alpha&project=beta&status=PLANNED", f.agent, nil)["ideas"].([]any)
	if got := f.ids(planned); fmt.Sprint(got) != fmt.Sprint([]string{a2, a1, b2}) {
		t.Fatalf("status=PLANNED: got %v", got)
	}

	// Refusals: unknown project alongside valid one -> 404; blank alongside valid one -> 400.
	f.refused(404, "Project not found: nope", "GET", "/ideas?project=alpha&project=nope", f.agent, nil)
	f.refused(400, "project must not be blank", "GET", "/ideas?project=alpha&project=", f.agent, nil)

	// Ambiguous project name -> 409.
	for _, p := range [][2]string{{"p-dup1", "dup-one"}, {"p-dup2", "dup-two"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: p[0], Name: "Shared Name", Slug: p[1]}); err != nil {
			t.Fatal(err)
		}
	}
	f.refused(409, "'Shared Name' names more than one project: dup-one, dup-two. Use the slug.",
		"GET", "/ideas?project=alpha&project=Shared+Name", f.agent, nil)

	// Role parity: all 5 allowed roles succeed on omitted and multi-project calls; unauthorized roles get 403.
	for _, role := range []string{"qits:admin", "qits:admin-agent", "qits:desk-admin", "qits:agent", "qits:system"} {
		tok := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, role)
		for _, path := range []string{"/ideas", "/ideas?project=alpha&project=beta"} {
			list := f.must(200, "GET", path, tok, nil)["ideas"].([]any)
			if len(list) == 0 {
				t.Fatalf("role %s %s: expected ideas", role, path)
			}
		}
	}
	for _, role := range []string{"qits:desk", "qits:ci-run", "qits:other"} {
		tok := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, role)
		for _, path := range []string{"/ideas", "/ideas?project=alpha&project=beta"} {
			if code, raw := f.env.Call(t, "GET", api+path, tok, nil); code != 403 {
				t.Fatalf("role %s %s: want 403, got %d %s", role, path, code, raw)
			}
		}
	}
}

func TestPatch(t *testing.T) {
	f := setup(t)
	a := f.idea("A", "description", "first")
	b := f.idea("B")
	f.env.Bus.Reset()
	out := f.must(200, "PATCH", "/ideas/"+b, f.desk, map[string]any{"title": "B2", "description": "more", "enabledBy": a, "priority": 3})
	if out["title"] != "B2" || out["description"] != "more" || out["enabledByQualifiedId"] != "alpha-i-1" || out["priority"] != 3.0 {
		t.Fatalf("%v", out)
	}
	before := out["updatedAt"]
	// The same edit writes nothing, but is announced.
	out = f.must(200, "PATCH", "/ideas/"+b, f.desk, map[string]any{"title": "B2", "enabledBy": a})
	if out["updatedAt"] != before {
		t.Fatalf("%v", out)
	}
	if got := f.env.Bus.Names(); len(got) != 2 || got[1] != "IdeaUpdated" {
		t.Fatal(got)
	}
	out = f.must(200, "PATCH", "/ideas/"+b, f.desk, map[string]any{"description": nil, "enabledBy": nil, "priority": nil})
	if out["description"] != nil || out["enabledByQualifiedId"] != nil || out["priority"] != nil {
		t.Fatalf("%v", out)
	}
	f.must(200, "PATCH", "/ideas/"+b, f.desk, map[string]any{"enabledBy": a})
	for _, c := range []struct {
		body   string
		status int
		msg    string
	}{
		{`[]`, 400, "a merge patch must be a JSON object"},
		{`{}`, 400, "a merge patch must name at least one property"},
		{`{"status":"DONE","color":1,"title":null,"priority":1.5,"description":2}`, 400,
			"status is not written by a patch: it is derived from the work naming the idea, never written; unknown property: color; " +
				"title cannot be cleared; priority must be an integer, or null to clear it; description must be a string"},
		{`{"priority":"1"}`, 400, "priority must be an integer, or null to clear it"},
		{`{"priority":99999999999}`, 400, "priority must be an integer, or null to clear it"},
		{`{"title":" "}`, 400, "title is required"},
		{`{"description":"` + strings.Repeat("b", 601) + `"}`, 400, "description has 601 characters; at most 600 keeps an idea short"},
		{`{"enabledBy":"` + b + `"}`, 400, "an idea cannot be enabled by itself"},
		{`{"enabledBy":"` + f.idea("C") + `"}`, 400, "enabledBy is one layer deep: idea " + f.name(a) + " already enables other ideas, so it is not enabled by one"},
	} {
		target := b
		if strings.Contains(c.msg, "already enables") {
			target = a
		}
		f.refused(c.status, c.msg, "PATCH", "/ideas/"+target, f.desk, json.RawMessage(c.body))
	}
	f.refused(404, "Idea not found: nope", "PATCH", "/ideas/nope", f.desk, map[string]any{"title": "x"})
	f.refused(403, "The delivery desk may write only the entities of its own project.", "PATCH", "/ideas/"+a, f.beta, map[string]any{"title": "x"})
	f.must(200, "POST", "/ideas/"+a+"/archive", f.desk, map[string]any{"reason": "gone"})
	f.refused(409, "The priority of idea "+f.name(a)+" is not written: it is archived, and an archived or DONE idea takes no part in an order",
		"PATCH", "/ideas/"+a, f.desk, map[string]any{"priority": 1})
}

func TestArchive(t *testing.T) {
	f := setup(t)
	a := f.idea("A")
	f.must(200, "PATCH", "/ideas/"+a, f.desk, map[string]any{"priority": 2})
	f.env.Bus.Reset()
	f.refused(400, "reason is required to archive an idea", "POST", "/ideas/"+a+"/archive", f.desk, map[string]any{"reason": " "})
	f.refused(400, "an archive must be a JSON object", "POST", "/ideas/"+a+"/archive", f.desk, json.RawMessage(`"x"`))
	out := f.must(200, "POST", "/ideas/"+a+"/archive", f.desk, map[string]any{"reason": " Not now. "})
	if out["archived"] != true || out["archiveReason"] != "Not now." || out["archivedAt"] == nil || out["priority"] != nil {
		t.Fatalf("%v", out)
	}
	out = f.must(200, "POST", "/ideas/"+a+"/unarchive", f.desk, nil)
	if out["archived"] != false || out["archiveReason"] != nil || out["archivedAt"] != nil {
		t.Fatalf("%v", out)
	}
	f.must(200, "POST", "/ideas/"+a+"/unarchive", f.desk, nil)
	if got := f.env.Bus.Names(); fmt.Sprint(got) != "[IdeaArchived IdeaUnarchived]" {
		t.Fatal(got)
	}
	f.refused(404, "Idea not found: nope", "POST", "/ideas/nope/archive", f.desk, map[string]any{"reason": "x"})
	f.refused(404, "Idea not found: nope", "POST", "/ideas/nope/unarchive", f.desk, nil)
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/ideas/"+a+"/unarchive", f.beta, nil)
}

func TestReprioritize(t *testing.T) {
	f := setup(t)
	a, b, c := f.idea("A"), f.idea("B"), f.idea("C")
	f.must(200, "PATCH", "/ideas/"+a, f.admin, map[string]any{"priority": 2})
	f.env.Bus.Reset()
	items := f.must(200, "PUT", "/ideas/"+c+"/priority", f.desk, map[string]any{"above": a})["items"].([]any)
	if fmt.Sprint(items) != "[map[priority:3 qualifiedId:alpha-i-3]]" {
		t.Fatal(items)
	}
	if got := f.env.Bus.Names(); len(got) != 1 {
		t.Fatal(got)
	}
	items = f.must(200, "PUT", "/ideas/"+b+"/priority", f.desk, map[string]any{"below": a})["items"].([]any)
	if fmt.Sprint(items) != "[map[priority:3 qualifiedId:alpha-i-3] map[priority:2 qualifiedId:alpha-i-1] map[priority:1 qualifiedId:alpha-i-2]]" {
		t.Fatal(items)
	}
	if got := f.env.Bus.Names(); len(got) != 2 {
		t.Fatal(got)
	}
	list := f.ids(f.must(200, "GET", "/ideas?project=alpha", f.agent, nil)["ideas"].([]any))
	if fmt.Sprint(list) != fmt.Sprint([]string{c, a, b}) {
		t.Fatal(list)
	}
	// One named by its qualified id, the other by its UUID.
	f.must(200, "PUT", "/ideas/alpha-i-2/priority", f.desk, map[string]any{"above": a})
	f.must(200, "PUT", "/ideas/"+b+"/priority", f.desk, map[string]any{"below": "alpha-i-1"})
	if got := f.ids(f.must(200, "GET", "/ideas?project=alpha", f.agent, nil)["ideas"].([]any)); fmt.Sprint(got) != fmt.Sprint(list) {
		t.Fatal(got)
	}
	other := f.id(f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "beta", "title": "Elsewhere"}))
	anchor := `a reprioritize names exactly one anchor: {"above": <id>} or {"below": <id>}`
	f.refused(400, anchor, "PUT", "/ideas/"+a+"/priority", f.desk, map[string]any{})
	f.refused(400, anchor, "PUT", "/ideas/"+a+"/priority", f.desk, map[string]any{"above": b, "below": c})
	f.refused(400, "a reprioritize must be a JSON object", "PUT", "/ideas/"+a+"/priority", f.desk, json.RawMessage(`[]`))
	f.refused(400, "The anchor names no idea: nope", "PUT", "/ideas/"+a+"/priority", f.desk, map[string]any{"above": "nope"})
	f.refused(400, "The anchor is the idea itself: an idea is not moved relative to itself", "PUT", "/ideas/"+a+"/priority", f.desk, map[string]any{"above": a})
	f.refused(400, "The anchor "+f.name(other)+" is not a rankable idea beside "+f.name(a)+": it must be an idea of the same project, neither archived nor DONE",
		"PUT", "/ideas/"+a+"/priority", f.desk, map[string]any{"above": other})
	f.must(200, "POST", "/ideas/"+b+"/archive", f.desk, map[string]any{"reason": "x"})
	f.refused(409, "The priority of idea "+f.name(b)+" is not written: it is archived, and an archived or DONE idea takes no part in an order",
		"PUT", "/ideas/"+b+"/priority", f.desk, map[string]any{"above": a})
	f.refused(404, "Idea not found: nope", "PUT", "/ideas/nope/priority", f.desk, map[string]any{"above": a})
}

// TestInspiredWork: a work item names an idea, and the idea's status
// follows the work (Java IdeaStatusRecompute).
func TestInspiredWork(t *testing.T) {
	f := setup(t)
	idea := f.idea("Faster builds")
	other := f.id(f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "beta", "title": "Elsewhere"}))
	f.refused(400, "inspiredBy must name an idea of the same project: "+other+" is another project's", "POST", "/work", f.admin,
		map[string]any{"archetype": "EPIC", "title": "x", "project": "alpha", "inspiredBy": other})
	f.env.Bus.Reset()
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Cache", "project": "alpha", "inspiredBy": idea})
	if epic["inspiredByQualifiedId"] != "alpha-i-1" {
		t.Fatalf("%v", epic)
	}
	if got := f.env.Bus.Names(); fmt.Sprint(got) != "[IdeaUpdated EntityAssigned EntityCreated]" {
		t.Fatal(got)
	}
	status := func() string { return f.must(200, "GET", "/ideas/"+idea, f.agent, nil)["status"].(string) }
	if status() != "QUEUED" {
		t.Fatal(status())
	}
	d := f.must(200, "GET", "/ideas/"+idea, f.agent, nil)
	if w := d["inspired"].([]any)[0].(map[string]any); w["qualifiedId"] != "alpha-2" || w["archetype"] != "EPIC" || w["status"] != "REPORTED" {
		t.Fatalf("%v", w)
	}
	ticket := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "Bug", "project": "alpha",
		"ticketType": "BUG", "impetus": "broke"})
	tid := f.workID(ticket)
	f.must(200, "PATCH", "/work/"+tid, f.admin, map[string]any{"inspiredBy": idea})
	f.refused(400, "inspiredBy names no idea: nope", "PATCH", "/work/"+tid, f.admin, map[string]any{"inspiredBy": "nope"})
	// Dropping the epic leaves the ticket counted.
	f.must(200, "POST", "/work/alpha-2/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if status() != "QUEUED" {
		t.Fatal(status())
	}
	// Unlinking the ticket leaves only the dropped epic: PLANNED.
	f.must(200, "PATCH", "/work/"+tid, f.admin, map[string]any{"inspiredBy": nil})
	if status() != "PLANNED" {
		t.Fatal(status())
	}
	f.must(200, "PATCH", "/work/"+tid, f.admin, map[string]any{"inspiredBy": idea})
	if status() != "QUEUED" {
		t.Fatal(status())
	}
	// Deleting the ticket recomputes as well.
	f.must(200, "DELETE", "/work/"+tid, f.admin, nil)
	if status() != "PLANNED" {
		t.Fatal(status())
	}
	// Every counted item DONE: DONE, and a DONE idea takes no rank.
	t2 := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "Bug2", "project": "alpha",
		"ticketType": "BUG", "impetus": "broke", "inspiredBy": idea})
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set status = 'DONE' where id = $1", f.workID(t2)); err != nil {
		t.Fatal(err)
	}
	f.must(200, "PATCH", "/work/"+f.workID(t2), f.admin, map[string]any{"title": "Bug two"})
	if status() != "DONE" {
		t.Fatal(status())
	}
	f.refused(409, "The priority of idea "+f.name(idea)+" is not written: it is DONE, and an archived or DONE idea takes no part in an order",
		"PATCH", "/ideas/"+idea, f.desk, map[string]any{"priority": 1})
}

// An idea's logical id is <project slug>-i-<n>: n counts up per project and
// is never reused, after an archive or a delete either; every idea API takes
// it beside the id, and the answers carry it (qits-3611).
func TestLogicalIDs(t *testing.T) {
	f := setup(t)
	a := f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "A"})
	if a["qualifiedId"] != "alpha-i-1" || a["enabledByQualifiedId"] != nil {
		t.Fatalf("%v", a)
	}
	other := f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "beta", "title": "Elsewhere"})
	if other["qualifiedId"] != "beta-i-1" {
		t.Fatalf("%v", other)
	}
	b := f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "B", "enabledBy": "alpha-i-1"})
	if b["qualifiedId"] != "alpha-i-2" || b["enabledByQualifiedId"] != "alpha-i-1" {
		t.Fatalf("%v", b)
	}
	// A create that fails after its number is taken leaves a gap.
	f.refused(400, "enabledBy is one layer deep: idea alpha-i-2 is itself enabled by alpha-i-1", "POST", "/ideas", f.admin,
		map[string]any{"project": "alpha", "title": "x", "enabledBy": "alpha-i-2"})
	f.refused(400, "enabledBy names no idea: alpha-i-99", "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "x", "enabledBy": "alpha-i-99"})
	f.refused(400, "enabledBy must name an idea of the same project: beta-i-1 is another project's", "POST", "/ideas", f.admin,
		map[string]any{"project": "alpha", "title": "x", "enabledBy": "beta-i-1"})

	// Read, edit, rank, archive and unarchive by the logical id.
	d := f.must(200, "GET", "/ideas/alpha-i-2", f.agent, nil)
	if d["projectSlug"] != "alpha" || d["qualifiedId"] != "alpha-i-2" || d["enabledByQualifiedId"] != "alpha-i-1" ||
		d["enabledByIdea"].(map[string]any)["qualifiedId"] != "alpha-i-1" {
		t.Fatalf("%v", d)
	}
	d = f.must(200, "GET", "/ideas/"+f.id(a), f.agent, nil)
	if e := d["enables"].([]any)[0].(map[string]any); e["qualifiedId"] != "alpha-i-2" {
		t.Fatalf("%v", d)
	}
	if p := f.must(200, "PATCH", "/ideas/alpha-i-2", f.desk, map[string]any{"title": "B2"}); p["title"] != "B2" || p["qualifiedId"] != "alpha-i-2" {
		t.Fatalf("%v", p)
	}
	f.refused(400, "qualifiedId is not written by a patch: it is server-owned: the idea's logical id, <project slug>-i-<n>",
		"PATCH", "/ideas/alpha-i-2", f.desk, map[string]any{"qualifiedId": "alpha-i-7"})
	f.must(200, "PATCH", "/ideas/alpha-i-2", f.desk, map[string]any{"enabledBy": nil})
	c := f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "C"})
	// The two creates refused inside their write took 3 and 4: gaps, never reused.
	if c["qualifiedId"] != "alpha-i-5" {
		t.Fatalf("%v", c)
	}
	items := f.must(200, "PUT", "/ideas/alpha-i-5/priority", f.desk, map[string]any{"above": "alpha-i-1"})["items"].([]any)
	if it := items[0].(map[string]any); it["qualifiedId"] != "alpha-i-5" {
		t.Fatal(items)
	}
	f.refused(400, "The anchor names no idea: alpha-i-9", "PUT", "/ideas/alpha-i-5/priority", f.desk, map[string]any{"above": "alpha-i-9"})
	if out := f.must(200, "POST", "/ideas/alpha-i-5/archive", f.desk, map[string]any{"reason": "later"}); out["archived"] != true {
		t.Fatalf("%v", out)
	}
	f.must(200, "POST", "/ideas/alpha-i-5/unarchive", f.desk, nil)
	f.refused(404, "Idea not found: alpha-i-9", "GET", "/ideas/alpha-i-9", f.agent, nil)
	f.refused(404, "Idea not found: gamma-i-1", "GET", "/ideas/gamma-i-1", f.agent, nil)
	f.refused(403, "The delivery desk may write only the entities of its own project.", "PATCH", "/ideas/alpha-i-1", f.beta, map[string]any{"title": "x"})

	// The list carries the logical ids.
	list := f.must(200, "GET", "/ideas?project=alpha&archived=true", f.agent, nil)["ideas"].([]any)
	got := map[string]bool{}
	for _, i := range list {
		got[i.(map[string]any)["qualifiedId"].(string)] = true
	}
	if len(got) != 3 || !got["alpha-i-1"] || !got["alpha-i-2"] || !got["alpha-i-5"] {
		t.Fatal(list)
	}

	// Archived or deleted, a number is never handed out again.
	f.must(200, "POST", "/ideas/alpha-i-5/archive", f.desk, map[string]any{"reason": "later"})
	if _, err := f.env.Deps.DB.Exec(context.Background(), "delete from idea where id = $1", f.id(c)); err != nil {
		t.Fatal(err)
	}
	if n := f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "D"}); n["qualifiedId"] != "alpha-i-6" {
		t.Fatalf("%v", n)
	}

	// Work names an idea by its logical id, and answers it.
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Cache", "project": "alpha", "inspiredBy": "alpha-i-1"})
	if epic["inspiredByQualifiedId"] != "alpha-i-1" {
		t.Fatalf("%v", epic)
	}
	if w := f.must(200, "GET", "/work/"+f.workID(epic), f.agent, nil); w["inspiredByQualifiedId"] != "alpha-i-1" {
		t.Fatalf("%v", w)
	}
	p := f.must(200, "PATCH", "/work/"+f.workID(epic), f.admin, map[string]any{"inspiredBy": "alpha-i-2"})
	if p["inspiredByQualifiedId"] != "alpha-i-2" {
		t.Fatalf("%v", p)
	}
	f.refused(400, "inspiredBy names no idea: alpha-i-99", "PATCH", "/work/"+f.workID(epic), f.admin, map[string]any{"inspiredBy": "alpha-i-99"})
	f.refused(400, "inspiredBy must name an idea of the same project: beta-i-1 is another project's", "PATCH", "/work/"+f.workID(epic),
		f.admin, map[string]any{"inspiredBy": "beta-i-1"})
	if d := f.must(200, "GET", "/ideas/alpha-i-2", f.agent, nil); d["status"] != "QUEUED" || len(d["inspired"].([]any)) != 1 {
		t.Fatalf("%v", d)
	}
}

// An agent whose token names no project writes no idea either (qits-5427).
func TestNoIdeaOfAnAgentWithoutAProject(t *testing.T) {
	f := setup(t)
	free := f.env.Idp.MintClaims(t, map[string]any{"context_kind": "workspace", "agent": "0196a000-0000-7000-8000-0000000000aa"}, "qits:agent")
	if code, raw := f.env.Call(t, "POST", "/projects/api/ideas", free, map[string]any{"projectId": "alpha", "title": "x"}); code != 403 {
		t.Fatalf("%d %s", code, raw)
	}
}
