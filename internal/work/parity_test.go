package work_test

import (
	"testing"
)

// The repository and holder rules, per operation and caller, as Java
// enforces them. Java checks a task's repository on create and patch only,
// and a project agent's holder on patch only; PUT and the bulk transition
// (Java EntityTransitionService) check neither. The Go APIs mirror that,
// gap included.

// TestRepositoryRuleParity: Java WorkEntityDoors.requireRepositoryIn
// (WorkEntityDoors.java:560), called from create (:317) and patch (:395);
// EntityTransitionService.java:865 writes PUT's and the transition's
// repositoryId unchecked.
func TestRepositoryRuleParity(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Epic")                                             // alpha-1
	f.child("alpha-1", "Feature", nil)                                  // alpha-2
	f.child("alpha-2", "Task", map[string]any{"repositoryId": f.repoA}) // alpha-3
	callers := map[string]string{
		"person":        f.admin,
		"agent":         f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent"),
		"project agent": f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-ada"}, "qits:agent"),
	}
	foreign := "Repository " + f.repoB + " is not in this entity's project"
	task := func(repo string) map[string]any {
		return state("TASK", "Task", "REPORTED", map[string]any{"repositoryId": repo, "membership": map[string]any{"parent": "alpha-2"}})
	}
	for who, bearer := range callers {
		t.Run(who, func(t *testing.T) {
			// create (:317): refused.
			f.refused(400, foreign, "POST", "/work/alpha-2/children", bearer, map[string]any{"title": "T", "repositoryId": f.repoB})
			f.refused(404, "Repository not found: ghost", "POST", "/work/alpha-2/children", bearer, map[string]any{"title": "T", "repositoryId": "ghost"})
			// patch (:395): refused.
			f.refused(400, foreign, "PATCH", "/work/alpha-3", bearer, map[string]any{"repositoryId": f.repoB})
			f.refused(404, "Repository not found: ghost", "PATCH", "/work/alpha-3", bearer, map[string]any{"repositoryId": "ghost"})
			// replace (:865, no check in Java): written.
			if got := f.must(200, "PUT", "/work/alpha-3", bearer, task(f.repoB)); got["repositoryId"] != f.repoB {
				t.Fatalf("PUT: %v", got)
			}
			// transition (:865, no check in Java): written.
			got := f.must(200, "POST", "/work/transition", bearer, map[string]any{"alpha-3": task("ghost")})
			if row, _ := got["alpha-3"].(map[string]any); row["repositoryId"] != "ghost" {
				t.Fatalf("transition: %v", got)
			}
			f.must(200, "PATCH", "/work/alpha-3", f.admin, map[string]any{"repositoryId": f.repoA})
		})
	}
}

// TestHolderRuleParity: Java WorkEntityDoors.refuseAnotherHoldersItem
// (WorkEntityDoors.java:434), called from patch only (:377); create has no
// holder to refuse, and EntityTransitionService.java:860 claims PUT's and
// the transition's assignee unchecked.
func TestHolderRuleParity(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug") // alpha-1
	held := "alpha-1 is assigned to someone; a project agent takes only unassigned work"
	pa := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-ada"}, "qits:agent")
	agent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	hold := func() { f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "someone"}) }
	for _, c := range []struct {
		who    string
		bearer string
		patch  int // the patch's answer on another holder's item
	}{
		{"person", f.admin, 200},
		{"agent", agent, 200},
		{"project agent", pa, 409},
	} {
		t.Run(c.who, func(t *testing.T) {
			// create: nothing is held yet, so nothing is refused.
			body := map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha", "ticketType": "BUG", "impetus": "x", "assignee": "other"}
			if got := f.must(201, "POST", "/work", c.bearer, body); got["assignee"] != "other" {
				t.Fatalf("create: %v", got)
			}
			// patch (:377).
			hold()
			if c.patch == 409 {
				f.refused(409, held, "PATCH", "/work/alpha-1", c.bearer, map[string]any{"assignee": "ada"})
				f.refused(409, held, "PATCH", "/work/alpha-1", c.bearer, map[string]any{"assignee": nil})
			} else {
				f.must(200, "PATCH", "/work/alpha-1", c.bearer, map[string]any{"assignee": "ada"})
			}
			// replace (:860, no check in Java): written.
			hold()
			if got := f.must(200, "PUT", "/work/alpha-1", c.bearer, ticketState("REPORTED", map[string]any{"assignee": "ada"})); got["assignee"] != "ada" {
				t.Fatalf("PUT: %v", got)
			}
			// transition (:860, no check in Java): written.
			hold()
			got := f.must(200, "POST", "/work/transition", c.bearer, map[string]any{"alpha-1": ticketState("REPORTED", map[string]any{"assignee": "ada"})})
			if row, _ := got["alpha-1"].(map[string]any); row["assignee"] != "ada" {
				t.Fatalf("transition: %v", got)
			}
		})
	}
	// The project agent's own item, or an unheld one, is its to write.
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "ada"})
	f.must(200, "PATCH", "/work/alpha-1", pa, map[string]any{"assignee": nil})
	f.must(200, "PATCH", "/work/alpha-1", pa, map[string]any{"assignee": "ada"})
}
