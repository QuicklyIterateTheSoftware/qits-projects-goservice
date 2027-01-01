package work

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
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
		return deref(h.typ) == apigen.AssigneeTypeAgent.String() && strings.EqualFold(*h.id, id)
	}
	return name != "" && name == deref(h.name) && deref(h.typ) != apigen.AssigneeTypeUser.String()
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

// onlyHolder: the body states nothing but the assignee.
func onlyHolder(body ojson.Object) bool {
	for _, m := range body {
		if m.Name != wireAssignee && m.Name != wireAssigneeType && m.Name != wireAssigneeID {
			return false
		}
	}
	return hasHolder(body)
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
	setNameOnly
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

// changes: the write gives the item to somebody else, or to nobody. An old
// name that gets its id is the same holder.
func (c holderChange) changes(cur held) bool {
	switch c.verdict {
	case keepHolder, findAgain:
		return false
	case clearHolder:
		return cur.name != nil
	case setHolder:
		if cur.id == nil {
			return c.to.Name != strings.TrimSpace(deref(cur.name))
		}
		return c.to.Type != deref(cur.typ) || !strings.EqualFold(c.to.ID, *cur.id)
	case setNameOnly:
		return c.to.Name != strings.TrimSpace(deref(cur.name)) || cur.typ != nil || cur.id != nil
	}
	return true
}

// find looks the holder of c up among the users and the live agents, when it
// must be: 400 when it names nobody, 503 when the system to ask does not
// answer. The present name stated again never means an agent of another
// project.
func (s Service) find(ctx context.Context, c holderChange, h statedHolder, cur held, projectID string) (holderChange, error) {
	if c.verdict != findByName && c.verdict != findByID && c.verdict != findAgain {
		return c, nil
	}
	if c.verdict == findAgain && isRefinerName(h.name) && deref(cur.typ) != apigen.AssigneeTypeUser.String() {
		return holderChange{}, nil
	}
	project, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return c, err
	}
	in := assignees.Project{ID: project.ID, Slug: project.Slug}
	var found assignees.Holder
	switch c.verdict {
	case findByID:
		found, err = s.D.Assignees.ByID(ctx, in, *h.typ, *h.id)
	case findAgain:
		found, err = s.D.Assignees.ByNameWithin(ctx, in, *h.name)
	default:
		found, err = s.D.Assignees.ByName(ctx, in, *h.name)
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
	change := holderChange{setHolder, found}
	if c.verdict == findAgain && deref(cur.typ) == apigen.AssigneeTypeAgent.String() && cur.id != nil && change.changes(cur) {
		// The successor of a holder that is gone, or the namesake of a live one
		// of another project, which keeps the item.
		if present, err := s.D.Assignees.Agent(ctx, *cur.id, false); err != nil || present != nil {
			return holderChange{}, nil
		}
	}
	return change, nil
}

// apply writes c into r. An assignee a person or an agent wrote is claimed. An
// open item that its agent leaves to nobody is returned (giveback.go).
func (c holderChange) apply(r *store.Entity, now time.Time) {
	switch c.verdict {
	case clearHolder:
		if isOpenOfAgent(*r) {
			returned(r, now)
		}
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed = nil, nil, nil, false
	case setHolder:
		to := held{&c.to.Name, &c.to.Type, &c.to.ID}
		if to.same(heldBy(*r)) {
			return
		}
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed, r.ReturnedAt = to.name, to.typ, to.id, true, nil
	case setNameOnly:
		name := c.to.Name
		to := held{name: &name}
		if to.same(heldBy(*r)) {
			return
		}
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed, r.ReturnedAt = to.name, nil, nil, true, nil
	}
}

// holds: the calling agent holds e. A name means an agent of one project, so
// an agent of no project holds by its id alone, and namesake is no holder.
func (m mover) holds(e store.Entity) bool {
	if m.everywhere {
		return m.agentID != "" && e.AssigneeID != nil && heldBy(e).isAgent(m.agentID, "")
	}
	return !m.namesake && heldBy(e).isAgent(m.agentID, m.agentName)
}

// known is m, a namesake when it would hold e by its name alone and e's holder
// is an agent of another project, or it is not known of which.
func (s Service) known(ctx context.Context, m mover, e store.Entity) mover {
	if m.everywhere || !m.projectAgent || m.agentID != "" || e.AssigneeID == nil || strings.EqualFold(*e.AssigneeID, m.tokenID) || !m.holds(e) {
		return m
	}
	own, err := s.D.Assignees.OfProject(ctx, *e.AssigneeID, s.slugOf(ctx, m.project))
	if err != nil {
		s.D.Log.Warn("could not read whose agent holds an item, so its namesake does not schedule it", "item", e.ID, "error", err)
	}
	m.namesake = !own
	return m
}

// The codes of the 409 of a write that would take an item from its holder: its
// writer states another holder than the present one, or does not say that it
// means to (qits-5133).
const (
	AssigneeChanged = "ASSIGNEE_CHANGED"
	AssigneeHeld    = "ASSIGNEE_HELD"
)

// expectation is who the writer of an assignee says holds the item now
// (qits-5035). A nil name or id that was given says nobody.
type expectation struct {
	name, id       *string
	hasName, hasID bool
	// overwrite: the writer means to take the item from whoever holds it
	// (qits-5133). A stated holder must be the present one all the same.
	overwrite bool
}

// splitExpected takes the expectation out of body: the members left are what
// the write changes. why is what is wrong with its shape; "" for nothing.
func splitExpected(body ojson.Object) (e expectation, rest ojson.Object, why string) {
	var refused []string
	read := func(m ojson.Member) *string {
		if ojson.Kind(m.Value) == "null" {
			return nil
		}
		s, ok := ojson.Text(m.Value)
		if !ok {
			refused = append(refused, m.Name+" must be a string, or null for nobody")
		}
		return trimmed(&s)
	}
	for _, m := range body {
		switch m.Name {
		case wireExpectedName:
			e.name, e.hasName = read(m), true
			if e.name != nil {
				if _, name := assignees.SplitName(*e.name); name == "" {
					refused = append(refused, wireExpectedName+" names nobody: "+*e.name)
				}
			}
		case wireExpectedID:
			e.id, e.hasID = read(m), true
			if e.id != nil && !uuidShape.MatchString(*e.id) {
				refused = append(refused, wireExpectedID+" must be the id of a user or an agent (a UUID). To state a name, write "+wireExpectedName)
			}
		default:
			rest = append(rest, m)
		}
	}
	if len(refused) == 0 && e.hasName && e.hasID && (e.name == nil) != (e.id == nil) {
		refused = append(refused, wireExpectedName+" and "+wireExpectedID+" contradict each other: one says nobody. State one of them")
	}
	return e, rest, strings.Join(refused, "; ")
}

func (e expectation) given() bool { return e.hasName || e.hasID }

// fits: everything stated is true of the present holder.
func (e expectation) fits(cur held) bool {
	if e.name == nil && e.id == nil {
		return blank(cur.name)
	}
	return (e.name == nil || e.fitsName(cur)) && (e.id == nil || strings.EqualFold(*e.id, deref(cur.id)))
}

// fitsName: the stated name is the present holder's. A prefix is no
// contradiction to a name whose type is not known.
func (e expectation) fitsName(cur held) bool {
	if isName(*e.name, cur) {
		return true
	}
	typ, name := assignees.SplitName(*e.name)
	return typ != "" && cur.typ == nil && name == strings.TrimSpace(deref(cur.name))
}

// refusal says who holds item and, when the writer stated somebody, whom, and
// how the write would go through. An id is never shown.
func (e expectation) refusal(item string, cur held) string {
	now, expected := "nobody", ""
	if !blank(cur.name) {
		now = *cur.name
	}
	switch {
	case e.name != nil && !e.fitsName(cur):
		expected = ", not to " + *e.name
		if _, name := assignees.SplitName(*e.name); name == now && cur.typ != nil {
			now = strings.ToLower(*cur.typ) + ":" + now
		}
	case e.id != nil:
		expected = ", not to the holder that " + wireExpectedID + " names"
	}
	stated := wireExpectedName
	switch {
	case e.hasName && e.hasID:
		stated += " and " + wireExpectedID
	case e.hasID:
		stated = wireExpectedID
	}
	out := item + " is assigned to " + now + " now" + expected + ", so nothing was changed. "
	if blank(cur.name) {
		return out + "To assign it, send the same update without " + stated + "."
	}
	return out + "Ask the holder first. To hand it over on purpose, send the same update without " + stated + " and with " + overwriteWay + "."
}

// overwriteParam makes a write go through that the holder's 409 refused.
const (
	overwriteParam = "overwriteAssignee=true"
	overwriteWay   = "?" + overwriteParam + " (qits work update: --overwrite-assignee)"
)

// requireExpected: a write that changes who holds cur is a 409 when its
// writer states another holder than the present one, and when somebody holds
// the item and the writer neither states them nor says that it overwrites.
// That is so for everybody, also for the holder.
func (s Service) requireExpected(ctx context.Context, cur store.Entity, change holderChange, e expectation) error {
	now := heldBy(cur)
	if !change.changes(now) {
		return nil
	}
	refused := &app.HTTPError{Status: http.StatusConflict, Holder: strings.TrimSpace(deref(now.name))}
	switch {
	case e.given():
		if e.fits(now) {
			return nil
		}
		refused.Code, refused.Message = AssigneeChanged, e.refusal(s.nameOf(ctx, cur), now)
	case e.overwrite || blank(now.name):
		return nil
	default:
		refused.Code, refused.SendAgainWith = AssigneeHeld, overwriteParam
		refused.Message = s.nameOf(ctx, cur) + " is assigned to " + refused.Holder + ", so nothing was changed. Ask the holder first. " +
			"To hand it over on purpose, send the same update with " + overwriteWay + ". " +
			"An older qits without that option takes \"" + wireExpectedName + "\": " + quoted(refused.Holder) + " in the JSON."
	}
	return refused
}

// quoted is a text as JSON writes it.
func quoted(text string) string {
	raw, _ := json.Marshal(text) // a string always has a form
	return string(raw)
}

// errHolderMoved: the item got another holder between the judgement of a
// write and its transaction. Nothing is written; the write is judged again.
var errHolderMoved = errors.New("the assignee changed meanwhile")

const holderTries = 10

// judgedAgain runs write until no other write of the assignee came between
// its judgement and its transaction. So of two writers that state the same
// holder, the second is judged against the first one's holder.
func judgedAgain[T any](write func() (T, error)) (T, error) {
	for range holderTries - 1 {
		if out, err := write(); !errors.Is(err, errHolderMoved) {
			return out, err
		}
	}
	out, err := write()
	if errors.Is(err, errHolderMoved) {
		err = conflict("The assignee is being changed by others at the same time. Nothing was written; try again.")
	}
	return out, err
}

// lockHolders locks the rows of judged, by id, and is errHolderMoved when one
// has another holder than it was judged with. A row that is gone is left to
// the write.
func lockHolders(ctx context.Context, q *store.Queries, judged map[string]held) error {
	ids := make([]string, 0, len(judged))
	for id := range judged {
		ids = append(ids, id)
	}
	rows, err := q.LockEntities(ctx, ids)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if !judged[r.ID].same(heldBy(r)) {
			return errHolderMoved
		}
	}
	return nil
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
	if isRefinerName(&r.Assignee) {
		return 0, nil
	}
	project, err := s.q().GetProject(ctx, r.ProjectID)
	if err != nil {
		return 0, err
	}
	e, err := s.q().GetEntity(ctx, r.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	in := assignees.Project{ID: project.ID, Slug: project.Slug}
	h, err := s.D.Assignees.Identify(ctx, in, r.Assignee, resolve.ItemIn(project, e), !r.AssigneeClaimed)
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
	return lifecycle.SpecOf(archetype).Permits(apigen.EntityPropertyAssignee)
}
