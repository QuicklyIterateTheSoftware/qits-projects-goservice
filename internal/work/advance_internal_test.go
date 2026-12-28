package work

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Every phase turn opens with the guide pointer and its hash, then the
// template of its archetype and phase (Java PhasePrompts.render).
func TestThePhaseTurns(t *testing.T) {
	bug := "BUG"
	ticket := store.Entity{ID: "t1", Archetype: apigen.ArchetypeTicket.String(), Title: "Fix it", Slug: "fix-it", TicketType: &bug}
	epic := store.Entity{ID: "e1", Archetype: apigen.ArchetypeEpic.String(), Title: "Billing", Slug: "billing"}
	for _, c := range []struct {
		e            store.Entity
		phase, q     string
		head, ending string
	}{
		{ticket, lifecycle.PhaseRefine, "qits-1", `Refine ticket "Fix it" (BUG, qits-1, slug fix-it, id t1).`, "That ends this run: a person schedules it next."},
		{ticket, lifecycle.PhaseImplement, "", `Implement ticket "Fix it" (BUG, slug fix-it, id t1).`, "call work_block with what is missing."},
		{ticket, lifecycle.PhaseVerify, "qits-1", `Verify ticket "Fix it" (BUG, qits-1, slug fix-it, id t1).`, "unreleased work."},
		{epic, lifecycle.PhaseRefine, "qits-2", `Refine epic "Billing" (qits-2, slug billing, id e1).`, "and ends this run: a person schedules it next."},
		{epic, lifecycle.PhaseImplement, "qits-2", `Implement epic "Billing" (qits-2, slug billing, id e1).`, "feat(qits-2): add the export."},
		{epic, lifecycle.PhaseVerify, "", `Verify epic "Billing" (slug billing, id e1).`, "the desk closes it."},
	} {
		got := phaseTurn(c.e, c.phase, c.q, "abc")
		if !strings.HasPrefix(got, "Run qits help guide first (guide-hash abc; read it again only when the hash is new). "+c.head) ||
			!strings.Contains(got, c.ending) {
			t.Fatalf("%s %s: %s", c.e.Archetype, c.phase, got)
		}
		if c.q == "" && strings.Contains(got, "Each commit subject") {
			t.Fatalf("no qualified id, but commit subjects: %s", got)
		}
		// qits-5552: whoever verifies does not fix it.
		if fixed := strings.Contains(got, "have it fixed on this branch and released, and checked again as the guide says;"); fixed != (c.phase == lifecycle.PhaseVerify) ||
			strings.Contains(got, "fix it on this branch") {
			t.Fatalf("%s %s on a defect: %s", c.e.Archetype, c.phase, got)
		}
	}
	// A ticket with no type reads Java's null; a pre-approval schedules.
	dana := "dana"
	ticket.TicketType, ticket.PreApprovedBy = nil, &dana
	if got := phaseTurn(ticket, lifecycle.PhaseRefine, "", "h"); !strings.Contains(got, "(null, slug fix-it") ||
		!strings.Contains(got, "with work_status. dana pre-approved it: the platform schedules it; implement here.") {
		t.Fatal(got)
	}
}

// What a ticket's DONE says, per way its release ended (Java
// TicketWrapperDone.sentence).
func TestTheEndedSentences(t *testing.T) {
	const b = "ticket/qits-1"
	for _, c := range []struct {
		e    app.WrapperEnding
		want string
	}{
		{app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "r-1"}, "The wrapper release request `r-1` carrying `ticket/qits-1` is **FINALIZED**. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "EMPTY", QualifiedID: "r-1"}, "The wrapper release request `r-1` carrying `ticket/qits-1` was withdrawn because its fold adds nothing to main: there is nothing left to release. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1", DeletedSha: "0123456789abcdef"}, "The wrapper branch `ticket/qits-1` was deleted at `0123456789ab`, which main already contains (wrapper release request `r-1`): nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1", DeletedSha: "abc"}, "The wrapper branch `ticket/qits-1` was deleted at `abc`, which main already contains (wrapper release request `r-1`): nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1"}, "The wrapper branch `ticket/qits-1` was deleted, and the last fold of it, in the wrapper release request `r-1`, is already contained in main: nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "NO_BRANCH"}, "The platform looked for branches named `ticket/qits-1` and `external/qits-1`, also with a suffix, in all projects: none is left to release. The wrapper repository has no `ticket/qits-1`, and none of its release requests carried one. The platform moves this ticket to **DONE**."},
	} {
		if got := endedSentence(b, c.e); got != c.want {
			t.Fatalf("%s:\n%s\nwant\n%s", c.e.Ending, got, c.want)
		}
	}
}

// A drop with nobody named reads "an unnamed caller".
func TestTheStopTurnNamesNobody(t *testing.T) {
	if got := stopTurn("qits-1", " ", store.Entity{}, ""); !strings.HasPrefix(got,
		"`qits-1` was moved to DROPPED by an unnamed caller, with no outcome recorded. Stop work on it now.") {
		t.Fatal(got)
	}
}

// A machine's press records no pre-approval.
func TestAMachinesPressRecordsNoPreApproval(t *testing.T) {
	dana := "dana"
	e := store.Entity{ID: "t1", PreApprovedBy: &dana}
	got, err := Service{}.recordPreApproval(t.Context(), e, apigen.DispatchModeFlow, mover{}, false)
	if err != nil || got.PreApprovedBy != &dana {
		t.Fatalf("%+v %v", got, err)
	}
}
