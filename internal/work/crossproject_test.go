package work_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What crosses the projects (qits-5428): the holder, needs, relatedTo and
// supersededBy.

func item(q, status string) m { return m{"item": q, "status": status} }

// boundAgent is the bearer of a work agent of the project.
func (f *fixture) boundAgent(projectID string) string {
	return f.env.Idp.MintClaims(f.t, m{"project": projectID, "context_kind": "workspace", "agent": testkit.HolderID("agent fox")}, "qits:agent")
}

// heldBy is GET /work?assigneeId= with the rest of the query: the qualified ids.
func (f *fixture) heldBy(query string) []string {
	f.t.Helper()
	out := []string{}
	for _, e := range f.must(200, "GET", "/work?assigneeId="+query, f.admin, nil)["entities"].([]any) {
		e := e.(m)
		q := str(e, "qualifiedId")
		if str(e, "projectSlug") != q[:strings.LastIndex(q, "-")] {
			f.t.Fatal("not named with its own project", e)
		}
		out = append(out, q)
	}
	return out
}

func TestWhatOneHoldsInEveryProject(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	fox, hen := testkit.HolderID("agent fox"), testkit.HolderID("agent hen")
	hold := func(project, title, holder string) string {
		q := str(f.ticket(project, title), "qualifiedId")
		f.give(f.idOf(f.must(200, "GET", "/work/"+q, f.admin, nil)), holder)
		return q
	}
	a := hold("alpha", "One", "fox")
	b := hold("beta", "Two", "fox")
	done, dropped := hold("beta", "Done", "fox"), hold("alpha", "Dropped", "fox")
	f.set(f.idOf(f.must(200, "GET", "/work/"+done, f.admin, nil)), "status", "DONE")
	f.must(200, "POST", "/work/"+dropped+"/status", f.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	other := hold("beta", "Other", "hen")
	f.store(f.idOf(f.ticket("beta", "By name")), "fox", nil, nil)
	f.must(200, "PATCH", "/work/"+b, f.admin, m{"priority": 5, "needs": []any{item(other, "DONE")}})

	for query, want := range map[string][]string{
		fox:                                 {dropped, done, b, a},
		strings.ToUpper(fox):                {dropped, done, b, a},
		hen:                                 {other},
		nobody:                              {},
		fox + "&active=true":                {b, a},
		fox + "&active=true&order=priority": {b, a},
		fox + "&order=priority&limit=1":     {b},
		fox + "&limit=3":                    {dropped, done, b},
		fox + "&status=DROPPED":             {dropped},
		fox + "&archetype=EPIC":             {},
		fox + "&archetype=ticket&status=REPORTED": {b, a},
	} {
		if got := f.heldBy(query); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	// The entries are those of the project's list.
	mine := f.must(200, "GET", "/work?limit=1&order=priority&assigneeId="+fox, f.admin, nil)["entities"].([]any)[0]
	if theirs := f.rows("/projects/beta/work")[b]; fmt.Sprint(mine) != fmt.Sprint(theirs) || mine.(m)["unmetNeeds"] != float64(1) {
		t.Errorf("%v\nwant %v", mine, theirs)
	}

	const noID = "assigneeId must be the id of a user or an agent (a UUID); by name, use assignee"
	for query, want := range map[string]string{
		"":                                  "the work of all projects needs at least one of archetype, status and assigneeId",
		"?assigneeId=":                      noID,
		"?assigneeId=fox":                   noID,
		"?assigneeId=" + fox + "&active=no": "active must be true",
		"?assigneeId=" + fox + "&order=age": "order must be priority",
		"?assigneeId=" + fox + "&limit=201": "limit must be an integer from 1 to 200",
		"?assigneeId=" + fox + "&status=x":  "Unknown status: x",
	} {
		f.refused(400, want, "GET", "/work"+query, f.admin, nil)
	}
	for _, bearer := range []string{f.boundAgent(f.alpha), f.freeWorker("hen"), f.env.Idp.MintClaims(t, nil, "qits:system")} {
		if got := f.must(200, "GET", "/work?assigneeId="+fox, bearer, nil)["entities"].([]any); len(got) != 4 {
			t.Errorf("read %d", len(got))
		}
	}
	if code, _ := f.call("GET", "/work?assigneeId="+fox, "", nil); code != 401 {
		t.Error("without a token", code)
	}
	if code, _ := f.call("GET", "/work?assigneeId="+fox, f.env.Idp.MintClaims(t, nil, "qits:ci-run"), nil); code != 403 {
		t.Error("with another role", code)
	}
}

// Without limit nothing is cut, and what is at an end is there too:
// qits-workspaces releases the push rights of what is missing.
func TestWhatOneHoldsIsNeverCut(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	const n = 230 // more than the largest limit
	if _, err := f.env.Deps.DB.Exec(t.Context(), `insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status,
			ticket_type, impetus, assignee, assignee_type, assignee_id, assignee_claimed, created_at, updated_at)
		select gen_random_uuid(), p.id, 'TICKET', 1000 + i, 't', 't-' || i, p.id, case i % 3 when 0 then 'DONE' when 1 then 'DROPPED' else 'REPORTED' end,
			'BUG', 'i', 'fox', 'AGENT', $1, true, now(), now()
		from generate_series(1, $2::int) i join project p on p.slug = case i % 2 when 0 then 'alpha' else 'beta' end`,
		testkit.HolderID("agent fox"), n); err != nil {
		t.Fatal(err)
	}
	if got := f.heldBy(testkit.HolderID("agent fox")); len(got) != n {
		t.Fatalf("%d of %d", len(got), n)
	}
	if got := f.heldBy(testkit.HolderID("agent fox") + "&limit=200"); len(got) != 200 {
		t.Fatal(len(got))
	}
	// What a deleted project left behind has no name any more.
	if _, err := f.env.Deps.DB.Exec(t.Context(), "delete from project where id = $1", f.beta); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"": n / 2, "&limit=100": 100} { // the limit counts what is left
		if got := f.heldBy(testkit.HolderID("agent fox") + query); len(got) != want {
			t.Fatal(query, len(got))
		}
	}
	if got := f.must(200, "GET", "/work?archetype=TICKET&status=DONE&limit=30", f.admin, nil)["entities"].([]any); len(got) != 30 {
		t.Fatal(len(got))
	}
}

// An answer that cannot be whole is an error.
func TestWhatOneHoldsIsReadWhole(t *testing.T) {
	for _, table := range []string{"project", "work_need", "entity"} {
		f := setup(t)
		f.freeHolders()
		f.give(f.idOf(f.ticket("beta", "One")), "fox")
		restore := f.unreadable(table)
		if code, got := f.call("GET", "/work?assigneeId="+testkit.HolderID("agent fox"), f.admin, nil); code < 500 {
			t.Errorf("without %s: %d %v", table, code, got)
		}
		restore()
	}
}

// Two agents of other projects have the name: only the id says which.
func TestAnAssigneeOfSeveralProjects(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	h := f.holders()
	one, two := testkit.HolderID("one"), testkit.HolderID("two")
	h.AddAgent(workspaces.LiveAgent{Name: "same", AgentID: one, ProjectSlug: "beta"})
	h.AddAgent(workspaces.LiveAgent{Name: "same", AgentID: two, ProjectSlug: "gamma"})
	f.refused(400, "assignee same names more than one live agent: same of beta, same of gamma. State assigneeType AGENT and the agent's id as assigneeId",
		"PATCH", "/work/alpha-1", f.admin, m{"assignee": "same"})
	f.holds(f.must(200, "PATCH", "/work/alpha-1", f.admin, m{"assigneeType": "AGENT", "assigneeId": two}), "same", "AGENT", two)

	// The takeover asks as for every holder.
	f.refused(409, heldRefusal("alpha-1", "same"), "PATCH", "/work/alpha-1", f.admin, m{"assigneeType": "AGENT", "assigneeId": one})
	f.holds(f.must(200, "PATCH", "/work/alpha-1", f.admin, m{"assigneeType": "AGENT", "assigneeId": one, "expectedAssigneeId": two}), "same", "AGENT", one)

	// The project's own agent comes first, and the present holder stays when its name is stated again.
	own := testkit.HolderID("own")
	h.AddAgent(workspaces.LiveAgent{Name: "same", AgentID: own, ProjectSlug: "alpha"})
	for _, d := range doors[1:] {
		f.holds(d.write(f, 200, m{"assignee": "same"}), "same", "AGENT", one)
	}
	f.ticket("alpha", "New")
	f.holds(f.must(200, "PATCH", "/work/alpha-2", f.admin, m{"assignee": "same"}), "same", "AGENT", own)

	// An old name without an id gets none from another project.
	f.store(f.idOf(f.must(200, "GET", "/work/alpha-2", f.admin, nil)), "far", nil, nil)
	f.holds(f.must(200, "PATCH", "/work/alpha-2", f.admin, m{"assignee": "far"}), "far", "", "")
}

// Orphaned is only what the agent of another project no longer holds alive.
func TestAHolderOfAnotherProjectIsNotGone(t *testing.T) {
	o := orphans(t)
	q := o.item("alpha", "One", "far")
	if got := o.listed("alpha"); got != "" {
		t.Fatal(got)
	}
	o.h.SetAgentState("far", "OBSOLETE")
	if got := o.listed("alpha"); !strings.Contains(got, q) {
		t.Fatalf("listed %q", got)
	}
}

// A project agent does not schedule what its namesake of another project holds.
func TestANamesakeSchedulesNothing(t *testing.T) {
	f := setup(t)
	h := testkit.NewHolders()
	own, far := testkit.HolderID("own"), testkit.HolderID("far")
	h.AddAgent(workspaces.LiveAgent{Name: "bob", AgentID: own, ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "bob", AgentID: far, ProjectSlug: "beta"})
	f.env.Deps.Assignees = h.Directory()
	f.delivery(f.alpha, true, true)
	id := f.idOf(f.ticket("alpha", "One"))
	f.must(200, "PATCH", "/work/alpha-1", f.admin, m{"acceptanceCriteria": []string{"It works."}})
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	token := func(more m) string {
		claims := m{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-bob"}
		for k, v := range more {
			claims[k] = v
		}
		return f.env.Idp.MintClaims(t, claims, "qits:agent")
	}
	refused := func(bearer string) {
		t.Helper()
		if code, got := f.call("POST", "/work/alpha-1/status", bearer, target("READY_FOR_DEV")); code != 409 ||
			!strings.Contains(str(got, "message"), "a project agent schedules only its own project's items assigned to it") {
			t.Fatal(code, got)
		}
	}
	f.store(id, "bob", "AGENT", far)
	refused(token(nil))
	refused(token(m{"agent_id": own}))
	h.Fail(nil, errors.New("down"))
	refused(token(m{"agent_id": own}))
	f.store(id, "bob", "AGENT", own)
	f.move(200, "alpha-1", token(m{"agent_id": own}), target("READY_FOR_DEV")) // its own id needs no question
	h.Fail(nil, nil)
	f.set(id, "status", "REFINED")
	f.move(200, "alpha-1", token(nil), target("READY_FOR_DEV"))
}

// A need of another project is shown, sent and refused with its own slug.
func TestANeedOfAnotherProject(t *testing.T) {
	f, _, _ := dispatching(t)
	far := f.ticket("beta", "Far")
	fid := f.idOf(far)
	q := f.waits(item("beta-1", "IMPLEMENTED"))
	id := f.idOf(f.must(200, "GET", "/work/"+q, f.admin, nil))
	shown := func(where string, needs any) {
		t.Helper()
		if n := needs.([]any); len(n) != 1 || n[0].(m)["qualifiedId"] != "beta-1" || n[0].(m)["title"] != "Far" {
			t.Errorf("%s: %v", where, needs)
		}
	}
	shown("get", f.must(200, "GET", "/work/"+q, f.admin, nil)["needs"])
	shown("list", f.rows("/projects/alpha/work")[q]["needs"])
	across := f.must(200, "GET", "/work?archetype=TICKET", f.admin, nil)["entities"].([]any)
	at := slices.IndexFunc(across, func(e any) bool { return e.(m)["qualifiedId"] == q })
	shown("list of all projects", across[at].(m)["needs"])
	epic := f.epic("alpha", "Epic")
	f.child(str(epic, "qualifiedId"), "Part", m{"needs": []any{item(fid, "DONE")}})
	shown("children", f.must(200, "GET", "/work/"+str(epic, "qualifiedId")+"/children", f.admin, nil)["children"].([]any)[0].(m)["needs"])

	f.ready(q)
	f.set(id, "status", "REFINED")
	if code, got := f.call("POST", "/work/"+q+"/dispatch", f.admin, m{"mode": "FLOW"}); code != 409 || !strings.Contains(str(got, "message"), "beta-1 at IMPLEMENTED (now REPORTED)") {
		t.Fatal(got)
	}

	// The move of the needed item tells its waiters and resumes the held run.
	f.set(id, "pre_approved_by", "dana")
	f.set(fid, "status", "IMPLEMENTING")
	f.env.Bus.Reset()
	f.move(200, "beta-1", f.admin, target("IMPLEMENTED"))
	if f.status(q) != "IMPLEMENTING" {
		t.Error("the held run did not resume:", f.status(q))
	}
	met := f.metEvents()
	if len(met) != 1 || met[0]["projectId"] != "alpha" || met[0]["qualifiedId"] != q || met[0]["neededQualifiedId"] != "beta-1" ||
		met[0]["entityId"] != id || met[0]["allMet"] != true {
		t.Errorf("met: %v", met)
	}
	f.env.Bus.Reset()
	f.must(200, "POST", "/work/beta-1/comments", f.admin, m{"body": "Hello."})
	found := false
	for i, e := range f.env.Bus.Snapshot() {
		if e.Name == "EntityCommented" {
			p := f.payload(i)
			found = strings.Contains(fmt.Sprint(p["neededByQualifiedIds"]), q) && strings.Contains(fmt.Sprint(p["neededBy"]), id)
		}
	}
	if !found {
		t.Error("the comment does not name who needs the item", f.env.Bus.Snapshot())
	}
}

// The sweep at start resumes a run whose need of another project was met.
func TestTheSweepResumesAcrossProjects(t *testing.T) {
	f, _, _ := dispatching(t)
	fid := f.idOf(f.ticket("beta", "Far"))
	q := f.waits(item("beta-1", "DONE"))
	id := f.idOf(f.must(200, "GET", "/work/"+q, f.admin, nil))
	f.ready(q)
	f.set(id, "status", "REFINED")
	f.set(id, "pre_approved_by", "dana")
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(t.Context()); n != 0 {
		t.Fatal("resumed with an unmet need", n)
	}
	f.set(fid, "status", "DONE")
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(t.Context()); n != 1 || f.status(q) != "IMPLEMENTING" {
		t.Fatal(n, f.status(q))
	}
}

func TestACycleThroughProjects(t *testing.T) {
	f := setup(t)
	for _, p := range []string{"alpha", "beta", "alpha", "beta"} {
		f.ticket(p, "One")
	}
	need := func(want int, q string, on ...string) m {
		t.Helper()
		var needs []any
		for _, o := range on {
			needs = append(needs, item(o, "DONE"))
		}
		return f.must(want, "PATCH", "/work/"+q, f.admin, needing(needs...))
	}
	need(200, "alpha-1", "beta-1")
	if got := need(400, "beta-1", "alpha-1"); got["message"] != "needs would close a cycle: beta-1 → alpha-1 → beta-1" {
		t.Fatal(got)
	}
	need(200, "beta-1", "alpha-2")
	need(200, "alpha-2", "beta-2")
	if got := need(400, "beta-2", "alpha-1"); got["message"] != "needs would close a cycle: beta-2 → alpha-1 → beta-1 → alpha-2 → beta-2" {
		t.Fatal(got)
	}
	// Needs that are replaced close none.
	need(200, "alpha-1")
	need(200, "beta-2", "alpha-1")
}

// An agent names an item it may only read, and still writes none of it.
func TestAnAgentNamesItemsOfOtherProjects(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Own")
	f.ticket("alpha", "Drop")
	f.ticket("beta", "Far")
	f.epic("beta", "Epic")
	agent := f.boundAgent(f.alpha)
	f.must(200, "PATCH", "/work/alpha-1", agent, needing(item("beta-1", "DONE")))
	f.must(201, "POST", "/work", agent, m{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "i",
		"needs": []any{item("beta-1", "DONE")}})
	got := f.must(200, "POST", "/work/alpha-2/status", agent, m{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": "beta-1"})
	if got["supersededByQualifiedId"] != "beta-1" || f.must(200, "GET", "/work/alpha-2", agent, nil)["supersededByQualifiedId"] != "beta-1" ||
		f.rows("/projects/alpha/work?supersededBy=beta-1")["alpha-2"]["supersededByQualifiedId"] != "beta-1" {
		t.Error(got)
	}
	desk := f.env.Idp.MintClaims(t, m{"project": f.alpha}, "qits:desk")
	if got := f.must(201, "POST", "/work", desk, m{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha", "relatedTo": "beta-1"}); got["relatedToQualifiedId"] != "beta-1" {
		t.Error(got)
	}

	// The item it named stays closed to it.
	f.refused(403, ownOnly, "PATCH", "/work/beta-1", agent, needing(item("alpha-1", "DONE")))
	f.refused(403, ownOnly, "PATCH", "/work/beta-1", agent, m{"title": "x"})
	f.refused(403, ownOnly, "POST", "/work/beta-1/status", agent, m{"target": "DROPPED", "outcome": "DUPLICATE", "supersededBy": "alpha-1"})
	f.refused(403, ownOnly, "POST", "/work", agent, m{"archetype": "FEATURE", "title": "x", "parent": "beta-2"})
}

// Parents, the rank and ideas stay within a project.
func TestWhatStaysInItsProject(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "One")
	f.epic("beta", "Two")
	f.child("alpha-1", "Part", nil)
	f.must(201, "POST", "/ideas", f.admin, m{"project": "beta", "title": "Later"})
	for name, w := range map[string]struct {
		method, path string
		body         any
	}{
		"parent": {"PUT", "/work/alpha-2", m{"archetype": "FEATURE", "title": "Part", "status": "REPORTED", "acceptanceCriteria": []string{},
			"membership": m{"parent": "beta-1", "position": 0}}},
		"rank": {"PUT", "/work/alpha-1/priority", m{"above": "beta-1"}},
		"idea": {"PATCH", "/work/alpha-1", m{"inspiredBy": "beta-i-1"}},
	} {
		if code, got := f.call(w.method, w.path, f.admin, w.body); code != 400 {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	// A whole state may name a successor of any project.
	f.ticket("alpha", "Drop")
	got := f.must(200, "PUT", "/work/alpha-3", f.admin, ticketState("DROPPED", m{"outcome": "SUPERSEDED", "supersededBy": "beta-1"}))
	if got["supersededByQualifiedId"] != "beta-1" {
		t.Error(got)
	}
}
