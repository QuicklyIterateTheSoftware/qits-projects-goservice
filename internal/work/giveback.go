package work

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Giving an item back (qits-5419). An agent that cannot go on states what the
// item waits for and lets go of it, so that another one takes it up later. When
// a person has to act, the agent files an issue about the item first and then
// needs that issue. The branch and the thread stay as they are.

// isOpenOfAgent: an agent holds e, and e is not at an end or VERIFIED.
// Items held by the Refiner named agent are in refinement, not active agent work.
func isOpenOfAgent(e store.Entity) bool {
	if isRefinerHeld(e) {
		return false
	}
	return deref(e.AssigneeType) == apigen.AssigneeTypeAgent.String() && !slices.Contains(keepsHolder, e.Status)
}

// returned marks e as one that waits for a new holder since now. The wait of the
// agent that leaves it holds it no more.
func returned(e *store.Entity, now time.Time) {
	e.ReturnedAt = &now
	e.AgentWaitingSince, e.AgentWaitingCause, e.AgentWaitingOn = nil, nil, nil
	e.AgentActivityAt = &now
}

// returnedAt is since when e waits for a new holder, as the API says it. An item
// at an end waits for nobody; the row keeps the mark for a reopening.
func returnedAt(e store.Entity) *time.Time {
	if closed(e) {
		return nil
	}
	return utc(e.ReturnedAt)
}

// holdsItself: the calling agent, and not somebody above or of its name, holds e.
func (s Service) holdsItself(ctx context.Context, c caller.Caller, e store.Entity) bool {
	if c.IsProjectAgent() {
		return s.known(ctx, s.moverOf(ctx, c, e.ProjectID, false), e).holds(e)
	}
	id := agentOf(c)
	if c.NamesNoProject() {
		id = c.HolderID()
	}
	return id != "" && heldBy(e).isAgent(id, "")
}

// requireIssueOfHolder: an agent files an issue only about an item that it
// holds, or about a feature or a task of an epic that it holds.
func (s Service) requireIssueOfHolder(ctx context.Context, c caller.Caller, relatedTo *string) error {
	refused := forbidden("Only the delivery desk, a platform service (qits:system) or the agent that holds the item it is about creates an issue." +
		" An agent names that item in relatedTo; for anything else, ask the desk with an @desk comment.")
	if blank(relatedTo) {
		return refused
	}
	e, err := s.resolve(ctx, strings.TrimSpace(*relatedTo))
	if err != nil {
		if transient(err) == nil {
			return refused
		}
		return err
	}
	if s.holdsItself(ctx, c, e) {
		return nil
	}
	root, err := auditRoot(ctx, s.q(), e.ID)
	if err != nil {
		return err
	}
	if root != e.ID {
		if e, err = s.q().GetEntity(ctx, root); err != nil {
			return err
		}
		if s.holdsItself(ctx, c, e) {
			return nil
		}
	}
	return refused
}

// requireWaiting refuses an agent that leaves an open item it holds to nobody
// while the item waits for nothing. needs are those the same write states; nil
// when it states none. A person, an admin agent, the desk and an ad-hoc agent,
// which a person leads, give an item back at any time.
func (s Service) requireWaiting(ctx context.Context, c caller.Caller, cur store.Entity, change holderChange, needs []stated) error {
	if change.verdict != clearHolder || !isOpenOfAgent(cur) || isDeskCaller(c) || c.IsPerson() || c.HasAny(caller.Admin, caller.AdminAgent, caller.System) ||
		!s.holdsItself(ctx, c, cur) {
		return nil
	}
	waits, err := s.waitsStill(ctx, cur, needs)
	if err != nil || waits {
		return err
	}
	if m := s.asAdhoc(ctx, c, s.moverOf(ctx, c, cur.ProjectID, false)); m.adhoc {
		return nil
	} else if m.unknown {
		return app.Errorf(http.StatusServiceUnavailable,
			"qits-workspaces did not say whether this is an ad-hoc agent, which may give an item back at any time. Nothing was changed; try again.")
	}
	item := s.nameOf(ctx, cur)
	return conflict(item + " waits for nothing, so its holder does not give it back; nothing was changed. If it cannot go on, first state in its needs" +
		" what it waits for: an item, a release request, a branch or a date. When a person has to act, file an issue about it (archetype ISSUE," +
		" relatedTo " + item + ") and need that issue at " + lifecycle.Resolved + ". Write where the work stands as a comment, then send this again.")
}

// waitsStill: cur has a need that is open. One that can no longer be met is
// none: nothing would bring the item back.
func (s Service) waitsStill(ctx context.Context, cur store.Entity, needs []stated) (bool, error) {
	if needs == nil {
		held, err := needsOf(ctx, s.q(), []string{cur.ID})
		return slices.ContainsFunc(held[cur.ID], func(n need) bool { return n.State == apigen.NeedStateOpen }), err
	}
	for _, n := range needs {
		if n.outside == nil {
			e, err := s.q().GetEntity(ctx, *n.id)
			if err != nil {
				return false, err
			}
			if !lifecycle.NeedReached(e.Status, *n.status) && !lifecycle.NeedImpossible(e.Archetype, e.Status, *n.status) {
				return true, nil
			}
			continue
		}
		state := n.outside.row.State
		if state == "" { // stated just now, so nobody has read it yet
			read, err := s.readNeed(ctx, n.outside.row, s.D.Clock())
			if err != nil {
				return false, s.unread(ctx, "Whether the "+n.outside.words()+" is still open could not be read", err)
			}
			state = read.state
		}
		if state == apigen.NeedStateOpen.String() {
			return true, nil
		}
	}
	return false, nil
}

// tellNeedersInVain writes on each open item whose need on r has just become
// impossible (an issue moved to OBSOLETE, or an item moved to DROPPED when
// needed at a non-DROPPED status) that nothing will answer it: to the holder
// and the desk. It is part of the move's transaction, so that a restart neither
// loses nor repeats it. It also returns the needers left with zero open needs,
// so pre-approved items can resume after commit.
func (s Service) tellNeedersInVain(ctx context.Context, q *store.Queries, r *row, before string) ([]*toldComment, []string, error) {
	if before == r.Status {
		return nil, nil, nil
	}
	obsolete := r.Archetype == apigen.ArchetypeIssue.String() && r.Status == lifecycle.Obsolete
	if !obsolete && r.Status != lifecycle.Dropped {
		return nil, nil, nil
	}
	waiting, err := q.NeedersOf(ctx, []string{r.ID})
	if err != nil {
		return nil, nil, err
	}
	var out []*toldComment
	var unblocked []string
	var part string
	if obsolete {
		part = "issue " + s.nameOf(ctx, r.Entity) + " (it was made obsolete)"
	} else {
		part = strings.ToLower(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " (it was dropped)"
	}
	for _, w := range waiting {
		if !lifecycle.NeedImpossible(r.Archetype, r.Status, w.Status) {
			continue
		}
		e, err := q.GetEntity(ctx, w.EntityID)
		if err != nil {
			return nil, nil, err
		}
		if closed(e) {
			continue
		}
		all, err := needsOf(ctx, q, []string{e.ID})
		if err != nil {
			return nil, nil, err
		}
		remainingOpen := openNeeds(all[e.ID])
		said, err := s.writeToHolder(ctx, q, e, true, inVainText(e, remainingOpen, part))
		if err != nil {
			return nil, nil, err
		}
		out = append(out, said)
		if remainingOpen == 0 && !slices.Contains(unblocked, e.ID) {
			unblocked = append(unblocked, e.ID)
		}
	}
	return out, unblocked, nil
}
