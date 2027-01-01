package work_test

import (
	"context"
	"strings"
	"testing"
)

// A pre-approved run held at REFINED whose scheduling the platform refuses
// stays REFINED and says why on its thread, naming who pre-approved it and
// what a person does next (Java PhaseAdvance.scheduleAs,
// ScheduleNeedsAPersonDoorTest); a storage failure in the scheduling says
// nothing and moves nothing.
func TestARefusedPreApprovalIsSaidOnTheThread(t *testing.T) {
	f, _, _ := dispatching(t)
	first := f.ticket("alpha", "First")
	fq := str(first, "qualifiedId")
	held := func(title, approver string) (string, string) {
		tk := f.must(201, "POST", "/work", f.admin, map[string]any{
			"archetype": "TICKET", "title": title, "project": "alpha", "ticketType": "IMPROVEMENT", "impetus": "it broke", "assignee": nil,
		})
		id, q := f.idOf(tk), str(tk, "qualifiedId")
		f.ready(q)
		f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{{"item": fq, "status": "IMPLEMENTED"}}})
		f.set(id, "status", "REFINED")
		f.set(id, "pre_approved_by", approver)
		// What the platform refuses: the criteria went missing underneath it.
		if _, err := f.env.Deps.DB.Exec(context.Background(), "delete from entity_acceptance_criterion where entity_id = $1", id); err != nil {
			t.Fatal(err)
		}
		return id, q
	}
	gate := func(id string) string {
		return "Ticket " + f.name(id) + " cannot move to READY_FOR_DEV: ACCEPTANCE_CRITERIA: it has no acceptance criteria — write them first" +
			" (acceptanceCriteria: the qits MCP server's work_update, qits work update or PATCH /work/{qualifiedId})"
	}

	id, q := held("By a person", "dana")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{}})
	if want := "dana pre-approved scheduling this ticket, but the platform could not schedule it: " + gate(id) +
		". It stays REFINED. Once that is fixed, a person or an admin agent can schedule it (READY_FOR_DEV)."; last(f.said(q)) != want || f.status(q) != "REFINED" {
		t.Fatalf("a person's: %s %q", f.status(q), f.said(q))
	}

	f.platformProject()
	f.delivery("p-qits", true, true)
	id, q = held("By the desk", "delivery desk (start-refined, .config/qits/project.yml)")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{}})
	if want := "The delivery desk (start_refined) pre-approved scheduling this ticket, but the platform could not schedule it: " + gate(id) +
		". It stays REFINED. Once that is fixed, a person or an admin agent can schedule it (READY_FOR_DEV), or the delivery desk while start_refined is" +
		" on."; last(f.said(q)) != want || f.status(q) != "REFINED" {
		t.Fatalf("the desk's: %s %q", f.status(q), f.said(q))
	}

	// The scheduling write fails: nothing moves and nothing is said.
	id, q = held("Unlucky", "dana")
	f.ready(q)
	heal := f.failing("entity", "update", "NEW.id = '"+id+"' and NEW.status = 'READY_FOR_DEV'")
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"needs": []map[string]any{}})
	heal()
	if said := f.said(q); f.status(q) != "REFINED" || len(said) != 0 {
		t.Fatalf("a failed schedule: %s %q", f.status(q), said)
	}
	if strings.TrimSpace(f.row(id, "pre_approved_by").(string)) != "dana" {
		t.Fatal("a failed schedule withdrew the pre-approval")
	}
}
