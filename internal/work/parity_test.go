package work_test

import (
	"fmt"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The repository and holder rules, per operation and caller, as Java
// enforces them. Create and patch check a task's repository and a project
// agent's holder; PUT and the bulk transition check both too (qits-3422),
// judging only a value that changes, since both restate the whole row.

// TestRepositoryRuleParity: Java WorkEntityDoors.requireRepositoryIn,
// called from create, patch, and PUT and the transition
// (requireCreateAndPatchRules).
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
			// replace (qits-3422): refused.
			f.refused(400, foreign, "PUT", "/work/alpha-3", bearer, task(f.repoB))
			f.refused(404, "Repository not found: ghost", "PUT", "/work/alpha-3", bearer, task("ghost"))
			// transition (qits-3422): refused.
			f.refused(400, foreign, "POST", "/work/transition", bearer, map[string]any{"alpha-3": task(f.repoB)})
			f.refused(404, "Repository not found: ghost", "POST", "/work/transition", bearer, map[string]any{"alpha-3": task("ghost")})
			// The repository the task holds, restated, is written through both.
			if got := f.must(200, "PUT", "/work/alpha-3", bearer, task(f.repoA)); got["repositoryId"] != f.repoA {
				t.Fatalf("PUT: %v", got)
			}
			got := f.must(200, "POST", "/work/transition", bearer, map[string]any{"alpha-3": task(f.repoA)})
			if row, _ := got["alpha-3"].(map[string]any); row["repositoryId"] != f.repoA {
				t.Fatalf("transition: %v", got)
			}
		})
	}
}

// TestHolderRuleParity: patch, PUT and the transition have one rule for a
// write that changes the assignee and does not state the present holder: only
// a project agent is refused (qits-5035; Java refused it always). Create has
// no holder to state.
func TestHolderRuleParity(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug") // alpha-1
	held := "alpha-1 is assigned to someone. To change that, ask the holder first, then state who holds it now in expectedAssigneeId or expectedAssignee"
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
				// The holder stated, it takes the item.
				f.must(200, "PATCH", "/work/alpha-1", c.bearer, map[string]any{"assignee": "ada", "expectedAssignee": "someone"})
			} else {
				f.must(200, "PATCH", "/work/alpha-1", c.bearer, map[string]any{"assignee": "ada"})
			}
			// replace and transition (qits-3422): the patch's answer.
			hold()
			if c.patch == 409 {
				f.refused(409, held, "PUT", "/work/alpha-1", c.bearer, ticketState("REPORTED", map[string]any{"assignee": "ada"}))
				f.refused(409, held, "PUT", "/work/alpha-1", c.bearer, ticketState("REPORTED", nil))
				f.refused(409, held, "POST", "/work/transition", c.bearer, map[string]any{"alpha-1": ticketState("REPORTED", map[string]any{"assignee": "ada"})})
				f.refused(409, held, "POST", "/work/transition", c.bearer, map[string]any{"alpha-1": ticketState("REPORTED", nil)})
				// The holder restated takes nothing: the rest is written.
				if got := f.must(200, "PUT", "/work/alpha-1", c.bearer, ticketState("REPORTED", map[string]any{"assignee": "someone"})); got["assignee"] != "someone" {
					t.Fatalf("PUT restating: %v", got)
				}
			} else {
				if got := f.must(200, "PUT", "/work/alpha-1", c.bearer, ticketState("REPORTED", map[string]any{"assignee": "ada"})); got["assignee"] != "ada" {
					t.Fatalf("PUT: %v", got)
				}
				hold()
				got := f.must(200, "POST", "/work/transition", c.bearer, map[string]any{"alpha-1": ticketState("REPORTED", map[string]any{"assignee": "ada"})})
				if row, _ := got["alpha-1"].(map[string]any); row["assignee"] != "ada" {
					t.Fatalf("transition: %v", got)
				}
			}
		})
	}
	// The project agent's own item, or an unheld one, is its to write.
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "ada"})
	f.must(200, "PATCH", "/work/alpha-1", pa, map[string]any{"assignee": nil})
	f.must(200, "PATCH", "/work/alpha-1", pa, map[string]any{"assignee": "ada"})
}

// TestARepositoryByItsName: every write that names a task's repository takes
// its name too, and stores the id. The name is one of the item's project.
func TestARepositoryByItsName(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Epic")            // alpha-1
	f.child("alpha-1", "Feature", nil) // alpha-2
	own, other := "alpha-service", "beta-service"
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Repos[0].Name, gh.Repos[1].Name = &own, &other
	// Another project has a repository of the same name, and it is listed first.
	gh.Repos = append([]githost.Repository{{ID: "r-twin", ProjectSlug: "beta", Name: &own}}, gh.Repos...)
	holds := func(got map[string]any) {
		t.Helper()
		if got["repositoryId"] != f.repoA {
			t.Fatal(got)
		}
	}
	task := state("TASK", "Task", "REPORTED", map[string]any{"repositoryId": own, "membership": map[string]any{"parent": "alpha-2"}})
	made := f.must(201, "POST", "/work/alpha-2/children", f.admin, map[string]any{"title": "Task", "repositoryId": own}) // alpha-3
	holds(made)
	if made["parentQualifiedId"] != "alpha-2" || made["projectSlug"] != "alpha" {
		t.Fatal(made)
	}
	holds(f.must(200, "PATCH", "/work/alpha-3", f.admin, map[string]any{"repositoryId": own}))
	holds(f.must(200, "PUT", "/work/alpha-3", f.admin, task))
	holds(f.must(200, "POST", "/work/transition", f.admin, map[string]any{"alpha-3": task})["alpha-3"].(map[string]any))
	f.refused(404, "Repository not found: "+other, "PATCH", "/work/alpha-3", f.admin, map[string]any{"repositoryId": other})

	// What cannot be a repository's name never reaches the githost.
	gh.Asked = nil
	for _, odd := range []string{"..", "../../idp", "a/b", "a?b"} {
		f.refused(404, "Repository not found: "+odd, "PATCH", "/work/alpha-3", f.admin, map[string]any{"repositoryId": odd})
	}
	if len(gh.Asked) != 0 {
		t.Fatal(gh.Asked)
	}
	// Tasks that name the same repository ask for it once.
	f.child("alpha-2", "Second", map[string]any{"repositoryId": own}) // alpha-4
	second := "alpha-second"
	gh.Repos = append(gh.Repos, githost.Repository{ID: "r-second", ProjectSlug: "alpha", Name: &second})
	task["repositoryId"] = second
	gh.Asked = nil
	f.must(200, "POST", "/work/transition", f.admin, map[string]any{"alpha-3": task, "alpha-4": state("TASK", "Second", "REPORTED",
		map[string]any{"repositoryId": second, "membership": map[string]any{"parent": "alpha-2"}})})
	if len(gh.Asked) != 2 { // the project's by name, and once for the names both answers show
		t.Fatal(gh.Asked)
	}
}

func TestARequestNamesAtMost200Items(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Epic") // alpha-1
	entries, needs := map[string]any{}, []any{}
	for i := range 201 {
		id := fmt.Sprintf("alpha-%d", i+1)
		entries[id] = state("EPIC", "Epic", "REPORTED", nil)
		needs = append(needs, map[string]any{"item": id, "status": "DONE"})
	}
	f.refused(400, "Too many entries: 201 — at most 200 per request", "POST", "/work/transition", f.admin, entries)
	f.refused(400, "Too many needs: 201 — at most 200 per request", "PATCH", "/work/alpha-1", f.admin, map[string]any{"needs": needs})
}
