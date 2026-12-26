package work

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// get is GET /work/{qualifiedId}: the item with its needs.
func (s Service) get(ctx context.Context, e store.Entity) (Item, error) {
	r, err := loadOne(ctx, s.q(), e.ID)
	if err != nil {
		return Item{}, err
	}
	if r == nil {
		return Item{}, notFound(e.ID)
	}
	it, err := s.answer(ctx, r, r)
	if err != nil || e.CreatedBy == nil {
		return it, err
	}
	if n := s.authorName(ctx, e.ProjectID, *e.CreatedBy); n != nil {
		it.CreatedByName = *n
	}
	return it, nil
}

// children is GET /work/{qualifiedId}/children: an epic's features or a
// feature's tasks, in position order, with their needs.
func (s Service) children(ctx context.Context, parent store.Entity) ([]Item, error) {
	out := []Item{}
	var of []*row
	kind := lifecycle.ChildKind(parent.Archetype)
	if kind == "" {
		return out, nil
	}
	q := s.q()
	edges, err := q.ListChildren(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	var childIDs []string
	for _, m := range edges {
		childIDs = append(childIDs, m.ChildID)
	}
	rows, err := load(ctx, q, childIDs)
	if err != nil {
		return nil, err
	}
	needs, err := needsOf(ctx, q, childIDs)
	if err != nil {
		return nil, err
	}
	slug := s.slugOf(ctx, parent.ProjectID)
	now := s.D.Clock()
	for _, id := range childIDs {
		r := rows[id]
		if r == nil || r.Archetype != kind {
			continue
		}
		it := r.wire(slug, now)
		withNeeds(&it, needs[id])
		out, of = append(out, it), append(of, r)
	}
	answered := make([]answer[Item], len(out))
	for i := range out {
		answered[i] = answer[Item]{of[i], &out[i]}
	}
	s.named(ctx, answered...)
	return out, nil
}

// createChild is POST /work/{qualifiedId}/children: the create of a
// feature under an epic or a task under a feature.
func (s Service) createChild(ctx context.Context, c caller.Caller, parent store.Entity, raw []byte) (Item, error) {
	kind := lifecycle.ChildKind(parent.Archetype)
	if kind == "" {
		return Item{}, conflict("A " + strings.ToLower(lifecycle.Noun(parent.Archetype)) +
			" has no children: only an epic (its features) and a feature (its tasks) do.")
	}
	body, err := ojson.Members(raw)
	if err != nil {
		return Item{}, badRequest("a child must be a JSON object")
	}
	var named []string
	for _, n := range []string{"archetype", wireParent, wireProject} {
		if body.Has(n) {
			named = append(named, n)
		}
	}
	if len(named) > 0 {
		verb := " are"
		if len(named) == 1 {
			verb = " is"
		}
		return Item{}, badRequest(strings.Join(named, ", ") + verb +
			" decided by the path: the parent is the entity it names, and the child's archetype is " + kind)
	}
	a, _ := ojson.Marshal(kind)
	p, _ := ojson.Marshal(parent.ID)
	full := append(ojson.Object{{Name: "archetype", Value: a}, {Name: wireParent, Value: p}}, body...)
	return s.create(ctx, c, full)
}

// listQuery is GET /projects/{project}/work's query.
type listQuery struct {
	archetype, status, parent, outcome, supersededBy, tag, assignee *string
	assigneeID                                                      *string
	unassigned, active, order, limit, errorIssue                    *string
}

func blank(s *string) bool { return s == nil || strings.TrimSpace(*s) == "" }

func flag(name string, v *string) (bool, error) {
	if v == nil {
		return false, nil
	}
	if *v == "true" {
		return true, nil
	}
	return false, badRequest(name + " must be true")
}

const maxListLimit = 200

// listFilter is a listQuery that was read; "", false and 0 filter nothing.
type listFilter struct {
	kind, word, closedAs, tag, holder, holderID string
	parentID, successorID, errorIssue           string
	takeable, activeOnly, byPriority            bool
	limit                                       int
}

// filter reads all of lq but the items it names, or is its 400.
func (lq listQuery) filter() (f listFilter, _ error) {
	if lq.errorIssue != nil && !errorIssueShape.MatchString(*lq.errorIssue) {
		return f, badRequest(errorIssueMalformed(*lq.errorIssue))
	}
	f.errorIssue = deref(lq.errorIssue)
	if lq.assignee != nil {
		if f.holder = strings.TrimSpace(*lq.assignee); f.holder == "" {
			return f, badRequest("assignee must not be blank")
		}
	}
	var err error
	if f.takeable, err = flag("unassigned", lq.unassigned); err != nil {
		return f, err
	}
	if f.holder != "" && f.takeable {
		return f, badRequest("assignee and unassigned exclude each other")
	}
	if lq.assigneeID != nil {
		if f.holderID = strings.TrimSpace(*lq.assigneeID); !uuidShape.MatchString(f.holderID) {
			return f, badRequest("assigneeId must be the id of a user or an agent (a UUID); by name, use assignee")
		}
		if f.takeable {
			return f, badRequest("assigneeId and unassigned exclude each other")
		}
	}
	if f.activeOnly, err = flag("active", lq.active); err != nil {
		return f, err
	}
	if lq.order != nil && *lq.order != "priority" {
		return f, badRequest("order must be priority")
	}
	f.byPriority = lq.order != nil
	if lq.limit != nil {
		n, err := strconv.Atoi(strings.TrimSpace(*lq.limit))
		if err != nil || n < 1 || n > maxListLimit {
			return f, badRequest("limit must be an integer from 1 to 200")
		}
		f.limit = n
	}
	if !blank(lq.tag) {
		t, ok := lifecycle.ParseTag(*lq.tag)
		if !ok {
			return f, badRequest("Unknown tag: " + *lq.tag + " — one of " + strings.Join(lifecycle.Tags, ", "))
		}
		f.tag = t
	}
	if !blank(lq.archetype) {
		if f.kind = strings.ToUpper(strings.TrimSpace(*lq.archetype)); !lifecycle.IsArchetype(f.kind) {
			return f, badRequest("Unknown archetype: " + *lq.archetype)
		}
	}
	if !blank(lq.status) {
		if f.word = strings.ToUpper(strings.TrimSpace(*lq.status)); !lifecycle.IsStatus(f.word) {
			return f, badRequest("Unknown status: " + *lq.status)
		}
	}
	if f.kind != "" && f.word != "" && !lifecycle.IsLegalStatus(f.kind, f.word) {
		return f, badRequest("Unknown status: " + *lq.status)
	}
	if !blank(lq.outcome) {
		o, ok := lifecycle.ParseOutcome(*lq.outcome)
		if !ok {
			return f, badRequest("Unknown outcome: " + *lq.outcome + " — one of " + strings.Join(lifecycle.Outcomes, ", "))
		}
		f.closedAs = o
	}
	return f, nil
}

// keeps: r passes every filter but the one for takeable work.
func (f listFilter) keeps(r *row) bool {
	return (f.kind == "" || r.Archetype == f.kind) &&
		(f.word == "" || r.Status == f.word) &&
		(f.parentID == "" || deref(r.Parent) == f.parentID) &&
		(f.closedAs == "" || deref(r.Outcome) == f.closedAs) &&
		(f.successorID == "" || deref(r.SupersededByEntityID) == f.successorID) &&
		(f.tag == "" || hasTag(r.Tags, f.tag)) &&
		(f.errorIssue == "" || deref(r.ErrorIssue) == f.errorIssue) &&
		(f.holder == "" || strings.TrimSpace(deref(r.Assignee)) == f.holder) &&
		(f.holderID == "" || strings.EqualFold(deref(r.AssigneeID), f.holderID)) &&
		(!f.activeOnly || r.Status != lifecycle.Verified && r.Status != lifecycle.Done && r.Status != lifecycle.Dropped)
}

// kept are the rows that pass the filters, in the order asked for.
func (f listFilter) kept(rows []*row) []*row {
	var out []*row
	for _, r := range rows {
		if f.keeps(r) {
			out = append(out, r)
		}
	}
	if f.byPriority {
		sort.SliceStable(out, func(i, j int) bool { return backlogLess(out[i], out[j]) })
	}
	return out
}

// cut are the first rows up to the limit.
func (f listFilter) cut(rows []*row) []*row {
	if f.limit > 0 && len(rows) > f.limit {
		return rows[:f.limit]
	}
	return rows
}

// list is GET /projects/{project}/work (Java WorkEntityDoors.list).
func (s Service) list(ctx context.Context, project string, lq listQuery) ([]Summary, error) {
	f, err := lq.filter()
	if err != nil {
		return nil, err
	}
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return nil, err
	}
	for _, named := range []struct {
		raw *string
		id  *string
	}{{lq.parent, &f.parentID}, {lq.supersededBy, &f.successorID}} {
		if !blank(named.raw) {
			e, err := s.resolve(ctx, *named.raw)
			if err != nil {
				return nil, err
			}
			*named.id = e.ID
		}
	}
	rows, err := s.treeOrder(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	kept := f.kept(rows)
	needs := map[string][]need{}
	if len(kept) > 0 {
		if needs, err = projectNeeds(ctx, s.q(), p.ID); err != nil {
			return nil, err
		}
	}
	if f.takeable {
		now := s.D.Clock()
		kept = slices.DeleteFunc(kept, func(r *row) bool { return !isTakeable(r, now, needs[r.ID]) })
	}
	return s.summaries(ctx, slugs{p.ID: p.Slug}, rows, f.cut(kept), needs), nil
}

// listHeld is GET /work?assigneeId=: what one user or agent holds, in every
// project.
func (s Service) listHeld(ctx context.Context, lq listQuery) ([]Summary, error) {
	if lq.assigneeID == nil {
		return nil, badRequest("assigneeId is required: the id of the user or the agent whose items to list")
	}
	f, err := lq.filter()
	if err != nil {
		return nil, err
	}
	read, err := s.q().ListHolderEntityRows(ctx, store.ListHolderEntityRowsParams{Excerpted: excerpted, Lead: leadLimit, HolderID: f.holderID})
	if err != nil {
		return nil, err
	}
	es := make([]store.Entity, len(read))
	for i, e := range read {
		es[i] = listEntity(store.ListProjectEntityRowsRow(e))
	}
	rows, err := s.inTreeOrder(ctx, es)
	if err != nil {
		return nil, err
	}
	projects, err := s.q().ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	in := slugs{}
	for _, p := range projects {
		in[p.ID] = p.Slug
	}
	kept := f.cut(f.kept(rows))
	ids := make([]string, len(kept))
	for i, r := range kept {
		ids[i] = r.ID
	}
	needs, err := needsOf(ctx, s.q(), ids)
	if err != nil {
		return nil, err
	}
	return s.summaries(ctx, in, rows, kept, needs), nil
}

// summaries are the answer of a list: only the rows answered pay for their
// summary and its excerpt. in are the projects of the rows, and read are all
// rows that were read.
func (s Service) summaries(ctx context.Context, in slugs, read, kept []*row, needs map[string][]need) []Summary {
	now := s.D.Clock()
	out := make([]Summary, len(kept))
	answered := make([]answer[Summary], len(kept))
	for i, r := range kept {
		out[i] = r.summary(in[r.ProjectID], now, needs[r.ID])
		answered[i] = answer[Summary]{r, &out[i]}
	}
	s.namedRows(ctx, in, read, answered...)
	return out
}

// isTakeable is Java Takeable: open, unassigned, unblocked, untagged epics
// and tickets whose needs are met. It reads what the row's summary would
// answer as blocked and unmet without building the summary.
func isTakeable(r *row, now time.Time, needs []need) bool {
	statuses := []string{lifecycle.Reported, lifecycle.ReadyForDev, lifecycle.Implementing, lifecycle.Implemented, lifecycle.Verifying}
	return (r.Archetype == apigen.ArchetypeEpic.String() || r.Archetype == apigen.ArchetypeTicket.String()) &&
		strings.TrimSpace(deref(r.Assignee)) == "" && slices.Contains(statuses, r.Status) &&
		(lifecycle.RunsNoPhase(r.Archetype) || !blockOf(r.Entity, now).blocked) &&
		!hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) && !hasTag(r.Tags, apigen.WorkTagCondition.String()) &&
		unmet(needs) == 0
}

// backlogLess is Java BacklogOrder: bugs first, then priority high to low,
// then oldest, then id.
func backlogLess(a, b *row) bool {
	ab, bb := deref(a.TicketType) == "BUG", deref(b.TicketType) == "BUG"
	if ab != bb {
		return ab
	}
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// treeOrder is the project's rows: each root oldest first, followed depth
// first by its descendants in position order; orphans last. They are list
// rows: a description is only the lead of an item the list excerpts.
func (s Service) treeOrder(ctx context.Context, projectID string) ([]*row, error) {
	read, err := s.q().ListProjectEntityRows(ctx, store.ListProjectEntityRowsParams{
		Excerpted: excerpted, Lead: leadLimit, ProjectID: projectID,
	})
	if err != nil {
		return nil, err
	}
	es := make([]store.Entity, len(read))
	for i, e := range read {
		es[i] = listEntity(e)
	}
	return s.inTreeOrder(ctx, es)
}

// inTreeOrder are the rows of es, which are oldest first, in the order of
// treeOrder. An item whose parent is not among them counts as an orphan.
func (s Service) inTreeOrder(ctx context.Context, es []store.Entity) ([]*row, error) {
	rows, err := attach(ctx, s.q(), es)
	if err != nil {
		return nil, err
	}
	kids := map[string][]*row{}
	for _, e := range es {
		r := rows[e.ID]
		if r.Parent != nil {
			kids[*r.Parent] = append(kids[*r.Parent], r)
		}
	}
	for _, list := range kids {
		sort.SliceStable(list, func(i, j int) bool { return *list[i].Position < *list[j].Position })
	}
	out := make([]*row, 0, len(es))
	seen := map[string]bool{}
	var walk func(r *row)
	walk = func(r *row) {
		if seen[r.ID] {
			return
		}
		seen[r.ID] = true
		out = append(out, r)
		for _, k := range kids[r.ID] {
			walk(k)
		}
	}
	for _, e := range es {
		if r := rows[e.ID]; r.Parent == nil {
			walk(r)
		}
	}
	for _, e := range es {
		if !seen[e.ID] {
			walk(rows[e.ID])
		}
	}
	return out, nil
}

// excerpted are the archetypes whose list row has an excerpt.
var excerpted = []string{apigen.ArchetypeTicket.String(), apigen.ArchetypeEpic.String()}

// listEntity is the entity a list row read; an empty description is none.
// TestListEntityCopiesEveryColumn keeps it whole.
func listEntity(e store.ListProjectEntityRowsRow) store.Entity {
	out := store.Entity{
		ID: e.ID, CausationID: e.CausationID, ProjectID: e.ProjectID, Archetype: e.Archetype, Number: e.Number, Title: e.Title,
		Slug: e.Slug, SlugScope: e.SlugScope, Description: nil, Status: e.Status, Blocked: e.Blocked, DispatchContinues: e.DispatchContinues,
		PreApprovedBy: e.PreApprovedBy, BlockedBy: e.BlockedBy, BlockedReason: e.BlockedReason, AgentWaitingSince: e.AgentWaitingSince,
		AgentWaitingCause: e.AgentWaitingCause, AgentWaitingOn: e.AgentWaitingOn, AgentActivityAt: e.AgentActivityAt, TicketType: e.TicketType,
		Impetus: e.Impetus, Assignee: e.Assignee, AssigneeClaimed: e.AssigneeClaimed, CreatedBy: e.CreatedBy,
		SupersededByEntityID: e.SupersededByEntityID, Outcome: e.Outcome, RepositoryID: e.RepositoryID, ImplementedAt: e.ImplementedAt,
		ImplementingAt: e.ImplementingAt, InspiredBy: e.InspiredBy, RelatedTo: e.RelatedTo, ErrorIssue: e.ErrorIssue, Priority: e.Priority,
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt, AssigneeType: e.AssigneeType, AssigneeID: e.AssigneeID,
	}
	if e.Description != "" {
		d := e.Description
		out.Description = &d
	}
	return out
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	Brief  = apigen.WorkBrief
	Ranked = apigen.WorkPriority
)

const maxBriefIDs = 200

// briefs is GET /projects/{project}/work/briefs: the named items of the
// project, in the order named; the rest are left out.
func (s Service) briefs(ctx context.Context, project string, requested []string) ([]Brief, error) {
	var named []string
	seen := map[string]bool{}
	for _, v := range requested {
		for _, part := range strings.Split(v, ",") {
			if t := strings.ToLower(strings.TrimSpace(part)); t != "" && !seen[t] {
				seen[t] = true
				named = append(named, t)
			}
		}
	}
	if len(named) > maxBriefIDs {
		return nil, badRequest("Too many ids: " + strconv.Itoa(len(named)) + " — at most 200 per request")
	}
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return nil, err
	}
	var numbers []int64
	for _, id := range named {
		slug, n, ok := resolve.ParseQualified(id)
		if ok && strings.EqualFold(slug, p.Slug) && !slices.Contains(numbers, n) {
			numbers = append(numbers, n)
		}
	}
	out := []Brief{}
	if len(numbers) == 0 {
		return out, nil
	}
	rows, err := s.q().EntityBriefs(ctx, store.EntityBriefsParams{ProjectID: p.ID, Numbers: numbers})
	if err != nil {
		return nil, err
	}
	byNumber := map[int64]store.EntityBriefsRow{}
	for _, r := range rows {
		byNumber[r.Number] = r
	}
	for _, n := range numbers {
		if r, ok := byNumber[n]; ok {
			out = append(out, Brief{QualifiedID: renderQualified(p.Slug, n), Archetype: enum.Of(apigen.ParseArchetype, r.Archetype),
				Status: r.Status, Title: r.Title, UpdatedAt: events.Raw(r.UpdatedAt)})
		}
	}
	return out, nil
}

// remove is DELETE /work/{qualifiedId} (Java WorkEntityDoors.delete and
// WorkEntityService.delete): the row, its subtree and their comments, each
// audited.
func (s Service) remove(ctx context.Context, c caller.Caller, e store.Entity) error {
	if e.Archetype == apigen.ArchetypeIssue.String() {
		return conflict("An issue is not deleted: move it to OBSOLETE through POST /projects/api/work/{qualifiedId}/status.")
	}
	if (e.Archetype == apigen.ArchetypeEpic.String() || e.Archetype == apigen.ArchetypeTicket.String()) &&
		!c.HasAny(caller.Admin, caller.AdminAgent, caller.DeskAdmin) && !c.IsDesk() {
		what := "a ticket"
		if e.Archetype == apigen.ArchetypeEpic.String() {
			what = "an epic"
		}
		return forbidden("Deleting " + what + " is qits:admin alone: deleting is on no agent's surface.")
	}
	right, err := s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	if err != nil {
		return err
	}
	// After every refusal, before the row goes: a deleted item's room is
	// unreachable (Java WorkEntityDoors.delete, qits-3219).
	s.D.RoomsOf().DiscardOf(ctx, e.ID)
	by := changedBy(c)
	var ideaChanges []ideas.Change
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		r, err := loadOne(ctx, q, e.ID)
		if err != nil {
			return err
		}
		if r == nil {
			return notFound(e.ID)
		}
		root, err := auditRoot(ctx, q, e.ID)
		if err != nil {
			return err
		}
		if root != e.ID {
			owner, err := q.GetEntity(ctx, root)
			if err != nil {
				return err
			}
			if owner.Archetype == apigen.ArchetypeEpic.String() {
				if err := s.requireReported(ctx, owner); err != nil {
					return err
				}
			}
		}
		subtree, err := descendants(ctx, q, e.ID)
		if err != nil {
			return err
		}
		threaded := []string{e.ID}
		for _, d := range subtree {
			threaded = append(threaded, d.ID)
		}
		now := s.D.Clock()
		comments, err := q.ListCommentsOf(ctx, threaded)
		if err != nil {
			return err
		}
		for _, cm := range comments {
			if err := q.DeleteComment(ctx, cm.ID); err != nil {
				return err
			}
			if err := audit(ctx, q, now, "COMMENT", cm.ID, root, "DELETE", by, commentSnapshot(cm)); err != nil {
				return err
			}
		}
		sort.SliceStable(subtree, func(i, j int) bool {
			if !subtree[i].CreatedAt.Equal(subtree[j].CreatedAt) {
				return subtree[i].CreatedAt.Before(subtree[j].CreatedAt)
			}
			return subtree[i].ID < subtree[j].ID
		})
		for _, d := range subtree {
			if err := q.DeleteEntity(ctx, d.ID); err != nil {
				return err
			}
			if err := auditRow(ctx, q, now, d, root, "DELETE", by); err != nil {
				return err
			}
		}
		if r.Parent != nil {
			if err := q.DeleteMembership(ctx, r.ID); err != nil {
				return err
			}
			if err := q.CloseGapAfter(ctx, store.CloseGapAfterParams{ParentID: *r.Parent, Position: *r.Position, UpdatedAt: now}); err != nil {
				return err
			}
		}
		if err := q.DeleteEntity(ctx, r.ID); err != nil {
			return err
		}
		if err := auditRow(ctx, q, now, r, root, "DELETE", by); err != nil {
			return err
		}
		named := []*string{r.InspiredBy}
		for _, d := range subtree {
			named = append(named, d.InspiredBy)
		}
		ideaChanges, err = ideas.Recompute(ctx, q, named, by, now)
		return err
	})
	if err != nil {
		return err
	}
	ideas.Announce(ctx, s.D, ideaChanges)
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	return nil
}

// descendants are every row under id, read level by level.
func descendants(ctx context.Context, q *store.Queries, id string) ([]*row, error) {
	var out []*row
	seen := map[string]bool{id: true}
	level := []string{id}
	for len(level) > 0 {
		edges, err := q.ListChildrenOfAll(ctx, level)
		if err != nil {
			return nil, err
		}
		var next []string
		for _, m := range edges {
			if !seen[m.ChildID] {
				seen[m.ChildID] = true
				next = append(next, m.ChildID)
			}
		}
		rows, err := load(ctx, q, next)
		if err != nil {
			return nil, err
		}
		for _, n := range next {
			if r := rows[n]; r != nil {
				out = append(out, r)
			}
		}
		level = next
	}
	return out, nil
}

// commentSnapshot is a comment as Jackson writes the Java EntityComment.
func commentSnapshot(c store.EntityComment) string {
	m := ojson.New().Set("id", c.ID).Set("causationId", c.CausationID).Set("entityId", c.EntityID).
		Set("author", c.Author).Set("authorWorkId", c.AuthorWorkID).Set("body", c.Body).
		Set("createdAt", events.Instant(c.CreatedAt)).Set("updatedAt", events.Instant(c.UpdatedAt))
	raw, _ := ojson.Marshal(m)
	return string(raw)
}

// reprioritize is PUT /work/{qualifiedId}/priority (Java
// EntityPriorityService and SiblingPriorities.drop).
func (s Service) reprioritize(ctx context.Context, c caller.Caller, item store.Entity, above, below *string) ([]Ranked, error) {
	if _, err := s.items().Allow(ctx, c, item.ProjectID, access.Change(item.ID)); err != nil {
		return nil, err
	}
	hasAbove, hasBelow := !blank(above), !blank(below)
	if hasAbove == hasBelow {
		return nil, badRequest(`a reprioritize names exactly one anchor: {"above": <id>} or {"below": <id>}`)
	}
	named := strings.TrimSpace(deref(above))
	if hasBelow {
		named = strings.TrimSpace(deref(below))
	}
	anchor, err := s.resolve(ctx, named)
	if err != nil {
		var he *app.HTTPError
		if errors.As(err, &he) {
			return nil, badRequest("The anchor names no entity: " + named)
		}
		return nil, err
	}
	if item.Archetype == apigen.ArchetypeIssue.String() {
		return nil, badRequest("Issue " + s.nameOf(ctx, item) + " takes no part in an order: issues are not ranked among the project's roots")
	}
	if err := s.requireRankable(ctx, item); err != nil {
		return nil, err
	}
	if anchor.ID == item.ID {
		return nil, badRequest("The anchor is the item itself: an item is not moved relative to itself")
	}
	q := s.q()
	parentOf := func(id string) (string, error) {
		m, err := q.GetMembership(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return m.ParentID, err
	}
	parentID, err := parentOf(item.ID)
	if err != nil {
		return nil, err
	}
	anchorParent, err := parentOf(anchor.ID)
	if err != nil {
		return nil, err
	}
	if item.ProjectID != anchor.ProjectID || anchor.Archetype == apigen.ArchetypeIssue.String() || parentID != anchorParent ||
		anchor.Status == lifecycle.Done || anchor.Status == lifecycle.Dropped {
		return nil, badRequest("The anchor " + s.nameOf(ctx, anchor) + " is not a reorderable sibling of " + s.nameOf(ctx, item) +
			": it must hang under the same parent (or be a root of the same project, not an" +
			" issue) and be neither DONE nor DROPPED")
	}
	var siblings []store.Entity
	if parentID == "" {
		siblings, err = q.ListProjectRoots(ctx, item.ProjectID)
	} else {
		var edges []store.EntityMembership
		if edges, err = q.ListChildren(ctx, parentID); err == nil {
			var kidIDs []string
			for _, m := range edges {
				kidIDs = append(kidIDs, m.ChildID)
			}
			siblings, err = q.ListEntities(ctx, kidIDs)
		}
	}
	if err != nil {
		return nil, err
	}
	var order []store.Entity
	for _, sib := range siblings {
		if sib.ID != item.ID && sib.Status != lifecycle.Done && sib.Status != lifecycle.Dropped {
			order = append(order, sib)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		return a.ID < b.ID
	})
	at := slices.IndexFunc(order, func(e store.Entity) bool { return e.ID == anchor.ID })
	if hasBelow {
		at++
	}
	order = slices.Insert(order, at, item)
	// The floor is the highest priority below the drop, 0 when nothing is
	// below: negative when every row below is (Java SiblingPriorities.drop).
	var floor int32
	for i, below := range order[at+1:] {
		if i == 0 || below.Priority > floor {
			floor = below.Priority
		}
	}
	// The rank writes the items above the drop too. An agent without the project
	// claim writes only those whose priority changes, and none of another's.
	free := c.IsFreeAgent()
	rank := func(j int) int32 { return floor + int32(at+1-j) }
	asks := []access.Ask{access.Change(item.ID)}
	for j := 0; j < at; j++ {
		if order[j].ID != item.ID && order[j].Priority != rank(j) {
			asks = append(asks, access.Displace(order[j].ID))
		}
	}
	right, err := s.items().Allow(ctx, c, item.ProjectID, asks...)
	if err != nil {
		return nil, err
	}
	now := s.D.Clock()
	slug := s.slugOf(ctx, item.ProjectID)
	out := make([]Ranked, 0, at+1)
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		for j := 0; j <= at; j++ {
			p := rank(j)
			if !free || order[j].Priority != p {
				if err := q.SetEntityPriority(ctx, store.SetEntityPriorityParams{ID: order[j].ID, Priority: p, UpdatedAt: now}); err != nil {
					return err
				}
			}
			name := order[j].ID
			if slug != "" {
				name = renderQualified(slug, order[j].Number)
			}
			out = append(out, Ranked{QualifiedID: name, Priority: p})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.hint(item.ProjectID, hints.Epics, hints.Tickets)
	return out, nil
}
