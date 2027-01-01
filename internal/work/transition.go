package work

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// entry is one entity's whole post-state (Java EntityTransition). Members
// it has no slot for are ignored, as Jackson ignores them.
type entry struct {
	archetype                              *string
	parent                                 *string
	position                               *int
	title, description, status, ticketType *string
	impetus, supersededBy, repoID          *string
	stated                                 statedHolder
	holder                                 holderChange
	expected                               expectation
	implementedAt                          *time.Time
	criteria                               []string
	outcome                                *string
}

// unreadable is the 400 of an entry Jackson would not read; why stands in
// for Jackson's own words.
func unreadable(why string) error {
	return badRequest("a transition entry is the entity in full: " + why)
}

// readEntry reads one entry; nil for a JSON null.
func readEntry(v json.RawMessage) (*entry, error) {
	kind := ojson.Kind(v)
	if kind == "" || kind == "null" {
		return nil, nil
	}
	body, err := ojson.Members(v)
	if err != nil {
		return nil, unreadable("Cannot deserialize value of type `EntityTransition` from " + jsonWord(kind) + " value")
	}
	if dv, ok := body.Get(wireDependsOn); ok && ojson.Kind(dv) != "null" {
		return nil, badRequest(dependsOnRetired)
	}
	e := &entry{}
	expected, body, why := splitExpected(body)
	if why != "" {
		return nil, badRequest(why)
	}
	e.expected = expected
	var assignee, assigneeType, assigneeID *string
	texts := []struct {
		name string
		to   **string
	}{{"title", &e.title}, {"description", &e.description}, {"status", &e.status}, {"impetus", &e.impetus},
		{wireAssignee, &assignee},
		{wireAssigneeType, &assigneeType}, {wireAssigneeID, &assigneeID}, {"supersededBy", &e.supersededBy}, {"repositoryId", &e.repoID}}
	for _, t := range texts {
		if *t.to, err = textMember(body, t.name); err != nil {
			return nil, err
		}
	}
	e.stated = statedHolderOf(body, assignee, assigneeType, assigneeID)
	if why := e.stated.refusal(); why != "" {
		return nil, badRequest(why)
	}
	enums := []struct {
		name, class string
		words       []string
		to          **string
	}{{"archetype", "Archetype", lifecycle.Archetypes, &e.archetype}, {"ticketType", "TicketType", lifecycle.TicketTypes, &e.ticketType},
		{"outcome", "WorkOutcome", lifecycle.Outcomes, &e.outcome}}
	for _, en := range enums {
		s, err := textMember(body, en.name)
		if err != nil {
			return nil, err
		}
		if s != nil && !slices.Contains(en.words, *s) {
			return nil, unreadable(fmt.Sprintf("Cannot deserialize value of type `%s` from String %q: not one of the values accepted for Enum class: [%s]",
				en.class, *s, strings.Join(en.words, ", ")))
		}
		*en.to = s
	}
	if s, err := textMember(body, "implementedAt"); err != nil {
		return nil, err
	} else if s != nil {
		t, perr := parseInstant(*s)
		if perr != nil {
			return nil, unreadable(fmt.Sprintf("Cannot deserialize value of type `java.time.Instant` from String %q", *s))
		}
		e.implementedAt = &t
	}
	if v, ok := body.Get("acceptanceCriteria"); ok && ojson.Kind(v) != "null" {
		items, isArray := ojson.Items(v)
		if !isArray {
			return nil, unreadable("Cannot deserialize value of type `java.util.ArrayList<java.lang.String>` from " + jsonWord(ojson.Kind(v)) + " value")
		}
		e.criteria = []string{}
		for _, it := range items {
			s, isText := scalarText(it)
			if !isText && ojson.Kind(it) != "null" {
				return nil, unreadable("Cannot deserialize value of type `java.lang.String` from " + jsonWord(ojson.Kind(it)) + " value")
			}
			e.criteria = append(e.criteria, s)
		}
	}
	if v, ok := body.Get("membership"); ok && ojson.Kind(v) != "null" {
		m, err := ojson.Members(v)
		if err != nil {
			return nil, unreadable("Cannot deserialize value of type `Membership` from " + jsonWord(ojson.Kind(v)) + " value")
		}
		if e.parent, err = textMember(m, "parent"); err != nil {
			return nil, err
		}
		if pv, ok := m.Get("position"); ok && ojson.Kind(pv) != "null" {
			var n int32
			if ojson.Kind(pv) != "number" || json.Unmarshal(pv, &n) != nil {
				return nil, unreadable("Cannot deserialize value of type `java.lang.Integer` from " + jsonWord(ojson.Kind(pv)) + " value")
			}
			p := int(n)
			e.position = &p
		}
	}
	return e, nil
}

func jsonWord(kind string) string {
	switch kind {
	case "object":
		return "Object"
	case "array":
		return "Array"
	case "string":
		return "String"
	case "bool":
		return "Boolean"
	}
	return "Number"
}

// textMember is a member read into a string as Jackson reads it: a scalar's
// text, nil for absent or null, a 400 for an object or an array.
func textMember(body ojson.Object, name string) (*string, error) {
	v, ok := body.Get(name)
	if !ok || ojson.Kind(v) == "null" {
		return nil, nil
	}
	s, isText := scalarText(v)
	if !isText {
		return nil, unreadable("Cannot deserialize value of type `java.lang.String` from " + jsonWord(ojson.Kind(v)) + " value")
	}
	return &s, nil
}

// stated is one keyed entry of a request.
type keyed struct {
	key string
	e   *entry
}

// readEntries reads the bulk body (Java WorkEntityDoors.entries); nil for
// a JSON null.
func readEntries(raw []byte) ([]keyed, error) {
	if k := ojson.Kind(raw); k == "" || k == "null" {
		return nil, nil
	}
	body, err := ojson.Members(raw)
	if err != nil {
		return nil, badRequest("a transition is a JSON object: {\"<id or qualified id>\": <the entity in full>, …}")
	}
	var out []keyed
	var refused []string
	for _, m := range body {
		if ojson.Kind(m.Value) == "object" {
			if inner, _ := ojson.Members(m.Value); inner != nil {
				if dv, ok := inner.Get(wireDependsOn); ok && ojson.Kind(dv) != "null" {
					refused = append(refused, m.Name+": "+dependsOnRetired)
					continue
				}
			}
		}
		e, err := readEntry(m.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, keyed{m.Name, e})
	}
	if len(refused) > 0 {
		return nil, badRequest(strings.Join(refused, "; "))
	}
	return out, nil
}

// put is PUT /work/{qualifiedId}: the transition of one entry, keyed by the
// row's id.
func (s Service) put(ctx context.Context, c caller.Caller, row store.Entity, raw []byte, overwrite bool) (Item, error) {
	e, err := readEntry(json.RawMessage(strings.TrimSpace(string(raw))))
	if err != nil {
		return Item{}, err
	}
	if _, err := s.items().Allow(ctx, c, row.ProjectID, access.Change(row.ID)); err != nil {
		return Item{}, err
	}
	if e == nil {
		return Item{}, badRequest("a PUT must state the entity: a JSON object")
	}
	out, err := s.transition(ctx, c, []keyed{{row.ID, e}}, overwrite)
	if err != nil {
		return Item{}, err
	}
	it, _ := out.Get(row.ID)
	return it.(Item), nil
}

// transition is POST /work/transition (Java WorkEntityDoors.transition over
// EntityTransitionService): the answer is keyed as the request was.
func (s Service) transition(ctx context.Context, c caller.Caller, request []keyed, overwrite bool) (*ojson.Map, error) {
	var stated []keyed
	asSent := map[string]string{}
	if len(request) > maxNamed {
		return nil, tooMany("entries", len(request))
	}
	if request != nil {
		var refused []string
		known := map[string]*string{} // each name is looked up once
		idOf := func(name *string) (*string, error) {
			if id, ok := known[*name]; ok {
				return id, nil
			}
			id, err := s.entityID(ctx, name)
			if err == nil {
				known[*name] = id
			}
			return id, err
		}
		for _, k := range request {
			id := k.key
			if strings.TrimSpace(id) != "" {
				resolved, err := idOf(&k.key)
				if err != nil {
					return nil, err
				}
				id = *resolved
			}
			if earlier, ok := asSent[id]; ok {
				refused = append(refused, earlier+" and "+k.key+" name the same entity")
				continue
			}
			asSent[id] = k.key
			if k.e != nil {
				k.e.expected.overwrite = overwrite
				for _, p := range []**string{&k.e.parent, &k.e.supersededBy} {
					if *p != nil && strings.TrimSpace(**p) != "" {
						r, err := idOf(*p)
						if err != nil {
							return nil, err
						}
						*p = r
					}
				}
			}
			stated = append(stated, keyed{id, k.e})
		}
		if len(refused) > 0 {
			return nil, badRequest(strings.Join(refused, "; "))
		}
	}
	right, err := s.requireAgentProjects(ctx, c, stated)
	if err != nil {
		return nil, err
	}
	by := changedBy(c)
	done, err := judgedAgain(func() (*transitioned, error) {
		judged, err := s.requireCreateAndPatchRules(ctx, c, stated)
		if err != nil {
			return nil, err
		}
		if err := normalise(stated); err != nil {
			return nil, err
		}
		return s.applyTransition(ctx, right, stated, judged, by)
	})
	if err != nil {
		return nil, err
	}
	// A closed item's room goes as the status move's does (qits-3441; Java
	// EntityResolutions.afterWrite): after the commit, since the batch has no
	// preview to act on, so a refused batch has discarded nothing.
	for _, w := range done.written {
		if w.r.Status != w.before && closes(w.r.Status) {
			s.D.RoomsOf().DiscardOf(ctx, w.r.ID)
		}
	}
	for _, w := range done.written {
		s.publishAssigned(ctx, c, w.r.Entity, w.holderBefore)
	}
	ideas.Announce(ctx, s.D, done.ideas)
	for _, w := range done.written {
		if w.cleared {
			reason := "cleared by transition to " + w.r.Status
			s.publishBlockChanged(ctx, w.r, &reason, by)
		}
	}
	var batch []moved
	projects := []string{}
	for _, w := range done.written {
		batch = append(batch, moved{r: w.r, before: w.before})
		if !slices.Contains(projects, w.r.ProjectID) {
			projects = append(projects, w.r.ProjectID)
		}
	}
	s.announceMoves(ctx, batch, by)
	for _, t := range done.told {
		s.announce(ctx, t)
	}
	for _, id := range done.unblocked {
		s.resumeHeld(ctx, id, platform)
	}
	for _, p := range projects {
		s.hint(p, hints.Epics, hints.Tickets)
	}
	// As the status API does; what these take too long for, the pass does.
	for began, i := time.Now(), 0; i < len(done.written) && time.Since(began) < sweepAtMove; i++ {
		if w := done.written[i]; w.r.Status != w.before && w.r.ReleaseDueAt != nil {
			s.deliver(ctx, w.r.Entity, deref(by), false)
		}
	}
	ids := make([]string, len(done.written))
	for i, w := range done.written {
		ids[i] = w.r.ID
	}
	needs, err := needsOf(ctx, s.q(), ids)
	if err != nil {
		return nil, err
	}
	byKey := ojson.New()
	now := s.D.Clock()
	items := make([]Item, len(done.written))
	answered := make([]answer[Item], len(done.written))
	for i, w := range done.written {
		items[i] = w.r.wire(s.slugOf(ctx, w.r.ProjectID), now, needs[w.r.ID])
		before := w.before
		items[i].StatusBefore, items[i].ChangedBy = &before, by
		answered[i] = answer[Item]{w.r, &items[i]}
	}
	s.named(ctx, answered...)
	for i, w := range done.written {
		key := w.r.ID
		if k, ok := asSent[key]; ok {
			key = k
		}
		byKey.Set(key, items[i])
	}
	return byKey, nil
}

// requireAgentProjects: a bound agent or desk writes only its project's
// rows and places them only under its project's rows. An agent without the
// project claim writes only the items it holds, and moves none into or within
// what somebody else holds.
func (s Service) requireAgentProjects(ctx context.Context, c caller.Caller, stated []keyed) (access.Right, error) {
	if c.IsFreeAgent() {
		asks, err := s.asksOf(ctx, stated)
		if err != nil {
			return access.Right{}, err
		}
		return s.items().Allow(ctx, c, "", asks...)
	}
	return access.Right{}, s.requireOwnRows(ctx, c, stated)
}

// asksOf is what the entries do: each writes its item, and one that changes
// its item's parent or position also writes the order below both parents.
func (s Service) asksOf(ctx context.Context, stated []keyed) ([]access.Ask, error) {
	ids := make([]string, len(stated))
	for i, k := range stated {
		ids[i] = k.key
	}
	edges, err := s.q().ListMembershipsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	now := map[string]store.EntityMembership{}
	for _, m := range edges {
		now[m.ChildID] = m
	}
	var asks []access.Ask
	for _, k := range stated {
		asks = append(asks, access.Change(k.key))
		if k.e == nil {
			continue
		}
		was, had := now[k.key]
		to := deref(k.e.parent)
		if had && to == was.ParentID && k.e.position != nil && *k.e.position == int(was.Position) {
			continue
		}
		if had {
			asks = append(asks, access.Displace(was.ParentID))
		}
		if to != "" && to != was.ParentID {
			asks = append(asks, access.Below(to))
		}
	}
	return asks, nil
}

// requireOwnRows is requireAgentProjects for a caller bound to a project.
func (s Service) requireOwnRows(ctx context.Context, c caller.Caller, stated []keyed) error {
	if len(stated) == 0 || !(c.IsBoundAgent(caller.Admin, caller.AdminAgent, caller.System) || c.IsDesk()) {
		return nil
	}
	var named []string
	for _, k := range stated {
		named = append(named, k.key)
		if k.e != nil && k.e.parent != nil {
			named = append(named, *k.e.parent)
		}
	}
	rows, err := s.q().ListEntities(ctx, named)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := access.RequireProject(c, r.ProjectID); err != nil {
			return err
		}
	}
	return nil
}

// requireCreateAndPatchRules: PUT and the transition write the assignee and
// the repository by the rules create and patch apply (qits-3422, Java
// WorkEntityDoors.requireCreateAndPatchRules), in patch's order: the
// expected assignee's 409 for every entry, then each repository's 404 or 400,
// then each assignee's 400 or 503. Both restate the whole row, so only a value
// that changes is judged: the held
// assignee or the bound repository restated passes. A repository is judged
// only where the stated archetype has one; elsewhere it is the transition's
// own 400. An absent or blank value
// clears, and clearing an assignee is a change of it too. An id naming no row
// is left to the transition's own 400. The answer is the holder each row was
// judged with.
func (s Service) requireCreateAndPatchRules(ctx context.Context, c caller.Caller, stated []keyed) (map[string]held, error) {
	judged := map[string]held{}
	if len(stated) == 0 {
		return judged, nil
	}
	ids := make([]string, 0, len(stated))
	for _, k := range stated {
		ids = append(ids, k.key)
	}
	rows, err := s.q().ListEntities(ctx, ids)
	if err != nil {
		return nil, err
	}
	current := make(map[string]*store.Entity, len(rows))
	for i := range rows {
		current[rows[i].ID] = &rows[i]
	}
	for _, k := range stated {
		cur := current[k.key]
		if cur == nil || k.e == nil {
			continue
		}
		k.e.holder = k.e.stated.against(heldBy(*cur))
		judged[cur.ID] = heldBy(*cur)
		if err := s.requireWaiting(ctx, c, *cur, k.e.holder, nil); err != nil {
			return nil, err
		}
		if err := s.requireExpected(ctx, *cur, k.e.holder, k.e.expected); err != nil {
			return nil, err
		}
	}
	type named struct{ project, repository string }
	known := map[named]*string{} // each repository is looked up once
	for _, k := range stated {
		cur := current[k.key]
		if cur == nil || k.e == nil || k.e.archetype == nil || !lifecycle.SpecOf(*k.e.archetype).Permits(apigen.EntityPropertyRepositoryID) {
			// An archetype with no repository is the transition's own 400.
			continue
		}
		repo := asWritten(k.e.repoID)
		if repo == "" || repo == deref(cur.RepositoryID) {
			continue
		}
		at := named{cur.ProjectID, repo}
		id, ok := known[at]
		if !ok {
			if id, err = s.repositoryIn(ctx, &repo, cur.ProjectID); err != nil {
				return nil, err
			}
			known[at] = id
		}
		k.e.repoID = id
	}
	for _, k := range stated {
		cur := current[k.key]
		if cur == nil || k.e == nil || k.e.archetype == nil || !permitsHolder(*k.e.archetype) {
			// An archetype with no assignee is the transition's own 400.
			continue
		}
		if k.e.holder, err = s.find(ctx, k.e.holder, k.e.stated, heldBy(*cur), cur.ProjectID); err != nil {
			return nil, err
		}
		// The name restated can be a new agent's: a change, seen only now.
		if err := s.requireExpected(ctx, *cur, k.e.holder, k.e.expected); err != nil {
			return nil, err
		}
	}
	return judged, nil
}

// asWritten is a stated value as the transition writes it: blank is none
// (""), anything else untouched.
func asWritten(v *string) string {
	if v == nil || strings.TrimSpace(*v) == "" {
		return ""
	}
	return *v
}

// normalise is Java EntityTransitionService.normalise.
func normalise(stated []keyed) error {
	if len(stated) == 0 {
		return badRequest("a transition must state at least one entity")
	}
	var refused []string
	for _, k := range stated {
		switch {
		case strings.TrimSpace(k.key) == "":
			refused = append(refused, "an entity id is required as the key of every entry")
		case k.e == nil:
			refused = append(refused, k.key+" states no target state — a transition entry is the entity in full")
		case k.e.archetype == nil:
			refused = append(refused, k.key+" states no archetype, and the target archetype is what it is judged as")
		}
	}
	if len(refused) > 0 {
		return badRequest(strings.Join(refused, "; "))
	}
	return nil
}

// written is one row a transition wrote.
type written struct {
	r            *row
	before       string
	holderBefore held
	cleared      bool
}

type transitioned struct {
	written []written
	// ideas are the idea statuses the transition moved.
	ideas []ideas.Change
	// told are the comments the transition wrote on the items it leaves waiting in vain.
	told []*toldComment
	// unblocked are the items whose last open need became impossible in this transition.
	unblocked []string
}

// applyTransition is Java EntityTransitionService.apply, in one
// transaction. The repository and holder rules of create and patch are
// asked before it, by requireCreateAndPatchRules (qits-3422); judged are the
// holders it saw, and errHolderMoved says that one changed since.
func (s Service) applyTransition(ctx context.Context, right access.Right, stated []keyed, judged map[string]held, by *string) (*transitioned, error) {
	var out *transitioned
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		if err := lockHolders(ctx, q, judged); err != nil {
			return err
		}
		ids := make([]string, len(stated))
		for i, k := range stated {
			ids[i] = k.key
		}
		rows, err := load(ctx, q, ids)
		if err != nil {
			return err
		}
		if err := refuseIssues(stated, rows); err != nil {
			return err
		}
		var wanted []string
		for _, k := range stated {
			if p := k.e.parent; p != nil && rows[*p] == nil {
				wanted = append(wanted, *p)
			}
		}
		parents, err := load(ctx, q, wanted)
		if err != nil {
			return err
		}
		violations, err := s.validateTransition(ctx, q, stated, rows, parents)
		if err != nil {
			return err
		}
		if len(violations) > 0 {
			return badRequest(strings.Join(violations, "; "))
		}
		for _, k := range stated {
			criteria := k.e.criteria
			if criteria == nil {
				criteria = []string{}
			}
			if !slices.Equal(criteria, rows[k.key].Criteria) {
				if err := s.requireCriteriaEditable(ctx, rows[k.key].Entity); err != nil {
					return err
				}
			}
		}
		if err := refuseTicketDone(stated, rows); err != nil {
			return err
		}
		if err := refuseGatedStatus(stated, rows); err != nil {
			return err
		}
		if err := refuseRefinerUnassign(stated, rows); err != nil {
			return err
		}
		now := s.D.Clock()
		out = &transitioned{}
		for _, k := range stated {
			r := rows[k.key]
			cur := &row{Entity: r.Entity, Criteria: slices.Clone(r.Criteria), Tags: r.Tags}
			w := written{r: r, before: r.Status, holderBefore: heldBy(r.Entity)}
			writeEntry(r, k.e, now)
			if w.before != r.Status {
				w.cleared = r.Blocked
				clearBlocks(&r.Entity, now)
			}
			if !sameRow(cur, r) {
				r.UpdatedAt = now
				if err := save(ctx, q, r.Entity); err != nil {
					return err
				}
				if k.e.holder.verdict != keepHolder {
					if err := saveHolder(ctx, q, r.Entity); err != nil {
						return err
					}
				}
				if !slices.Equal(cur.Criteria, r.Criteria) {
					if err := writeCriteria(ctx, q, r.ID, r.Criteria); err != nil {
						return err
					}
				}
			}
			out.written = append(out.written, w)
		}
		if err := replaceMemberships(ctx, q, stated, rows, now); err != nil {
			return err
		}
		for _, w := range out.written {
			root, err := auditRoot(ctx, q, w.r.ID)
			if err != nil {
				return err
			}
			if err := auditRow(ctx, q, now, w.r, root, "UPDATE", by); err != nil {
				return err
			}
		}
		named := make([]*string, len(out.written))
		for i, w := range out.written {
			named[i] = w.r.InspiredBy
		}
		out.ideas, err = ideas.Recompute(ctx, q, named, by, now)
		if err != nil {
			return err
		}
		for _, w := range out.written {
			told, unblocked, err := s.tellNeedersInVain(ctx, q, w.r, w.before)
			if err != nil {
				return err
			}
			out.told = append(out.told, told...)
			for _, id := range unblocked {
				if !slices.Contains(out.unblocked, id) {
					out.unblocked = append(out.unblocked, id)
				}
			}
		}
		return nil
	})
	return out, err
}

// writeEntry is Java EntityTransitionService.write: absent clears.
func writeEntry(r *row, e *entry, now time.Time) {
	a := *e.archetype
	spec := lifecycle.SpecOf(a)
	r.Archetype = a
	r.Title = deref(e.title)
	r.Description = blankToNil(e.description)
	if to := deref(blankToNil(e.status)); to != r.Status {
		r.Status = to
		releaseDue(&r.Entity, now)
	}
	if r.Status == lifecycle.Dropped {
		r.PreApprovedBy = nil
	}
	r.TicketType = e.ticketType
	r.Impetus = blankToNil(e.impetus)
	e.holder.apply(&r.Entity, now)
	r.SupersededByEntityID = blankToNil(e.supersededBy)
	r.Outcome = e.outcome
	r.RepositoryID = blankToNil(e.repoID)
	r.ImplementedAt = e.implementedAt
	if !spec.Permits(apigen.EntityPropertyImplementingAt) {
		r.ImplementingAt = nil
	}
	criteria := e.criteria
	if criteria == nil {
		criteria = []string{}
	}
	if !slices.Equal(criteria, r.Criteria) {
		r.Criteria = slices.Clone(criteria)
	}
	if !spec.Permits(apigen.EntityPropertyCreatedBy) {
		r.CreatedBy, r.CreatedByAgentID, r.CreatedByWorkID = nil, nil, nil
	}
	r.SlugScope = r.ProjectID
	if e.parent != nil {
		r.SlugScope = *e.parent
	}
	if a != apigen.ArchetypeTicket.String() {
		r.ErrorIssue = nil
	}
}

func refuseIssues(stated []keyed, rows map[string]*row) error {
	var refused []string
	for _, k := range stated {
		if *k.e.archetype == apigen.ArchetypeIssue.String() || (rows[k.key] != nil && rows[k.key].Archetype == apigen.ArchetypeIssue.String()) {
			refused = append(refused, k.key)
		}
	}
	if len(refused) > 0 {
		return conflict(strings.Join(refused, ", ") + ": an issue is not reshaped. The desk creates one through POST" +
			" /projects/api/work, and it moves through POST /projects/api/work/{qualifiedId}/status (qits work status).")
	}
	return nil
}

func refuseTicketDone(stated []keyed, rows map[string]*row) error {
	var refused []string
	for _, k := range stated {
		r := rows[k.key]
		word := deref(blankToNil(k.e.status))
		if word != lifecycle.Done || word == r.Status {
			continue
		}
		if r.Archetype == apigen.ArchetypeTicket.String() || *k.e.archetype == apigen.ArchetypeTicket.String() {
			refused = append(refused, k.key+" would move from "+r.Status+" to DONE")
		}
	}
	if len(refused) > 0 {
		return conflict(strings.Join(refused, "; ") + ": " + ticketDoneIsThePlatforms)
	}
	return nil
}

func scheduled(status string) bool {
	return lifecycle.WalkIndex(status) >= 0 && lifecycle.IsAtOrPast(status, lifecycle.ReadyForDev)
}

func refuseGatedStatus(stated []keyed, rows map[string]*row) error {
	var refused []string
	for _, k := range stated {
		r := rows[k.key]
		word := deref(blankToNil(k.e.status))
		if word == "" || word == r.Status || !lifecycle.IsStatus(r.Status) || !lifecycle.IsStatus(word) {
			continue
		}
		mv := k.key + " would move from " + r.Status + " to " + word
		switch {
		case r.Status == lifecycle.ReadyForDev || word == lifecycle.ReadyForDev:
			refused = append(refused, mv+": scheduling and unscheduling are moves of their own")
		case !scheduled(r.Status) && scheduled(word):
			refused = append(refused, mv+": that starts work nobody scheduled (READY_FOR_DEV)")
		default:
			if gates := lifecycle.GatesOn(*k.e.archetype, r.Status, word); len(gates) > 0 {
				refused = append(refused, mv+": that move has quality gates ("+strings.Join(gates, ", ")+")")
			}
		}
	}
	if len(refused) > 0 {
		return conflict(strings.Join(refused, "; ") + " — move it through POST /projects/api/work/{qualifiedId}/status, which judges the move")
	}
	return nil
}

func refuseRefinerUnassign(stated []keyed, rows map[string]*row) error {
	var refused []string
	for _, k := range stated {
		r := rows[k.key]
		if !isRefinerHeld(r.Entity) || k.e.holder.verdict != clearHolder {
			continue
		}
		target := deref(blankToNil(k.e.status))
		if target == "" {
			target = r.Status
		}
		if target == lifecycle.Reported || target == lifecycle.Refined {
			refused = append(refused, k.key+" cannot clear "+RefinerAssignee+" while "+target)
		}
	}
	if len(refused) > 0 {
		return conflict(strings.Join(refused, "; ") + " — unassign " + RefinerAssignee +
			" through PATCH /projects/api/work/{qualifiedId}, which atomically moves the item to READY_FOR_DEV")
	}
	return nil
}

// validateTransition is Java EntityTransitionService.validate: every
// violation of the stated state, in Java's order.
func (s Service) validateTransition(ctx context.Context, q *store.Queries, stated []keyed, rows, parents map[string]*row) ([]string, error) {
	var out []string
	for _, k := range stated {
		if rows[k.key] == nil {
			out = append(out, "there is no "+k.key+" to transition — a transition moves what exists and creates nothing")
		}
	}
	var named []string
	for _, k := range stated {
		if p := blankToNil(k.e.supersededBy); p != nil && rows[*p] == nil {
			named = append(named, strings.TrimSpace(*p))
		}
	}
	refs, err := load(ctx, q, named)
	if err != nil {
		return nil, err
	}
	for id, r := range rows {
		refs[id] = r
	}
	for _, k := range stated {
		r := rows[k.key]
		if r == nil {
			continue
		}
		out = append(out, finalityViolations(k, r)...)
		out = append(out, propertyViolations(k.e, r)...)
		out = append(out, outcomeViolations(k, r, refs)...)
		if p := k.e.parent; p != nil {
			parent := rows[*p]
			if parent == nil {
				parent = parents[*p]
			}
			if parent != nil && parent.ProjectID != r.ProjectID {
				out = append(out, k.key+" is in project "+resolve.SlugOrID(ctx, q, r.ProjectID)+" and "+*p+" is in project "+resolve.SlugOrID(ctx, q, parent.ProjectID)+
					" — a transition does not move work between projects")
			}
		}
	}
	slugs, err := slugViolations(ctx, q, stated, rows)
	if err != nil {
		return nil, err
	}
	out = append(out, slugs...)
	nesting, err := nestingViolations(ctx, q, stated, rows)
	if err != nil {
		return nil, err
	}
	return append(out, nesting...), nil
}

func finalityViolations(k keyed, r *row) []string {
	if !lifecycle.IsTerminal(r.Status) {
		return nil
	}
	if *k.e.archetype != r.Archetype {
		return []string{k.key + " is " + r.Status + " and cannot be re-archetyped from " + r.Archetype + " to " + *k.e.archetype +
			": " + lifecycle.Finality(r.Status)}
	}
	if word := blankToNil(k.e.status); word == nil || *word != r.Status {
		return []string{k.key + " is " + r.Status + " and cannot be moved to " + deref2(word) + ": " + lifecycle.Finality(r.Status)}
	}
	return nil
}

func propertyViolations(e *entry, r *row) []string {
	a := *e.archetype
	spec := lifecycle.SpecOf(a)
	has := func(p *string) bool { return p != nil && strings.TrimSpace(*p) != "" }
	present := map[apigen.EntityProperty]bool{
		apigen.EntityPropertyTitle: has(e.title), apigen.EntityPropertyDescription: has(e.description),
		apigen.EntityPropertyTicketType: has(e.ticketType), apigen.EntityPropertyImpetus: has(e.impetus),
		apigen.EntityPropertyAssignee: e.stated.names(), apigen.EntityPropertySupersededBy: has(e.supersededBy),
		apigen.EntityPropertyRepositoryID: has(e.repoID), apigen.EntityPropertyImplementedAt: e.implementedAt != nil,
		apigen.EntityPropertyAcceptanceCriteria: len(e.criteria) > 0, apigen.EntityPropertySlug: strings.TrimSpace(r.Slug) != "",
		apigen.EntityPropertyCreatedBy: spec.Permits(apigen.EntityPropertyCreatedBy) && has(r.CreatedBy),
		apigen.EntityPropertyStatus:    has(e.status),
	}
	status := deref(blankToNil(e.status))
	out := lifecycle.Validate(a, present, status, false)
	if spec.Permits(apigen.EntityPropertyAcceptanceCriteria) {
		out = append(out, criteriaRefusals("acceptanceCriteria", e.criteria)...)
	}
	if status == "" {
		out = append(out, lifecycle.MissingRequired(a, apigen.EntityPropertyStatus))
	}
	if e.impetus != nil && (r.Impetus == nil || *e.impetus != *r.Impetus) {
		if msg := textLengthRefusal("impetus", e.impetus, lifecycle.ImpetusLimit); msg != "" {
			out = append(out, msg)
		}
	}
	if e.description != nil && (r.Description == nil || *e.description != *r.Description) {
		if msg := textLengthRefusal("description", e.description, lifecycle.DescriptionLimit); msg != "" {
			out = append(out, msg)
		}
	}
	return out
}

func outcomeViolations(k keyed, r *row, refs map[string]*row) []string {
	var out []string
	d := newDrop(k.e.outcome, k.e.supersededBy)
	word := deref(blankToNil(k.e.status))
	dropped := word == lifecycle.Dropped
	legacy := dropped && r.Status == lifecycle.Dropped && r.Outcome == nil && k.e.outcome == nil
	switch {
	case dropped && !legacy:
		for _, why := range d.refusals(lifecycle.Dropped) {
			out = append(out, k.key+": "+why)
		}
	case !dropped && k.e.outcome != nil:
		out = append(out, k.key+": an outcome is recorded only on a DROPPED entity, and this one is stated "+deref2(k.e.status)+": leave outcome out")
	}
	if d.supersededBy != nil {
		var found *store.Entity
		if ref := refs[*d.supersededBy]; ref != nil {
			found = &ref.Entity
		}
		if why := referenceRefusal(r.Entity, *d.supersededBy, found); why != "" {
			out = append(out, k.key+": "+why)
		}
	}
	return out
}

func scopeOf(e *entry, r *row) string {
	if e.parent != nil {
		return *e.parent
	}
	return r.ProjectID
}

func slugViolations(ctx context.Context, q *store.Queries, stated []keyed, rows map[string]*row) ([]string, error) {
	isStated := map[string]bool{}
	var scopes []string
	for _, k := range stated {
		isStated[k.key] = true
		if r := rows[k.key]; r != nil {
			scopes = append(scopes, scopeOf(k.e, r))
		}
	}
	residents, err := q.ListBySlugScopes(ctx, scopes)
	if err != nil {
		return nil, err
	}
	occupied := map[string]map[string]string{}
	take := func(scope, slug, id string) string {
		if occupied[scope] == nil {
			occupied[scope] = map[string]string{}
		}
		if holder, ok := occupied[scope][slug]; ok {
			return holder
		}
		occupied[scope][slug] = id
		return ""
	}
	for _, res := range residents {
		if !isStated[res.ID] {
			take(res.SlugScope, res.Slug, res.ID)
		}
	}
	var out []string
	for _, k := range stated {
		r := rows[k.key]
		if r == nil {
			continue
		}
		scope := scopeOf(k.e, r)
		if holder := take(scope, r.Slug, k.key); holder != "" {
			out = append(out, "the slug "+r.Slug+" is already taken by "+holder+" under "+scope+
				" — a move keeps its slug, so "+k.key+" cannot become part of "+scope)
		}
	}
	return out, nil
}

// fact is one row's place in the tree (Java EntityFact).
type fact struct {
	id, archetype string
	parent        *string
}

type nestingViolation struct {
	id     string
	reason int
	msg    string
}

// nestingViolations is Java Nesting.check over the stated rows and the
// stored children of them.
func nestingViolations(ctx context.Context, q *store.Queries, stated []keyed, rows map[string]*row) ([]string, error) {
	intended := map[string]fact{}
	var order []string
	for _, k := range stated {
		if rows[k.key] != nil {
			intended[k.key] = fact{k.key, *k.e.archetype, k.e.parent}
			order = append(order, k.key)
		}
	}
	stored := map[string]*fact{}
	storedFacts := func(ids []string) error {
		var want []string
		for _, id := range ids {
			if _, ok := stored[id]; !ok {
				want = append(want, id)
			}
		}
		if len(want) == 0 {
			return nil
		}
		found, err := load(ctx, q, want)
		if err != nil {
			return err
		}
		for _, id := range want {
			if r := found[id]; r != nil {
				stored[id] = &fact{r.ID, r.Archetype, r.Parent}
			} else {
				stored[id] = nil
			}
		}
		return nil
	}
	subjects := slices.Clone(order)
	kids, err := q.ListChildrenOfAll(ctx, order)
	if err != nil {
		return nil, err
	}
	var kidIDs []string
	for _, e := range kids {
		if _, ok := intended[e.ChildID]; !ok && !slices.Contains(kidIDs, e.ChildID) {
			kidIDs = append(kidIDs, e.ChildID)
		}
	}
	if err := storedFacts(kidIDs); err != nil {
		return nil, err
	}
	for _, id := range kidIDs {
		if stored[id] != nil {
			subjects = append(subjects, id)
		}
	}
	resolve := func(id string) (*fact, error) {
		if f, ok := intended[id]; ok {
			return &f, nil
		}
		if err := storedFacts([]string{id}); err != nil {
			return nil, err
		}
		return stored[id], nil
	}
	var vs []nestingViolation
	for _, id := range subjects {
		subj, _ := resolve(id)
		if subj.parent == nil {
			if !lifecycle.SpecOf(subj.archetype).MayBeRoot {
				vs = append(vs, nestingViolation{id, 0, "a " + subj.archetype + " cannot stand on its own — it must be part of something"})
			}
			continue
		}
		cycle := nestingViolation{id, 3, "this would make " + id + " part of itself"}
		if *subj.parent == id {
			vs = append(vs, cycle)
			continue
		}
		parent, err := resolve(*subj.parent)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			vs = append(vs, nestingViolation{id, 1, "there is no " + *subj.parent + " to be part of"})
			continue
		}
		if lifecycle.SpecOf(parent.archetype).Depth >= lifecycle.SpecOf(subj.archetype).Depth {
			vs = append(vs, nestingViolation{id, 2, "a " + subj.archetype + " cannot be part of a " + parent.archetype})
			continue
		}
		seen := map[string]bool{id: true}
		walker := subj
		for step := 0; step < 64; step++ {
			if walker.parent == nil {
				break
			}
			if seen[*walker.parent] {
				vs = append(vs, cycle)
				break
			}
			seen[*walker.parent] = true
			if walker, err = resolve(*walker.parent); err != nil {
				return nil, err
			}
			if walker == nil {
				break
			}
		}
	}
	sort.SliceStable(vs, func(i, j int) bool {
		if vs[i].id != vs[j].id {
			return vs[i].id < vs[j].id
		}
		return vs[i].reason < vs[j].reason
	})
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.msg
	}
	return out, nil
}

// replaceMemberships is Java EntityTransitionService.replaceMemberships:
// each stated row placed under its parent at its position (clamped; absent
// appends), a row with no parent made a root, every affected parent's
// children numbered densely from 0.
func replaceMemberships(ctx context.Context, q *store.Queries, stated []keyed, rows map[string]*row, now time.Time) error {
	isStated := map[string]bool{}
	var affected []string
	add := func(p string) {
		if !slices.Contains(affected, p) {
			affected = append(affected, p)
		}
	}
	for _, k := range stated {
		isStated[k.key] = true
		if p := rows[k.key].Parent; p != nil {
			add(*p)
		}
	}
	for _, k := range stated {
		if k.e.parent != nil {
			add(*k.e.parent)
		}
	}
	ordered := map[string][]string{}
	edges, err := q.ListChildrenOfAll(ctx, affected)
	if err != nil {
		return err
	}
	for _, e := range edges {
		if !isStated[e.ChildID] {
			ordered[e.ParentID] = append(ordered[e.ParentID], e.ChildID)
		}
	}
	for _, k := range stated {
		r := rows[k.key]
		if k.e.parent == nil {
			if r.Parent != nil {
				if err := q.DeleteMembership(ctx, r.ID); err != nil {
					return err
				}
				r.Parent, r.Position = nil, nil
			}
			continue
		}
		p := *k.e.parent
		if r.Parent == nil {
			if err := q.InsertMembership(ctx, store.InsertMembershipParams{
				ID: r.ID, ParentID: p, ChildID: r.ID, Position: 0, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return err
			}
		}
		r.Parent = &p
		sibs := ordered[p]
		at := len(sibs)
		if k.e.position != nil {
			at = min(max(*k.e.position, 0), len(sibs))
		}
		ordered[p] = slices.Insert(sibs, at, r.ID)
	}
	for _, p := range affected {
		for i, child := range ordered[p] {
			if err := q.SetMembership(ctx, store.SetMembershipParams{ChildID: child, ParentID: p, Position: int32(i), UpdatedAt: now}); err != nil {
				return err
			}
			if r := rows[child]; r != nil && isStated[child] {
				pos := int32(i)
				r.Position = &pos
			}
		}
	}
	return nil
}
