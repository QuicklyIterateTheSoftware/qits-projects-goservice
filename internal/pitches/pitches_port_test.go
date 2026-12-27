package pitches_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// changes are the PitchChanged payloads published so far.
func (f *fixture) changes() []map[string]any {
	var out []map[string]any
	for _, e := range f.env.Bus.Snapshot() {
		if e.Name != "PitchChanged" {
			continue
		}
		raw, _ := json.Marshal(e.Payload)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out = append(out, m)
	}
	return out
}

// A named agent pitches and the pitch is its own: created by its token
// subject, and every change is announced with the project's slug, the
// agent, the screenshot and the version it reached (Java
// PitchControllerTest.aNamedAgentPitchesAndThePitchIsItsOwn,
// thePitchesAgentAddsVersionsAndEveryVersionIsKept,
// anArchivedPitchTakesNoVersionAndTheArchiveIsIdempotent).
func TestPitchChangedAnnouncesEveryChange(t *testing.T) {
	f := setup(t)
	made := f.must(201, "POST", "/pitches", f.ui, pitch("route", "/home", "screenshot", "home/landing.html"))
	id := made["id"].(string)
	if v := made["versions"].([]any)[0].(map[string]any); v["html"] != nil {
		t.Fatalf("a detail carries no document: %v", v)
	}
	var createdBy string
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select created_by from pitch where id = $1", id).Scan(&createdBy); err != nil || createdBy != "s-ui" {
		t.Fatal(createdBy, err)
	}
	// Only the archive reads the repository again: a version's event never asks.
	asked := len(f.gh.Asked)
	added := f.must(201, "POST", "/pitches/"+id+"/versions", f.ui, map[string]any{"html": "<p>version two</p>", "note": "bolder"})
	if added["html"] != nil || added["note"] != "bolder" || added["htmlBytes"] != 18.0 {
		t.Fatalf("%v", added)
	}
	if len(f.gh.Asked) != asked {
		t.Fatalf("adding a version asked the githost: %v", f.gh.Asked[asked:])
	}
	renamed := "app-renamed"
	f.gh.Repos[0].Name = &renamed
	first := f.must(200, "POST", "/pitches/"+id+"/archive", f.ui, nil)
	again := f.must(200, "POST", "/pitches/"+id+"/archive", f.ui, nil)
	if first["archivedAt"] == nil || again["archivedAt"] != first["archivedAt"] {
		t.Fatalf("a second archive changes nothing: %v %v", first["archivedAt"], again["archivedAt"])
	}
	got := f.changes()
	if len(got) != 3 {
		t.Fatal(got)
	}
	for i, want := range []struct {
		change     string
		version    float64
		repository any
	}{{"CREATED", 1, "app"}, {"VERSION_ADDED", 2, nil}, {"ARCHIVED", 2, "app-renamed"}} {
		e := got[i]
		if e["change"] != want.change || e["version"] != want.version || e["pitchId"] != id || e["projectId"] != "alpha" ||
			e["agentName"] != "ui-builder" || e["repositoryId"] != "r-app" || e["repositoryName"] != want.repository || e["route"] != "/home" ||
			e["screenshot"] != "home/landing.html" || e["changedAt"] == "" {
			t.Fatalf("%d: %v", i, e)
		}
		for _, envelope := range []string{"name", "occurredAt", "signature"} {
			if _, ok := e[envelope]; ok {
				t.Fatalf("PitchChanged spells the envelope word %s: %v", envelope, e)
			}
		}
	}
	// Nothing is deleted: the archived pitch still reads.
	if v := f.must(200, "GET", "/pitches/"+id+"/versions/latest", f.admin, nil); v["number"] != 2.0 {
		t.Fatalf("%v", v)
	}
}

// Only a named agent pitches, admins included; only the pitch's agent adds
// a version; the agent, an admin or the desk-admin archives; every reader
// of the project reads and no other project does (Java PitchControllerTest
// onlyANamedAgentPitchesAdminsIncluded, onlyThePitchesAgentChangesIt,
// theAgentAnAdminOrTheDeskAdminArchives,
// everyProjectReaderReadsAndNoOtherProjectDoes).
func TestPitchRoles(t *testing.T) {
	f := setup(t)
	claims := map[string]any{"project": "p-alpha"}
	desk := f.env.Idp.MintClaims(t, claims, "qits:desk")
	deskAdmin := f.env.Idp.MintClaims(t, claims, "qits:desk-admin")
	adminAgent := f.env.Idp.MintClaims(t, claims, "qits:admin-agent")
	service := f.env.Idp.ServiceClient(t, "dev-qits-maintenance", "qits:system")
	otherUI := f.env.Idp.MintClaims(t, map[string]any{"sub": "s-ui", "project": "p-beta"}, "qits:agent")

	for _, bearer := range []string{f.admin, f.nameless, desk, deskAdmin, adminAgent} {
		f.refused(403, "Only a named agent pitches.", "POST", "/pitches", bearer, pitch("route", "/refused"))
	}
	// Another project's agent naming this project: its token covers its own project only.
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/pitches", otherUI, pitch())
	if code, _ := f.env.Call(t, "POST", api+"/pitches", "", pitch()); code != 401 {
		t.Fatal(code)
	}
	if l := f.must(200, "GET", "/pitches?project=alpha&route=/refused", f.admin, nil)["pitches"].([]any); len(l) != 0 {
		t.Fatal(l)
	}

	byAdmin := f.must(201, "POST", "/pitches", f.ui, pitch("screenshot", "a.html"))["id"].(string)
	byDeskAdmin := f.must(201, "POST", "/pitches", f.ui, pitch("screenshot", "b.html"))["id"].(string)
	refused := f.must(201, "POST", "/pitches", f.ui, pitch("screenshot", "c.html"))["id"].(string)

	for _, bearer := range []string{desk, deskAdmin, f.nameless, f.other} {
		f.refused(403, "Only the pitch's agent may change it.", "POST", "/pitches/"+refused+"/versions", bearer, map[string]any{"html": "<p>mine</p>"})
	}
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/pitches/"+refused+"/versions", otherUI,
		map[string]any{"html": "<p>mine</p>"})
	// The designer's pitch is not the UI builder's to change either.
	designers := f.must(201, "POST", "/pitches", f.other, pitch("screenshot", "d.html"))["id"].(string)
	f.refused(403, "Only the pitch's agent may change it.", "POST", "/pitches/"+designers+"/versions", f.ui, map[string]any{"html": "x"})
	f.refused(404, "No such pitch: 00000000-0000-4000-8000-000000000001", "POST", "/pitches/00000000-0000-4000-8000-000000000001/versions",
		f.ui, map[string]any{"html": "x"})

	f.must(200, "POST", "/pitches/"+byAdmin+"/archive", f.admin, nil)
	f.must(200, "POST", "/pitches/"+byDeskAdmin+"/archive", deskAdmin, nil)
	for _, bearer := range []string{desk, f.nameless} {
		f.refused(403, "Only the pitch's agent, an admin or the desk-admin may archive it.", "POST", "/pitches/"+refused+"/archive", bearer, nil)
	}
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/pitches/"+refused+"/archive", otherUI, nil)
	if d := f.must(200, "GET", "/pitches/"+refused, f.admin, nil); d["archivedAt"] != nil || d["latestVersion"] != 1.0 {
		t.Fatalf("%v", d)
	}

	for _, bearer := range []string{f.admin, service, f.nameless, desk, deskAdmin, adminAgent, f.ui} {
		f.must(200, "GET", "/pitches/"+refused, bearer, nil)
		f.must(200, "GET", "/pitches/"+refused+"/versions/latest", bearer, nil)
		f.must(200, "GET", "/pitches?project=p-alpha", bearer, nil)
	}
	f.refused(403, "An agent may write only the entities of its own project.", "GET", "/pitches/"+refused+"/versions/1", otherUI, nil)
	f.refused(403, "An agent may write only the entities of its own project.", "GET", "/pitches?project=alpha", otherUI, nil)
	f.refused(404, "Project not found: gamma", "GET", "/pitches?project=gamma", f.admin, nil)
	f.refused(404, "No such pitch: not-a-pitch", "GET", "/pitches/not-a-pitch", f.admin, nil)
}

// The listing puts the newest change first and an archived pitch only when
// asked for (Java PitchControllerTest
// theListingFiltersAndPutsTheNewestChangeFirst,
// anArchivedPitchListsOnlyWhenAskedFor).
func TestListingOrderAndFilters(t *testing.T) {
	f := setup(t)
	first := f.must(201, "POST", "/pitches", f.ui, pitch("route", "/f", "screenshot", "a.html"))["id"].(string)
	second := f.must(201, "POST", "/pitches", f.ui, pitch("route", "/f", "screenshot", "b.html"))["id"].(string)
	elsewhere := f.must(201, "POST", "/pitches", f.ui, pitch("route", "/f", "screenshot", "a.html", "repository", "lib"))["id"].(string)
	f.must(201, "POST", "/pitches/"+first+"/versions", f.ui, map[string]any{"html": "<p>bumped</p>"})
	list := func(query string) []map[string]any {
		var out []map[string]any
		for _, p := range f.must(200, "GET", "/pitches?project=alpha&route=/f"+query, f.nameless, nil)["pitches"].([]any) {
			out = append(out, p.(map[string]any))
		}
		return out
	}
	ids := func(l []map[string]any) string {
		var out []string
		for _, p := range l {
			out = append(out, p["id"].(string))
		}
		return strings.Join(out, ",")
	}
	all := list("")
	if ids(all) != first+","+elsewhere+","+second || all[0]["latestVersion"] != 2.0 || all[1]["repositoryName"] != "lib" {
		t.Fatalf("%v", all)
	}
	if _, ok := all[0]["html"]; ok {
		t.Fatal("a listing carries no document")
	}
	if got := ids(list("&repository=app")); got != first+","+second {
		t.Fatal(got)
	}
	if got := ids(list("&screenshot=a.html")); got != first+","+elsewhere {
		t.Fatal(got)
	}
	if got := list("&agent=desk"); len(got) != 0 {
		t.Fatal(got)
	}
	f.must(200, "POST", "/pitches/"+second+"/archive", f.ui, nil)
	if got := ids(list("&archived=false")); got != first+","+elsewhere {
		t.Fatal(got)
	}
	archived := list("&archived=true")
	if ids(archived) != second+","+first+","+elsewhere || archived[0]["archivedAt"] == nil {
		t.Fatalf("%v", archived)
	}
}

// A body larger than any API reads is a 413, and a storage that fails
// answers a 500 at each step of a read or a write, never a partial answer.
func TestTooLargeAndStorageFailures(t *testing.T) {
	f := setup(t)
	id := f.must(201, "POST", "/pitches", f.ui, pitch())["id"].(string)
	f.refused(413, "The request body is larger than 67108864 bytes.", "POST", "/pitches", f.ui,
		testkit.PaddedJSON(`{"project":"alpha"}`, app.MaxBody+1))

	exec := func(sql string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	broken := func(method, path, bearer string, body any) {
		t.Helper()
		f.refused(500, "Internal Server Error", method, path, bearer, body)
	}
	// The versions are unreadable: every read and write that reaches them fails.
	exec("alter table pitch_version rename to pitch_version_gone")
	broken("GET", "/pitches?project=alpha", f.ui, nil)
	broken("GET", "/pitches/"+id, f.ui, nil)
	broken("GET", "/pitches/"+id+"/versions/latest", f.ui, nil)
	broken("GET", "/pitches/"+id+"/versions/1", f.ui, nil)
	broken("POST", "/pitches/"+id+"/versions", f.ui, map[string]any{"html": "x"})
	broken("POST", "/pitches/"+id+"/archive", f.ui, nil)
	exec("alter table pitch_version_gone rename to pitch_version")
	// The archive above was written before its answer failed; it stays archived.
	if d := f.must(200, "GET", "/pitches/"+id, f.ui, nil); d["archivedAt"] == nil {
		t.Fatalf("%v", d)
	}
	// The pitches are unreadable: the listing and a create fail.
	exec("alter table pitch rename to pitch_gone")
	broken("GET", "/pitches?project=alpha", f.ui, nil)
	broken("POST", "/pitches", f.ui, pitch())
}

// The platform's desk is a named agent of the platform's project and of no
// other, with a project claim and without one (qits-5426).
func TestThePlatformsDeskPitchesInItsOwnProject(t *testing.T) {
	f := setup(t)
	if err := store.New(f.env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "p-qits", Name: "qits", Slug: "qits"}); err != nil {
		t.Fatal(err)
	}
	app := "app"
	f.gh.Repos = append(f.gh.Repos, githost.Repository{ID: "r-qits", ProjectSlug: "qits", Name: &app})
	for name, claims := range map[string]map[string]any{
		"with the claim": {"project": "p-qits"}, "without the claim": {"context_kind": "desk-delivery"},
	} {
		claims["sub"] = "s-desk"
		desk := f.env.Idp.MintClaims(t, claims, "qits:agent", "qits:desk")
		if got := f.must(201, "POST", "/pitches", desk, pitch("project", "qits")); got["agent"] != "desk" {
			t.Errorf("%s: %v", name, got)
		}
		f.refused(403, "Only a named agent pitches.", "POST", "/pitches", desk, pitch())
	}
}

// The platform's UI builder lists, reads, makes, versions and archives pitches
// in every project under its own name (qits-5404); a named agent of another
// project stays in its own.
func TestThePlatformsUIBuilderPitchesInEveryProject(t *testing.T) {
	f := setup(t)
	web := "web"
	f.gh.Repos[2].Name = &web
	body := pitch("project", "beta", "repository", "web")
	as := func(sub, kind, project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"sub": sub, "context_kind": kind, "project": project}, "qits:agent")
	}
	ui := as("s-builder", "named-agent", "p-qits")
	// While the platform's project is not known, its claim is any project's.
	f.must(403, "POST", "/pitches", ui, body)
	if err := store.New(f.env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "p-qits", Name: "qits", Slug: "qits"}); err != nil {
		t.Fatal(err)
	}
	made := f.must(201, "POST", "/pitches", ui, body)
	id := made["id"].(string)
	if made["agent"] != "ui-builder" {
		t.Fatal(made)
	}
	f.must(201, "POST", "/pitches/"+id+"/versions", ui, map[string]any{"html": "<p>2</p>"})
	f.must(200, "GET", "/pitches/"+id+"/versions/latest", ui, nil)
	if list := f.must(200, "GET", "/pitches?project=beta", ui, nil)["pitches"].([]any); len(list) != 1 {
		t.Fatal(list)
	}
	for name, other := range map[string]string{
		"a named agent of alpha": as("s-ui", "named-agent", "p-alpha"), "a work agent of qits": as("s-builder", "workspace", "p-qits"),
	} {
		for _, c := range []struct{ method, path string }{{"POST", "/pitches"}, {"GET", "/pitches/" + id}, {"POST", "/pitches/" + id + "/versions"},
			{"POST", "/pitches/" + id + "/archive"}, {"GET", "/pitches?project=beta"}} {
			if code, raw := f.env.Call(t, c.method, "/projects/api"+c.path, other, body); code != 403 {
				t.Errorf("%s: %v %d %s", name, c, code, raw)
			}
		}
	}
	// Another agent beside it does not own its pitches.
	f.must(403, "POST", "/pitches/"+id+"/archive", as("s-none", "named-agent", "p-qits"), nil)
	f.must(200, "POST", "/pitches/"+id+"/archive", ui, nil)

	// Its images: made and read in every project.
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	image := f.must(201, "POST", "/projects/beta/images", ui, map[string]any{"dataBase64": png})
	f.must(200, "GET", "/images/"+image["id"].(string), ui, nil)
	f.must(403, "POST", "/projects/beta/images", as("s-ui", "named-agent", "p-alpha"), map[string]any{"dataBase64": png})
}
