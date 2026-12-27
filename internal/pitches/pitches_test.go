package pitches_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/pitches"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

// named knows one agent: subject "s-ui" is ui-builder of p-alpha, "s-other"
// is designer of p-alpha, "s-desk" is the desk of p-qits.
type named struct{}

func (named) Resolve(_ context.Context, project, subject string) (string, bool) {
	switch {
	case project == "p-alpha" && subject == "s-ui":
		return "ui-builder", true
	case project == "p-alpha" && subject == "s-other":
		return "designer", true
	case project == "p-qits" && subject == "s-builder":
		return "ui-builder", true
	case project == "p-qits" && subject == "s-desk":
		return "desk", true
	}
	return "", false
}

type fixture struct {
	t                          *testing.T
	env                        *testkit.Env
	gh                         *testkit.Githost
	admin, ui, other, nameless string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	gh := &testkit.Githost{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh; d.NamedAgents = named{} })
	q := store.New(env.Deps.DB)
	for _, p := range [][2]string{{"p-alpha", "alpha"}, {"p-beta", "beta"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: p[0], Name: p[1], Slug: p[1]}); err != nil {
			t.Fatal(err)
		}
	}
	app, other := "app", "lib"
	gh.Repos = []githost.Repository{{ID: "r-app", ProjectSlug: "alpha", Name: &app}, {ID: "r-lib", ProjectSlug: "alpha", Name: &other},
		{ID: "r-beta", ProjectSlug: "beta"}}
	agent := func(sub string) string {
		return env.Idp.MintClaims(t, map[string]any{"sub": sub, "project": "p-alpha"}, "qits:agent")
	}
	return &fixture{t: t, env: env, gh: gh, admin: env.Idp.Person(t, "qits:admin"), ui: agent("s-ui"), other: agent("s-other"),
		nameless: agent("s-none")}
}

func (f *fixture) must(want int, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if code != want {
		f.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, code, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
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

func pitch(extra ...any) map[string]any {
	b := map[string]any{"project": "alpha", "repository": "app", "route": "/work", "screenshot": "work/board.html",
		"kind": "data", "viewport": " DESKTOP ", "manifestVersion": "1", "title": "Calmer", "html": "<main>é</main>"}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i].(string)] = extra[i+1]
	}
	return b
}

func TestCreateAndRead(t *testing.T) {
	f := setup(t)
	made := f.must(201, "POST", "/pitches", f.ui, pitch("note", " ", "versionNote", "First", "colorScheme", "dark"))
	id := made["id"].(string)
	if made["agent"] != "ui-builder" || made["repositoryName"] != "app" ||
		made["kind"] != "DATA" || made["viewport"] != "DESKTOP" || made["colorScheme"] != "DARK" || made["note"] != nil ||
		made["latestVersion"] != 1.0 || len(made["versions"].([]any)) != 1 {
		t.Fatalf("%v", made)
	}
	if v, has := made["repositoryId"]; has {
		t.Fatalf("the answer names the repository by its name alone (qits-4936): %v", v)
	}
	if v := made["versions"].([]any)[0].(map[string]any); v["htmlBytes"] != 15.0 || v["note"] != "First" {
		t.Fatalf("%v", v)
	}
	if got := f.env.Bus.Names(); fmt.Sprint(got) != "[PitchChanged]" {
		t.Fatal(got)
	}
	v := f.must(201, "POST", "/pitches/"+id+"/versions", f.ui, map[string]any{"html": "<p>2</p>", "note": "Two"})
	if v["number"] != 2.0 || v["htmlBytes"] != 8.0 {
		t.Fatalf("%v", v)
	}
	d := f.must(200, "GET", "/pitches/"+strings.ToUpper(id), f.admin, nil)
	if d["latestVersion"] != 2.0 || len(d["versions"].([]any)) != 2 {
		t.Fatalf("%v", d)
	}
	if got := f.must(200, "GET", "/pitches/"+id+"/versions/latest", f.ui, nil); got["html"] != "<p>2</p>" {
		t.Fatalf("%v", got)
	}
	if got := f.must(200, "GET", "/pitches/"+id+"/versions/1", f.ui, nil); got["html"] != "<main>é</main>" {
		t.Fatalf("%v", got)
	}
	f.refused(404, "Pitch "+id+" has no version 3", "GET", "/pitches/"+id+"/versions/3", f.ui, nil)
	for _, bad := range []string{"0", "x", "99999999999"} {
		f.refused(400, "A version is a number from 1 or 'latest', not '"+bad+"'.", "GET", "/pitches/"+id+"/versions/"+bad, f.ui, nil)
	}
	f.refused(404, "No such pitch: nope", "GET", "/pitches/nope", f.ui, nil)
	f.refused(404, "No such pitch: 00000000-0000-4000-8000-000000000000", "GET", "/pitches/00000000-0000-4000-8000-000000000000", f.ui, nil)
	f.refused(404, "No such pitch: nope", "GET", "/pitches/nope/versions/1", f.ui, nil)
	beta := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")
	f.refused(403, "An agent may write only the entities of its own project.", "GET", "/pitches/"+id, beta, nil)
	// A repository that is gone answers no name.
	f.gh.Repos = f.gh.Repos[1:]
	if d := f.must(200, "GET", "/pitches/"+id, f.admin, nil); d["repositoryName"] != nil {
		t.Fatalf("%v", d)
	}
	f.gh.Err = errors.New("down")
	f.refused(500, "Internal Server Error", "GET", "/pitches/"+id, f.admin, nil)
}

func TestCreateRefusals(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		bearer string
		body   any
		status int
		msg    string
	}{
		{f.ui, nil, 400, "A pitch needs a body."},
		{f.ui, json.RawMessage(`[]`), 400, "The body is not a JSON object of strings."},
		{f.ui, pitch("project", " "), 400, "project is required."},
		{f.ui, pitch("project", "gamma"), 404, "Project not found: gamma"},
		{f.ui, pitch("project", "beta"), 403, "An agent may write only the entities of its own project."},
		{f.nameless, pitch(), 403, "Only a named agent pitches."},
		{f.admin, pitch(), 403, "Only a named agent pitches."},
		{f.ui, pitch("repository", nil), 400, "repository is required."},
		{f.ui, pitch("repository", "r-beta"), 404, "The project has no repository r-beta."},
		{f.ui, pitch("route", ""), 400, "route is required."},
		{f.ui, pitch("screenshot", nil), 400, "screenshot is required."},
		{f.ui, pitch("kind", nil), 400, "kind is required: DATA, NO_DATA, PENDING, ERROR."},
		{f.ui, pitch("kind", "x"), 400, "kind must be one of DATA, NO_DATA, PENDING, ERROR, not 'x'."},
		{f.ui, pitch("viewport", "WIDE"), 400, "viewport must be one of PHONE, TABLET, DESKTOP, not 'WIDE'."},
		{f.ui, pitch("colorScheme", "dim"), 400, "colorScheme must be one of LIGHT, DARK, not 'dim'."},
		{f.ui, pitch("manifestVersion", " "), 400, "manifestVersion is required."},
		{f.ui, pitch("title", nil), 400, "title is required."},
		{f.ui, pitch("html", " "), 400, "A pitch needs its HTML: html is empty."},
		{f.ui, pitch("html", strings.Repeat("a", pitches.MaxHTML+1)), 413,
			fmt.Sprintf("The pitch's HTML is %d bytes, larger than %d.", pitches.MaxHTML+1, pitches.MaxHTML)},
	} {
		f.refused(c.status, c.msg, "POST", "/pitches", c.bearer, c.body)
	}
	f.must(201, "POST", "/pitches", f.ui, pitch("repository", "r-lib", "html", strings.Repeat("a", pitches.MaxHTML)))
}

func TestVersionsAndArchive(t *testing.T) {
	f := setup(t)
	id := f.must(201, "POST", "/pitches", f.ui, pitch())["id"].(string)
	f.refused(403, "Only the pitch's agent may change it.", "POST", "/pitches/"+id+"/versions", f.other, map[string]any{"html": "x"})
	f.refused(403, "Only the pitch's agent may change it.", "POST", "/pitches/"+id+"/versions", f.admin, map[string]any{"html": "x"})
	f.refused(400, "A version needs a body.", "POST", "/pitches/"+id+"/versions", f.ui, nil)
	f.refused(400, "The body is not a JSON object of strings.", "POST", "/pitches/"+id+"/versions", f.ui, json.RawMessage(`1`))
	f.refused(400, "A pitch needs its HTML: html is empty.", "POST", "/pitches/"+id+"/versions", f.ui, map[string]any{})
	f.refused(404, "No such pitch: nope", "POST", "/pitches/nope/versions", f.ui, map[string]any{"html": "x"})
	f.refused(403, "Only the pitch's agent, an admin or the desk-admin may archive it.", "POST", "/pitches/"+id+"/archive", f.other, nil)
	f.env.Bus.Reset()
	a := f.must(200, "POST", "/pitches/"+id+"/archive", f.ui, nil)
	if a["archivedAt"] == nil {
		t.Fatalf("%v", a)
	}
	f.must(200, "POST", "/pitches/"+id+"/archive", f.admin, nil)
	if got := f.env.Bus.Names(); len(got) != 1 {
		t.Fatal(got)
	}
	f.refused(409, "Pitch "+id+" is archived and takes no new version.", "POST", "/pitches/"+id+"/versions", f.ui, map[string]any{"html": "x"})
	f.refused(404, "No such pitch: nope", "POST", "/pitches/nope/archive", f.ui, nil)
}

func TestList(t *testing.T) {
	f := setup(t)
	a := f.must(201, "POST", "/pitches", f.ui, pitch())["id"].(string)
	b := f.must(201, "POST", "/pitches", f.other, pitch("repository", "lib", "screenshot", "other.html"))["id"].(string)
	c := f.must(201, "POST", "/pitches", f.ui, pitch("route", "/x"))["id"].(string)
	f.must(200, "POST", "/pitches/"+c+"/archive", f.ui, nil)
	f.must(201, "POST", "/pitches/"+a+"/versions", f.ui, map[string]any{"html": "y"})
	ids := func(query string) string {
		list := f.must(200, "GET", "/pitches?"+query, f.ui, nil)["pitches"].([]any)
		var out []string
		for _, p := range list {
			out = append(out, p.(map[string]any)["id"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := ids("project=alpha"); got != a+","+b {
		t.Fatal(got)
	}
	if got := ids("project=p-alpha&archived=TRUE"); got != a+","+c+","+b {
		t.Fatal(got)
	}
	if got := ids("project=alpha&agent=designer"); got != b {
		t.Fatal(got)
	}
	if got := ids("project=alpha&repository=r-lib"); got != b {
		t.Fatal(got)
	}
	if got := ids("project=alpha&route=/work&screenshot=work/board.html"); got != a {
		t.Fatal(got)
	}
	list := f.must(200, "GET", "/pitches?project=alpha", f.ui, nil)["pitches"].([]any)
	if p := list[0].(map[string]any); p["latestVersion"] != 2.0 || p["repositoryName"] != "app" {
		t.Fatalf("%v", p)
	}
	f.refused(400, "project is required.", "GET", "/pitches", f.ui, nil)
	f.refused(404, "The project has no repository nope.", "GET", "/pitches?project=alpha&repository=nope", f.ui, nil)
	f.gh.Err = errors.New("down")
	f.refused(500, "Internal Server Error", "GET", "/pitches?project=alpha", f.ui, nil)
	f.refused(500, "Internal Server Error", "GET", "/pitches?project=alpha&repository=app", f.ui, nil)
}

// everywhere also knows the UI builder whichever project its row is of.
type everywhere struct{ named }

func (e everywhere) Resolve(ctx context.Context, project, subject string) (string, bool) {
	if project == "" {
		project = "p-alpha"
	}
	return e.named.Resolve(ctx, project, subject)
}

// A named agent whose token names no project pitches in every one; no other
// kind of agent without a project is a named agent (qits-5427).
func TestNamedAgentWithoutAProject(t *testing.T) {
	f := setup(t)
	f.env.Deps.NamedAgents = everywhere{}
	repo := "web"
	f.gh.Repos[2].Name = &repo
	free := func(kind, sub string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"sub": sub, "context_kind": kind}, "qits:agent")
	}
	body := pitch("project", "beta", "repository", "web")
	ui := free("named-agent", "s-ui")
	id := f.must(201, "POST", "/pitches", ui, body)["id"].(string)
	f.must(201, "POST", "/pitches/"+id+"/versions", ui, map[string]any{"html": "<p>2</p>"})
	for _, kind := range []string{"workspace", "project-agent", "refinement", "desk-session"} {
		f.must(403, "POST", "/pitches", free(kind, "s-ui"), body)
		f.must(200, "GET", "/pitches/"+id, free(kind, "s-ui"), nil)
	}
	f.must(403, "POST", "/pitches", free("named-agent", "s-none"), body)
	f.must(403, "POST", "/pitches", free("ci-run", "s-ui"), body)
	f.must(403, "GET", "/pitches/"+id, free("ci-run", "s-ui"), nil)
	f.must(403, "POST", "/pitches", f.ui, body) // its token names alpha
	f.must(403, "POST", "/pitches/"+id+"/versions", free("named-agent", "s-other"), map[string]any{"html": "<p>3</p>"})
}
