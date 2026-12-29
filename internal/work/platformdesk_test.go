package work_test

import (
	"context"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The platform's one desk (qits-5058) writes and schedules the items
// of every project; start_refined of qits holds for the REFINED ones of all of
// them (qits-5340). No other token of the platform's project does, and no other
// project's desk.
func TestThePlatformsDeskServesEveryProject(t *testing.T) {
	for name, desk := range platformDesks {
		t.Run(name, func(t *testing.T) { servesEveryProject(t, desk) })
	}
}

func servesEveryProject(t *testing.T, deskOf func(*fixture) string) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	token := func(project string, roles ...string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project}, roles...)
	}
	desk := deskOf(f)
	unbound := func(claims map[string]any, roles ...string) string { return f.env.Idp.MintClaims(t, claims, roles...) }
	others := map[string]string{
		"another project's desk of the kind": unbound(map[string]any{"project": f.beta, "context_kind": "desk-delivery"},
			"qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk of another kind without a project": unbound(map[string]any{"context_kind": "desk-session"}, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk without a project and a kind":      unbound(nil, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk whose project is a list": unbound(map[string]any{"project": []string{"p-qits"}, "context_kind": "desk-delivery"},
			"qits:agent", "qits:desk", "qits:desk-admin"),
		"a desk admin without a desk and a project": unbound(map[string]any{"context_kind": "desk-delivery"}, "qits:agent", "qits:desk-admin"),
		"another project's desk":                    token(f.beta, "qits:agent", "qits:desk", "qits:desk-admin"),
		"a plain agent of the project":              token("p-qits", "qits:agent"),
		"a desk admin without a desk":               token("p-qits", "qits:agent", "qits:desk-admin"),
	}
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	path := "/work/" + q
	f.delivery("p-qits", true, true)
	for name, bearer := range others {
		for _, w := range []struct {
			method, path string
			body         any
		}{
			{"PATCH", path, map[string]any{"title": "Taken"}},
			{"POST", path + "/status", map[string]any{"target": "DROPPED", "outcome": "WONT_DO"}},
			{"POST", "/work", map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "x"}},
		} {
			if code, raw := f.env.Call(t, w.method, api+w.path, bearer, w.body); code != 403 {
				t.Errorf("%s, %s %s: %d %s", name, w.method, w.path, code, raw)
			}
		}
	}
	f.must(200, "PATCH", path, desk, map[string]any{"title": "Fixed by the desk"})
	f.must(201, "POST", "/work", desk, map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "x"})

	// A REFINED item: with start_refined off in qits the door refuses,
	// whatever the item's own project sets.
	f.ready(q)
	f.set(id, "status", "REFINED")
	f.delivery("p-qits", true, false)
	f.delivery(f.alpha, true, true)
	unscheduled := "Ticket " + f.name(id) + " cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; "
	f.refused(409, unscheduled+"test-subject is a machine credential — the delivery desk schedules only under front_desk.delivery.start_refined",
		"POST", path+"/status", desk, target("READY_FOR_DEV"))

	// On in qits alone, it opens the item to the platform's desk and to nobody else.
	f.delivery("p-qits", true, true)
	f.delivery(f.alpha, false, false)
	for name, bearer := range others {
		t.Log(name)
		f.move(403, q, bearer, target("READY_FOR_DEV"))
	}
	// The claim "*" is no desk's: it schedules nothing.
	every := unbound(map[string]any{"project": "*", "context_kind": "desk-delivery"}, "qits:agent", "qits:desk", "qits:desk-admin")
	f.move(409, q, every, target("READY_FOR_DEV"))
	own := token(f.alpha, "qits:agent", "qits:desk", "qits:desk-admin")
	f.move(409, q, own, target("READY_FOR_DEV"))
	plain := token(f.alpha, "qits:agent")
	f.move(409, q, plain, target("READY_FOR_DEV"))
	f.set(id, "assignee", "bob")
	projectAgent := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"project": project, "context_kind": "project-agent",
			"sub": "tok-project-agent-alpha-bob"}, "qits:agent")
	}
	f.refused(409, unscheduled+"tok-project-agent-alpha-bob is a machine credential — a project agent schedules only under"+
		" front_desk.delivery.start_refined", "POST", path+"/status", projectAgent(f.alpha), target("READY_FOR_DEV"))
	f.move(403, q, projectAgent("p-qits"), target("READY_FOR_DEV"))
	f.set(id, "assignee", nil)
	if f.status(q) != "REFINED" {
		t.Fatalf("somebody else scheduled it: %s", f.status(q))
	}

	f.move(200, q, desk, target("READY_FOR_DEV"))
	if turns := ws.Turns(); f.status(q) != "READY_FOR_DEV" || len(turns) != 0 {
		t.Fatalf("scheduled: %s %v", f.status(q), turns)
	}
	// Closing it is the desk's too.
	other := str(f.ticket("beta", "Old"), "qualifiedId")
	f.must(200, "POST", "/work/"+other+"/status", desk, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
}

// While the platform's project cannot be read, its desk without a project claim
// still writes and closes the items of every project, but has no start_refined
// (qits-5426).
func TestTheDeskWithoutAClaimWhileThePlatformsProjectIsUnread(t *testing.T) {
	f, _, _ := dispatching(t)
	desk := f.claimlessDesk()
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.must(200, "PATCH", "/work/"+q, desk, map[string]any{"title": "Fixed by the desk"})
	f.set(id, "status", "REFINED")
	f.refused(409, "Ticket "+q+" cannot move to READY_FOR_DEV: PERSON_APPROVAL: scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; "+
		"test-subject is a machine credential — the delivery desk schedules only under front_desk.delivery.start_refined",
		"POST", "/work/"+q+"/status", desk, target("READY_FOR_DEV"))
	f.must(200, "POST", "/work/"+q+"/status", desk, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
}

// The desk's pre-approval, given by a press of the dispatch before qits-5425,
// still schedules an item of any project once it is refined, under
// start_refined of qits; turned off in between, it is withdrawn; not readable,
// it is kept (qits-5340).
func TestThePlatformsDeskPreApprovesInEveryProject(t *testing.T) {
	f, ws, _ := dispatching(t)
	f.platformProject()
	f.delivery("p-qits", true, true)
	const byTheDesk = "delivery desk (start-refined, .config/qits/project.yml)"
	const waits = "Refined; waiting for a person or an admin agent to schedule it (READY_FOR_DEV)."
	agent := f.agent(f.alpha, testkit.AgentID)
	// approved is an item of alpha that carries the desk's pre-approval, with its agent at work.
	approved := func(title string) (string, string) {
		t.Helper()
		tk := f.ticket("alpha", title)
		id, q := f.idOf(tk), str(tk, "qualifiedId")
		f.ready(q)
		f.set(id, "pre_approved_by", byTheDesk)
		ws.Agents = []workspaces.Agent{{AgentID: testkit.AgentID, Repository: testkit.Repo("wrap-a"), Item: id}}
		return id, q
	}

	id, q := approved("Goes on")
	f.move(200, q, agent, target("REFINED"))
	if f.status(q) != "READY_FOR_DEV" || f.row(id, "pre_approved_by") != nil {
		t.Fatalf("goes on: %s %v %q", f.status(q), f.row(id, "pre_approved_by"), f.said(q))
	}

	for name, off := range map[string][2]bool{"start_refined off": {true, false}, "the loop off": {false, true}} {
		id, q = approved(name)
		f.delivery("p-qits", off[0], off[1])
		f.move(200, q, agent, target("REFINED"))
		if f.status(q) != "REFINED" || f.row(id, "pre_approved_by") != nil || last(f.said(q)) != waits {
			t.Fatalf("%s: %s %v %q", name, f.status(q), f.row(id, "pre_approved_by"), f.said(q))
		}
		f.delivery("p-qits", true, true)
	}

	// The platform's project cannot be read: the pre-approval is kept, and the
	// boot sweep, which carries no caller, schedules it once it can be. The
	// sweep reads the items with needs, so this one has a met one.
	first := f.ticket("alpha", "First")
	f.set(f.idOf(first), "status", "DONE")
	id, q = approved("Kept")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{{"item": str(first, "qualifiedId"), "status": "DONE"}}})
	rename := func(slug string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(context.Background(), "update project set slug = $1 where id = 'p-qits'", slug); err != nil {
			t.Fatal(err)
		}
	}
	rename("gone")
	f.move(200, q, agent, target("REFINED"))
	if f.status(q) != "REFINED" || f.row(id, "pre_approved_by") != byTheDesk || last(f.said(q)) != waits {
		t.Fatalf("kept: %s %v %q", f.status(q), f.row(id, "pre_approved_by"), f.said(q))
	}
	rename("qits")
	if n := (work.Service{D: f.env.Deps}).ResumeHeld(context.Background()); n != 1 || f.status(q) != "READY_FOR_DEV" {
		t.Fatalf("the sweep: %d %s", n, f.status(q))
	}
}
