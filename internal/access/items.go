package access

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What an agent without the project claim may write follows the items it holds
// (qits-5427). It holds an item when the item or an ancestor of it is assigned
// to it by its id; a refinement room holds the item its token names and what is
// below it.

// Ask is one thing a door is about to do to an item.
type Ask struct {
	verb verb
	item string
}

type verb int

const (
	change verb = iota
	take
	below
	displace
)

// Change: the item is written. The agent must hold it.
func Change(itemID string) Ask { return Ask{change, itemID} }

// ChangeOrTake: the write states nothing but the assignee. The agent must hold
// the item, or nobody holds it and the agent takes it for itself (Right.Taker).
func ChangeOrTake(itemID string) Ask { return Ask{take, itemID} }

// Below: an item is put below this one. The agent or nobody must hold it.
func Below(parentID string) Ask { return Ask{below, parentID} }

// Displace: the write moves this item, or what is below it, in its order. The
// agent or nobody must hold it.
func Displace(itemID string) Ask { return Ask{displace, itemID} }

// Items judges what a caller may do to work items.
type Items struct{ D *app.Deps }

// Right is what Allow allowed. A door calls Still in the transaction that
// writes. The zero value is of a caller who is not bound to what it holds.
type Right struct {
	c     caller.Caller
	bound bool
	asks  []Ask
	// taking: nobody holds the item, and the agent may only take it.
	taking bool
	// known: the agent's id needs no check at qits-workspaces, or had it.
	known bool
	// parents are the items above the asked ones, as Allow saw them.
	parents map[string]string
}

var (
	// errAskFirst: the agent is the holder by an id that is not checked yet.
	errAskFirst = errors.New("the agent's id is not checked")
	errMoved    = app.Errorf(http.StatusConflict, "The item or its holder was changed by others at the same time. Nothing was written; try again.")
)

// Allow is nil when c may do all of asks to items of the project. An agent
// without the project claim is judged by the items it holds, every other
// caller by RequireProject. An item that does not exist is left to the door.
// It may ask qits-workspaces, so no transaction may be open.
func (i Items) Allow(ctx context.Context, c caller.Caller, projectID string, asks ...Ask) (Right, error) {
	if !c.IsFreeAgent() {
		return Right{}, RequireProject(c, projectID)
	}
	r := Right{c: c, bound: true, asks: slices.Clone(asks), known: !c.IsProjectAgent()}
	q := store.New(i.D.DB)
	var err error
	if r.parents, err = parentsOf(ctx, q, r.items()); err != nil {
		return Right{}, err
	}
	rows, err := q.ListEntities(ctx, r.lineage())
	if err != nil {
		return Right{}, err
	}
	r.taking, err = r.judge(ctx, q, rows)
	if errors.Is(err, errAskFirst) {
		if err = i.requireStanding(ctx, c); err == nil {
			r.known = true
			r.taking, err = r.judge(ctx, q, rows)
		}
	}
	if err != nil {
		return Right{}, err
	}
	return r, nil
}

// requireStanding: a project agent holds items by its claim agent_id only
// while it is an ACTIVE standing agent at qits-workspaces.
func (i Items) requireStanding(ctx context.Context, c caller.Caller) error {
	a, err := i.D.Assignees.Agent(ctx, c.HolderID(), true)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		i.D.Log.Warn("could not check whether a project agent is active, so its write is refused", "agent", c.HolderID(), "error", err)
		return app.Errorf(http.StatusServiceUnavailable, "Whether this agent is active could not be checked: qits-workspaces does not answer. Nothing was written; try again.")
	case a == nil:
		return app.Errorf(http.StatusForbidden, "This token's agent is no active standing agent, so it holds no item.")
	}
	return nil
}

// Still judges the right again on the rows as they are now, and locks them and
// the items above them until the transaction ends. So nobody takes an item
// between the check and the write. Call it before the first write.
func (r Right) Still(ctx context.Context, tx *store.Queries) error {
	if !r.bound {
		return nil
	}
	rows, err := tx.LockEntities(ctx, r.lineage())
	if err != nil {
		return err
	}
	parents, err := parentsOf(ctx, tx, r.items())
	if err != nil {
		return err
	}
	if !maps.Equal(parents, r.parents) {
		return errMoved
	}
	takes, err := r.judge(ctx, tx, rows)
	if errors.Is(err, errAskFirst) || err == nil && takes && !r.taking {
		return errMoved
	}
	return err
}

// Taker refuses another holder than the caller itself for an item it may only
// take. typ and id are the holder the write states; "" for nobody.
func (r Right) Taker(typ, id string) error {
	if !r.taking || typ == apigen.AssigneeTypeAgent.String() && strings.EqualFold(id, r.c.HolderID()) {
		return nil
	}
	return app.Errorf(http.StatusForbidden, "An agent may take an item that nobody holds only for itself.")
}

func (r Right) items() []string {
	out := make([]string, len(r.asks))
	for i, a := range r.asks {
		out[i] = a.item
	}
	return out
}

// lineage are the asked items and all above them.
func (r Right) lineage() []string {
	ids := r.items()
	for _, p := range r.parents {
		ids = append(ids, p)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// parentsOf is the parent of each of ids and of each item above them.
func parentsOf(ctx context.Context, q *store.Queries, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for level := ids; len(level) > 0; {
		edges, err := q.ListMembershipsOf(ctx, level)
		if err != nil {
			return nil, err
		}
		level = nil
		for _, e := range edges {
			if _, seen := out[e.ChildID]; !seen {
				out[e.ChildID] = e.ParentID
				level = append(level, e.ParentID)
			}
		}
	}
	return out, nil
}

// judge is the refusal of the first ask that the holders in rows do not allow;
// takes says that nobody holds the item the agent may only take.
func (r Right) judge(ctx context.Context, q *store.Queries, rows []store.Entity) (takes bool, err error) {
	byID := make(map[string]store.Entity, len(rows))
	for _, e := range rows {
		byID[e.ID] = e
	}
	for _, a := range r.asks {
		item, there := byID[a.item]
		if !there {
			continue
		}
		mine, other, root, err := r.holderOf(ctx, q, byID, item)
		switch {
		case err != nil:
			return false, err
		case mine:
		case other == nil && (a.verb == below || a.verb == displace):
		case other == nil && a.verb == take && r.c.HolderID() != "" && takeable(item):
			if !r.known {
				return false, errAskFirst
			}
			takes = true
		default:
			return false, r.refusal(ctx, q, a.verb, item, other, root)
		}
	}
	return takes, nil
}

// holderOf goes up from item: mine when the agent holds one on the way, else
// other, the first that somebody holds; nil for none. root is the topmost.
func (r Right) holderOf(ctx context.Context, q *store.Queries, byID map[string]store.Entity, item store.Entity) (mine bool, other *store.Entity, root store.Entity, err error) {
	for e := item; ; {
		if refined, err := r.refines(ctx, q, e); err != nil || refined {
			return refined, nil, e, err
		}
		if r.holds(e) {
			if !r.known {
				return false, nil, e, errAskFirst
			}
			return true, nil, e, nil
		}
		if other == nil && isHeld(e) {
			held := e
			other = &held
		}
		parent, more := r.parents[e.ID]
		if !more {
			return false, other, e, nil
		}
		if e, more = byID[parent]; !more {
			return false, nil, e, errMoved
		}
	}
}

// holds: e is assigned to the calling agent, by its id.
func (r Right) holds(e store.Entity) bool {
	id := r.c.HolderID()
	return id != "" && e.AssigneeID != nil && e.AssigneeType != nil &&
		*e.AssigneeType == apigen.AssigneeTypeAgent.String() && strings.EqualFold(*e.AssigneeID, id)
}

// refines: the caller is the refinement room of e.
func (r Right) refines(ctx context.Context, q *store.Queries, e store.Entity) (bool, error) {
	named := r.c.RefinedEntity()
	if named == "" || named == e.ID {
		return named != "", nil
	}
	i, err := resolve.Item(ctx, q, e)
	return err == nil && i.QualifiedID != "" && strings.EqualFold(named, i.QualifiedID), err
}

func isHeld(e store.Entity) bool {
	return e.AssigneeID != nil || e.Assignee != nil && strings.TrimSpace(*e.Assignee) != ""
}

// takeable: only an epic and a ticket have an assignee.
func takeable(e store.Entity) bool {
	return e.Archetype == apigen.ArchetypeEpic.String() || e.Archetype == apigen.ArchetypeTicket.String()
}

// refusal says what is missing: who holds the item, and what to do.
func (r Right) refusal(ctx context.Context, q *store.Queries, v verb, item store.Entity, other *store.Entity, root store.Entity) error {
	name := func(e store.Entity) string {
		if i, err := resolve.Item(ctx, q, e); err == nil && i.QualifiedID != "" {
			return i.QualifiedID
		}
		return e.ID
	}
	rule := map[verb]string{
		change: "An agent may change only the items it holds", take: "An agent may change only the items it holds",
		below:    "An agent may put an item only below one that it or nobody holds",
		displace: "An agent may not move the items that others hold",
	}[v]
	if refined := r.c.RefinedEntity(); refined != "" && (v == change || v == take) {
		rule = "A refinement room may change only the item it refines, " + refined + ", and what is below it"
	}
	held := "nobody"
	hint := ""
	switch {
	case other != nil:
		if held = "somebody else"; other.Assignee != nil && strings.TrimSpace(*other.Assignee) != "" && !assignees.HoldsID(*other.Assignee) {
			held = strings.TrimSpace(*other.Assignee)
			if other.AssigneeType != nil && *other.AssigneeType == apigen.AssigneeTypeAgent.String() {
				held = "the agent " + held
			}
		}
		if other.ID != item.ID {
			held += " through " + name(*other)
		}
	case r.c.HolderID() == "" || !takeable(root):
	case root.ID == item.ID:
		hint = " Take it first."
	default:
		hint = " Take " + name(root) + " first."
	}
	return app.Errorf(http.StatusForbidden, "%s; %s is held by %s.%s", rule, name(item), held, hint)
}
