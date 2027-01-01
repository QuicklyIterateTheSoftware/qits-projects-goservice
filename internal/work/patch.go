package work

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// patchMoves are the names a patch refuses, and the API that writes them.
var patchMoves = map[string]string{
	"status":    "a lifecycle move — POST /projects/api/work/{qualifiedId}/status",
	"archetype": "a reshape — state it through PUT /projects/api/work/{qualifiedId} or POST /projects/api/work/transition",
	"membership": "a reparent — state it through PUT /projects/api/work/{qualifiedId} or POST" +
		" /projects/api/work/transition",
	"supersededBy": "stated with a drop — POST /projects/api/work/{qualifiedId}/status with target" +
		" DROPPED, an outcome and supersededBy — or through PUT" +
		" /projects/api/work/{qualifiedId} or POST /projects/api/work/transition",
	"outcome": "stated with a drop — POST /projects/api/work/{qualifiedId}/status with target DROPPED and an outcome",
	"blocked": "the block — set it through POST /projects/api/work/{qualifiedId}/blocked",
}

// edit is one patch, read (Java EntityWrite). A nil field is untouched; a
// clear flag clears it.
type edit struct {
	title, description, impetus, ticketType, repositoryID *string
	clearDescription, clearImpetus                        bool
	// right is what lets the caller write.
	right                         access.Right
	stated                        statedHolder
	holder                        holderChange
	implementedAt, implementingAt *time.Time
	clearImplementedAt            bool
	criteria                      []string
	inspiredBy                    *string
	clearInspiredBy               bool
	priority                      *int32
	touchesPriority               bool
	tags                          []string
	relatedTo                     *string
	clearRelatedTo                bool
	errorIssue                    *string
	clearErrorIssue               bool
}

func (w edit) touchesMarker() bool {
	return w.implementedAt != nil || w.clearImplementedAt || w.implementingAt != nil
}

// touchesScope is what an epic's freeze holds: what the work is. Who holds it (the assignee), its
// tags, its rank and its idea are not scope, so they are written at every status (qits-4861).
func (w edit) touchesScope() bool {
	return w.title != nil || w.description != nil || w.clearDescription || w.impetus != nil || w.clearImpetus ||
		w.ticketType != nil || w.repositoryID != nil ||
		(!w.touchesMarker() && !w.stated.any && w.criteria == nil && w.inspiredBy == nil && !w.clearInspiredBy &&
			!w.touchesPriority && w.tags == nil)
}

// editable are the names a patch writes, and their registry property.
func editable(name string) (apigen.EntityProperty, bool) {
	s, ok := slotByWire(name)
	if !ok || isMove(s.prop) {
		return apigen.EntityProperty{}, false
	}
	return s.prop, true
}

func patchText(body ojson.Object, name string) *string {
	v, ok := body.Get(name)
	if !ok || ojson.Kind(v) == "null" {
		return nil
	}
	return text(body, name)
}

func cleared(body ojson.Object, name string) bool {
	v, ok := body.Get(name)
	return ok && ojson.Kind(v) == "null"
}

// readPatch is Java WorkEntityDoors.readPatch: every member judged, all
// refusals in one 400. body is without the expected assignee; whyExpected is
// what is wrong with that one.
func readPatch(archetype string, body ojson.Object, needRefusals []string, whyExpected string) (edit, error) {
	if len(body) == 0 {
		return edit{}, badRequest("a merge patch must name at least one property")
	}
	spec := lifecycle.SpecOf(archetype)
	var refused []string
	add := func(s string) {
		if s != "" {
			refused = append(refused, s)
		}
	}
	for _, m := range body {
		name, v := m.Name, m.Value
		prop, isEditable := editable(name)
		switch {
		case archetype == apigen.ArchetypeIssue.String() && (name == wireInspiredBy || name == wirePriority):
			add(name + " is not a property of an issue")
		case name == wireInspiredBy:
			add(inspiredByRefusal(v))
		case name == wirePriority:
			add(priorityRefusal(v))
		case name == wireTags:
			add(tagsRefusal(v))
		case name == wireNeeds:
			if !lifecycle.HasNeeds(archetype) {
				add(needsNotPermitted(archetype))
			} else {
				refused = append(refused, needsShapeRefusals(v)...)
				refused = append(refused, needRefusals...)
			}
		case name == wireDependsOn:
			add(dependsOnRetired)
		case name == wireErrorIssue:
			if !lifecycle.HasErrorIssue(archetype) {
				add(errorIssueNotPermitted(archetype))
			} else {
				add(errorIssueRefusal(v))
			}
		case patchMoves[name] != "":
			add(name + " is not written by a patch: it is " + patchMoves[name])
		case name == "slug" || name == "createdBy":
			add(name + " is server-owned and never written")
		case !isEditable:
			add("unknown property: " + name)
		case !spec.Permits(prop):
			add(lifecycle.NotPermitted(archetype, prop))
		case ojson.Kind(v) == "null":
			if s, _ := slotByWire(name); !s.clearable {
				add(name + " cannot be cleared")
			}
		case prop == apigen.EntityPropertyAcceptanceCriteria:
			add(listRefusal(name, v))
		case ojson.Kind(v) != "string":
			add(name + " must be a string")
		case name == "implementedAt" || name == "implementingAt":
			s, _ := ojson.Text(v)
			if _, err := parseInstant(s); err != nil {
				add(name + " must be an ISO-8601 instant: " + s)
			}
		}
	}
	stated := statedHolderOf(body, patchText(body, wireAssignee), patchText(body, wireAssigneeType), patchText(body, wireAssigneeID))
	add(stated.refusal())
	add(whyExpected)
	if len(refused) > 0 {
		return edit{}, badRequest(strings.Join(refused, "; "))
	}
	w := edit{
		stated: stated,
		title:  patchText(body, "title"), description: patchText(body, "description"),
		clearDescription: cleared(body, "description"), impetus: patchText(body, "impetus"),
		clearImpetus: cleared(body, "impetus"), ticketType: patchText(body, "ticketType"),
		repositoryID: patchText(body, "repositoryId"), clearImplementedAt: cleared(body, "implementedAt"),
		inspiredBy: patchText(body, wireInspiredBy), clearInspiredBy: cleared(body, wireInspiredBy),
		relatedTo: patchText(body, wireRelatedTo), clearRelatedTo: cleared(body, wireRelatedTo),
		errorIssue: patchText(body, wireErrorIssue), clearErrorIssue: cleared(body, wireErrorIssue),
	}
	if s := patchText(body, "implementedAt"); s != nil {
		t, _ := parseInstant(*s)
		w.implementedAt = &t
	}
	if s := patchText(body, "implementingAt"); s != nil {
		t, _ := parseInstant(*s)
		w.implementingAt = &t
	}
	if v, ok := body.Get("acceptanceCriteria"); ok {
		w.criteria, _ = stringItems(v)
		if w.criteria == nil {
			w.criteria = []string{}
		}
	}
	if v, ok := body.Get(wirePriority); ok {
		w.touchesPriority = true
		if ojson.Kind(v) != "null" {
			var n int32
			_ = json.Unmarshal(v, &n)
			w.priority = &n
		}
	}
	tv, tpresent := body.Get(wireTags)
	w.tags = tagsOf(tv, tpresent)
	return w, nil
}

// patch is PATCH /work/{qualifiedId} (Java WorkEntityDoors.patch).
func (s Service) patch(ctx context.Context, c caller.Caller, id string, raw []byte, overwrite bool) (Item, error) {
	return judgedAgain(func() (Item, error) { return s.patchOnce(ctx, c, id, raw, overwrite) })
}

func (s Service) patchOnce(ctx context.Context, c caller.Caller, id string, raw []byte, overwrite bool) (Item, error) {
	body, perr := ojson.Members(raw)
	expected, body, whyExpected := splitExpected(body)
	expected.overwrite = overwrite
	cur, err := loadOne(ctx, s.q(), id)
	if err != nil {
		return Item{}, err
	}
	if cur == nil {
		return Item{}, notFound(id)
	}
	may := access.Change(cur.ID)
	if perr == nil && onlyHolder(body) {
		may = access.ChangeOrTake(cur.ID)
	}
	right, err := s.items().Allow(ctx, c, cur.ProjectID, may)
	if err != nil {
		return Item{}, err
	}
	if cur.Archetype == apigen.ArchetypeIssue.String() && !isDeskCaller(c) && !c.HasAny(caller.Admin, caller.AdminAgent) {
		return Item{}, forbidden("Only the delivery desk, a person or an admin agent edits an issue.")
	}
	if perr == nil && body.Has(wireInspiredBy) {
		if err := access.RequireIdeaWriter(c); err != nil {
			return Item{}, err
		}
	}
	if perr != nil {
		return Item{}, badRequest("a merge patch must be a JSON object")
	}
	var needs []stated
	var needRefusals []string
	if v, ok := body.Get(wireNeeds); ok && lifecycle.HasNeeds(cur.Archetype) && len(needsShapeRefusals(v)) == 0 {
		if needs, err = s.statedNeeds(ctx, cur.ProjectID, cur.ID, needEntries(v, true)); err != nil {
			return Item{}, err
		}
		if needRefusals, err = s.needRefusals(ctx, cur.ID, needs); err != nil {
			return Item{}, err
		}
	}
	w, err := readPatch(cur.Archetype, body, needRefusals, whyExpected)
	if err != nil {
		return Item{}, err
	}
	w.right = right
	if w.stated.any {
		w.holder = w.stated.against(heldBy(cur.Entity))
		if err := s.requireWaiting(ctx, c, cur.Entity, w.holder, needs); err != nil {
			return Item{}, err
		}
		if err := s.requireExpected(ctx, cur.Entity, w.holder, expected); err != nil {
			return Item{}, err
		}
	}
	if w.relatedTo, err = s.entityID(ctx, w.relatedTo); err != nil {
		return Item{}, err
	}
	if w.repositoryID, err = s.repositoryIn(ctx, w.repositoryID, cur.ProjectID); err != nil {
		return Item{}, err
	}
	if w.stated.any {
		if w.holder, err = s.find(ctx, w.holder, w.stated, heldBy(cur.Entity), cur.ProjectID); err != nil {
			return Item{}, err
		}
		if err := right.Taker(w.holder.to.Type, w.holder.to.ID); err != nil {
			return Item{}, err
		}
		// The name restated can be a new agent's: a change, seen only now.
		if err := s.requireExpected(ctx, cur.Entity, w.holder, expected); err != nil {
			return Item{}, err
		}
	}
	var hadBlock blockState
	if needs != nil && lifecycle.RunsPhases(cur.Archetype) {
		prevNeeds, err := needsOf(ctx, s.q(), []string{cur.ID})
		if err != nil {
			return Item{}, err
		}
		hadBlock = blockOf(cur.Entity, s.D.Clock(), prevNeeds[cur.ID])
	}
	by := changedBy(c)
	var written *row
	if needs != nil && len(body) == 1 {
		written, err = s.replaceNeeds(ctx, right, cur, needs, by)
	} else {
		written, err = s.edit(ctx, c, cur, w, needs, by)
	}
	if err != nil {
		return Item{}, err
	}
	s.readStatedNeeds(ctx, written.ID, needs)
	s.hint(cur.ProjectID, hints.Epics, hints.Tickets)
	if lifecycle.RunsPhases(written.Archetype) {
		now := s.D.Clock()
		if written.Title != cur.Title {
			// A retitle tells the item's agent and its room (Java
			// AgentEntitySignals.onRetitled).
			s.signalTheAgent(ctx, written.Entity, now)
		} else if needs != nil {
			if after, err := needsOf(ctx, s.q(), []string{written.ID}); err == nil {
				b := blockOf(written.Entity, now, after[written.ID])
				if hadBlock.blocked != b.blocked || deref(hadBlock.source) != deref(b.source) {
					s.signalTheAgent(ctx, written.Entity, now)
				}
			}
		}
	}
	if needs != nil {
		// A needs write that leaves none unmet resumes the run they held
		// (Java WorkEntityDoors.resumeIfReleased).
		s.resumeHeld(ctx, written.ID, deref(by))
	}
	return s.answer(ctx, written, cur)
}

// answer is the written row with the edge as it was before the write, and
// its needs.
func (s Service) answer(ctx context.Context, written, before *row) (Item, error) {
	written.Parent, written.Position = before.Parent, before.Position
	needs, err := needsOf(ctx, s.q(), []string{written.ID})
	if err != nil {
		return Item{}, err
	}
	slug := s.slugOf(ctx, written.ProjectID)
	it := written.wire(slug, s.D.Clock(), needs[written.ID])
	s.named(ctx, answer[Item]{written, &it})
	withNeeds(&it, needs[written.ID])
	return it, nil
}

// projectAgentPrefix starts the subject of a project agent's token,
// tok-project-agent-<slug>-<name>.
const projectAgentPrefix = "tok-project-agent-"

// projectAgentOf is the agent's name in a project agent's subject; "" for
// another subject. A slug may hold hyphens, so it is the longest one of a
// project that fits.
func (s Service) projectAgentOf(ctx context.Context, subject string) string {
	of, ok := strings.CutPrefix(subject, projectAgentPrefix)
	if !ok {
		return ""
	}
	all, err := s.q().ListProjects(ctx)
	if err != nil {
		s.D.Log.Warn("could not read the projects, so an agent stays without its name", "error", err)
		return ""
	}
	slug, name := "", ""
	for _, p := range all {
		if n, ok := strings.CutPrefix(of, p.Slug+"-"); ok && n != "" && len(p.Slug) > len(slug) {
			slug, name = p.Slug, n
		}
	}
	return name
}

// projectAgentName is the project agent's name in projectID: its subject
// after tok-project-agent-<slug>-. The name of one without the project claim
// is the same in every project.
func (s Service) projectAgentName(ctx context.Context, c caller.Caller, projectID string) string {
	if c.IsFreeAgent() {
		return s.projectAgentOf(ctx, c.Subject())
	}
	if c.Claim(caller.ClaimProject) != projectID {
		return ""
	}
	slug := s.slugOf(ctx, projectID)
	prefix := projectAgentPrefix + slug + "-"
	if slug == "" || !strings.HasPrefix(c.Subject(), prefix) || len(c.Subject()) == len(prefix) {
		return ""
	}
	return strings.TrimPrefix(c.Subject(), prefix)
}

// replaceNeeds is a needs-only patch: no freeze and no status rule; the row
// is touched and audited.
func (s Service) replaceNeeds(ctx context.Context, right access.Right, cur *row, needs []stated, by *string) (*row, error) {
	now := s.D.Clock()
	r := *cur
	r.UpdatedAt = now
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		if err := writeNeeds(ctx, q, r.ID, needs, now); err != nil {
			return err
		}
		if err := save(ctx, q, r.Entity); err != nil {
			return err
		}
		root, err := auditRoot(ctx, q, r.ID)
		if err != nil {
			return err
		}
		return auditRow(ctx, q, now, &r, root, "UPDATE", by)
	})
	return &r, err
}

// moved is a row whose status a write moved.
type moved struct {
	r      *row
	before string
	// adminAgent is the bare name of the admin agent that moved an issue (""
	// when unnamed); nil for any other mover and item.
	adminAgent *string
}

// edit is Java WorkEntityService.edit, then the needs and the task's
// implementing mark.
func (s Service) edit(ctx context.Context, c caller.Caller, cur *row, w edit, needs []stated, by *string) (*row, error) {
	q := s.q()
	r := &row{Entity: cur.Entity, Criteria: slices.Clone(cur.Criteria), Tags: slices.Clone(cur.Tags), Parent: cur.Parent, Position: cur.Position,
		InspiredNumber: cur.InspiredNumber}
	var owner *store.Entity
	root := r.ID
	if lifecycle.FreezeOwner(r.Archetype) != "" {
		var err error
		if root, err = auditRoot(ctx, q, r.ID); err != nil {
			return nil, err
		}
		o, err := q.GetEntity(ctx, root)
		if err != nil {
			return nil, err
		}
		if o.Archetype == apigen.ArchetypeEpic.String() {
			owner = &o
		}
	}
	if owner != nil {
		if w.touchesScope() {
			if err := s.requireReported(ctx, *owner); err != nil {
				return nil, err
			}
		}
		if w.touchesMarker() {
			if err := s.requireBeingImplemented(ctx, *owner); err != nil {
				return nil, err
			}
		}
	}
	if w.title != nil {
		if strings.TrimSpace(*w.title) == "" {
			return nil, badRequest("title is required")
		}
		r.Title = *w.title
	}
	switch {
	case w.clearImpetus:
		r.Impetus = nil
	case w.impetus != nil:
		r.Impetus = w.impetus
	}
	switch {
	case w.clearDescription:
		r.Description = nil
	case w.description != nil:
		r.Description = w.description
	}
	if w.ticketType != nil {
		if !slices.Contains(lifecycle.TicketTypes, *w.ticketType) {
			return nil, badRequest("Unknown ticket type: " + *w.ticketType)
		}
		r.TicketType = w.ticketType
	}
	holderBefore := heldBy(cur.Entity)
	w.holder.apply(&r.Entity, s.D.Clock())
	if w.repositoryID != nil {
		r.RepositoryID = w.repositoryID
	}
	if w.criteria != nil {
		if why := criteriaRefusals("acceptanceCriteria", w.criteria); len(why) > 0 {
			return nil, badRequest(strings.Join(why, "; "))
		}
		if !slices.Equal(w.criteria, r.Criteria) {
			if err := s.requireCriteriaEditable(ctx, r.Entity); err != nil {
				return nil, err
			}
			r.Criteria = slices.Clone(w.criteria)
		}
	}
	switch {
	case w.clearInspiredBy:
		r.InspiredBy, r.InspiredNumber = nil, nil
	case w.inspiredBy != nil:
		idea, err := ideas.RequireInspirable(ctx, q, *w.inspiredBy, r.ProjectID)
		if err != nil {
			return nil, err
		}
		r.InspiredBy, r.InspiredNumber = &idea.ID, &idea.Number
	}
	if w.touchesPriority {
		if err := s.requireRankable(ctx, r.Entity); err != nil {
			return nil, err
		}
		r.Priority = 0
		if w.priority != nil {
			r.Priority = *w.priority
		}
	}
	if w.tags != nil && !slices.Equal(w.tags, r.Tags) {
		r.Tags = slices.Clone(w.tags)
	}
	statusBefore := r.Status
	piece := lifecycle.IsPlanPiece(r.Archetype)
	if w.implementingAt != nil {
		r.ImplementingAt = w.implementingAt
		if piece {
			if err := s.advanceTo(ctx, r, lifecycle.Implementing); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case w.clearImplementedAt:
		r.ImplementedAt = nil
		if piece && r.Status == lifecycle.Implemented {
			r.Status = lifecycle.ReadyForDev
			if r.ImplementingAt != nil {
				r.Status = lifecycle.Implementing
			}
		}
	case w.implementedAt != nil:
		r.ImplementedAt = w.implementedAt
		if piece {
			if err := s.advanceTo(ctx, r, lifecycle.Implemented); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case w.clearRelatedTo:
		r.RelatedTo = nil
	case w.relatedTo != nil:
		rel, err := q.GetEntity(ctx, *w.relatedTo)
		if err != nil || rel.ID == r.ID {
			return nil, badRequest("relatedTo must name another work item: " + *w.relatedTo)
		}
		if r.Archetype == apigen.ArchetypeIssue.String() {
			if err := s.requireIssueRelatedNeedsMet(ctx, q, rel); err != nil {
				return nil, err
			}
		}
		r.RelatedTo = w.relatedTo
	}
	switch {
	case w.clearErrorIssue:
		r.ErrorIssue = nil
	case w.errorIssue != nil:
		r.ErrorIssue = w.errorIssue
	}
	if err := requireShortIssue(r.Entity); err != nil {
		return nil, err
	}
	if w.impetus != nil {
		if err := requireTextLength("impetus", w.impetus, lifecycle.ImpetusLimit); err != nil {
			return nil, err
		}
	}
	if w.description != nil && r.Archetype != apigen.ArchetypeIssue.String() {
		if err := requireTextLength("description", w.description, lifecycle.DescriptionLimit); err != nil {
			return nil, err
		}
	}
	if v := lifecycle.Validate(r.Archetype, present(r), r.Status, false); len(v) > 0 {
		return nil, badRequest(strings.Join(v, "; "))
	}
	now := s.D.Clock()
	unassignsRefinerToReady := isRefinerHeld(cur.Entity) && lifecycle.RunsPhases(cur.Archetype) &&
		w.holder.verdict == clearHolder && (cur.Status == lifecycle.Reported || cur.Status == lifecycle.Refined)
	clearedBlock := false
	if unassignsRefinerToReady {
		if err := s.requireRefinerReleaseGates(ctx, q, r, cur, c); err != nil {
			return nil, err
		}
		clearedBlock = r.Blocked
		r.Status = lifecycle.ReadyForDev
		releaseDue(&r.Entity, now)
		clearBlocks(&r.Entity, now)
		r.PreApprovedBy = nil
		if v := lifecycle.Validate(r.Archetype, present(r), r.Status, false); len(v) > 0 {
			return nil, badRequest(strings.Join(v, "; "))
		}
	}
	dirty := !sameRow(cur, r)
	if dirty {
		r.UpdatedAt = now
	}
	var ideaChanges []ideas.Change
	var carried []moved
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := w.right.Still(ctx, q); err != nil {
			return err
		}
		if w.stated.any {
			if err := lockHolders(ctx, q, map[string]held{r.ID: holderBefore}); err != nil {
				return err
			}
			if unassignsRefinerToReady {
				locked, err := q.GetEntity(ctx, r.ID)
				if err != nil {
					return err
				}
				if locked.Status != cur.Status {
					return errHolderMoved
				}
			}
		}
		if dirty {
			if err := save(ctx, q, r.Entity); err != nil {
				return err
			}
			if w.holder.verdict != keepHolder {
				if err := saveHolder(ctx, q, r.Entity); err != nil {
					return err
				}
			}
			if !slices.Equal(cur.Criteria, r.Criteria) {
				if err := writeCriteria(ctx, q, r.ID, r.Criteria); err != nil {
					return err
				}
			}
			if !slices.Equal(cur.Tags, r.Tags) {
				if err := writeTags(ctx, q, r.ID, r.Tags); err != nil {
					return err
				}
			}
		}
		if err := auditRow(ctx, q, now, r, root, "UPDATE", by); err != nil {
			return err
		}
		if needs != nil {
			if err := writeNeeds(ctx, q, r.ID, needs, now); err != nil {
				return err
			}
		}
		var err error
		if unassignsRefinerToReady {
			if carried, err = s.carryRefinerDescendants(ctx, q, r, by, now); err != nil {
				return err
			}
		}
		ideaChanges, err = ideas.Recompute(ctx, q, []*string{cur.InspiredBy, r.InspiredBy}, by, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	ideas.Announce(ctx, s.D, ideaChanges)
	if clearedBlock {
		reason := "cleared by transition to " + r.Status
		s.publishBlockChanged(ctx, r, &reason, by)
	}
	var movedRows []moved
	if statusBefore != r.Status {
		movedRows = append(movedRows, moved{r: r, before: statusBefore})
	}
	movedRows = append(movedRows, carried...)
	if r.Archetype == apigen.ArchetypeTask.String() && w.implementingAt != nil {
		more, err := s.markImplementing(ctx, r, owner, *w.implementingAt, by)
		if err != nil {
			return nil, err
		}
		movedRows = append(movedRows, more...)
	}
	s.announceMoves(ctx, movedRows, by)
	if r.Archetype == apigen.ArchetypeTask.String() && w.implementingAt != nil {
		s.startEpic(ctx, owner, by)
	}
	s.publishAssigned(ctx, c, r.Entity, holderBefore)
	return r, nil
}

// sameRow: the write changed nothing.
func sameRow(a, b *row) bool {
	x, y := a.Entity, b.Entity
	return (x == y || equalEntity(x, y)) && slices.Equal(a.Criteria, b.Criteria) && slices.Equal(a.Tags, b.Tags)
}

func equalEntity(x, y store.Entity) bool {
	jx, _ := json.Marshal(x)
	jy, _ := json.Marshal(y)
	return string(jx) == string(jy)
}

// advanceTo moves a plan piece forward to target, unless it is there or
// past it; a DROPPED piece takes no marker.
func (s Service) advanceTo(ctx context.Context, r *row, target string) error {
	if r.Status == lifecycle.Dropped {
		return conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " is DROPPED: it was decided against, so it takes no marker." +
			" Reopen it first if the work is to be done after all.")
	}
	if lifecycle.WalkIndex(r.Status) >= 0 && lifecycle.IsAtOrPast(r.Status, target) {
		return nil
	}
	r.Status = target
	return nil
}

// markImplementing stamps the task's feature the first time a task starts
// and moves it to IMPLEMENTING, and starts the epic's implement phase
// (Java WorkEntityService.markImplementing).
func (s Service) markImplementing(ctx context.Context, task *row, epic *store.Entity, at time.Time, by *string) ([]moved, error) {
	if task.Parent == nil || epic == nil {
		return nil, nil
	}
	var out []moved
	now := s.D.Clock()
	err := s.inTx(ctx, func(q *store.Queries) error {
		f, err := loadOne(ctx, q, *task.Parent)
		if err != nil || f == nil || f.ImplementingAt != nil {
			return err
		}
		before := f.Status
		f.ImplementingAt = &at
		if f.Status != lifecycle.Dropped {
			_ = s.advanceTo(ctx, f, lifecycle.Implementing)
		}
		f.UpdatedAt = now
		if err := save(ctx, q, f.Entity); err != nil {
			return err
		}
		if before != f.Status {
			out = append(out, moved{r: f, before: before})
		}
		return auditRow(ctx, q, now, f, epic.ID, "UPDATE", by)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// startEpic is the epic's "implementation started" move a task's start
// makes (READY_FOR_DEV → IMPLEMENTING), through the status move as a
// machine, and only while the epic still stands where it was read.
func (s Service) startEpic(ctx context.Context, epic *store.Entity, by *string) {
	if epic == nil || !PhaseImplementStarts(epic.Status) {
		return
	}
	res, err := s.move(ctx, apigen.ArchetypeEpic.String(), epic.ID, epic.Status, lifecycle.StartedStatusOf(epic.Status), mover{name: by}, dropOutcome{})
	if err != nil {
		s.D.Log.Warn("could not start the epic's implementation", "epic", epic.ID, "error", err)
		return
	}
	s.afterMove(ctx, res, by)
}

// PhaseImplementStarts: a task's start moves the epic on from this status.
func PhaseImplementStarts(status string) bool {
	return lifecycle.PhaseStartedBy(status) == lifecycle.PhaseImplement && lifecycle.StartedStatusOf(status) != ""
}

// announceMoves publishes EntityTransitioned for one batch of moved rows
// and WorkNeedMet for the needs their moves met, and tells the agent of
// each epic and ticket its new state (Java EntityTransitionAnnouncer and
// AgentEntitySignals). A before of "" is a row the batch created (a
// supersede's successor).
func (s Service) announceMoves(ctx context.Context, rows []moved, by *string) {
	if len(rows) == 0 {
		return
	}
	q := s.q()
	now := s.D.Clock()
	name := s.userName(ctx, by)
	var entries []events.TransitionedEntity
	for _, m := range rows {
		r := m.r
		slug := s.slugOf(ctx, r.ProjectID)
		e := events.TransitionedEntity{
			EntityID: r.ID, ProjectID: s.slugOrID(ctx, r.ProjectID), Archetype: r.Archetype, Slug: r.Slug,
			Title: r.Title, Status: r.Status, ChangedBy: by, Number: r.Number,
			QualifiedID: qualify(slug, r.Number), ChangedByName: name, NeededBy: []string{}, NeededByQualifiedIDs: []string{},
		}
		if m.adminAgent != nil {
			label := adminAgentLabel(*m.adminAgent)
			e.ChangedByName = &label
			e.ChangedByAdminAgent = m.adminAgent
		}
		if m.before != "" {
			b := m.before
			e.StatusBefore = &b
		}
		if m.before != r.Status {
			e.NeededBy = neededBy(ctx, q, r.ID)
			e.NeededByQualifiedIDs = s.neededByQualified(ctx, e.NeededBy)
		}
		if edge, err := q.GetMembership(ctx, r.ID); err == nil {
			e.ParentID, e.Position = &edge.ParentID, &edge.Position
			if p, err := q.GetEntity(ctx, edge.ParentID); err == nil {
				e.ParentQualifiedID = qualify(slug, p.Number)
			}
		}
		entries = append(entries, e)
	}
	s.D.Publisher().Publish(ctx, events.NameEntityTransitioned, now, events.EntityTransitioned{
		Entities: entries, TransitionedAt: events.Instant(now),
	})
	for _, m := range rows {
		if lifecycle.RunsPhases(m.r.Archetype) {
			s.signalTheAgent(ctx, m.r.Entity, now)
		}
	}
	s.announceMet(ctx, rows)
}

// announceMet publishes WorkNeedMet for each need a move flipped to met, and
// tells the holder of an item whose last need it was.
func (s Service) announceMet(ctx context.Context, rows []moved) {
	q := s.q()
	byID := map[string]moved{}
	var idsMoved []string
	for _, m := range rows {
		if m.before == "" || m.before == m.r.Status {
			continue
		}
		byID[m.r.ID] = m
		idsMoved = append(idsMoved, m.r.ID)
	}
	if len(idsMoved) == 0 {
		return
	}
	waiting, err := q.NeedersOf(ctx, idsMoved)
	if err != nil {
		return
	}
	now := s.D.Clock()
	var released []string
	notes := map[string][]string{} // what the holder of a waiting item is told besides
	hinted := map[string]bool{}
	flipped := map[string]store.Entity{}
	for _, w := range waiting {
		m := byID[w.NeededEntityID]
		if (lifecycle.NeedReached(m.before, w.Status) || lifecycle.NeedImpossible(m.r.Archetype, m.before, w.Status)) &&
			!lifecycle.NeedReached(m.r.Status, w.Status) && !lifecycle.NeedImpossible(m.r.Archetype, m.r.Status, w.Status) {
			// It is open again, so that the holder is told again.
			if err := q.SetOutsideNeedsTold(ctx, store.SetOutsideNeedsToldParams{Ids: []string{w.EntityID}}); err != nil {
				s.D.Log.Warn("a need that is open again was not noted", "item", w.EntityID, "error", err)
			}
		}
		waiter, err := q.GetEntity(ctx, w.EntityID)
		if err != nil {
			continue
		}
		if waiter.ProjectID != m.r.ProjectID && !hinted[waiter.ID] {
			// The move's own hint reaches the moved item's project only.
			hinted[waiter.ID] = true
			s.hint(waiter.ProjectID, hints.TopicOf(waiter.Archetype))
		}
		wasMet, nowMet := lifecycle.NeedReached(m.before, w.Status), lifecycle.NeedReached(m.r.Status, w.Status)
		if wasMet != nowMet {
			flipped[waiter.ID] = waiter
		}
		if wasMet || !nowMet {
			continue
		}
		all, _ := needsOf(ctx, q, []string{w.EntityID})
		s.D.Publisher().Publish(ctx, events.NameWorkNeedMet, now, events.WorkNeedMet{
			ProjectID: s.slugOrID(ctx, waiter.ProjectID), EntityID: w.EntityID, QualifiedID: qualify(s.slugOf(ctx, waiter.ProjectID), waiter.Number),
			NeededEntityID: m.r.ID, NeededQualifiedID: qualify(s.slugOf(ctx, m.r.ProjectID), m.r.Number), Status: w.Status,
			NeededStatus: m.r.Status, AllMet: unmet(all[w.EntityID]) == 0, MetAt: events.Instant(now),
			Kind: apigen.NeedKindItem.String(),
		})
		if m.adminAgent != nil {
			notes[w.EntityID] = append(notes[w.EntityID], renderQualified(s.slugOf(ctx, m.r.ProjectID), m.r.Number)+" was resolved by "+adminAgentLabel(*m.adminAgent)+
				", not by a person. The reason is on its thread.")
		}
		if openNeeds(all[w.EntityID]) == 0 && !slices.Contains(released, w.EntityID) {
			released = append(released, w.EntityID)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(flipped)) {
		if _, movedItself := byID[id]; movedItself {
			continue
		}
		waiter := flipped[id]
		if closed(waiter) || !lifecycle.RunsPhases(waiter.Archetype) {
			continue
		}
		all, err := needsOf(ctx, q, []string{id})
		if err != nil {
			continue
		}
		after := all[id]
		before := make([]need, len(after))
		copy(before, after)
		for i, n := range before {
			if m, ok := byID[n.id]; ok {
				before[i].Met = lifecycle.NeedReached(m.before, n.Status)
			}
		}
		wasB, curB := blockOf(waiter, now, before), blockOf(waiter, now, after)
		if wasB.blocked != curB.blocked || deref(wasB.source) != deref(curB.source) {
			s.signalTheAgent(ctx, waiter, now)
		}
	}
	// The runs the met needs held resume (Java NeedsMetResume).
	for _, id := range slices.Sorted(maps.Keys(notes)) {
		if !slices.Contains(released, id) {
			s.tellMetByItem(ctx, id, strings.Join(notes[id], " "))
		}
	}
	for _, id := range released {
		s.tellMetByItem(ctx, id, strings.Join(notes[id], " "))
		s.resumeHeld(ctx, id, platform)
	}
}
