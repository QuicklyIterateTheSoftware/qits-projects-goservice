package work_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Everything an answer names by a technical id it names readably too
// (qits-4930).

const nobody = "0194c0de-0000-7000-8000-00000000dead"

// namedRepos gives alpha the repository "alpha-service" and beta
// "beta-service".
func (f *fixture) namedRepos() *testkit.Githost {
	own, other := "alpha-service", "beta-service"
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Repos[0].Name, gh.Repos[1].Name = &own, &other
	return gh
}

func (f *fixture) rows(path string) map[string]map[string]any {
	f.t.Helper()
	out := map[string]map[string]any{}
	for _, e := range f.must(200, "GET", path, f.admin, nil)["entities"].([]any) {
		m := e.(map[string]any)
		out[str(m, "qualifiedId")] = m
	}
	return out
}

func TestAnswersNameTheRepository(t *testing.T) {
	f := setup(t)
	gh := f.namedRepos()
	f.epic("alpha", "Epic")            // alpha-1
	f.child("alpha-1", "Feature", nil) // alpha-2
	named := func(from string, m map[string]any) {
		t.Helper()
		if m["repositoryId"] != f.repoA || m["repositoryName"] != "alpha-service" || m["parentQualifiedId"] != "alpha-2" {
			t.Fatalf("%s: %v", from, m)
		}
	}
	named("create", f.child("alpha-2", "One", map[string]any{"repositoryId": f.repoA})) // alpha-3
	named("create by name", f.child("alpha-2", "Two", map[string]any{"repositoryId": "alpha-service"}))
	named("get", f.must(200, "GET", "/work/alpha-3", f.admin, nil))
	named("patch", f.must(200, "PATCH", "/work/alpha-3", f.admin, map[string]any{"title": "One more"}))
	full := state("TASK", "One", "REPORTED", map[string]any{"repositoryId": "alpha-service", "membership": map[string]any{"parent": "alpha-2"}})
	named("put", f.must(200, "PUT", "/work/alpha-3", f.admin, full))
	named("transition", f.must(200, "POST", "/work/transition", f.admin, map[string]any{"alpha-3": full})["alpha-3"].(map[string]any))
	for _, c := range f.must(200, "GET", "/work/alpha-2/children", f.admin, nil)["children"].([]any) {
		named("children", c.(map[string]any))
	}
	gh.Asked = nil
	rows := f.rows("/projects/alpha/work")
	named("list", rows["alpha-3"])
	named("list", rows["alpha-4"])
	if v, has := rows["alpha-1"]["repositoryName"]; v != nil || !has {
		t.Fatalf("no repository: %v", rows["alpha-1"])
	}
	if len(gh.Asked) != 0 {
		t.Fatalf("the list asked again: %v", gh.Asked)
	}
}

// A githost that does not answer costs a list its repository names and
// nothing else.
func TestNoRepositoryNamesWithoutTheGithost(t *testing.T) {
	f := setup(t)
	gh := f.namedRepos()
	f.epic("alpha", "Epic")
	f.child("alpha-1", "Feature", nil)
	task := f.child("alpha-2", "One", map[string]any{"repositoryId": f.repoA})
	other := githost.Repository{ID: "later", ProjectSlug: "alpha"}
	f.set(f.idOf(task), "repository_id", other.ID)
	gh.Err = errors.New("down")
	gh.Asked = nil
	for range 2 {
		row := f.rows("/projects/alpha/work")["alpha-3"]
		if v, has := row["repositoryName"]; v != nil || !has || row["repositoryId"] != other.ID || row["parentQualifiedId"] != "alpha-2" {
			t.Fatal(row)
		}
	}
	if len(gh.Asked) != 1 {
		t.Fatalf("a githost that is down is asked for each list: %v", gh.Asked)
	}
}

func TestAnswersNameTheRelatedItem(t *testing.T) {
	f := setup(t)
	tk := f.ticket("alpha", "One")
	f.ticket("beta", "Far")
	issue := func(related string) map[string]any {
		return map[string]any{"archetype": "ISSUE", "title": "Odd " + related, "description": "d", "project": "alpha", "relatedTo": related}
	}
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	for _, form := range []string{"alpha-1", f.idOf(tk)} {
		made := f.must(201, "POST", "/work", desk, issue(form))
		got := f.must(200, "GET", "/work/"+str(made, "qualifiedId"), f.admin, nil)
		for _, m := range []map[string]any{made, got} {
			if f.row(f.idOf(m), "related_to") != f.idOf(tk) || m["relatedToQualifiedId"] != "alpha-1" {
				t.Fatalf("%s: %v", form, m)
			}
		}
	}
	if v, has := tk["relatedToQualifiedId"]; has {
		t.Fatalf("relates to nothing: %v", v)
	}
	unknown, _ := f.call("POST", "/work", desk, issue(nobody))
	unnamed, _ := f.call("POST", "/work", desk, issue("alpha-99"))
	if unknown/100 != 4 || unnamed != unknown {
		t.Fatal(unknown, unnamed)
	}
	if far := f.must(201, "POST", "/work", desk, issue("beta-1")); far["relatedToQualifiedId"] != "beta-1" {
		t.Fatal(far)
	}
}

// A patch of anything else still names the idea.
func TestAPatchNamesTheInspiringIdea(t *testing.T) {
	f := setup(t)
	f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": "Later"})
	var id string
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select id from idea where project_id = $1", f.alpha).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "beta", "title": "Far"})
	f.ticket("alpha", "One") // the ideas have their own numbers
	for _, form := range []string{"alpha-i-1", id} {
		f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"inspiredBy": form})
		for _, m := range []map[string]any{f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"title": "Two " + form}),
			f.must(200, "GET", "/work/alpha-1", f.admin, nil)} {
			if f.row(f.idOf(m), "inspired_by") != id || m["inspiredByQualifiedId"] != "alpha-i-1" {
				t.Fatalf("%s: %v", form, m)
			}
		}
	}
	for _, wrong := range []string{nobody, "alpha-i-9", "beta-i-1"} {
		if code, out := f.call("PATCH", "/work/alpha-1", f.admin, map[string]any{"inspiredBy": wrong}); code != 400 {
			t.Errorf("%s: %d %v", wrong, code, out)
		}
	}
}

// A name is looked up in the project qits-workspaces names beside it, and an id
// that is not known is "".
func TestWorkspacesNameTheRepository(t *testing.T) {
	f := setup(t)
	f.namedRepos()
	ws := f.workspaces()
	id := f.idOf(f.ticket("alpha", "One"))
	ws.Agents = []workspaces.Agent{{AgentID: "a1", Repository: testkit.Repo(f.repoA), Item: id}, {AgentID: "a2", Repository: testkit.Repo("gone"), Item: id},
		{AgentID: "a3", Repository: workspaces.Repository{ProjectSlug: "beta", Name: "alpha-service"}, Item: id}, {AgentID: "a4", Repository: testkit.Repo(f.repoB), Item: id},
		{AgentID: "a5", Repository: workspaces.Repository{Name: "alpha-service"}, Item: id}}
	check := func(got []any) {
		t.Helper()
		want := []any{"alpha-service", nil, "alpha-service", "beta-service", "alpha-service"}
		if len(got) != len(want) {
			t.Fatal(got)
		}
		for i, w := range want {
			if r := got[i].(map[string]any); r["repositoryName"] != w {
				t.Errorf("%v, want %v", r, w)
			}
		}
	}
	check(f.must(200, "GET", "/work/alpha-1/workspaces", f.admin, nil)["workspaces"].([]any))
	check(f.must(200, "GET", "/projects/alpha/work/workspaces", f.admin, nil)["workspaces"].([]any)[0].(map[string]any)["workspaces"].([]any))
}

// Every request that names an item takes its qualified id and its UUID alike,
// and refuses an unknown one of either form the same way.
func TestRequestsTakeEitherForm(t *testing.T) {
	f := setup(t)
	f.namedRepos()
	ids := map[string]string{}
	for _, title := range []string{"One", "Two", "Three"} {
		m := f.ticket("alpha", title)
		ids[str(m, "qualifiedId")] = f.idOf(m)
	}
	epic := f.epic("alpha", "Epic") // alpha-4
	f.epic("beta", "Far")           // beta-1
	forms := func(q string) []string { return []string{q, ids[q]} }
	ids["alpha-4"] = f.idOf(epic)

	for _, path := range []string{"", "/audit", "/children", "/comments", "/dispatch", "/dossier", "/dossier-assets", "/workspaces"} {
		for _, q := range forms("alpha-4") {
			f.must(200, "GET", "/work/"+q+path, f.admin, nil)
		}
		if path == "/audit" {
			continue // of a deleted item by its id
		}
		for _, q := range []string{nobody, "alpha-99"} {
			if code, _ := f.call("GET", "/work/"+q+path, f.admin, nil); code != 404 {
				t.Errorf("GET /work/%s%s: %d", q, path, code)
			}
		}
	}
	for _, p := range forms("alpha-4") {
		f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "FEATURE", "title": "Under " + p, "parent": p})
		f.must(200, "GET", "/projects/alpha/work?parent="+p, f.admin, nil)
		f.must(200, "GET", "/projects/"+f.alpha+"/work?supersededBy="+p, f.admin, nil)
	}
	for _, p := range []string{nobody, "alpha-99"} {
		for _, q := range []string{"parent", "supersededBy"} {
			if code, _ := f.call("GET", "/projects/alpha/work?"+q+"="+p, f.admin, nil); code != 404 {
				t.Errorf("%s=%s: %d", q, p, code)
			}
		}
	}

	// needs, and a rank among siblings, with a mix of both.
	for _, q := range forms("alpha-2") {
		got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"needs": []any{map[string]any{"item": q, "status": "DONE"}}})
		if n := got["needs"].([]any)[0].(map[string]any); n["qualifiedId"] != "alpha-2" {
			t.Fatal(got)
		}
	}
	for _, item := range forms("alpha-3") {
		for _, anchor := range forms("alpha-1") {
			for _, side := range []string{"above", "below"} {
				f.must(200, "PUT", "/work/"+item+"/priority", f.admin, map[string]any{side: anchor})
			}
		}
	}
	rank := func(wrong string) string {
		code, out := f.call("PUT", "/work/alpha-3/priority", f.admin, map[string]any{"above": wrong})
		return fmt.Sprint(code, out["message"])
	}
	if rank(nobody) != "400The anchor names no entity: "+nobody || rank("alpha-99") != "400The anchor names no entity: alpha-99" {
		t.Error(rank(nobody), rank("alpha-99"))
	}

	// supersededBy, in a status body.
	for item, q := range map[string]string{"alpha-1": "alpha-2", ids["alpha-3"]: ids["alpha-2"]} {
		got := f.must(200, "POST", "/work/"+item+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": q})
		if got["supersededByQualifiedId"] != "alpha-2" {
			t.Fatal(got)
		}
	}
	for _, q := range []string{nobody, "alpha-99"} {
		if code, _ := f.call("POST", "/work/alpha-2/status", f.admin,
			map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": q}); code/100 != 4 {
			t.Errorf("superseded by %s: %d", q, code)
		}
	}

	// A whole item, by either form of every id in it.
	f.child("alpha-5", "Task", map[string]any{"repositoryId": f.repoA}) // alpha-7
	other := f.idOf(f.must(200, "GET", "/work/alpha-6", f.admin, nil))
	for _, c := range [][2]string{{"alpha-6", "alpha-service"}, {other, f.repoA}} {
		got := f.must(200, "PUT", "/work/alpha-7", f.admin, state("TASK", "Task", "REPORTED",
			map[string]any{"repositoryId": c[1], "membership": map[string]any{"parent": c[0]}}))
		if got["parentQualifiedId"] != "alpha-6" || got["repositoryId"] != f.repoA {
			t.Fatal(got)
		}
	}
	for _, repo := range []string{"nope", "beta-service", f.repoB} {
		if code, _ := f.call("PATCH", "/work/alpha-7", f.admin, map[string]any{"repositoryId": repo}); code/100 != 4 {
			t.Errorf("repository %s: %d", repo, code)
		}
	}
}

// The answers name a thing by its readable id. These technical ids stood beside one and nobody
// read them, so they were dropped (qits-4936, qits-4935); they do not come back.
func TestTheDroppedTechnicalIDsStayAway(t *testing.T) {
	f := setup(t)
	f.namedRepos()
	ws := f.workspaces()
	for _, title := range []string{"First", "Second"} {
		f.must(201, "POST", "/ideas", f.admin, map[string]any{"project": "alpha", "title": title})
	}
	f.must(200, "PATCH", "/ideas/alpha-i-2", f.admin, map[string]any{"enabledBy": "alpha-i-1"})
	ep := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Plan", "project": "alpha", "inspiredBy": "alpha-i-1"})
	f.child("alpha-1", "Piece", nil)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha", "relatedTo": "alpha-1"})
	f.ticket("alpha", "Twice") // alpha-4
	ws.Agents = []workspaces.Agent{{AgentID: "a1", Repository: testkit.Repo(f.repoA), Item: f.idOf(ep)}}

	first := func(m map[string]any, list string) map[string]any {
		t.Helper()
		l, _ := m[list].([]any)
		if len(l) == 0 {
			t.Fatalf("no %s: %v", list, m)
		}
		return l[0].(map[string]any)
	}
	get := func(path string) map[string]any { return f.must(200, "GET", path, f.admin, nil) }
	idea, enabled := get("/ideas/alpha-i-1"), get("/ideas/alpha-i-2")
	for _, a := range []struct {
		what    string
		answer  map[string]any
		dropped []string
		// readable is a field that has to be there, so that the item has what the dropped ones named.
		readable string
	}{
		{"the work list", f.rows("/projects/alpha/work")["alpha-2"], []string{"id", "projectId", "parent"}, "parentQualifiedId"},
		{"a listed item", f.rows("/projects/alpha/work")["alpha-1"], []string{"id", "projectId"}, "projectSlug"},
		{"a created item", ep, []string{"id", "projectId"}, "qualifiedId"},
		{"an item read by its id", get("/work/" + f.idOf(ep)), []string{"id", "projectId"}, "qualifiedId"},
		{"an item's project", get("/work/alpha-1"), []string{"projectId"}, "projectSlug"},
		{"a child", first(get("/work/alpha-1/children"), "children"), []string{"id", "projectId", "parent"}, "parentQualifiedId"},
		{"a patched item", f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"title": "Plan B", "acceptanceCriteria": []string{"works"}}), []string{"id", "projectId"}, "qualifiedId"},
		{"a moved item", f.must(200, "POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "REFINED"}), []string{"id", "projectId"}, "qualifiedId"},
		{"an epic", get("/work/alpha-1"), []string{"inspiredBy", "relatedTo"}, "inspiredByQualifiedId"},
		{"an issue", get("/work/alpha-3"), []string{"inspiredBy", "relatedTo"}, "relatedToQualifiedId"},
		{"a dropped item", f.must(200, "POST", "/work/alpha-4/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": "alpha-1"}), []string{"supersededBy"}, "supersededByQualifiedId"},
		{"a dropped item read", get("/work/alpha-4"), []string{"supersededBy"}, "supersededByQualifiedId"},
		{"a dropped item listed", f.rows("/projects/alpha/work")["alpha-4"], []string{"supersededBy"}, "supersededByQualifiedId"},
		{"an item's workspaces", first(get("/work/alpha-1/workspaces"), "workspaces"), []string{"repositoryId"}, "repositoryName"},
		{"the ideas", first(get("/ideas?project=alpha"), "ideas"), []string{"id", "enabledBy"}, "qualifiedId"},
		{"an enabled idea", enabled, []string{"enabledBy"}, "enabledByQualifiedId"},
		{"the enabling idea", enabled["enabledByIdea"].(map[string]any), []string{"id"}, "qualifiedId"},
		{"an idea it enables", first(idea, "enables"), []string{"id"}, "qualifiedId"},
		{"the work an idea inspired", first(idea, "inspired"), []string{"id"}, "qualifiedId"},
		{"a ranked idea", first(f.must(200, "PUT", "/ideas/alpha-i-2/priority", f.admin, map[string]any{"above": "alpha-i-1"}), "items"), []string{"id"}, "qualifiedId"},
	} {
		if v, _ := a.answer[a.readable].(string); v == "" {
			t.Errorf("%s has no %s: %v", a.what, a.readable, a.answer)
		}
		for _, name := range a.dropped {
			if v, has := a.answer[name]; has {
				t.Errorf("%s has %s again: %v", a.what, name, v)
			}
		}
	}
}

// An item outlives its project. It is still found by its id, and has no
// readable id then: no slug, but its number.
func TestAnItemOfADeletedProjectHasNoReadableID(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "One"))
	if m := f.must(200, "GET", "/work/"+id, f.admin, nil); m["qualifiedId"] != "alpha-1" || m["projectSlug"] != "alpha" {
		t.Fatal(m)
	}
	if _, err := store.New(f.env.Deps.DB).DeleteProject(context.Background(), f.alpha); err != nil {
		t.Fatal(err)
	}
	if m := f.must(200, "GET", "/work/"+id, f.admin, nil); m["qualifiedId"] != nil || m["projectSlug"] != nil || m["number"] != 1.0 {
		t.Fatal(m)
	}
	if code, _ := f.call("GET", "/work/alpha-1", f.admin, nil); code != 404 {
		t.Fatal(code)
	}
}
