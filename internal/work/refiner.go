package work

import (
	"context"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// RefinerAssignee is the canonical assignee name of the project's Refiner
// named agent (desk.Refiner.Name).
const RefinerAssignee = "refiner"

// isRefinerName reports whether name names the Refiner named agent.
func isRefinerName(name *string) bool {
	return name != nil && strings.EqualFold(strings.TrimSpace(*name), RefinerAssignee)
}

// isRefinerHeld reports whether e is assigned to the Refiner agent (either
// name-only with assigneeType == nil, or with assigneeType == "AGENT"). A user
// whose username happens to be "refiner" (assigneeType == "USER") is not
// matched.
func isRefinerHeld(e store.Entity) bool {
	return isRefinerName(e.Assignee) && deref(e.AssigneeType) != apigen.AssigneeTypeUser.String()
}

// autoAssignsRefiner reports whether a newly created item of archetype and
// ticketType defaults to RefinerAssignee when the caller omits all assignee
// fields.
func autoAssignsRefiner(archetype string, ticketType *string) bool {
	return archetype == apigen.ArchetypeEpic.String() ||
		(archetype == apigen.ArchetypeTicket.String() && deref(ticketType) == "IMPROVEMENT")
}

// autoAdvancesOnCreate reports whether a newly created item of archetype with
// acceptance criteria skips Refiner auto-assignment and attempts to start at
// READY_FOR_DEV.
func autoAdvancesOnCreate(archetype string, criteria []string) bool {
	return lifecycle.RunsPhases(archetype) && len(criteria) > 0
}

// canCreateReadyForDev reports whether c may mint r straight at READY_FOR_DEV
// by evaluating the REFINED -> READY_FOR_DEV gates on r. Real errors are
// propagated; any gate refusal answers (false, nil).
func (s Service) canCreateReadyForDev(ctx context.Context, q *store.Queries, r *row, c caller.Caller) (bool, error) {
	m := s.moverOf(ctx, c, r.ProjectID, true)
	for _, gate := range lifecycle.GatesOn(r.Archetype, lifecycle.Refined, lifecycle.ReadyForDev) {
		why, err := s.gateRefusal(ctx, q, gate, r, m)
		if err != nil {
			return false, err
		}
		if why != "" {
			return false, nil
		}
	}
	return true, nil
}

// acceptanceCriteriaOptional reports whether e may pass the ACCEPTANCE_CRITERIA
// gate without acceptance criteria (BUG and MAINTENANCE tickets).
func acceptanceCriteriaOptional(e store.Entity) bool {
	if e.Archetype != apigen.ArchetypeTicket.String() {
		return false
	}
	tt := deref(e.TicketType)
	return tt == "BUG" || tt == "MAINTENANCE"
}

// requireRefinerReleaseGates judges the READY_FOR_DEV gates on r when a PATCH
// clears RefinerAssignee from a REPORTED or REFINED item. Criteria and ticket
// type are evaluated against the post-edit row r; PERSON_APPROVAL is evaluated
// with cur's holder intact so start_refined desk credentials remain refused.
func (s Service) requireRefinerReleaseGates(ctx context.Context, q *store.Queries, r, cur *row, c caller.Caller) error {
	m := s.asWorker(ctx, c, s.asAdhoc(ctx, c, s.moverOf(ctx, c, r.ProjectID, true)))
	var refused []string
	if why, err := s.gateRefusal(ctx, q, lifecycle.GateAcceptanceCriteria, r, m); err != nil {
		return err
	} else if why != "" {
		refused = append(refused, lifecycle.GateAcceptanceCriteria+": "+why)
	}
	heldRow := *r
	heldRow.Assignee, heldRow.AssigneeType, heldRow.AssigneeID = cur.Assignee, cur.AssigneeType, cur.AssigneeID
	if why, err := s.gateRefusal(ctx, q, lifecycle.GatePersonApproval, &heldRow, m); err != nil {
		return err
	} else if why != "" {
		refused = append(refused, lifecycle.GatePersonApproval+": "+why)
	}
	if len(refused) > 0 {
		return conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " cannot move to " + lifecycle.ReadyForDev + ": " + strings.Join(refused, "; "))
	}
	return nil
}

// carryRefinerDescendants carries every REPORTED and REFINED descendant of an
// epic to READY_FOR_DEV when unassigning RefinerAssignee atomically releases
// the epic.
func (s Service) carryRefinerDescendants(ctx context.Context, q *store.Queries, epic *row, by *string, now time.Time) ([]moved, error) {
	if epic.Archetype != apigen.ArchetypeEpic.String() {
		return nil, nil
	}
	t, err := loadTree(ctx, q, epic.ID)
	if err != nil {
		return nil, err
	}
	var out []moved
	for _, n := range t.preOrder(epic.ID) {
		if n.Status != lifecycle.Reported && n.Status != lifecycle.Refined {
			continue
		}
		before := n.Status
		n.Status, n.UpdatedAt = lifecycle.ReadyForDev, now
		if err := save(ctx, q, n.Entity); err != nil {
			return nil, err
		}
		if err := auditRow(ctx, q, now, n, epic.ID, "UPDATE", by); err != nil {
			return nil, err
		}
		out = append(out, moved{r: n, before: before})
	}
	return out, nil
}
