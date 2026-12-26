package work_test

import (
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Agents whose token names no project (qits-5427).

// free is the bearer of an agent without the project claim.
func (f *fixture) free(kind string, claims map[string]any, roles ...string) string {
	f.t.Helper()
	all := map[string]any{"context_kind": kind, "sub": "tok-" + kind}
	for k, v := range claims {
		all[k] = v
	}
	return f.env.Idp.MintClaims(f.t, all, append(roles, "qits:agent")...)
}

// freeWorker is the token of the work agent with that name.
func (f *fixture) freeWorker(name string) string {
	id := testkit.HolderID("agent " + name)
	return f.free("workspace", map[string]any{"agent": id, "agent_id": id})
}

// freeStanding is that of the project agent of alpha with that name.
func (f *fixture) freeStanding(name string) string {
	return f.free("project-agent", map[string]any{"agent_id": testkit.HolderID("agent " + name),
		"sub": "tok-project-agent-alpha-" + name})
}

// freeHolders are the agents fox and hen (WORK) and developer (STANDING), all of alpha.
func (f *fixture) freeHolders() *testkit.Holders {
	h := testkit.NewHolders("dana")
	for name, kind := range map[string]string{"fox": "WORK", "hen": "WORK", "developer": "STANDING"} {
		h.AddAgent(workspaces.LiveAgent{Name: name, AgentID: testkit.HolderID("agent " + name), ProjectSlug: "alpha", Kind: kind})
	}
	f.env.Deps.Assignees = h.Directory()
	return h
}

// give stores the agent with that name as the holder.
func (f *fixture) give(id, name string) {
	f.t.Helper()
	f.store(id, name, "AGENT", testkit.HolderID("agent "+name))
}

const (
	holdsNone = "An agent may change only the items it holds; "
	ownOnly   = "An agent may write only the entities of its own project."
)

func me(name string) m {
	return m{"assignee": name, "assigneeType": "AGENT", "assigneeId": testkit.HolderID("agent " + name)}
}

// Every write of an item takes the item's holder, in every project.
func TestFreeAgentChangesWhatItHolds(t *testing.T) {
	writes := []struct {
		name, method, path string
		body               any
	}{
		{"patch", "PATCH", "/work/beta-1", m{"title": "New"}},
		{"assignee and more", "PATCH", "/work/beta-1", m{"title": "New", "assignee": "fox"}},
		{"needs", "PATCH", "/work/beta-1", m{"needs": []any{}}},
		{"put", "PUT", "/work/beta-1", ticketState("REPORTED", m{})},
		{"transition", "POST", "/work/transition", m{"beta-1": ticketState("REPORTED", m{})}},
		{"status", "POST", "/work/beta-1/status", target("REFINED")},
		{"block", "POST", "/work/beta-1/blocked", m{"blocked": true, "reason": "x"}},
		{"dossier", "POST", "/work/beta-1/dossier", m{"title": "Page"}},
	}
	for _, w := range writes {
		t.Run(w.name, func(t *testing.T) {
			f := setup(t)
			f.freeHolders()
			id := f.idOf(f.ticket("beta", "One"))
			fox := f.freeWorker("fox")
			f.refused(403, holdsNone+"beta-1 is held by nobody. Take it first.", w.method, w.path, fox, w.body)
			f.give(id, "hen")
			f.refused(403, holdsNone+"beta-1 is held by the agent hen.", w.method, w.path, fox, w.body)
			f.store(id, "fox", nil, nil) // a name is no holder
			f.refused(403, holdsNone+"beta-1 is held by fox.", w.method, w.path, fox, w.body)
			f.give(id, "fox")
			f.must(200, "PATCH", "/work/beta-1", fox, m{"acceptanceCriteria": []string{"It works."}})
			switch w.name { // a whole state states the holder too
			case "assignee and more":
				w.body = m{"title": "New", "assignee": "agent:fox"}
			case "put":
				w.body = ticketState("REPORTED", me("fox"))
			case "transition":
				w.body = m{"beta-1": ticketState("REPORTED", me("fox"))}
			}
			if code, got := f.call(w.method, w.path, fox, w.body); code/100 != 2 {
				t.Fatalf("the holder is refused: %d %v", code, got)
			}
			// With the claim everything is as it was.
			bound := f.env.Idp.MintClaims(t, m{"project": "p-alpha", "context_kind": "workspace", "agent": testkit.HolderID("agent fox")}, "qits:agent")
			f.refused(403, ownOnly, w.method, w.path, bound, w.body)
		})
	}
}

// No other token without the claim gets anything new, and one that names two
// agents is nobody's.
func TestFreeAgentKinds(t *testing.T) {
	f := setup(t)
	h := f.freeHolders()
	id := f.idOf(f.ticket("beta", "One"))
	f.give(id, "fox")
	fox, hen := testkit.HolderID("agent fox"), testkit.HolderID("agent hen")
	edit := func(want int, message, bearer string) {
		t.Helper()
		if want == 200 {
			f.must(200, "PATCH", "/work/beta-1", bearer, m{"title": "New"})
			return
		}
		f.refused(want, message, "PATCH", "/work/beta-1", bearer, m{"title": "New"})
	}
	for _, kind := range []string{"agent-container", "node-mirror", "ci-run", "bootstrap-publish", "repo-read", "target-runner", "person", "service", ""} {
		bearer := f.free(kind, m{"agent": fox, "agent_id": fox})
		edit(403, ownOnly, bearer)
		f.refused(403, ownOnly, "POST", "/work/beta-1/comments", bearer, m{"body": "x"})
		f.refused(403, ownOnly, "POST", "/work", bearer, m{"archetype": "TICKET", "project": "beta", "title": "t", "ticketType": "BUG"})
	}
	// These kinds hold nothing by an id; the container's own token has none.
	for _, kind := range []string{"named-agent", "refinement", "desk-session"} {
		edit(403, holdsNone+"beta-1 is held by the agent fox.", f.free(kind, m{"agent": fox, "agent_id": fox}))
	}
	edit(403, holdsNone+"beta-1 is held by the agent fox.", f.free("workspace", m{"workspace": "w1"}))
	edit(403, holdsNone+"beta-1 is held by the agent fox.", f.free("workspace", m{"agent_id": fox}))
	edit(403, holdsNone+"beta-1 is held by the agent fox.", f.free("workspace", m{"agent": "fox"}))
	// Two agents in one token.
	edit(403, ownOnly, f.free("workspace", m{"agent": fox, "agent_id": hen}))
	edit(403, ownOnly, f.free("project-agent", m{"agent": hen, "agent_id": fox}))
	edit(200, "", f.free("workspace", m{"agent": fox, "agent_id": strings.ToUpper(fox)}))
	// A claim that is there counts, whatever it is.
	edit(403, ownOnly, f.free("workspace", m{"agent": fox, "project": 7}))
	edit(200, "", f.free("workspace", m{"agent": fox, "project": " "}))
	edit(200, "", f.free("workspace", m{"agent": fox, "project": nil}))
	edit(200, "", f.free("workspace-admin", m{"agent": hen}, "qits:admin-agent"))
	if _, agents := h.Reads(); len(agents) != 0 {
		t.Errorf("a work agent's write asked qits-workspaces: %v", agents)
	}
}

// A project agent holds by agent_id only while it is ACTIVE and STANDING.
func TestFreeProjectAgentIsChecked(t *testing.T) {
	f := setup(t)
	h := f.freeHolders()
	id := f.idOf(f.ticket("beta", "One"))
	dev := f.freeStanding("developer")
	edit := func(want int, message, bearer string) {
		t.Helper()
		if want == 200 {
			f.must(200, "PATCH", "/work/beta-1", bearer, m{"title": "New"})
			return
		}
		f.refused(want, message, "PATCH", "/work/beta-1", bearer, m{"title": "New"})
	}
	const none = "This token's agent is no active standing agent, so it holds no item."
	const down = "Whether this agent is active could not be checked: qits-workspaces does not answer. Nothing was written; try again."

	// Only an item it would hold makes the question.
	h.Fail(nil, errors.New("down"))
	edit(403, holdsNone+"beta-1 is held by nobody. Take it first.", dev)
	f.give(id, "hen")
	edit(403, holdsNone+"beta-1 is held by the agent hen.", dev)
	f.must(200, "POST", "/work/beta-1/comments", dev, m{"body": "x"})
	f.give(id, "developer")
	edit(503, down, dev)
	h.Fail(nil, nil)
	edit(200, "", dev)
	h.SetAgentState("developer", "ENDED")
	edit(403, none, dev)
	h.SetAgentState("developer", "")
	edit(403, none, dev)
	// The id of a work agent.
	f.give(id, "fox")
	edit(403, none, f.freeStanding("fox"))
	// A page is a write of the item.
	h.Fail(nil, errors.New("down"))
	f.refused(503, down, "POST", "/work/beta-1/dossier", f.freeStanding("fox"), m{"title": "Page"})
}

// An agent takes for itself what nobody holds, and nothing else.
func TestFreeAgentTakes(t *testing.T) {
	f := setup(t)
	h := f.freeHolders()
	f.ticket("beta", "One")
	fox := f.freeWorker("fox")
	foxID, devID := testkit.HolderID("agent fox"), testkit.HolderID("agent developer")

	f.refused(403, "An agent may take an item that nobody holds only for itself.", "PATCH", "/work/beta-1", fox, m{"assignee": "user:dana"})
	f.refused(403, "An agent may take an item that nobody holds only for itself.", "PATCH", "/work/beta-1", fox, m{"assignee": nil})
	f.holds(f.must(200, "PATCH", "/work/beta-1", fox, me("fox")), "fox", "AGENT", foxID)
	f.must(200, "PATCH", "/work/beta-1", fox, m{"title": "Mine"})
	f.refused(403, holdsNone+"beta-1 is held by the agent fox.", "PATCH", "/work/beta-1", f.freeWorker("hen"), me("hen"))
	f.refused(403, holdsNone+"beta-1 is held by the agent fox.", "PATCH", "/work/beta-1?overwriteAssignee=true", f.freeWorker("hen"), me("hen"))

	// By its name, and a project agent.
	f.ticket("beta", "Two")
	h.Fail(nil, errors.New("down"))
	if code, got := f.call("PATCH", "/work/beta-2", f.freeStanding("developer"), m{"assignee": "agent:developer"}); code != 503 {
		t.Fatal(code, got)
	}
	h.Fail(nil, nil)
	f.holds(f.must(200, "PATCH", "/work/beta-2", f.freeStanding("developer"), m{"assignee": "agent:developer"}), "developer", "AGENT", devID)

	// What is below a held epic is held; what is below an unheld one has no assignee to take.
	epic := f.epic("beta", "Epic")
	part := f.child(f.name(f.idOf(epic)), "Part", nil)
	q, pq := f.name(f.idOf(epic)), f.name(f.idOf(part))
	f.refused(403, holdsNone+pq+" is held by nobody. Take "+q+" first.", "PATCH", "/work/"+pq, fox, m{"title": "x"})
	f.must(200, "PATCH", "/work/"+q, fox, me("fox"))
	f.must(200, "PATCH", "/work/"+pq, fox, m{"title": "x"})
	f.refused(403, holdsNone+pq+" is held by the agent fox through "+q+".", "PATCH", "/work/"+pq, f.freeWorker("hen"), m{"title": "y"})
	f.must(200, "DELETE", "/work/"+pq, fox, nil)

	// The expected holder may stand beside it; anything else may not.
	more := f.name(f.idOf(f.ticket("beta", "More")))
	take := me("fox")
	take["title"] = "x"
	f.refused(403, holdsNone+more+" is held by nobody. Take it first.", "PATCH", "/work/"+more, fox, take)
	delete(take, "title")
	take["expectedAssignee"] = nil
	f.must(200, "PATCH", "/work/"+more, fox, take)

	// A named agent has no id to take with.
	f.ticket("beta", "Three")
	last := f.name(f.idOf(f.ticket("beta", "Four")))
	f.refused(403, holdsNone+last+" is held by nobody.", "PATCH", "/work/"+last, f.free("named-agent", m{"agent_id": foxID}), me("fox"))
}

// It creates below no parent, and below what it or nobody holds.
func TestFreeAgentCreatesAndComments(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	fox := f.freeWorker("fox")
	f.must(201, "POST", "/work", fox, m{"archetype": "TICKET", "project": "beta", "title": "t", "ticketType": "BUG", "impetus": "i"})
	epic := f.epic("beta", "Epic")
	id := f.idOf(epic)
	q := f.name(id)
	below := func(title string) m { return m{"archetype": "FEATURE", "parent": q, "title": title} }
	f.must(201, "POST", "/work", fox, below("a"))
	f.give(id, "hen")
	f.refused(403, "An agent may put an item only below one that it or nobody holds; "+q+" is held by the agent hen.", "POST", "/work", fox, below("b"))
	f.must(200, "POST", "/work/"+q+"/comments", fox, m{"body": "Hello."})
	f.give(id, "fox")
	f.must(201, "POST", "/work", fox, below("c"))
	f.must(200, "GET", "/work/"+q+"/dispatch", fox, nil)
	f.must(403, "GET", "/work/"+q+"/dispatch", f.free("ci-run", nil), nil)
}

// A move writes both parents, a rank the items it passes.
func TestFreeAgentMovesNothingOfOthers(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	fox := f.freeWorker("fox")
	one, two := f.epic("beta", "One"), f.epic("beta", "Two")
	a, b := f.idOf(one), f.idOf(two)
	part := f.name(f.idOf(f.child(f.name(a), "Part", nil)))
	f.give(a, "fox")
	f.give(b, "hen")
	state := m{"archetype": "FEATURE", "title": "Part", "status": "REPORTED", "acceptanceCriteria": []string{},
		"membership": m{"parent": f.name(b), "position": 0}}
	f.refused(403, "An agent may put an item only below one that it or nobody holds; "+f.name(b)+" is held by the agent hen.",
		"PUT", "/work/"+part, fox, state)

	first, last := f.name(f.idOf(f.ticket("beta", "First"))), f.name(f.idOf(f.ticket("beta", "Last")))
	f.set(f.idOf(f.must(200, "GET", "/work/"+first, f.admin, nil)), "priority", 5)
	lastID := f.idOf(f.must(200, "GET", "/work/"+last, f.admin, nil))
	rank := func(want int, bearer string) {
		t.Helper()
		f.must(want, "PUT", "/work/"+last+"/priority", bearer, m{"above": first})
	}
	rank(403, fox)
	f.give(lastID, "fox")
	rank(200, fox)
	// The item it passes would get another priority, and is another's.
	firstID := f.idOf(f.must(200, "GET", "/work/"+first, f.admin, nil))
	before := f.row(firstID, "priority")
	f.give(firstID, "hen")
	f.set(lastID, "priority", 0)
	f.set(firstID, "priority", 0)
	third := f.name(f.idOf(f.ticket("beta", "Third")))
	f.refused(403, "An agent may not move the items that others hold; "+f.name(b)+" is held by the agent hen.",
		"PUT", "/work/"+last+"/priority", fox, m{"above": third})
	if before == nil || f.row(firstID, "priority") != any(int32(0)) {
		t.Error("the refused rank wrote", f.row(firstID, "priority"))
	}
}

// A refinement room holds its item and what is below it.
func TestFreeRefinementRoom(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	epic, other := f.epic("beta", "Epic"), f.epic("beta", "Other")
	id := f.idOf(epic)
	q := f.name(id)
	part := f.name(f.idOf(f.child(q, "Part", nil)))
	f.give(id, "hen")
	for _, named := range []string{id, q, strings.ToUpper(q)} {
		room := f.free("refinement", m{"entity": named, "agent_id": testkit.HolderID("agent fox")})
		f.must(200, "PATCH", "/work/"+part, room, m{"title": "By " + named})
		f.must(200, "PATCH", "/work/"+q, room, m{"title": "By " + named})
		if code, _ := f.call("PATCH", "/work/"+f.name(f.idOf(other)), room, m{"title": "x"}); code != 403 {
			t.Fatal("a room wrote another item", code)
		}
	}
}

// An item somebody takes between the check and the write is not overwritten.
func TestFreeAgentIsOvertaken(t *testing.T) {
	for name, send := range map[string]func(f *fixture, bearer string) (int, map[string]any){
		"take": func(f *fixture, b string) (int, map[string]any) { return f.call("PATCH", "/work/beta-1", b, me("fox")) },
		"edit": func(f *fixture, b string) (int, map[string]any) {
			return f.call("PATCH", "/work/beta-1", b, m{"title": "x"})
		},
		"state": func(f *fixture, b string) (int, map[string]any) {
			return f.call("POST", "/work/beta-1/status", b, target("REFINED"))
		},
		"page": func(f *fixture, b string) (int, map[string]any) {
			return f.call("POST", "/work/beta-1/dossier", b, m{"title": "x"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.freeHolders()
			id := f.idOf(f.ticket("beta", "One"))
			f.must(200, "PATCH", "/work/beta-1", f.admin, m{"acceptanceCriteria": []string{"It works."}})
			if name != "take" {
				f.give(id, "fox")
			}
			var code int
			var got map[string]any
			f.overtaken(id, func() { code, got = send(f, f.freeWorker("fox")) })
			if code != 403 || got["message"] != holdsNone+"beta-1 is held by both." {
				t.Fatal(code, got)
			}
			after := f.must(200, "GET", "/work/beta-1", f.admin, nil)
			if after["title"] != "One" || after["status"] != "REPORTED" || after["assignee"] != "both" {
				t.Fatal(after)
			}
		})
	}
}

// Scheduling: an ad-hoc agent what it holds, a project agent under the
// start_refined of the item's project.
func TestFreeAgentSchedules(t *testing.T) {
	f, ws, _ := dispatching(t)
	f.freeHolders()
	foxID := testkit.HolderID("agent fox")
	refined := func(title, holder string) string {
		t.Helper()
		id := f.idOf(f.ticket("beta", title))
		f.must(200, "PATCH", "/work/"+id, f.admin, m{"acceptanceCriteria": []string{"It works."}})
		f.move(200, id, f.admin, target("REFINED"))
		f.give(id, holder)
		return id
	}
	one := refined("One", "fox")
	if _, got := f.call("POST", "/work/"+one+"/status", f.freeWorker("fox"), target("READY_FOR_DEV")); !strings.Contains(str(got, "message"), "is a machine credential") {
		t.Fatal("a work agent scheduled", got)
	}
	ws.Adhoc = map[string]workspaces.AdhocAgent{foxID: {Name: "fox", ProjectSlug: "alpha"}}
	f.move(200, one, f.freeWorker("fox"), target("READY_FOR_DEV"))
	// An admin agent may write every item, and schedules only its own.
	two := refined("Two", "hen")
	admin := f.free("workspace-admin", m{"agent": foxID}, "qits:admin-agent")
	if code, got := f.call("POST", "/work/"+two+"/status", admin, target("READY_FOR_DEV")); code != 409 ||
		!strings.Contains(str(got, "message"), "an ad-hoc agent schedules only items assigned to it, fox") {
		t.Fatal(code, got)
	}

	three, dev := refined("Three", "developer"), f.freeStanding("developer")
	f.delivery(f.alpha, true, true)
	if code, got := f.call("POST", "/work/"+three+"/status", dev, target("READY_FOR_DEV")); code != 409 ||
		!strings.Contains(str(got, "message"), "a project agent schedules only under front_desk.delivery.start_refined") {
		t.Fatal(code, got)
	}
	f.delivery(f.alpha, true, false)
	f.delivery(f.beta, true, true)
	f.move(200, three, dev, target("READY_FOR_DEV"))
}

// A comment names its agent in every project.
func TestFreeAgentNames(t *testing.T) {
	f := setup(t)
	f.freeHolders()
	f.ticket("beta", "One")
	if err := store.New(f.env.Deps.DB).InsertProject(t.Context(), store.InsertProjectParams{ID: "p-ab", Name: "ab", Slug: "alpha-beta"}); err != nil {
		t.Fatal(err)
	}
	for subject, want := range map[string]any{
		"tok-project-agent-alpha-developer":      "developer",
		"tok-project-agent-alpha-beta-developer": "developer",
		"tok-project-agent-gone-developer":       "tok-project-agent-gone-developer",
	} {
		got := f.must(200, "POST", "/work/beta-1/comments", f.free("project-agent", m{"sub": subject}), m{"body": "x"})
		if comment(got)["authorName"] != want {
			t.Errorf("%s is named %v", subject, comment(got)["authorName"])
		}
	}
}
