package work

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Who holds a work item (qits-5034): a user or an agent, by id. The name is a
// copy for people.

// held is who an item is assigned to; every field nil for nobody, typ and id
// nil for a name from before the ids.
type held struct {
	name, typ, id *string
}

func heldBy(e store.Entity) held { return held{e.Assignee, e.AssigneeType, e.AssigneeID} }

func (h held) same(o held) bool {
	return deref(h.name) == deref(o.name) && deref(h.typ) == deref(o.typ) && deref(h.id) == deref(o.id)
}

// isAgent: the agent with this id, or for want of an id on either side with
// this name, holds the item.
func (h held) isAgent(id, name string) bool {
	if id != "" && h.id != nil {
		return deref(h.typ) == assignees.Agent && strings.EqualFold(*h.id, id)
	}
	return name != "" && name == deref(h.name) && deref(h.typ) != assignees.User
}

// statedHolder is the assignee as a body states it. Each value is nil when it
// is absent, null or blank.
type statedHolder struct {
	name, typ, id *string
	// nameClears: assignee is there and null or blank.
	nameClears bool
	// any: the body has one of the three.
	any bool
}

// hasHolder: the body has one of the assignee's three members.
func hasHolder(body ojson.Object) bool {
	return body.Has(wireAssignee) || body.Has(wireAssigneeType) || body.Has(wireAssigneeID)
}

// statedHolderOf is the assignee that body states, its three values read by
// the caller.
func statedHolderOf(body ojson.Object, name, typ, id *string) statedHolder {
	h := statedHolder{name: trimmed(name), typ: trimmed(typ), id: trimmed(id), any: hasHolder(body)}
	h.nameClears = body.Has(wireAssignee) && h.name == nil
	return h
}

// names: the body names somebody.
func (h statedHolder) names() bool { return h.name != nil || h.typ != nil || h.id != nil }

// refusal is what is wrong with the shape; "" for nothing.
func (h statedHolder) refusal() string {
	switch {
	case (h.typ == nil) != (h.id == nil):
		return "assigneeType and assigneeId go together: state both or neither"
	case h.typ != nil && !slices.Contains(assignees.Types, *h.typ):
		return "assigneeType must be one of [" + strings.Join(assignees.Types, ", ") + "]: " + *h.typ
	case h.id != nil && !uuidShape.MatchString(*h.id):
		return "assigneeId must be the id of a user or an agent (a UUID). To assign by name, write assignee"
	case h.typ == nil && h.name != nil:
		if _, name := assignees.SplitName(*h.name); name == "" {
			return "assignee names nobody: " + *h.name
		}
	}
	return ""
}

// holderChange is what a write does to the assignee.
type holderChange struct {
	verdict holderVerdict
	to      assignees.Holder
}

type holderVerdict int

const (
	keepHolder holderVerdict = iota
	clearHolder
	setHolder
	// The holder must be looked up, by the name or by the type and the id.
	findByName
	findByID
	// The present name alone is stated again. It may be another agent's by
	// now; when nobody has it, the present holder stays.
	findAgain
)

// against judges the stated assignee against the present one. What repeats
// the present one never fails, so an old name without an id can be written
// back.
// A body read from this service states all three members; the one its writer
// changed decides.
func (h statedHolder) against(cur held) holderChange {
	samePair := h.id != nil && cur.id != nil && *h.typ == deref(cur.typ) && strings.EqualFold(*h.id, *cur.id)
	sameName := h.name != nil && cur.name != nil && isName(*h.name, cur)
	switch {
	case h.id != nil && !samePair:
		return holderChange{verdict: findByID}
	case h.name != nil && !sameName:
		return holderChange{verdict: findByName}
	case h.name == nil && (h.nameClears || !samePair):
		return holderChange{verdict: clearHolder}
	case h.id == nil:
		return holderChange{verdict: findAgain}
	}
	return holderChange{}
}

// isName: stated is the present holder's name, with the right prefix or none.
func isName(stated string, cur held) bool {
	if stated == strings.TrimSpace(deref(cur.name)) {
		return true
	}
	typ, name := assignees.SplitName(stated)
	return typ != "" && typ == deref(cur.typ) && name == deref(cur.name)
}

// changes: the write gives the item to somebody else, or to nobody.
func (c holderChange) changes(cur held) bool {
	return c.verdict != keepHolder && c.verdict != findAgain && (c.verdict != clearHolder || cur.name != nil)
}

// find looks the holder of c up among the users and the agents of the
// project, when it must be: 400 when it names nobody, 503 when the system to
// ask does not answer.
func (s Service) find(ctx context.Context, c holderChange, h statedHolder, cur held, projectID string) (holderChange, error) {
	if c.verdict != findByName && c.verdict != findByID && c.verdict != findAgain {
		return c, nil
	}
	project, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return c, err
	}
	in := assignees.Project{ID: project.ID, Slug: project.Slug}
	var found assignees.Holder
	if c.verdict != findByID {
		found, err = s.D.Assignees.ByName(ctx, in, *h.name)
	} else {
		found, err = s.D.Assignees.ByID(ctx, in, *h.typ, *h.id)
	}
	var refused *assignees.Refused
	var down *assignees.Unavailable
	switch {
	case ctx.Err() != nil:
		return c, ctx.Err()
	case c.verdict == findAgain && (errors.As(err, &refused) || errors.As(err, &down)):
		return holderChange{}, nil
	case errors.As(err, &refused):
		return c, badRequest(refused.Message)
	case errors.As(err, &down):
		s.D.Log.Warn("an assignee could not be checked, so the write is refused", "system", down.System, "error", down.Err)
		return c, &app.HTTPError{Status: http.StatusServiceUnavailable, Message: down.Error()}
	case err != nil:
		return c, err
	}
	if c.verdict == findByID && h.name != nil && !isName(*h.name, cur) &&
		!isName(*h.name, held{name: &found.Name, typ: &found.Type}) {
		return c, badRequest("assignee " + *h.name + " and assigneeId name two different holders: state one of them")
	}
	return holderChange{setHolder, found}, nil
}

// apply writes c into r. An assignee a person or an agent wrote is claimed.
func (c holderChange) apply(r *store.Entity) {
	switch c.verdict {
	case clearHolder:
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed = nil, nil, nil, false
	case setHolder:
		to := held{&c.to.Name, &c.to.Type, &c.to.ID}
		if to.same(heldBy(*r)) {
			return
		}
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed = to.name, to.typ, to.id, true
	}
}

// holds: the calling agent holds e.
func (m mover) holds(e store.Entity) bool { return heldBy(e).isAgent(m.agentID, m.agentName) }

// refuseAnotherHoldersItem: a project agent's write of the assignee, on an
// item another name holds, is a 409 (Java
// WorkEntityDoors.refuseAnotherHoldersItem). A patch writes it when it names
// the assignee at all; PUT and a transition entry when the assignee they state
// differs from the row's (qits-3422, see transition.go).
func (s Service) refuseAnotherHoldersItem(ctx context.Context, c caller.Caller, cur *store.Entity) error {
	if !c.IsProjectAgent() {
		return nil
	}
	h := heldBy(*cur)
	if blank(h.name) || h.isAgent(agentOf(c), s.projectAgentName(ctx, c, cur.ProjectID)) {
		return nil
	}
	return conflict(s.nameOf(ctx, *cur) + " is assigned to " + *h.name + "; a project agent takes only unassigned work")
}

// The pauses between two tries of IdentifyHolders: the first one, and the
// longest, each twice as long as the last.
const (
	IdentifyAgainAfter  = 10 * time.Second
	identifyAgainAtMost = time.Hour
)

// IdentifyHolders gives the assignees from before the ids their type and id,
// once after each start: every item not at an end whose name is a user's or a
// live agent's, or that a dispatch assigned to an agent that still lives. The
// others keep their name. It is no edit: no event, no audit entry, and
// updatedAt stays. A project whose holders could not be read is tried again
// until it was, or ctx ends.
func (s Service) IdentifyHolders(ctx context.Context, pause time.Duration) {
	for ; !s.identifyHolders(ctx); pause = min(2*pause, identifyAgainAtMost) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// identifyHolders is one pass; false when something could not be read or
// written.
func (s Service) identifyHolders(ctx context.Context) bool {
	rows, err := s.q().ListUnidentifiedHolders(ctx)
	if err != nil {
		s.D.Log.Warn("could not list the assignees without an id; it is tried again", "error", err)
		return false
	}
	done, given := true, 0
	unread := map[string]bool{}
	for _, r := range rows {
		if unread[r.ProjectID] {
			continue
		}
		n, err := s.identify(ctx, r)
		if err != nil {
			s.D.Log.Warn("could not give the assignees of a project their ids; it is tried again", "project", r.ProjectID, "error", err)
			done, unread[r.ProjectID] = false, true
		}
		given += int(n)
	}
	if len(rows) > 0 {
		s.D.Log.Info("gave the assignees from before the ids their id", "items", len(rows), "given", given)
	}
	return done
}

func (s Service) identify(ctx context.Context, r store.ListUnidentifiedHoldersRow) (int64, error) {
	project, err := s.q().GetProject(ctx, r.ProjectID)
	if err != nil {
		return 0, err
	}
	in := assignees.Project{ID: project.ID, Slug: project.Slug}
	h, err := s.D.Assignees.Identify(ctx, in, r.Assignee, r.ID, !r.AssigneeClaimed)
	if err != nil {
		var down *assignees.Unavailable
		if errors.As(err, &down) {
			return 0, down.Err
		}
		return 0, err
	}
	if h == nil {
		return 0, nil
	}
	return s.q().IdentifyHolder(ctx, store.IdentifyHolderParams{ID: r.ID, Was: r.Assignee, Name: h.Name, Type: h.Type, HolderID: h.ID})
}

// permitsHolder: an item of this archetype has an assignee.
func permitsHolder(archetype string) bool {
	return lifecycle.SpecOf(archetype).Permits(lifecycle.PropAssignee)
}
