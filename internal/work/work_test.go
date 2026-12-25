package work_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

// fixture is a running service with two projects, "alpha" and "beta", and
// a repository in each.
type fixture struct {
	t           *testing.T
	env         *testkit.Env
	admin       string
	alpha, beta string
	repoA       string
	repoB       string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	gh := &testkit.Githost{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh })
	f := &fixture{t: t, env: env, admin: env.Idp.Person(t, "qits:admin"), alpha: "p-alpha", beta: "p-beta"}
	q := store.New(env.Deps.DB)
	for _, p := range [][2]string{{f.alpha, "alpha"}, {f.beta, "beta"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: p[0], Name: p[1], Slug: p[1]}); err != nil {
			t.Fatal(err)
		}
	}
	f.repoA, f.repoB = "repo-a", "00000000-0000-4000-8000-00000000000b"
	gh.Repos = []githost.Repository{{ID: f.repoA, ProjectSlug: "alpha"}, {ID: f.repoB, ProjectSlug: "beta"}}
	return f
}

// call sends body as bearer and decodes the answer into a map.
func (f *fixture) call(method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return code, out
}

// must is call that fails the test on another status.
func (f *fixture) must(want int, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if code != want {
		f.t.Fatalf("%s %s: %d %s", method, path, code, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// refused checks the status and the message of a refused call.
func (f *fixture) refused(want int, message, method, path, bearer string, body any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var m apigen.Refusal
	_ = json.Unmarshal(raw, &m)
	if code != want || m.Message != message {
		f.t.Fatalf("%s %s: want %d %q, got %d %s", method, path, want, message, code, raw)
	}
}

// name is the qualified id of the item with id, as every text names it.
func (f *fixture) name(id string) string {
	f.t.Helper()
	var name string
	err := f.env.Deps.DB.QueryRow(f.t.Context(), "select p.slug || '-' || e.number from entity e join project p on p.id = e.project_id where e.id = $1", id).Scan(&name)
	if err != nil {
		f.t.Fatal(id, err)
	}
	return name
}

func (f *fixture) epic(project, title string) map[string]any {
	f.t.Helper()
	return f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": title, "project": project})
}

func (f *fixture) ticket(project, title string) map[string]any {
	f.t.Helper()
	return f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "title": title, "project": project, "ticketType": "BUG", "impetus": "it broke"})
}

func (f *fixture) child(parent, title string, extra map[string]any) map[string]any {
	f.t.Helper()
	b := map[string]any{"title": title}
	for k, v := range extra {
		b[k] = v
	}
	return f.must(201, "POST", "/work/"+parent+"/children", f.admin, b)
}

// set writes a column of a row directly, for states no API of this step
// reaches.
func (f *fixture) set(id, column string, value any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set "+column+" = $1 where id = $2", value, id); err != nil {
		f.t.Fatal(err)
	}
}

// idOf is the row's id of the work item an answer names; the answers have the
// qualified id alone.
func (f *fixture) idOf(item map[string]any) string {
	f.t.Helper()
	var id string
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select e.id from entity e join project p on p.id = e.project_id where p.slug || '-' || e.number = $1",
		item["qualifiedId"]).Scan(&id); err != nil {
		f.t.Fatalf("%v: %v", item["qualifiedId"], err)
	}
	return id
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func keys(raw []byte) []string {
	var out []string
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	_, _ = dec.Token()
	for dec.More() {
		k, _ := dec.Token()
		out = append(out, k.(string))
		var skip json.RawMessage
		_ = dec.Decode(&skip)
	}
	return out
}

func TestCreateAndGet(t *testing.T) {
	f := setup(t)
	epic := f.epic("alpha", "Ship the thing")
	if str(epic, "qualifiedId") != "alpha-1" || str(epic, "status") != "REPORTED" || str(epic, "slug") != "ship-the-thing" ||
		f.row(f.idOf(epic), "slug_scope") != f.alpha || epic["blocked"] != false || epic["createdBy"] != nil {
		t.Fatalf("epic: %v", epic)
	}
	if _, ok := epic["needs"]; ok {
		t.Fatalf("a create answers no needs: %v", epic)
	}
	if got := f.env.Bus.Names(); len(got) != 1 || got[0] != "EntityCreated" {
		t.Fatalf("events: %v", got)
	}
	f.env.Bus.Reset()

	// A ticket with an assignee is claimed, stamped with its creator and announced twice.
	tk := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "title": "Ship the thing", "project": f.alpha, "ticketType": "MAINTENANCE",
		"impetus": "why", "assignee": "dev", "tags": []string{"CONDITION", "RESERVED_FOR_HUMAN"},
		"acceptanceCriteria": []string{"It ships."}, "errorIssue": strings.Repeat("a", 32)})
	if str(tk, "slug") != "ship-the-thing-2" || str(tk, "createdBy") != "dev" || str(tk, "assignee") != "dev" ||
		fmt.Sprint(tk["tags"]) != "[RESERVED_FOR_HUMAN CONDITION]" || str(tk, "errorIssue") != strings.Repeat("a", 32) {
		t.Fatalf("ticket: %v", tk)
	}
	if got := f.env.Bus.Names(); len(got) != 2 || got[0] != "EntityAssigned" || got[1] != "EntityCreated" {
		t.Fatalf("events: %v", got)
	}
	var created map[string]any
	raw, _ := json.Marshal(f.env.Bus.Events[1].Payload)
	_ = json.Unmarshal(raw, &created)
	if created["projectId"] != "alpha" || created["qualifiedId"] != "alpha-2" || created["rootEntityId"] != f.idOf(tk) {
		t.Fatalf("EntityCreated: %v", created)
	}

	// Features and tasks hang under their parents, in order.
	feat := f.child("alpha-1", "Part one", nil)
	if str(feat, "parent") != f.idOf(epic) || feat["position"] != 0.0 || f.row(f.idOf(feat), "slug_scope") != f.idOf(epic) {
		t.Fatalf("feature: %v", feat)
	}
	if _, ok := feat["blocked"]; ok {
		t.Fatalf("a feature has no blocked: %v", feat)
	}
	f.child("alpha-1", "Part two", nil)
	task := f.child(str(feat, "qualifiedId"), "Do it", map[string]any{"repositoryId": f.repoA})
	if task["position"] != 0.0 || str(task, "repositoryId") != f.repoA {
		t.Fatalf("task: %v", task)
	}
	f.child(str(feat, "qualifiedId"), "Do it", map[string]any{"repositoryId": f.repoA})

	// An issue starts OPEN.
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "issue", "title": "Odd", "description": "short", "project": "alpha"})
	if str(issue, "status") != "OPEN" {
		t.Fatalf("issue: %v", issue)
	}

	// The read carries the needs; its keys are in the document's order.
	code, body := f.env.Call(t, "GET", api+"/work/alpha-2", f.admin, nil)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	want := "archetype projectSlug number qualifiedId title slug description status statusBefore ticketType impetus assignee assigneeType assigneeId createdBy createdByName supersededBy supersededByQualifiedId parentQualifiedId outcome repositoryId repositoryName implementedAt implementingAt parent position priority createdAt updatedAt changedBy blocked acceptanceCriteria tags errorIssue needs unmetNeeds"
	if got := strings.Join(keys(body), " "); got != want {
		t.Fatalf("keys:\n%s\n%s", got, want)
	}
	byID := f.must(200, "GET", "/work/"+f.idOf(tk), f.admin, nil)
	if byID["unmetNeeds"] != 0.0 || str(byID, "qualifiedId") != "alpha-2" {
		t.Fatalf("by id: %v", byID)
	}
	f.refused(404, "Entity not found: alpha-99", "GET", "/work/alpha-99", f.admin, nil)
	f.refused(404, "Entity not found: nope-1", "GET", "/work/nope-1", f.admin, nil)
	f.refused(404, "Entity not found: what", "GET", "/work/what", f.admin, nil)

	// Children.
	kids := f.must(200, "GET", "/work/alpha-1/children", f.admin, nil)["children"].([]any)
	if len(kids) != 2 || str(kids[0].(map[string]any), "title") != "Part one" || kids[0].(map[string]any)["unmetNeeds"] != 0.0 {
		t.Fatalf("children: %v", kids)
	}
	if kids := f.must(200, "GET", "/work/alpha-2/children", f.admin, nil)["children"].([]any); len(kids) != 0 {
		t.Fatalf("a ticket's children: %v", kids)
	}
}

func TestCreateRefusals(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Epic")
	f.ticket("alpha", "Ticket")
	f.epic("beta", "Other")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	cases := []struct {
		name, bearer string
		body         any
		code         int
		message      string
	}{
		{"not an object", f.admin, "[1]", 400, "a create must be a JSON object"},
		{"no archetype", f.admin, map[string]any{"title": "x"}, 400, "archetype is required: EPIC, TICKET, FEATURE, TASK or ISSUE"},
		{"unknown archetype", f.admin, map[string]any{"archetype": "saga"}, 400, "Unknown archetype: saga"},
		{"issue by an agent", agent, map[string]any{"archetype": "ISSUE"}, 403, "Only the delivery desk or a platform service (qits:system) creates an issue."},
		{"unknown project", f.admin, map[string]any{"archetype": "EPIC", "title": "x", "project": "nope"}, 404, "Project not found: nope"},
		{"unknown parent", f.admin, map[string]any{"archetype": "FEATURE", "title": "x", "parent": "alpha-77"}, 404, "Entity not found: alpha-77"},
		{"agent in another project", agent, map[string]any{"archetype": "EPIC", "title": "x", "project": "beta"}, 403, "An agent may write only the entities of its own project."},
		{"desk in another project", desk, map[string]any{"archetype": "EPIC", "title": "x", "project": "beta"}, 403, "The delivery desk may write only the entities of its own project."},
		{"agent links an idea", agent, map[string]any{"archetype": "EPIC", "title": "x", "project": "alpha", "inspiredBy": "idea-1"}, 403,
			"An agent may not link work to an idea (inspiredBy): file the work without it and ask the delivery desk (@desk) to link the idea. Only the delivery desk and admins write ideas."},
		{"missing title", f.admin, map[string]any{"archetype": "EPIC", "project": "alpha"}, 400, "title is required"},
		{"wrong parent kind", f.admin, map[string]any{"archetype": "FEATURE", "title": "x", "parent": "alpha-2"}, 400, "a FEATURE's parent must be an EPIC: alpha-2 is a TICKET"},
		{"task under an epic", f.admin, map[string]any{"archetype": "TASK", "title": "x", "parent": "alpha-1", "repositoryId": "ghost"}, 400, "a TASK's parent must be a FEATURE: alpha-1 is a EPIC"},
		{"idea unknown", f.admin, map[string]any{"archetype": "EPIC", "title": "x", "project": "alpha", "inspiredBy": "idea-1"}, 400, "inspiredBy names no idea: idea-1"},
		{"long issue", desk, map[string]any{"archetype": "ISSUE", "title": "x", "description": strings.Repeat("é", 281), "project": "alpha"}, 400,
			"An issue's description holds at most 280 characters. Put the analysis on the related work item."},
		{"related elsewhere", desk, map[string]any{"archetype": "ISSUE", "title": "x", "description": "d", "project": "alpha", "relatedTo": "beta-1"}, 400,
			"relatedTo must name another work item of the same project: " + "BETA1"},
		{"needs refused", f.admin, map[string]any{"archetype": "EPIC", "title": "x", "project": "alpha",
			"needs": []any{map[string]any{"item": "beta-1", "status": "DONE"}, map[string]any{"item": "alpha-2", "status": "OPEN"}, map[string]any{"item": "alpha-2", "status": "DONE"}}}, 400,
			"needs[0].item beta-1 is not a work item of this project; needs[1].status OPEN is not a status of the walk (REPORTED, REFINED, READY_FOR_DEV, IMPLEMENTING, IMPLEMENTED, VERIFYING, VERIFIED, DONE) or DROPPED; needs names alpha-2 twice"},
	}
	beta1 := f.must(200, "GET", "/work/beta-1", f.admin, nil)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			msg := strings.ReplaceAll(c.message, "BETA1", f.idOf(beta1))
			f.refused(c.code, msg, "POST", "/work", c.bearer, c.body)
		})
	}
	f.t = t

	// A task's repository is the githost's, in the task's project.
	feat := f.child("alpha-1", "Part", nil)
	fq := str(feat, "qualifiedId")
	f.refused(404, "Repository not found: ghost", "POST", "/work/"+fq+"/children", f.admin, map[string]any{"title": "x", "repositoryId": "ghost"})
	f.refused(400, "Repository "+f.repoB+" is not in this entity's project", "POST", "/work/"+fq+"/children", f.admin, map[string]any{"title": "x", "repositoryId": f.repoB})

	// A child's path decides its archetype and parent.
	f.refused(409, "A ticket has no children: only an epic (its features) and a feature (its tasks) do.", "POST", "/work/alpha-2/children", f.admin, map[string]any{"title": "x"})
	f.refused(400, "a child must be a JSON object", "POST", "/work/alpha-1/children", f.admin, "3")
	f.refused(400, "archetype, parent are decided by the path: the parent is the entity it names, and the child's archetype is FEATURE",
		"POST", "/work/alpha-1/children", f.admin, map[string]any{"archetype": "TASK", "parent": "x"})
	f.refused(400, "project is decided by the path: the parent is the entity it names, and the child's archetype is FEATURE",
		"POST", "/work/alpha-1/children", f.admin, map[string]any{"project": "x"})

	// A frozen epic takes no new pieces.
	f.set(f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil)), "status", "REFINED")
	epicID := f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil))
	f.refused(409, "The scope of epic "+f.name(epicID)+" is frozen: it is REFINED, and scope is editable only at REPORTED. Move the epic back to REPORTED to reopen its scope.",
		"POST", "/work/alpha-1/children", f.admin, map[string]any{"title": "x"})
	f.set(epicID, "status", "DONE")
	f.refused(409, "The scope of epic "+f.name(epicID)+" is frozen for good: DONE is final and has no exits — a follow-up is a new ticket or epic, which may refer to the done one.",
		"POST", "/work/alpha-1/children", f.admin, map[string]any{"title": "x"})

	// A title with nothing a slug keeps is named after the id.
	tk := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "!!!", "project": "alpha", "ticketType": "BUG", "impetus": "i"})
	if !strings.HasPrefix(str(tk, "slug"), "ticket-") {
		t.Fatalf("slug: %v", tk["slug"])
	}
	// Needs at create are written.
	e := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Waits", "project": "alpha",
		"needs": []any{map[string]any{"item": "alpha-2", "status": "VERIFIED"}}})
	got := f.must(200, "GET", "/work/"+f.idOf(e), f.admin, nil)
	if got["unmetNeeds"] != 1.0 || str(got["needs"].([]any)[0].(map[string]any), "qualifiedId") != "alpha-2" {
		t.Fatalf("needs: %v", got["needs"])
	}
}

func TestPatch(t *testing.T) {
	f := setup(t)
	epic := f.epic("alpha", "Epic")
	eid := f.idOf(epic)
	tk := f.ticket("alpha", "Ticket")
	tid := f.idOf(tk)
	f.epic("beta", "Elsewhere")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")

	f.refused(400, "a merge patch must be a JSON object", "PATCH", "/work/alpha-2", f.admin, "[]")
	f.refused(400, "a merge patch must name at least one property", "PATCH", "/work/alpha-2", f.admin, map[string]any{})
	f.refused(403, "An agent may write only the entities of its own project.", "PATCH", "/work/beta-1", agent, map[string]any{"title": "x"})
	f.refused(400, "status is not written by a patch: it is a lifecycle move — POST /projects/api/work/{qualifiedId}/status; "+
		"slug is server-owned and never written; unknown property: color; a TICKET has no implemented at; title cannot be cleared; "+
		"priority must be an integer, or null for 0; inspiredBy must be an idea id, or null to clear it",
		"PATCH", "/work/alpha-2", f.admin, `{"status":"DONE","slug":"x","color":1,"implementedAt":"2026-01-01T00:00:00Z","title":null,"priority":1.5,"inspiredBy":" "}`)
	f.refused(400, "Unknown ticket type: SPIKE", "PATCH", "/work/alpha-2", f.admin, map[string]any{"ticketType": "SPIKE"})
	f.refused(400, "title is required", "PATCH", "/work/alpha-2", f.admin, map[string]any{"title": " "})

	// A write: the row as written, with needs; EntityAssigned for the claim.
	f.env.Bus.Reset()
	got := f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"title": "Renamed", "assignee": "someone", "priority": 4,
		"tags": []string{"CONDITION"}, "acceptanceCriteria": []string{"It works."}, "description": "More."})
	if str(got, "title") != "Renamed" || str(got, "slug") != "ticket" || got["priority"] != 4.0 || got["unmetNeeds"] != 0.0 ||
		str(got, "assignee") != "someone" || fmt.Sprint(got["acceptanceCriteria"]) != "[It works.]" || got["statusBefore"] != nil {
		t.Fatalf("patched: %v", got)
	}
	if names := f.env.Bus.Names(); len(names) != 1 || names[0] != "EntityAssigned" {
		t.Fatalf("events: %v", names)
	}
	// Unassigning clears; null priority writes 0.
	got = f.must(200, "PATCH", "/work/alpha-2"+overwrite, f.admin, map[string]any{"assignee": nil, "priority": nil, "description": nil})
	if got["assignee"] != nil || got["priority"] != 0.0 || got["description"] != nil {
		t.Fatalf("cleared: %v", got)
	}

	// An item is taken from its holder only on purpose (takeover_test.go).
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"assignee": "holder"})
	pa := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-ada"}, "qits:agent")
	f.refused(409, heldRefusal("alpha-2", "holder"), "PATCH", "/work/alpha-2", pa, map[string]any{"assignee": "ada"})
	f.must(200, "PATCH", "/work/alpha-2"+overwrite, f.admin, map[string]any{"assignee": "ada"})
	f.must(200, "PATCH", "/work/alpha-2", pa, map[string]any{"assignee": "ada"})

	// Criteria freeze from READY_FOR_DEV on.
	f.set(tid, "status", "READY_FOR_DEV")
	f.refused(409, "The acceptance criteria of ticket "+f.name(tid)+" are frozen: it is READY_FOR_DEV, and what a person scheduled is not changed underneath them. Move it back to REFINED (unschedule it) to change them.",
		"PATCH", "/work/alpha-2", f.admin, map[string]any{"acceptanceCriteria": []string{"Other."}})
	f.set(tid, "status", "IMPLEMENTING")
	f.refused(409, "The acceptance criteria of ticket "+f.name(tid)+" are frozen: it is IMPLEMENTING, and what a person scheduled is not changed underneath them: they are frozen from READY_FOR_DEV on.",
		"PATCH", "/work/alpha-2", f.admin, map[string]any{"acceptanceCriteria": []string{"Other."}})
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	f.set(tid, "status", "DONE")
	f.refused(409, "The priority of ticket "+f.name(tid)+" is not written: it is DONE, and closed work takes no part in an order",
		"PATCH", "/work/alpha-2", f.admin, map[string]any{"priority": 2})

	// Needs: refusals with the cycle, a needs-only write.
	f.refused(400, "needs[0].item alpha-1 is this item itself", "PATCH", "/work/alpha-1", f.admin,
		map[string]any{"needs": []any{map[string]any{"item": "alpha-1", "status": "DONE"}}})
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"needs": []any{map[string]any{"item": "alpha-2", "status": "DONE"}}})
	f.refused(400, "needs would close a cycle: alpha-2 → alpha-1 → alpha-2", "PATCH", "/work/alpha-2", f.admin,
		map[string]any{"needs": []any{map[string]any{"item": "alpha-1", "status": "DONE"}}})
	e := f.must(200, "GET", "/work/alpha-1", f.admin, nil)
	if e["unmetNeeds"] != 0.0 || e["needs"].([]any)[0].(map[string]any)["met"] != true {
		t.Fatalf("needs: %v", e["needs"])
	}

	// The epic's scope freezes; its pieces' markers move only while it is built.
	feat := f.child("alpha-1", "Part", nil)
	fid := f.idOf(feat)
	task := f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	tq := str(task, "qualifiedId")
	f.refused(404, "Repository not found: ghost", "PATCH", "/work/"+tq, f.admin, map[string]any{"repositoryId": "ghost"})
	f.refused(400, "Repository "+f.repoB+" is not in this entity's project", "PATCH", "/work/"+tq, f.admin, map[string]any{"repositoryId": f.repoB})
	f.refused(409, "Task markers move only while an epic is READY_FOR_DEV or IMPLEMENTING (being implemented): epic "+f.name(eid)+" is REPORTED.",
		"PATCH", "/work/"+tq, f.admin, map[string]any{"implementingAt": "2026-12-01T10:00:00Z"})
	f.set(eid, "status", "REFINED")
	f.refused(409, "Task markers move only while an epic is READY_FOR_DEV or IMPLEMENTING (being implemented): epic "+f.name(eid)+" is REFINED. A REFINED epic waits for a person to schedule it (READY_FOR_DEV) first.",
		"PATCH", "/work/"+tq, f.admin, map[string]any{"implementingAt": "2026-12-01T10:00:00Z"})
	f.refused(409, "The scope of epic "+f.name(eid)+" is frozen: it is REFINED, and scope is editable only at REPORTED. Move the epic back to REPORTED to reopen its scope.",
		"PATCH", "/work/"+tq, f.admin, map[string]any{"title": "New"})
	f.refused(400, "implementingAt must be an ISO-8601 instant: soon", "PATCH", "/work/"+tq, f.admin, map[string]any{"implementingAt": "soon"})
	// Tags are not scope.
	f.must(200, "PATCH", "/work/"+tq, f.admin, map[string]any{"tags": []string{"CONDITION"}})
	// Nor is who holds the epic: an agent takes it and hands it back at any status (qits-4861).
	for _, status := range []string{"REFINED", "READY_FOR_DEV", "IMPLEMENTING", "VERIFYING"} {
		f.set(eid, "status", status)
		f.env.Bus.Reset()
		got = f.must(200, "PATCH", "/work/"+eid, agent, map[string]any{"assignee": "adhoc-one"})
		if str(got, "assignee") != "adhoc-one" || str(got, "status") != status {
			t.Fatalf("epic taken at %s: %v", status, got)
		}
		if names := f.env.Bus.Names(); len(names) != 1 || names[0] != "EntityAssigned" {
			t.Fatalf("events at %s: %v", status, names)
		}
		if got = f.must(200, "PATCH", "/work/"+eid+overwrite, agent, map[string]any{"assignee": nil}); got["assignee"] != nil {
			t.Fatalf("epic handed back at %s: %v", status, got)
		}
		// The assignee carries no scope past the freeze with it.
		f.refused(409, "The scope of epic "+f.name(eid)+" is frozen: it is "+status+", and scope is editable only at REPORTED. Move the epic back to REPORTED to reopen its scope.",
			"PATCH", "/work/"+eid, agent, map[string]any{"assignee": "adhoc-one", "title": "New"})
	}

	f.set(eid, "status", "READY_FOR_DEV")
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"needs": []any{map[string]any{"item": str(feat, "qualifiedId"), "status": "IMPLEMENTING"}}})
	f.env.Bus.Reset()
	got = f.must(200, "PATCH", "/work/"+tq, f.admin, map[string]any{"implementingAt": "2026-12-01T10:00:00Z"})
	if str(got, "status") != "IMPLEMENTING" || str(got, "implementingAt") != "2026-12-01T10:00:00Z" {
		t.Fatalf("task: %v", got)
	}
	if s := str(f.must(200, "GET", "/work/"+fid, f.admin, nil), "status"); s != "IMPLEMENTING" {
		t.Fatalf("feature: %s", s)
	}
	if s := str(f.must(200, "GET", "/work/"+eid, f.admin, nil), "status"); s != "IMPLEMENTING" {
		t.Fatalf("epic: %s", s)
	}
	// The task and its feature in one batch; the epic through its own status move.
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityTransitioned,WorkNeedMet,EntityTransitioned" {
		t.Fatalf("events: %v", names)
	}
	var moved struct{ Entities []map[string]any }
	raw, _ := json.Marshal(f.env.Bus.Events[0].Payload)
	_ = json.Unmarshal(raw, &moved)
	if len(moved.Entities) != 2 || moved.Entities[1]["parentQualifiedId"] != "alpha-1" {
		t.Fatalf("moved: %v", moved.Entities)
	}
	raw, _ = json.Marshal(f.env.Bus.Events[2].Payload)
	moved.Entities = nil
	_ = json.Unmarshal(raw, &moved)
	if len(moved.Entities) != 1 || moved.Entities[0]["statusBefore"] != "READY_FOR_DEV" || moved.Entities[0]["status"] != "IMPLEMENTING" {
		t.Fatalf("epic moved: %v", moved.Entities)
	}
	var met map[string]any
	raw, _ = json.Marshal(f.env.Bus.Events[1].Payload)
	_ = json.Unmarshal(raw, &met)
	if met["qualifiedId"] != "alpha-2" || met["allMet"] != true || met["neededStatus"] != "IMPLEMENTING" {
		t.Fatalf("met: %v", met)
	}
	got = f.must(200, "PATCH", "/work/"+tq, f.admin, map[string]any{"implementedAt": "2026-12-02T10:00:00Z"})
	if str(got, "status") != "IMPLEMENTED" {
		t.Fatalf("implemented: %v", got)
	}
	got = f.must(200, "PATCH", "/work/"+tq, f.admin, map[string]any{"implementedAt": nil})
	if str(got, "status") != "IMPLEMENTING" || got["implementedAt"] != nil {
		t.Fatalf("unmarked: %v", got)
	}
	f.set(f.idOf(task), "status", "DROPPED")
	f.refused(409, "Task "+f.name(f.idOf(task))+" is DROPPED: it was decided against, so it takes no marker. Reopen it first if the work is to be done after all.",
		"PATCH", "/work/"+tq, f.admin, map[string]any{"implementedAt": "2026-12-02T10:00:00Z"})

	// Issues: the desk or a person edits them.
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	iq := str(issue, "qualifiedId")
	f.refused(403, "Only the delivery desk or a person edits an issue.", "PATCH", "/work/"+iq, agent, map[string]any{"title": "x"})
	desk = f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk", "qits:agent")
	f.refused(400, "priority is not a property of an issue", "PATCH", "/work/"+iq, desk, map[string]any{"priority": 1})
	f.refused(400, "a ISSUE requires description, and none was given", "PATCH", "/work/"+iq, desk, map[string]any{"description": nil})
	f.must(200, "PATCH", "/work/"+iq, desk, map[string]any{"relatedTo": "alpha-2"})
}

func TestDelete(t *testing.T) {
	f := setup(t)
	epic := f.epic("alpha", "Epic")
	eid := f.idOf(epic)
	f1 := f.child("alpha-1", "One", nil)
	f2 := f.child("alpha-1", "Two", nil)
	f3 := f.child("alpha-1", "Three", nil)
	task := f.child(str(f1, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	q := store.New(f.env.Deps.DB)
	if err := q.InsertComment(context.Background(), store.InsertCommentParams{ID: "c1", EntityID: f.idOf(task), Body: "hi", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})

	f.refused(409, "An issue is not deleted: move it to OBSOLETE through POST /projects/api/work/{qualifiedId}/status.", "DELETE", "/work/"+f.idOf(issue), f.admin, nil)
	f.refused(403, "Deleting an epic is qits:admin alone: deleting is on no agent's surface.", "DELETE", "/work/alpha-1", agent, nil)
	f.set(eid, "status", "REFINED")
	f.refused(409, "The scope of epic "+f.name(eid)+" is frozen: it is REFINED, and scope is editable only at REPORTED. Move the epic back to REPORTED to reopen its scope.",
		"DELETE", "/work/"+f.idOf(f1), agent, nil)
	f.set(eid, "status", "REPORTED")

	taskID, f2ID := f.idOf(task), f.idOf(f2)
	if out := f.must(200, "DELETE", "/work/"+f.idOf(f1), agent, nil); out["success"] != true {
		t.Fatalf("delete: %v", out)
	}
	f.refused(404, "Entity not found: "+taskID, "GET", "/work/"+taskID, f.admin, nil)
	if p := f.must(200, "GET", "/work/"+f.idOf(f3), f.admin, nil)["position"]; p != 1.0 {
		t.Fatalf("later sibling moved to %v", p)
	}
	if p := f.must(200, "GET", "/work/"+f.idOf(f2), f.admin, nil)["position"]; p != 0.0 {
		t.Fatalf("sibling moved to %v", p)
	}
	audit, err := q.ListAuditOfRoot(context.Background(), eid)
	if err != nil {
		t.Fatal(err)
	}
	var ops []string
	for _, a := range audit {
		ops = append(ops, a.EntityType+" "+a.Operation)
	}
	if got := strings.Join(ops, ","); !strings.Contains(got, "FEATURE DELETE,TASK DELETE,COMMENT DELETE") {
		t.Fatalf("audit: %s", got)
	}
	// The epic, with its subtree, goes too.
	f.must(200, "DELETE", "/work/alpha-1", f.admin, nil)
	f.refused(404, "Entity not found: "+f2ID, "GET", "/work/"+f2ID, f.admin, nil)
}

func TestPriority(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "One")
	f.ticket("alpha", "Two")
	f.ticket("alpha", "Three")
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"priority": 5})
	out := f.must(200, "PUT", "/work/alpha-3/priority", f.admin, map[string]any{"above": "alpha-2"})
	if got := fmt.Sprint(out["items"]); got != "[map[priority:6 qualifiedId:alpha-3]]" {
		t.Fatalf("items: %s", got)
	}
	out = f.must(200, "PUT", "/work/alpha-1/priority", f.admin, map[string]any{"below": "alpha-2"})
	if got := fmt.Sprint(out["items"]); got != "[map[priority:3 qualifiedId:alpha-3] map[priority:2 qualifiedId:alpha-2] map[priority:1 qualifiedId:alpha-1]]" {
		t.Fatalf("items: %s", got)
	}
	f.refused(400, `a reprioritize names exactly one anchor: {"above": <id>} or {"below": <id>}`, "PUT", "/work/alpha-1/priority", f.admin, map[string]any{})
	f.refused(400, "The anchor names no entity: alpha-9", "PUT", "/work/alpha-1/priority", f.admin, map[string]any{"above": " alpha-9 "})
	f.refused(400, "The anchor is the item itself: an item is not moved relative to itself", "PUT", "/work/alpha-1/priority", f.admin, map[string]any{"above": "alpha-1"})
	f.epic("beta", "B")
	a1 := f.idOf(f.must(200, "GET", "/work/alpha-1", f.admin, nil))
	b1 := f.idOf(f.must(200, "GET", "/work/beta-1", f.admin, nil))
	f.refused(400, "The anchor "+f.name(b1)+" is not a reorderable sibling of "+f.name(a1)+": it must hang under the same parent (or be a root of the same project, not an issue) and be neither DONE nor DROPPED",
		"PUT", "/work/alpha-1/priority", f.admin, map[string]any{"above": "beta-1"})
	f.set(a1, "status", "DROPPED")
	f.refused(409, "The priority of ticket "+f.name(a1)+" is not written: it is DROPPED, and closed work takes no part in an order",
		"PUT", "/work/alpha-1/priority", f.admin, map[string]any{"above": "alpha-2"})
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	f.refused(400, "Issue "+f.name(f.idOf(issue))+" takes no part in an order: issues are not ranked among the project's roots",
		"PUT", "/work/"+f.idOf(issue)+"/priority", f.admin, map[string]any{"above": "alpha-2"})
	f.refused(400, `a reprioritize must be a JSON object: {"above": <id>} or {"below": <id>}`, "PUT", "/work/alpha-2/priority", f.admin, "[")

	// Children rank among their siblings.
	f.epic("alpha", "E")
	f.child("alpha-5", "F1", nil)
	f.child("alpha-5", "F2", nil)
	out = f.must(200, "PUT", "/work/alpha-7/priority", f.admin, map[string]any{"above": "alpha-6"})
	if got := fmt.Sprint(out["items"]); got != "[map[priority:1 qualifiedId:alpha-7]]" {
		t.Fatalf("children: %s", got)
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Epic")                               // 1
	f.ticket("alpha", "Bug")                              // 2
	f.child("alpha-1", "Feature", nil)                    // 3
	f.must(201, "POST", "/work", f.admin, map[string]any{ // 4
		"archetype": "TICKET", "title": "Improve", "project": "alpha", "ticketType": "IMPROVEMENT", "impetus": "i",
		"description": "# Head\n\nThe **first** paragraph with a [link](http://x) and `code_span`.\n\nSecond.", "assignee": "ada",
		"tags": []string{"CONDITION"}})
	f.must(200, "PATCH", "/work/alpha-4", f.admin, map[string]any{"priority": 9, "errorIssue": strings.Repeat("b", 32)})

	list := func(query string) []map[string]any {
		t.Helper()
		out := f.must(200, "GET", "/projects/alpha/work"+query, f.admin, nil)
		var rows []map[string]any
		for _, r := range out["entities"].([]any) {
			rows = append(rows, r.(map[string]any))
		}
		return rows
	}
	ids := func(rows []map[string]any) string {
		var out []string
		for _, r := range rows {
			out = append(out, str(r, "qualifiedId"))
		}
		return strings.Join(out, ",")
	}
	all := list("")
	if got := ids(all); got != "alpha-1,alpha-3,alpha-2,alpha-4" {
		t.Fatalf("tree order: %s", got)
	}
	if str(all[3], "excerpt") != "The first paragraph with a link and code_span." || all[1]["excerpt"] != nil || all[0]["needs"] == nil {
		t.Fatalf("rows: %v", all)
	}
	code, raw := f.env.Call(t, "GET", api+"/projects/p-alpha/work", f.admin, nil)
	var env struct{ Entities []json.RawMessage }
	_ = json.Unmarshal(raw, &env)
	want := "archetype projectSlug number qualifiedId title excerpt slug status statusBefore ticketType impetus assignee assigneeType assigneeId createdBy supersededBy supersededByQualifiedId parentQualifiedId outcome repositoryId repositoryName implementedAt implementingAt position priority createdAt updatedAt changedBy blocked tags needs unmetNeeds"
	if got := strings.Join(keys(env.Entities[0]), " "); code != 200 || got != want {
		t.Fatalf("keys:\n%s\n%s", got, want)
	}

	for q, want := range map[string]string{
		"?archetype=ticket":                      "alpha-2,alpha-4",
		"?status=reported&archetype=FEATURE":     "alpha-3",
		"?parent=alpha-1":                        "alpha-3",
		"?tag=condition":                         "alpha-4",
		"?assignee=%20ada%20":                    "alpha-4",
		"?unassigned=true":                       "alpha-1,alpha-2",
		"?active=true&archetype=EPIC":            "alpha-1",
		"?order=priority":                        "alpha-2,alpha-4,alpha-1,alpha-3",
		"?order=priority&limit=1":                "alpha-2",
		"?errorIssue=" + strings.Repeat("b", 32): "alpha-4",
		"?outcome=duplicate":                     "",
		"?supersededBy=alpha-2":                  "",
	} {
		if got := ids(list(q)); got != want {
			t.Errorf("%s: %s, want %s", q, got, want)
		}
	}
	for q, msg := range map[string]string{
		"?errorIssue=x":               "errorIssue must be an error issue's fingerprint, 32 lower-case hex digits: x",
		"?assignee=%20":               "assignee must not be blank",
		"?unassigned=false":           "unassigned must be true",
		"?assignee=a&unassigned=true": "assignee and unassigned exclude each other",
		"?active=yes":                 "active must be true",
		"?order=age":                  "order must be priority",
		"?limit=0":                    "limit must be an integer from 1 to 200",
		"?tag=hot":                    "Unknown tag: hot — one of RESERVED_FOR_HUMAN, CONDITION",
		"?archetype=saga":             "Unknown archetype: saga",
		"?status=open&archetype=EPIC": "Unknown status: open",
		"?status=later":               "Unknown status: later",
		"?outcome=meh":                "Unknown outcome: meh — one of DUPLICATE, RESOLVED_ELSEWHERE, SUPERSEDED, OBSOLETE, INVALID, WONT_DO",
	} {
		f.refused(400, msg, "GET", "/projects/alpha/work"+q, f.admin, nil)
	}
	f.refused(404, "Project not found: nope", "GET", "/projects/nope/work", f.admin, nil)
	f.refused(404, "Entity not found: alpha-99", "GET", "/projects/alpha/work?parent=alpha-99", f.admin, nil)
	f.refused(404, "Entity not found: alpha-99", "GET", "/projects/alpha/work?supersededBy=alpha-99", f.admin, nil)
	if rows := list("?archetype=TASK"); rows != nil {
		t.Fatalf("no tasks: %v", rows)
	}

	// Briefs: in the order named, the project's only.
	out := f.must(200, "GET", "/projects/alpha/work/briefs?id=ALPHA-4,alpha-2&id=alpha-04&id=beta-1&id=junk&id=alpha-77", f.admin, nil)
	briefs := out["briefs"].([]any)
	if len(briefs) != 2 || str(briefs[0].(map[string]any), "qualifiedId") != "alpha-4" || str(briefs[1].(map[string]any), "title") != "Bug" {
		t.Fatalf("briefs: %v", briefs)
	}
	if out := f.must(200, "GET", "/projects/alpha/work/briefs", f.admin, nil); fmt.Sprint(out["briefs"]) != "[]" {
		t.Fatalf("no ids: %v", out)
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = fmt.Sprintf("alpha-%d", i)
	}
	f.refused(400, "Too many ids: 201 — at most 200 per request", "GET", "/projects/alpha/work/briefs?id="+strings.Join(many, ","), f.admin, nil)
	f.refused(404, "Project not found: nope", "GET", "/projects/nope/work/briefs?id=x-1", f.admin, nil)
}

func TestArchetypes(t *testing.T) {
	f := setup(t)
	out := f.must(200, "GET", "/work/archetypes", f.admin, nil)
	if len(out) == 0 {
		t.Fatal("empty registry")
	}
	s := f.must(200, "GET", "/work/archetypes/%20ticket%20/schemas/CREATE", f.admin, nil)
	if s["title"] != "TICKET create" {
		t.Fatalf("schema: %v", s["title"])
	}
	f.refused(404, "No such archetype: saga", "GET", "/work/archetypes/saga/schemas/create", f.admin, nil)
	f.refused(404, "No schema for door read: it is create, update or transition", "GET", "/work/archetypes/EPIC/schemas/read", f.admin, nil)
}

// A 404 that says the work item is not there has a code beside its message (qits-4385); a 404 of
// anything else, such as its comment or a path that is no route, does not have that code.
func TestAMissingEntityIsNamedByItsCode(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "A ticket")
	gone := ids.New().String()
	for _, tc := range []struct{ method, path, named string }{
		{"GET", "/work/alpha-99", "alpha-99"},
		{"GET", "/work/" + gone, gone},
		{"GET", "/work/alpha-99/children", "alpha-99"},
		{"DELETE", "/work/alpha-99", "alpha-99"},
	} {
		code, raw := f.env.Call(t, tc.method, api+tc.path, f.admin, nil)
		if want := `{"message":"Entity not found: ` + tc.named + `","code":"NO_SUCH_ENTITY"}`; code != 404 || strings.TrimSpace(string(raw)) != want {
			t.Errorf("%s %s = %d %s, want 404 %s", tc.method, tc.path, code, raw, want)
		}
	}
	for _, path := range []string{"/work/alpha-1/comments/" + gone, "/work/alpha-1/no/such/route"} {
		if code, raw := f.env.Call(t, "DELETE", api+path, f.admin, nil); code/100 != 4 || strings.Contains(string(raw), "NO_SUCH_ENTITY") {
			t.Errorf("DELETE %s = %d %s, want no NO_SUCH_ENTITY", path, code, raw)
		}
	}
}
