package refinement_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

var bg = context.Background()

type fixture struct {
	t      *testing.T
	env    *testkit.Env
	q      *store.Queries
	gh     *testkit.Githost
	agents *testkit.Workspaces
	admin  string
	n      map[string]int64
}

// setup runs the service with two projects: alpha (slug alpha, wrapper
// alpha-alpha) and beta (no wrapper), beside the platform's, qits, whose desk
// the rooms of all are with.
func setup(t *testing.T, configure ...func(*app.Deps)) *fixture {
	t.Helper()
	f := &fixture{t: t, gh: &testkit.Githost{}, agents: &testkit.Workspaces{}, n: map[string]int64{}}
	f.env = testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = f.gh
		d.Workspaces = f.agents
		for _, c := range configure {
			c(d)
		}
	})
	f.q = store.New(f.env.Deps.DB)
	for _, p := range []string{"alpha", "beta", "qits"} {
		if err := f.q.InsertProject(bg, store.InsertProjectParams{ID: "p-" + p, Name: p, Slug: p}); err != nil {
			t.Fatal(err)
		}
	}
	wrapper := "alpha-alpha"
	f.gh.Repos = []githost.Repository{{ID: "r-wrap", ProjectSlug: "alpha", Name: &wrapper}}
	f.admin = f.env.Idp.Person(t, "qits:admin")
	return f
}

// item writes a work item of project with status; its id is the slug and the
// qualified id <slug of project>-<number>.
func (f *fixture) item(project, archetype, id, status string) string {
	f.t.Helper()
	f.n[project]++
	var kind, impetus *string
	if archetype == "TICKET" {
		kind, impetus = ptr("BUG"), ptr("it broke")
	}
	if err := f.q.InsertEntity(bg, store.InsertEntityParams{TicketType: kind, Impetus: impetus, ID: id, ProjectID: "p-" + project, Archetype: archetype, Number: f.n[project],
		Title: "title " + id, Slug: id, SlugScope: "p-" + project, Status: status, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		f.t.Fatal(err)
	}
	return fmt.Sprintf("%s-%d", project, f.n[project])
}

func (f *fixture) call(method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return code, out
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

func (f *fixture) refused(want int, message, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if code != want || out["message"] != message {
		f.t.Fatalf("%s %s: want %d %q, got %d %s", method, path, want, message, code, raw)
	}
	return out
}

// open opens the item's room as admin; the room.
func (f *fixture) open(qid string) map[string]any {
	f.t.Helper()
	return f.must(200, "POST", "/work/"+qid+"/refinement", f.admin, nil)["refinement"].(map[string]any)
}

func ptr(s string) *string { return &s }

func roomID(room map[string]any) string { return fmt.Sprint(int64(room["id"].(float64))) }

// events waits up to five seconds for n RefinementRoomChanged events and
// answers those there are.
func (f *fixture) events(n int) []map[string]any {
	f.t.Helper()
	var out []map[string]any
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		out = nil
		for _, e := range f.env.Bus.Snapshot() {
			if e.Name == "RefinementRoomChanged" {
				raw, _ := json.Marshal(e.Payload)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				out = append(out, m)
			}
		}
		if len(out) >= n {
			return out
		}
	}
	return out
}

// desired is the desired state of the platform's desk.
func (f *fixture) desired() string {
	f.t.Helper()
	var state string
	if err := f.env.Deps.DB.QueryRow(bg, "select desired from front_desk where project_id = 'p-qits'").Scan(&state); err != nil {
		f.t.Fatal(err)
	}
	return state
}

func TestOpenShowAndList(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "export-invoices", "REPORTED")
	room := f.open(qid)
	want := map[string]any{"id": 1.0, "qualifiedId": "alpha-1", "projectSlug": "alpha",
		"label": "refining-export-invoices", "runtimeStatus": "STARTING", "runtimeError": nil,
		"agentActivity": nil, "sessionId": nil, "commandId": nil}
	for k, v := range want {
		if room[k] != v {
			t.Errorf("%s: %v, want %v", k, room[k], v)
		}
	}
	if got := f.desired(); got != "RUNNING" {
		t.Error("an open room wants the desk", got)
	}
	if _, err := time.Parse(time.RFC3339Nano, room["createdAt"].(string)); err != nil {
		t.Fatal(err)
	}
	ev := f.events(1)
	if len(ev) != 1 || ev[0]["kind"] != "ROOM" || ev[0]["projectId"] != "alpha" || ev[0]["qualifiedId"] != qid ||
		ev[0]["workId"] != "export-invoices" || ev[0]["refinementId"] != 1.0 || ev[0]["eventId"] == "" {
		t.Fatal(ev)
	}

	again := f.open(qid)
	if again["id"] != 1.0 {
		t.Fatal("an open room is answered again", again)
	}
	if got := f.must(200, "GET", "/work/"+qid+"/refinement", f.admin, nil)["refinement"].(map[string]any); got["id"] != 1.0 {
		t.Fatal(got)
	}
	other := f.item("alpha", "TICKET", "other", "REPORTED")
	if got := f.must(200, "GET", "/work/"+other+"/refinement", f.admin, nil); got["refinement"] != nil {
		t.Fatal("an item without a room", got)
	}
	f.refused(404, "Entity not found: alpha-9", "GET", "/work/alpha-9/refinement", f.admin, nil)
	f.refused(404, "Entity not found: alpha-9", "POST", "/work/alpha-9/refinement", f.admin, nil)

	if got := f.must(200, "GET", "/refinements/1", f.admin, nil)["refinement"].(map[string]any); got["label"] != "refining-export-invoices" {
		t.Fatal(got)
	}
	f.refused(404, "No refinement 99", "GET", "/refinements/99", f.admin, nil)
	f.refused(404, "Entity not found: r-1", "GET", "/refinements/r-1", f.admin, nil)
	f.refused(404, "No refinement 99", "GET", "/refinements/99/events", f.admin, nil)

	list := f.must(200, "GET", "/projects/p-alpha/refinements", f.admin, nil)["refinements"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != 1.0 {
		t.Fatal(list)
	}
	f.refused(404, "Project not found: nowhere", "GET", "/projects/nowhere/refinements", f.admin, nil)
}

// A room's routes take its work item as well as the room's own id, and check
// the caller the same way.
func TestARoomNamedByItsItem(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "export-invoices", "REPORTED")
	empty := f.item("alpha", "TICKET", "no-room", "REPORTED")
	f.must(200, "POST", "/work/"+qid+"/refinement", f.admin, nil)
	named := []string{"1", qid, "export-invoices"}
	for _, room := range named {
		got := f.must(200, "GET", "/refinements/"+room, f.admin, nil)["refinement"].(map[string]any)
		if got["id"] != 1.0 || got["qualifiedId"] != qid || got["projectSlug"] != "alpha" || got["repositoryName"] != "alpha-alpha" {
			t.Fatal(room, got)
		}
		f.must(200, "PUT", "/refinements/"+room+"/prompt-draft", f.admin, map[string]any{"content": "{}"})
		f.must(200, "GET", "/refinements/"+room+"/designs", f.admin, nil)
	}
	f.refused(404, "Entity not found: alpha-9", "GET", "/refinements/alpha-9", f.admin, nil)
	f.refused(404, "No refinement is open for "+empty, "GET", "/refinements/"+empty+"/designs", f.admin, nil)

	bound := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha", "entity": "no-room"}, "qits:agent")
	stranger := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-desk", "project": "p-beta"}, "qits:desk")
	for _, room := range named {
		f.refused(403, "This credential is bound to entity no-room and may not reach the refinement of entity export-invoices.",
			"GET", "/refinements/"+room, bound, nil)
		f.refused(403, "The delivery desk may write only the entities of its own project.",
			"POST", "/refinements/"+room+"/discard", stranger, nil)
	}
	f.must(200, "POST", "/refinements/"+qid+"/discard", f.admin, nil)
	f.refused(404, "No refinement is open for "+qid, "GET", "/refinements/"+qid, f.admin, nil)
}

// One call opens a room and asks for its session, as open and ensure-container do.
func TestOpenWithItsSession(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "export-invoices", "REPORTED")
	got := f.must(200, "POST", "/work/"+qid+"/refinement?ensureSession=true", f.admin, nil)
	if room, _ := got["refinement"].(map[string]any); room["id"] != 1.0 || room["runtimeStatus"] != "STARTING" || got["technicalProcessId"] == nil {
		t.Fatal(got)
	}
	if got := f.must(200, "POST", "/work/"+qid+"/refinement", f.admin, nil); len(got) != 1 {
		t.Fatal("only the room", got)
	}
	f.refused(404, "Entity not found: alpha-9", "POST", "/work/alpha-9/refinement?ensureSession=true", f.admin, nil)
}

func TestOpenRefusals(t *testing.T) {
	f := setup(t)
	feature := f.item("alpha", "FEATURE", "a-feature", "REPORTED")
	f.refused(409, "A feature runs no phase of its own, so it is not refined on its own — only an epic or a ticket opens a"+
		" refinement. Refine the epic it belongs to.", "POST", "/work/"+feature+"/refinement", f.admin, nil)
	refined := f.item("alpha", "TICKET", "refined", "REFINED")
	f.refused(409, "Ticket "+refined+" is REFINED — only a REPORTED ticket can be refined. Move it back to REPORTED to reopen its scope.",
		"POST", "/work/"+refined+"/refinement", f.admin, nil)
	done := f.item("alpha", "EPIC", "done", "DONE")
	f.refused(409, "Epic "+done+" is DONE — only a REPORTED epic can be refined. DONE is final and has no exits — a follow-up is a"+
		" new ticket or epic, which may refer to the done one.", "POST", "/work/"+done+"/refinement", f.admin, nil)

	busy := f.item("alpha", "TICKET", "busy", "REPORTED")
	active, obsolete, branch, workID, elsewhere := "ACTIVE", "OBSOLETE", "ticket/alpha-4", "busy", "other"
	f.agents.Agents = []workspaces.Agent{{AgentID: "old", Item: workID, State: &obsolete},
		{AgentID: "far", Item: elsewhere, State: &active}}
	f.open(busy) // an agent no longer active, or of another item, refuses nothing
	f.must(200, "POST", "/refinements/1/discard", f.admin, nil)
	f.agents.Agents = append(f.agents.Agents, workspaces.Agent{AgentID: "a-1", Item: workID, WrapperBranch: &branch, State: &active})
	f.refused(409, "Ticket "+busy+" has an agent of its own working it (a-1, on ticket/alpha-4), so a refinement room will not be"+
		" opened beside it — two authors on one draft would overwrite each other. Let that run finish, or discard the agent,"+
		" then refine.", "POST", "/work/"+busy+"/refinement", f.admin, nil)
	f.agents.Agents[2].WrapperBranch = nil
	f.refused(409, "Ticket "+busy+" has an agent of its own working it (a-1, on null), so a refinement room will not be"+
		" opened beside it — two authors on one draft would overwrite each other. Let that run finish, or discard the agent,"+
		" then refine.", "POST", "/work/"+busy+"/refinement", f.admin, nil)
	f.agents.Nameless = true // whose agent it is, is not known: no room is opened
	f.refused(500, "Internal Server Error", "POST", "/work/"+busy+"/refinement", f.admin, nil)

	far := f.item("beta", "TICKET", "far", "REPORTED")
	// The githost lists nothing for beta: that says nothing about its wrapper.
	f.refused(500, "Internal Server Error", "POST", "/work/"+far+"/refinement", f.admin, nil)
	api := "api"
	f.gh.Repos = append(f.gh.Repos, githost.Repository{ID: "r-api", ProjectSlug: "beta", Name: &api})
	f.refused(409, "Project beta has no wrapper repository (beta-beta), so there is nothing to refine against.",
		"POST", "/work/"+far+"/refinement", f.admin, nil)
	f.gh.Err = errors.New("githost down")
	f.refused(500, "Internal Server Error", "POST", "/work/"+far+"/refinement", f.admin, nil)
}

// An unreadable qits-workspaces is not an absent agent: no room opens beside one that may be running.
func TestOpenRefusedWhenTheAgentsCannotBeRead(t *testing.T) {
	f := setup(t)
	busy := f.item("alpha", "TICKET", "busy", "REPORTED")
	active := "ACTIVE"
	f.agents.Agents = []workspaces.Agent{{AgentID: "a-1", Item: "busy", State: &active}}
	f.agents.AgentsErr = errors.New("qits-workspaces is down")
	down := "The agents of ticket " + busy + " could not be read from qits-workspaces, so it is not known whether one works it;" +
		" no refinement room was opened. Try again."
	f.refused(503, down, "POST", "/work/"+busy+"/refinement", f.admin, nil)

	quiet := f.item("alpha", "TICKET", "quiet", "REPORTED")
	f.agents.Agents = nil
	f.refused(503, strings.Replace(down, busy, quiet, 1), "POST", "/work/"+quiet+"/refinement", f.admin, nil)

	for _, qid := range []string{busy, quiet} {
		if shown := f.must(200, "GET", "/work/"+qid+"/refinement", f.admin, nil); shown["refinement"] != nil {
			t.Fatal("a room exists", shown)
		}
	}
	var rooms int
	if err := f.env.Deps.DB.QueryRow(context.Background(), "select count(*) from refinement").Scan(&rooms); err != nil || rooms != 0 {
		t.Fatal("a room was inserted", rooms, err)
	}

	f.agents.AgentsErr = nil // back up: the same press now meets the running agent
	f.agents.Agents = []workspaces.Agent{{AgentID: "a-1", Item: "busy", State: &active}}
	f.refused(409, "Ticket "+busy+" has an agent of its own working it (a-1, on null), so a refinement room will not be"+
		" opened beside it — two authors on one draft would overwrite each other. Let that run finish, or discard the agent,"+
		" then refine.", "POST", "/work/"+busy+"/refinement", f.admin, nil)
}

func TestTheCap(t *testing.T) {
	f := setup(t)
	var qids []string
	for i := range refinement.SessionsMax + 1 {
		qids = append(qids, f.item("alpha", "TICKET", fmt.Sprintf("t%d", i), "REPORTED"))
	}
	for _, qid := range qids[:refinement.SessionsMax] {
		f.open(qid)
	}
	full := "The platform already has 4 refinement rooms running (alpha-1, alpha-2, alpha-3, alpha-4), the most" +
		" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one."
	out := f.refused(409, full, "POST", "/work/"+qids[4]+"/refinement", f.admin, nil)
	if out["error"] != refinement.SessionsFull {
		t.Fatal(out)
	}
	if again := f.open(qids[0]); again["runtimeStatus"] != "STARTING" {
		t.Fatal("a wanted room is asked for again under a full cap", again)
	}

	if stopped := f.must(200, "POST", "/refinements/1/stop", f.admin, nil)["refinement"].(map[string]any); stopped["runtimeStatus"] != "STOPPED" ||
		f.desired() != "RUNNING" {
		t.Fatal("one stopped, the other rooms still want the desk", stopped, f.desired())
	}
	f.open(qids[4])
	// Room 1 is not wanted and four others are: its open answers it unasked, its ensure is refused.
	if quiet := f.open(qids[0]); quiet["runtimeStatus"] != "STOPPED" {
		t.Fatal(quiet)
	}
	f.refused(409, "The platform already has 4 refinement rooms running (alpha-2, alpha-3, alpha-4, alpha-5), the most"+
		" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one.", "POST", "/refinements/1/ensure", f.admin, nil)
	f.refused(409, "The platform already has 4 refinement rooms running (alpha-2, alpha-3, alpha-4, alpha-5), the most"+
		" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one.", "POST", "/refinements/1/ensure-container", f.admin, nil)

	// A room asked for longer ago than the idle window is not wanted,
	// unless the idle rule is off (zero or less).
	if _, err := f.env.Deps.DB.Exec(bg, "update refinement set last_demand_at = now() - interval '5 hours' where id = 2"); err != nil {
		t.Fatal(err)
	}
	f.env.Deps.Config.Desk.IdleTimeout = config.Never
	f.refused(409, "The platform already has 4 refinement rooms running (alpha-2, alpha-3, alpha-4, alpha-5), the most"+
		" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one.", "POST", "/refinements/1/ensure", f.admin, nil)
	f.env.Deps.Config.Desk.IdleTimeout = 0
	if got := f.must(200, "POST", "/refinements/1/ensure", f.admin, nil)["refinement"].(map[string]any); got["runtimeStatus"] != "STARTING" {
		t.Fatal(got)
	}
	// An item that lost its number is named by its id.
	if _, err := f.env.Deps.DB.Exec(bg, "update entity set number = 0 where id = 't2'"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "update project set slug = '' where id = 'p-alpha'"); err != nil {
		t.Fatal(err)
	}
	f.refused(409, "The platform already has 4 refinement rooms running (t0, t2, t3, t4), the most"+
		" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one.", "POST", "/refinements/2/ensure", f.admin, nil)
}

// The rooms of all projects share one workspace, so the cap counts them all (qits-5404).
func TestTheCapCountsTheRoomsOfAllProjects(t *testing.T) {
	f := setup(t)
	beta := "beta-beta"
	f.gh.Repos = append(f.gh.Repos, githost.Repository{ID: "r-beta", ProjectSlug: "beta", Name: &beta})
	for i, project := range []string{"alpha", "beta", "alpha", "beta"} {
		f.open(f.item(project, "TICKET", fmt.Sprintf("t%d", i), "REPORTED"))
	}
	for i, project := range []string{"alpha", "beta"} {
		qid := f.item(project, "TICKET", fmt.Sprintf("more%d", i), "REPORTED")
		out := f.refused(409, "The platform already has 4 refinement rooms running (alpha-1, beta-1, alpha-2, beta-2), the most"+
			" qits.projects.refinement-sessions-max allows. Stop one of them, then open this one.", "POST", "/work/"+qid+"/refinement", f.admin, nil)
		if out["error"] != refinement.SessionsFull {
			t.Fatal(out)
		}
	}
	// One of alpha stopped makes room for one of beta, and then not for itself.
	f.must(200, "POST", "/refinements/alpha-1/stop", f.admin, nil)
	f.open("beta-3")
	if quiet := f.open("alpha-1"); quiet["runtimeStatus"] != "STOPPED" {
		t.Fatal(quiet)
	}
	if code, _ := f.call("POST", "/refinements/alpha-1/ensure", f.admin, nil); code != 409 {
		t.Fatal(code)
	}
}

// Beyond the hour after its item is ready, a room whose agent went does not
// count towards the cap, though it is there (qits-5413).
func TestARoomWithoutAnAgentDoesNotCountTowardsTheCap(t *testing.T) {
	f := setup(t)
	var qids []string
	for i := range refinement.SessionsMax + 1 {
		qids = append(qids, f.item("alpha", "TICKET", fmt.Sprintf("t%d", i), "REPORTED"))
	}
	for _, qid := range qids[:refinement.SessionsMax] {
		f.open(qid)
	}
	set := func(query string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(bg, query); err != nil {
			t.Fatal(err)
		}
	}
	// Its agent works on past the hour: the room counts, however long ago it was asked for.
	set("update refinement set ready_since = now() - interval '2 hours', last_demand_at = now() - interval '9 hours'," +
		" session_state = 'RUNNING' where id = 1")
	if code, _ := f.call("POST", "/work/"+qids[4]+"/refinement", f.admin, nil); code != 409 {
		t.Fatal(code)
	}
	// Its agent stopped long ago, it does not, though the keeper did not forget its demand yet.
	set("update refinement set session_state = 'STOPPED' where id = 1")
	f.open(qids[4])
	set("update refinement set last_demand_at = null where id = 1") // as the desk's keeper does once it removed the agent
	// Opened again, it needs room as any other.
	if code, _ := f.call("POST", "/refinements/1/ensure", f.admin, nil); code != 409 {
		t.Fatal(code)
	}
}

func TestSessionAndDiscard(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	stopped := f.must(200, "POST", "/refinements/1/stop", f.admin, nil)["refinement"].(map[string]any)
	if stopped["runtimeStatus"] != "STOPPED" || f.desired() != "STOPPED" {
		t.Fatal("a stopped room, and nothing else wants the desk", stopped, f.desired())
	}
	if _, err := f.env.Deps.DB.Exec(bg, "update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-qits'"); err != nil {
		t.Fatal(err)
	}
	f.env.Deps.Desks().ProjectChanged(bg, "p-qits") // as the project reconcile tells it
	if got := f.desired(); got != "RUNNING" {
		t.Fatal("an always-on desk is wanted", got)
	}
	ensured := f.must(200, "POST", "/refinements/1/ensure-container", f.admin, nil)
	if r := ensured["refinement"].(map[string]any); r["runtimeStatus"] != "STARTING" || len(ensured["technicalProcessId"].(string)) != 36 {
		t.Fatal(ensured)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "update refinement set session_state = 'FAILED', session_detail = 'boom', session_id = 's',"+
		" session_command_id = 'c' where id = 1"); err != nil {
		t.Fatal(err)
	}
	got := f.must(200, "POST", "/refinements/1/ensure", f.admin, nil)["refinement"].(map[string]any)
	if got["runtimeStatus"] != "FAILED" || got["runtimeError"] != "boom" || got["sessionId"] != "s" || got["commandId"] != "c" {
		t.Fatal("the desk's report wins", got)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "delete from project where id = 'p-alpha'"); err == nil {
		if got := f.must(200, "GET", "/refinements/1", f.admin, nil)["refinement"].(map[string]any); got["projectSlug"] != nil {
			t.Fatal("a room of no project", got)
		}
		f.must(200, "POST", "/refinements/1/stop", f.admin, nil)
		f.refused(404, "Project not found: p-alpha", "POST", "/refinements/1/ensure", f.admin, nil)
	}
}

func TestDiscard(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	f.must(200, "PUT", "/refinements/1/prompt-draft", f.admin, map[string]any{"content": "{}"})
	if out := f.must(200, "POST", "/refinements/1/discard", f.admin, nil); out["success"] != true {
		t.Fatal(out)
	}
	if _, err := f.q.GetPromptDraft(bg, 1); err == nil {
		t.Fatal("the draft goes with the room")
	}
	f.refused(404, "No refinement 1", "POST", "/refinements/1/discard", f.admin, nil)
	rooms := 0
	for _, e := range f.events(3) {
		if e["kind"] == "ROOM" {
			rooms++
		}
	}
	if rooms != 2 {
		t.Fatal("the open and the discard announce the room", f.events(3))
	}
	if _, err := f.q.GetRefinementByEntity(bg, "t"); err == nil {
		t.Fatal("the room is gone")
	}
}

// raceWorkspaces opens the item's room in SQL while the open asks for its
// agents: the open's own insert then loses the race and adopts that room.
type raceWorkspaces struct {
	app.NoWorkspaces
	db func(string)
}

func (w raceWorkspaces) ReadAgents(_ context.Context, items []workspaces.Item) ([]workspaces.Agent, error) {
	w.db("insert into refinement (entity_id, project_id, repository_id, label, created_at) values ('" + items[0].ID +
		"', 'p-alpha', 'r-wrap', 'theirs', now())")
	return nil, nil
}

func TestTwoOpensRace(t *testing.T) {
	var f *fixture
	f = setup(t, func(d *app.Deps) {
		d.Workspaces = raceWorkspaces{db: func(q string) {
			if _, err := d.DB.Exec(bg, q); err != nil {
				t.Error(err)
			}
		}}
	})
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	room := f.open(qid)
	if room["label"] != "theirs" || room["runtimeStatus"] != "STOPPED" {
		t.Fatal("the loser adopts the winner's room", room)
	}
}

func TestAccess(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.item("alpha", "TICKET", "u", "REPORTED")
	f.open(qid)
	f.open("alpha-2")
	boundElsewhere := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha", "entity": "u"}, "qits:agent")
	refused := "This credential is bound to entity u and may not reach the refinement of entity t."
	f.refused(403, refused, "GET", "/refinements/1", boundElsewhere, nil)
	f.refused(403, refused, "GET", "/refinements/1/designs", boundElsewhere, nil)
	f.refused(403, refused, "GET", "/work/"+qid+"/refinement", boundElsewhere, nil)
	list := f.must(200, "GET", "/projects/p-alpha/refinements", boundElsewhere, nil)["refinements"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["qualifiedId"] != "alpha-2" {
		t.Fatal("a bound token sees only its own room", list)
	}
	// The claim names the item by its qualified id too (qits-4935).
	byName := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha", "entity": "alpha-2"}, "qits:agent")
	refusedByName := "This credential is bound to entity alpha-2 and may not reach the refinement of entity t."
	for _, room := range []string{"/refinements/2", "/refinements/alpha-2", "/refinements/2/designs", "/work/alpha-2/refinement", "/work/u/refinement"} {
		f.must(200, "GET", room, byName, nil)
	}
	for _, room := range []string{"/refinements/1", "/refinements/" + qid, "/refinements/1/designs", "/work/" + qid + "/refinement"} {
		f.refused(403, refusedByName, "GET", room, byName, nil)
	}
	list = f.must(200, "GET", "/projects/p-alpha/refinements", byName, nil)["refinements"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["qualifiedId"] != "alpha-2" {
		t.Fatal("a token bound by the qualified id sees only its own room", list)
	}
	// The claim binds whatever the roles.
	boundAdmin := f.env.Idp.MintClaims(t, map[string]any{"entity": "u"}, "qits:admin")
	f.refused(403, refused, "POST", "/refinements/1/stop", boundAdmin, nil)

	stranger := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")
	f.must(200, "GET", "/refinements/1", stranger, nil) // a read reaches any project's room
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/refinements/1/designs", stranger,
		map[string]any{"title": "x", "html": "<p>"})
	f.refused(403, "An agent may write only the entities of its own project.", "PUT", "/refinements/1/designs/d", stranger,
		map[string]any{"title": "x", "html": "<p>", "version": 0})
	f.refused(403, "An agent may write only the entities of its own project.", "GET", "/work/"+qid+"/refinement", stranger, nil)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:desk")
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/refinements/1/ensure", desk, nil)
	f.refused(403, "The delivery desk may write only the entities of its own project.", "POST", "/work/"+qid+"/refinement", desk, nil)
	home := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:desk")
	f.must(200, "POST", "/refinements/1/ensure", home, nil)
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:agent")
	if code, _ := f.call("POST", "/refinements/1/ensure", agent, nil); code != http.StatusForbidden {
		t.Fatal("a plain agent does not ask for a session", code)
	}
}

// roomAgents is a desk whose rooms have these agents, by qualified id.
type roomAgents struct {
	app.NoDesk
	of map[string]string
}

func (d roomAgents) RoomAgent(_ context.Context, _, qualifiedID string) *string {
	if a, ok := d.of[qualifiedID]; ok {
		return &a
	}
	return nil
}

func (d roomAgents) RoomAgents(context.Context, []string) map[string]string { return d.of }

// The rooms of all projects are those of each project's list, for every caller (qits-5418).
func TestTheRoomsOfAllProjects(t *testing.T) {
	f := setup(t)
	f.env.Deps.Desk = roomAgents{of: map[string]string{"alpha-2": "agent-u", "beta-1": "agent-v"}}
	wrapper := "beta-beta"
	f.gh.Repos = append(f.gh.Repos, githost.Repository{ID: "r-beta", ProjectSlug: "beta", Name: &wrapper})
	if list := f.must(200, "GET", "/refinements", f.admin, nil)["refinements"].([]any); len(list) != 0 {
		t.Fatal("no room is open", list)
	}
	f.item("alpha", "TICKET", "t", "REPORTED")
	f.item("alpha", "TICKET", "u", "REPORTED")
	f.item("beta", "TICKET", "v", "REPORTED")
	for _, qid := range []string{"alpha-1", "beta-1", "alpha-2"} {
		f.open(qid)
	}
	rooms := func(bearer, path string) []any {
		t.Helper()
		return f.must(200, "GET", path, bearer, nil)["refinements"].([]any)
	}
	of := func(bearer, path string, want ...string) {
		t.Helper()
		got := []string{}
		for _, r := range rooms(bearer, path) {
			room := r.(map[string]any)
			got = append(got, fmt.Sprint(room["qualifiedId"], " of ", room["projectSlug"]))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	of(f.admin, "/refinements", "alpha-1 of alpha", "beta-1 of beta", "alpha-2 of alpha")
	for _, named := range []string{"p-alpha", "alpha"} {
		of(f.admin, "/refinements?project="+named, "alpha-1 of alpha", "alpha-2 of alpha")
	}
	f.refused(404, "Project not found: nobody", "GET", "/refinements?project=nobody", f.admin, nil)
	all := rooms(f.admin, "/refinements")
	single := append(rooms(f.admin, "/projects/p-alpha/refinements"), rooms(f.admin, "/projects/p-beta/refinements")...)
	if want := []any{single[0], single[2], single[1]}; !reflect.DeepEqual(all, want) {
		t.Errorf("a room is shown as in its project's list: %v, want %v", all, want)
	}
	if room := f.must(200, "GET", "/refinements/2", f.admin, nil)["refinement"]; !reflect.DeepEqual(all[1], room) {
		t.Errorf("a room is shown as alone: %v, want %v", all[1], room)
	}
	for path, want := range map[string][]any{"/refinements": {nil, "agent-v", "agent-u"}, "/projects/p-alpha/refinements": {nil, "agent-u"}} {
		got := []any{}
		for _, r := range rooms(f.admin, path) {
			got = append(got, r.(map[string]any)["agentId"])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the rooms' agents are %v, want %v", path, got, want)
		}
	}
	// A credential bound to one item sees that item's room only, by either id.
	for _, entity := range []string{"u", "alpha-2"} {
		bound := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha", "entity": entity}, "qits:agent")
		of(bound, "/refinements", "alpha-2 of alpha")
		of(bound, "/refinements?project=alpha", "alpha-2 of alpha")
		of(bound, "/refinements?project=beta")
	}
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")
	of(agent, "/refinements?project=alpha", "alpha-1 of alpha", "alpha-2 of alpha")
	of(agent, "/refinements", "alpha-1 of alpha", "beta-1 of beta", "alpha-2 of alpha")
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:desk")
	if code, _ := f.call("GET", "/refinements", desk, nil); code != http.StatusForbidden {
		t.Error("the desk reads no list of rooms", code)
	}
	// A room whose project is deleted is not listed.
	if _, err := f.env.Deps.DB.Exec(bg, "update refinement set project_id = 'p-gone' where entity_id = 'v'"); err != nil {
		t.Fatal(err)
	}
	of(f.admin, "/refinements", "alpha-1 of alpha", "alpha-2 of alpha")
}

// The work APIs discard the room of an item that closes or is deleted.
func TestResolvedAndDeletedItemsLoseTheirRoom(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	f.must(200, "POST", "/work/"+qid+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if _, err := f.q.GetRefinementByEntity(bg, "t"); err == nil {
		t.Fatal("a dropped item's room is discarded")
	}
	other := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(other)
	f.must(200, "DELETE", "/work/"+other, f.admin, nil)
	if _, err := f.q.GetRefinementByEntity(bg, "e"); err == nil {
		t.Fatal("a deleted item's room is discarded")
	}
	// No room: nothing to discard.
	bare := f.item("alpha", "EPIC", "bare", "REPORTED")
	f.must(200, "DELETE", "/work/"+bare, f.admin, nil)
}

// The PUT and the batch transition discard the room of an item they resolve,
// as the status move and the delete do (qits-3441; Java
// EntityResolutions.afterWrite). A batch that resolves nothing, or is
// refused, leaves the room.
func TestPutAndBatchTransitionDiscardTheRoomOfAResolvedItem(t *testing.T) {
	f := setup(t)
	ticket := func(title string) (qid, id string) {
		created := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "project": "p-alpha", "title": title,
			"impetus": "it broke", "ticketType": "BUG", "acceptanceCriteria": []string{"works"}})
		qid = created["qualifiedId"].(string)
		f.open(qid)
		if err := f.env.Deps.DB.QueryRow(bg, "select id from entity where project_id = 'p-alpha' and number = $1", created["number"]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return qid, id
	}
	at := func(title, status string) map[string]any {
		state := map[string]any{"archetype": "TICKET", "title": title, "status": status,
			"impetus": "it broke", "ticketType": "BUG", "acceptanceCriteria": []string{"works"}}
		if status == "DROPPED" {
			state["outcome"] = "WONT_DO"
		}
		return state
	}

	put, putID := ticket("Put")
	f.must(200, "PUT", "/work/"+put, f.admin, at("Put", "DROPPED"))
	if _, err := f.q.GetRefinementByEntity(bg, putID); err == nil {
		t.Fatal("a PUT that resolves the item discards its room")
	}

	batch, batchID := ticket("Batch")
	f.must(200, "POST", "/work/transition", f.admin, map[string]any{batch: at("Batch", "DROPPED")})
	if _, err := f.q.GetRefinementByEntity(bg, batchID); err == nil {
		t.Fatal("a batch transition that resolves the item discards its room")
	}

	open, openID := ticket("Open")
	if _, err := f.env.Deps.DB.Exec(bg, "update entity set status = 'IMPLEMENTING' where id = $1", openID); err != nil {
		t.Fatal(err)
	}
	f.must(200, "POST", "/work/transition", f.admin, map[string]any{open: at("Open", "IMPLEMENTED")})
	if _, err := f.q.GetRefinementByEntity(bg, openID); err != nil {
		t.Fatal("a batch to IMPLEMENTED keeps the room", err)
	}

	kept, keptID := ticket("Kept")
	f.must(200, "POST", "/work/transition", f.admin, map[string]any{kept: at("Kept, reworded", "REPORTED")})
	if code, _ := f.call("POST", "/work/transition", f.admin, map[string]any{kept: at("Kept, reworded", "DONE")}); code < 400 {
		t.Fatal("a REPORTED ticket cannot be stated DONE", code)
	}
	if _, err := f.q.GetRefinementByEntity(bg, keptID); err != nil {
		t.Fatal("a batch that resolves nothing, or is refused, keeps the room", err)
	}
}

func TestADatabaseThatDoesNotAnswer(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	f.env.Deps.DB.Close()
	for _, c := range [][2]string{{"GET", "/refinements/1"}, {"POST", "/work/" + qid + "/refinement"},
		{"GET", "/work/" + qid + "/refinement"}, {"GET", "/projects/p-alpha/refinements"},
		{"GET", "/refinements"}, {"GET", "/refinements?project=alpha"}} {
		if code, _ := f.call(c[0], c[1], f.admin, nil); code != http.StatusInternalServerError {
			t.Errorf("%s %s: %d", c[0], c[1], code)
		}
	}
	f.env.Deps.RoomsOf().DiscardOf(bg, "t") // logs, never fails
}

// The label is refining-<slug>, anything else a hyphen, at most 64 characters.
func TestLabel(t *testing.T) {
	f := setup(t)
	long := "a/b  c" + strings.Repeat("x", 80)
	room := f.open(f.item("alpha", "TICKET", long, "REPORTED"))
	if want := ("refining-a-b-c" + strings.Repeat("x", 80))[:64]; room["label"] != want {
		t.Fatal(room["label"])
	}
}
