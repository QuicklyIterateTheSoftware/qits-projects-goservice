package work_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// idea files an idea of project with number n, PLANNED.
func (f *fixture) idea(id, project string, n int64) {
	f.t.Helper()
	if err := store.New(f.env.Deps.DB).InsertIdea(context.Background(), store.InsertIdeaParams{
		ID: id, ProjectID: project, Number: n, Title: "Idea " + id, Status: "PLANNED", CreatedAt: time.Now(),
	}); err != nil {
		f.t.Fatal(err)
	}
}

// Java WorkPatchApiTest.aNullClearsWhatMayBeClearedAndIsRefusedOnTheTitle,
// WorkTicketApiTest.theNullableFieldsEmptyThroughTheWholeRowEdit and
// blankTitlesTypesImpetusesAndBodiesAreRefused: a patch writes what it
// names, a null clears what may be cleared, and a blank assignee unassigns.
func TestAPatchWritesAndClearsTheNamedFields(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")

	f.refused(400, "impetus must be a string", "PATCH", "/work/alpha-1", f.admin, map[string]any{"impetus": 3})
	got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"impetus": "a new reason", "ticketType": "IMPROVEMENT"})
	if str(got, "impetus") != "a new reason" || str(got, "ticketType") != "IMPROVEMENT" {
		t.Fatalf("written: %v", got)
	}
	if got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"impetus": nil}); got["impetus"] != nil {
		t.Fatalf("a null clears the impetus: %v", got)
	}
	f.refused(400, "title cannot be cleared", "PATCH", "/work/alpha-1", f.admin, map[string]any{"title": nil})

	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "ann"})
	if got := f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, map[string]any{"assignee": "  "}); got["assignee"] != nil {
		t.Fatalf("a blank assignee unassigns: %v", got)
	}

	// An epic carries no impetus and no ticket type.
	f.epic("alpha", "Plan")
	f.refused(400, "a EPIC has no impetus", "PATCH", "/work/alpha-2", f.admin, map[string]any{"impetus": "x"})
}

// Java WorkErrorIssueApiTest.aPatchSetsChangesAndClearsIt and
// aPatchOnAnotherArchetypeIsRefused.
func TestAPatchSetsChangesAndClearsTheErrorIssue(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	f.epic("alpha", "Plan")
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	if got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"errorIssue": a}); str(got, "errorIssue") != a {
		t.Fatalf("set: %v", got)
	}
	if got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"errorIssue": b}); str(got, "errorIssue") != b {
		t.Fatalf("changed: %v", got)
	}
	f.refused(400, "errorIssue must be an error issue's fingerprint, 32 lower-case hex digits: XYZ", "PATCH", "/work/alpha-1", f.admin,
		map[string]any{"errorIssue": "XYZ"})
	if got := f.must(200, "GET", "/work/alpha-1", f.admin, nil); str(got, "errorIssue") != b {
		t.Fatalf("a refused patch wrote: %v", got)
	}
	got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"errorIssue": nil})
	if _, has := got["errorIssue"]; has {
		t.Fatalf("cleared: %v", got)
	}
	f.refused(400, "errorIssue is a ticket's alone: a EPIC is made from no error issue", "PATCH", "/work/alpha-2", f.admin,
		map[string]any{"errorIssue": a})
}

// Java WorkNeedApiTest.anIssueHasNoNeedsAndACampaignIsNoArchetype and
// everyViolationIsOneSentenceInOne400: an issue states no needs, and only an
// epic, a ticket, a feature or a task is needed.
func TestNeedsNameOnlyWork(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	iq := str(issue, "qualifiedId")
	f.refused(400, "a ISSUE has no needs", "PATCH", "/work/"+iq, f.admin, map[string]any{"needs": []any{}})
	f.refused(400, "needs[0].item "+iq+" is an ISSUE; only an epic, a ticket, a feature or a task can be needed", "PATCH", "/work/alpha-1", f.admin,
		map[string]any{"needs": []any{map[string]any{"item": iq, "status": "DONE"}}})
	f.refused(400, "needs[0].item "+iq+" is an ISSUE; only an epic, a ticket, a feature or a task can be needed", "POST", "/work", f.admin,
		map[string]any{"archetype": "EPIC", "title": "x", "project": "alpha", "needs": []any{map[string]any{"item": iq, "status": "DONE"}}})
}

// Java WorkIssueApiTest.itMayRelateToOneItemOfItsProjectByQualifiedId: an
// issue relates to another item of its own project, never to itself, and a
// null clears it.
func TestAnIssueRelatesToAnotherItemOfItsProject(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	f.ticket("beta", "Far")
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha", "relatedTo": "alpha-1"})
	iq, iid := str(issue, "qualifiedId"), str(issue, "id")
	far := str(f.must(200, "GET", "/work/beta-1", f.admin, nil), "id")
	f.refused(400, "relatedTo must name another work item of the same project: "+far, "PATCH", "/work/"+iq, f.admin, map[string]any{"relatedTo": "beta-1"})
	f.refused(400, "relatedTo must name another work item of the same project: "+iid, "PATCH", "/work/"+iq, f.admin, map[string]any{"relatedTo": iq})
	if got := f.must(200, "PATCH", "/work/"+iq, f.admin, map[string]any{"relatedTo": nil}); got["relatedToQualifiedId"] != nil || f.row(iid, "related_to") != nil {
		t.Fatalf("cleared: %v", got)
	}
}

// Java IdeaApiTest / WorkPatchApiTest: a person links an item to an idea of
// its project by the idea's logical id, every read names the idea, and a
// null unlinks it.
func TestAPatchLinksAndUnlinksAnIdea(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	f.idea("idea-a", f.alpha, 1)
	f.idea("idea-b", f.beta, 1)
	f.refused(400, "inspiredBy must name an idea of the same project: beta-i-1 is another project's", "PATCH", "/work/alpha-1", f.admin,
		map[string]any{"inspiredBy": "beta-i-1"})
	got := f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"inspiredBy": "alpha-i-1"})
	if f.row(str(got, "id"), "inspired_by") != "idea-a" || str(got, "inspiredByQualifiedId") != "alpha-i-1" {
		t.Fatalf("linked: %v", got)
	}
	if raw := f.raw(200, "/work/alpha-1"); !strings.Contains(raw, `"inspiredByQualifiedId":"alpha-i-1"`) {
		t.Fatalf("the read names no idea: %s", raw)
	}
	got = f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"inspiredBy": nil})
	if _, has := got["inspiredByQualifiedId"]; has || f.row(str(got, "id"), "inspired_by") != nil {
		t.Fatalf("unlinked: %v", got)
	}
	// A create links one the same way.
	made := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Idea's", "project": "alpha", "inspiredBy": "idea-a"})
	if str(made, "inspiredByQualifiedId") != "alpha-i-1" {
		t.Fatalf("created: %v", made)
	}
}

// Java WorkCreateApiTest.aTaskWhoseRepositoryIsInAnotherProjectIsA400 and
// the patch's twin: a task moves to another repository of its project.
func TestATaskMovesToAnotherRepositoryOfItsProject(t *testing.T) {
	f := setup(t)
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Repos = append(gh.Repos, githost.Repository{ID: "repo-a2", ProjectSlug: "alpha"})
	f.epic("alpha", "Plan")
	feat := f.child("alpha-1", "Part", nil)
	task := f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	if got := f.must(200, "PATCH", "/work/"+str(task, "qualifiedId"), f.admin, map[string]any{"repositoryId": "repo-a2"}); str(got, "repositoryId") != "repo-a2" {
		t.Fatalf("moved: %v", got)
	}
	f.refused(400, "Repository "+f.repoB+" is not in this entity's project", "POST", "/work/"+str(feat, "qualifiedId")+"/children", f.admin,
		map[string]any{"title": "Far", "repositoryId": f.repoB})
}
