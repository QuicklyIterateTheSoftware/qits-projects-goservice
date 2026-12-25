package work_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// state is a work item's whole post-state for PUT and the transition.
func state(archetype, title, status string, extra map[string]any) map[string]any {
	m := map[string]any{"archetype": archetype, "title": title, "status": status}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func ticketState(status string, extra map[string]any) map[string]any {
	m := map[string]any{"ticketType": "BUG", "impetus": "it broke"}
	for k, v := range extra {
		m[k] = v
	}
	return state("TICKET", "Bug", status, m)
}

func TestPutStatesTheWholeItem(t *testing.T) {
	f := setup(t)
	tk := f.ticket("alpha", "Bug")
	tid := f.idOf(tk)
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"description": "long", "tags": []string{"CONDITION"}})
	stranger := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:agent")

	f.refused(404, "Entity not found: alpha-9", "PUT", "/work/alpha-9", f.admin, ticketState("REPORTED", nil))
	f.refused(403, "An agent may write only the entities of its own project.", "PUT", "/work/alpha-1", stranger, nil)
	f.refused(400, "a PUT must state the entity: a JSON object", "PUT", "/work/alpha-1", f.admin, nil)
	f.refused(400, dependsOnRetired, "PUT", "/work/alpha-1", f.admin, ticketState("REPORTED", map[string]any{"dependsOn": "alpha-2"}))
	f.refused(400, "a transition entry is the entity in full: Cannot deserialize value of type `Archetype` from String \"BUG\": not one of the values"+
		" accepted for Enum class: [EPIC, TICKET, FEATURE, TASK, ISSUE]", "PUT", "/work/alpha-1", f.admin, state("BUG", "x", "REPORTED", nil))
	for _, bad := range []map[string]any{
		{"title": []any{}}, {"implementedAt": "soon"}, {"acceptanceCriteria": "one"}, {"acceptanceCriteria": []any{map[string]any{}}},
		{"membership": "alpha-1"}, {"membership": map[string]any{"position": "first"}}, {"membership": map[string]any{"parent": []any{}}},
		{"outcome": "nope"},
	} {
		code, raw := f.env.Call(t, "PUT", api+"/work/alpha-1", f.admin, ticketState("REPORTED", bad))
		if code != 400 || !strings.Contains(string(raw), "a transition entry is the entity in full: Cannot deserialize") {
			t.Fatalf("%v: %d %s", bad, code, raw)
		}
	}
	f.refused(400, "a transition entry is the entity in full: Cannot deserialize value of type `EntityTransition` from Array value",
		"PUT", "/work/alpha-1", f.admin, []any{})
	f.refused(400, "a TICKET requires title, and none was given; a TICKET requires status, and none was given; a TICKET requires status, and none was given",
		"PUT", "/work/alpha-1", f.admin, map[string]any{"archetype": "TICKET", "ticketType": "BUG"})
	f.refused(400, "a TICKET has no repository id; acceptanceCriteria[0] is blank", "PUT", "/work/alpha-1", f.admin,
		ticketState("REPORTED", map[string]any{"repositoryId": "r", "acceptanceCriteria": []any{" "}}))
	f.refused(400, "a TICKET has no status OPEN — it is not a word of the entity lifecycle (REPORTED, REFINED, READY_FOR_DEV, IMPLEMENTING,"+
		" IMPLEMENTED, VERIFYING, VERIFIED, DONE, DROPPED)", "PUT", "/work/alpha-1", f.admin, ticketState("OPEN", nil))

	// Absent clears; what PUT has no slot for stays.
	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "PUT", api+"/work/alpha-1", f.admin, ticketState("REPORTED", map[string]any{"title": 5, "assignee": "ann", "tags": []string{}}))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "needs") {
		t.Fatalf("a PUT answers no needs: %s", raw)
	}
	got := f.must(200, "GET", "/work/alpha-1", f.admin, nil)
	if got["description"] != nil || got["title"] != "5" || got["assignee"] != "ann" || len(got["tags"].([]any)) != 1 || got["createdBy"] != "dev" {
		t.Fatalf("put: %v", got)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityAssigned,EntityTransitioned" {
		t.Fatalf("events: %s", names)
	}
	if b := f.batch(1); b[0]["statusBefore"] != "REPORTED" || len(b[0]["neededBy"].([]any)) != 0 {
		t.Fatalf("batch: %v", b)
	}

	// Status rules.
	f.refused(409, tid+" would move from REPORTED to DONE: "+ticketDone, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("DONE", nil))
	sfx := " — move it through POST /projects/api/work/{qualifiedId}/status, which judges the move"
	f.refused(409, tid+" would move from REPORTED to READY_FOR_DEV: scheduling and unscheduling are moves of their own"+sfx,
		"PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("READY_FOR_DEV", nil))
	f.refused(409, tid+" would move from REPORTED to IMPLEMENTING: that starts work nobody scheduled (READY_FOR_DEV)"+sfx,
		"PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("IMPLEMENTING", nil))
	f.refused(409, tid+" would move from REPORTED to REFINED: that move has quality gates (ACCEPTANCE_CRITERIA)"+sfx,
		"PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REFINED", nil))
	f.refused(400, tid+": "+dropNeeds, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("DROPPED", nil))
	f.refused(400, "a TICKET has no superseded by; "+tid+": an outcome is recorded only on a DROPPED entity, and this one is stated REPORTED: leave outcome out; "+
		tid+": supersededBy names no work item: ghost", "PUT", "/work/alpha-1"+overwrite, f.admin,
		ticketState("REPORTED", map[string]any{"outcome": "WONT_DO", "supersededBy": "ghost"}))
	got = f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("DROPPED", map[string]any{"outcome": "WONT_DO"}))
	if got["status"] != "DROPPED" || got["outcome"] != "WONT_DO" || got["statusBefore"] != "REPORTED" || got["changedBy"] != "dev" {
		t.Fatalf("dropped: %v", got)
	}
	// A row dropped before outcomes were stated keeps passing without one.
	f.set(tid, "outcome", nil)
	f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("DROPPED", nil))
	f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", nil))

	// A move backwards is accepted, and clears the block.
	f.set(tid, "status", "IMPLEMENTING")
	f.set(tid, "blocked", true)
	f.env.Bus.Reset()
	f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", map[string]any{"assignee": "ann"}))
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityAssigned,EntityBlockChanged,EntityTransitioned" {
		t.Fatalf("events: %s", names)
	}

	// Frozen criteria and finality.
	f.set(tid, "status", "READY_FOR_DEV")
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"description": "x"})
	if _, err := f.env.Deps.DB.Exec(context.Background(), "insert into entity_acceptance_criterion values ($1, 0, 'It works.')", tid); err != nil {
		t.Fatal(err)
	}
	f.refused(409, "The acceptance criteria of ticket "+f.name(tid)+" are frozen: it is READY_FOR_DEV, and what a person scheduled is not changed"+
		" underneath them. Move it back to REFINED (unschedule it) to change them.", "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("READY_FOR_DEV", nil))
	f.set(tid, "status", "DONE")
	f.refused(400, tid+" is DONE and cannot be re-archetyped from TICKET to EPIC: DONE is final and has no exits — a follow-up is a new"+
		" ticket or epic, which may refer to the done one", "PUT", "/work/alpha-1"+overwrite, f.admin, state("EPIC", "x", "DONE", map[string]any{"acceptanceCriteria": []string{"It works."}}))
	f.refused(400, tid+" is DONE and cannot be moved to REPORTED: DONE is final and has no exits — a follow-up is a new"+
		" ticket or epic, which may refer to the done one", "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", map[string]any{"acceptanceCriteria": []string{"It works."}}))

	// Issues are not reshaped.
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	issue := f.must(201, "POST", "/work", desk, map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	f.refused(409, f.idOf(issue)+": an issue is not reshaped. The desk creates one through POST /projects/api/work, and it moves through"+
		" POST /projects/api/work/{qualifiedId}/status (qits work status).", "PUT", "/work/"+str(issue, "qualifiedId"), f.admin, ticketState("REPORTED", nil))
}

const dependsOnRetired = `dependsOn is retired: name what this waits for in needs, e.g. "needs":[{"item":"qits-12","status":"VERIFIED"}]`

const dropNeeds = "a move into DROPPED requires an outcome: one of DUPLICATE, RESOLVED_ELSEWHERE, SUPERSEDED, OBSOLETE, INVALID, WONT_DO" +
	" — DUPLICATE, RESOLVED_ELSEWHERE and SUPERSEDED with the supersededBy item that answers for it"

func TestTransitionReshapesAndNests(t *testing.T) {
	f := setup(t)
	e1 := f.epic("alpha", "One")
	e2 := f.epic("alpha", "Two")
	a := f.child("alpha-1", "Part", nil)
	b := f.child("alpha-1", "Other", nil)
	c := f.child("alpha-2", "Part", nil)
	task := f.child(str(a, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.epic("beta", "Far")
	under := func(parent string, pos any) map[string]any {
		m := map[string]any{"parent": parent}
		if pos != nil {
			m["position"] = pos
		}
		return map[string]any{"membership": m}
	}
	tr := func(body map[string]any) (int, map[string]any) {
		return f.call("POST", "/work/transition", f.admin, body)
	}

	f.refused(400, "a transition must state at least one entity", "POST", "/work/transition", f.admin, map[string]any{})
	f.refused(400, "a transition must state at least one entity", "POST", "/work/transition", f.admin, nil)
	f.refused(400, "a transition is a JSON object: {\"<id or qualified id>\": <the entity in full>, …}", "POST", "/work/transition", f.admin, []any{})
	f.refused(400, "alpha-1: "+dependsOnRetired+"; alpha-2: "+dependsOnRetired, "POST", "/work/transition", f.admin, map[string]any{
		"alpha-1": map[string]any{"dependsOn": "x"}, "alpha-2": map[string]any{"dependsOn": "y"}})
	f.refused(400, f.idOf(e1)+" and alpha-1 name the same entity", "POST", "/work/transition", f.admin, map[string]any{
		"alpha-1": state("EPIC", "One", "REPORTED", nil), f.idOf(e1): state("EPIC", "One", "REPORTED", nil)})
	f.refused(400, f.idOf(e1)+" states no target state — a transition entry is the entity in full; "+f.idOf(e2)+
		" states no archetype, and the target archetype is what it is judged as", "POST", "/work/transition", f.admin,
		map[string]any{"alpha-1": nil, "alpha-2": map[string]any{"title": "x"}})
	f.refused(400, "there is no ghost to transition — a transition moves what exists and creates nothing", "POST", "/work/transition", f.admin,
		map[string]any{"ghost": state("EPIC", "x", "REPORTED", nil)})
	stranger := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:agent")
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/work/transition", stranger,
		map[string]any{"beta-1": state("EPIC", "Far", "REPORTED", nil)})

	// Nesting, slugs and projects.
	f.refused(400, "a TASK cannot stand on its own — it must be part of something", "POST", "/work/transition", f.admin,
		map[string]any{str(task, "qualifiedId"): state("TASK", "Do", "REPORTED", map[string]any{"repositoryId": f.repoA})})
	f.refused(400, "there is no ghost to be part of", "POST", "/work/transition", f.admin,
		map[string]any{str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under("ghost", nil))})
	f.refused(400, "this would make "+f.idOf(b)+" part of itself", "POST", "/work/transition", f.admin,
		map[string]any{str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under(str(b, "qualifiedId"), nil))})
	f.refused(400, "a FEATURE cannot be part of a TASK", "POST", "/work/transition", f.admin,
		map[string]any{str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under(str(task, "qualifiedId"), nil))})
	f.refused(400, "the slug part is already taken by "+f.idOf(c)+" under "+f.idOf(e2)+" — a move keeps its slug, so "+f.idOf(a)+
		" cannot become part of "+f.idOf(e2), "POST", "/work/transition", f.admin,
		map[string]any{str(a, "qualifiedId"): state("FEATURE", "Part", "REPORTED", under("alpha-2", nil))})
	f.refused(400, f.idOf(b)+" is in project alpha and "+f.idOf(f.must(200, "GET", "/work/beta-1", f.admin, nil))+" is in project beta"+
		" — a transition does not move work between projects", "POST", "/work/transition", f.admin,
		map[string]any{str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under("beta-1", nil))})
	// A demoted epic's stored features are judged too.
	f.refused(400, "a FEATURE cannot be part of a FEATURE; a FEATURE cannot be part of a FEATURE", "POST", "/work/transition", f.admin,
		map[string]any{"alpha-1": state("FEATURE", "One", "REPORTED", under("alpha-2", nil))})
	// Two cycle members name each other.
	if code, out := tr(map[string]any{
		str(a, "qualifiedId"): state("FEATURE", "Part", "REPORTED", under(str(b, "qualifiedId"), nil)),
		str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under(str(a, "qualifiedId"), nil)),
	}); code != 400 || !strings.Contains(str(out, "message"), "cannot be part of a FEATURE") {
		t.Fatalf("%d %v", code, out)
	}

	// Reorder: b first under its epic, keyed as sent.
	f.env.Bus.Reset()
	code, out := tr(map[string]any{str(b, "qualifiedId"): state("FEATURE", "Other", "REPORTED", under("alpha-1", -3))})
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	got := out[str(b, "qualifiedId")].(map[string]any)
	if got["position"] != 0.0 || got["parentQualifiedId"] != e1["qualifiedId"] || got["statusBefore"] != "REPORTED" {
		t.Fatalf("reordered: %v", got)
	}
	if p := f.must(200, "GET", "/work/"+f.idOf(a), f.admin, nil)["position"]; p != 1.0 {
		t.Fatalf("sibling at %v", p)
	}
	// Promote a feature to an epic: its tasks stay with it.
	code, out = tr(map[string]any{f.idOf(a): state("EPIC", "Part", "REPORTED", nil)})
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	got = out[f.idOf(a)].(map[string]any)
	if got["archetype"] != "EPIC" || got["parentQualifiedId"] != nil || f.row(f.idOf(a), "slug_scope") != f.alpha || got["acceptanceCriteria"] == nil {
		t.Fatalf("promoted: %v", got)
	}
	if p := f.must(200, "GET", "/work/"+f.idOf(b), f.admin, nil)["position"]; p != 0.0 {
		t.Fatalf("left sibling at %v", p)
	}
	audit, _ := store.New(f.env.Deps.DB).ListAuditOfEntity(context.Background(), store.ListAuditOfEntityParams{EntityType: "EPIC", EntityID: f.idOf(a)})
	if len(audit) != 1 || audit[0].EpicID != f.idOf(a) {
		t.Fatalf("audit: %v", audit)
	}
	// And back under the other epic, at the end.
	code, out = tr(map[string]any{f.idOf(a): state("FEATURE", "Part", "REPORTED", map[string]any{"membership": map[string]any{"parent": "alpha-1", "position": 9}})})
	if code != 200 || out[f.idOf(a)].(map[string]any)["position"] != 1.0 {
		t.Fatalf("%d %v", code, out)
	}
}

// A qits CLI up to 2026.1224.12528 sends an item back as it read it, with the ids parent and
// supersededBy. No answer has them any more (qits-4936), so it leaves them out. The door must
// refuse that: absent clears, and the item would lose its place or its successor.
func TestAnItemWithoutItsParentOrSuccessorIsRefused(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	f.child("alpha-1", "Part", nil)
	f.child("alpha-2", "Do", map[string]any{"repositoryId": f.repoA})
	f.ticket("alpha", "First") // alpha-4
	type held struct {
		q, says string
		body    map[string]any
	}
	var items []held
	for q, body := range map[string]map[string]any{
		"alpha-2": state("FEATURE", "Part", "REPORTED", nil),
		"alpha-3": state("TASK", "Do", "REPORTED", map[string]any{"repositoryId": f.repoA}),
	} {
		says := "a " + str(body, "archetype") + " cannot stand on its own"
		items = append(items, held{q, says, body})
		placed := map[string]any{"membership": map[string]any{"position": 0}}
		for k, v := range body {
			placed[k] = v
		}
		items = append(items, held{q, says, placed})
	}
	for i, outcome := range []string{"DUPLICATE", "RESOLVED_ELSEWHERE", "SUPERSEDED"} {
		q := fmt.Sprintf("alpha-%d", 5+i)
		f.ticket("alpha", "Bug "+outcome)
		f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": outcome, "supersededBy": "alpha-4"})
		items = append(items, held{q, "outcome " + outcome + " requires supersededBy",
			ticketState("DROPPED", map[string]any{"title": "Bug " + outcome, "outcome": outcome})})
	}
	for _, it := range items {
		before := f.must(200, "GET", "/work/"+it.q, f.admin, nil)
		if str(before, "parentQualifiedId") == "" && before["supersededByQualifiedId"] != "alpha-4" {
			t.Fatalf("%s names nothing that could be lost: %v", it.q, before)
		}
		f.env.Bus.Reset()
		for _, send := range []func() (int, map[string]any){
			func() (int, map[string]any) { return f.call("PUT", "/work/"+it.q, f.admin, it.body) },
			func() (int, map[string]any) {
				return f.call("POST", "/work/transition", f.admin, map[string]any{it.q: it.body})
			},
		} {
			if code, out := send(); code != 400 || !strings.Contains(str(out, "message"), it.says) {
				t.Errorf("%s: %d %v", it.q, code, out)
			}
		}
		if after := f.must(200, "GET", "/work/"+it.q, f.admin, nil); !reflect.DeepEqual(before, after) {
			t.Errorf("%s changed: %v, was %v", it.q, after, before)
		}
		if names := f.env.Bus.Names(); len(names) != 0 {
			t.Errorf("%s: events %v", it.q, names)
		}
	}
}
