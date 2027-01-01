package work

import (
	"cmp"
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
	if err != nil {
		return it, err
	}
	if it.GivenUpBranches, err = s.givenUpOf(ctx, e); err != nil {
		return it, err
	}
	if it.Attachments, err = s.attachmentsOf(ctx, e); err != nil {
		return it, err
	}
	if e.CreatedBy == nil {
		return it, nil
	}
	if n := s.creatorName(ctx, e); n != nil {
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
		it := r.wire(slug, now, needs[id])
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

// listQuery is the query of GET /projects/{project}/work and GET /work.
type listQuery struct {
	archetype, status, parent, outcome, supersededBy, tag, assignee *string
	assigneeID                                                      *string
	unassigned, active, order, limit, errorIssue                    *string
	projects                                                        []string // of GET /work: the projects it names
}

// orderTree is the order of GET /work that answers as a project's list does.
const orderTree = "tree"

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

// list is GET /projects/{project}/work (Java WorkEntityDoors.list) and, without
// a project, GET /work: the same rows of every project, or of those that lq
// names, newest first, at most maxListLimit unless they are all that one user or
// agent holds. With orderTree it is the list of these projects as if they were
// one: in tree order and whole. cut says that the limit left matching rows out.
func (s Service) list(ctx context.Context, project *string, lq listQuery) (out []Summary, cut bool, _ error) {
	if lq.errorIssue != nil && !errorIssueShape.MatchString(*lq.errorIssue) {
		return nil, false, badRequest(errorIssueMalformed(*lq.errorIssue))
	}
	holder := ""
	if lq.assignee != nil {
		if holder = strings.TrimSpace(*lq.assignee); holder == "" {
			return nil, false, badRequest("assignee must not be blank")
		}
	}
	takeable, err := flag("unassigned", lq.unassigned)
	if err != nil {
		return nil, false, err
	}
	if holder != "" && takeable {
		return nil, false, badRequest("assignee and unassigned exclude each other")
	}
	holderID := ""
	if lq.assigneeID != nil {
		if holderID = strings.TrimSpace(*lq.assigneeID); !uuidShape.MatchString(holderID) {
			return nil, false, badRequest("assigneeId must be the id of a user or an agent (a UUID); by name, use assignee")
		}
		if takeable {
			return nil, false, badRequest("assigneeId and unassigned exclude each other")
		}
	}
	activeOnly, err := flag("active", lq.active)
	if err != nil {
		return nil, false, err
	}
	tree := project != nil
	if lq.order != nil {
		switch {
		case project == nil && *lq.order == orderTree:
			tree, lq.order = true, nil
		case *lq.order == "priority":
		case project == nil:
			return nil, false, badRequest("order must be priority or tree")
		default:
			return nil, false, badRequest("order must be priority")
		}
	}
	limit := 0
	if lq.limit != nil {
		n, err := strconv.Atoi(strings.TrimSpace(*lq.limit))
		if err != nil || n < 1 || n > maxListLimit {
			return nil, false, badRequest("limit must be an integer from 1 to 200")
		}
		limit = n
	}
	tag := ""
	if !blank(lq.tag) {
		t, ok := lifecycle.ParseTag(*lq.tag)
		if !ok {
			return nil, false, badRequest("Unknown tag: " + *lq.tag + " — one of " + strings.Join(lifecycle.Tags, ", "))
		}
		tag = t
	}
	kind := ""
	if !blank(lq.archetype) {
		if kind = strings.ToUpper(strings.TrimSpace(*lq.archetype)); !lifecycle.IsArchetype(kind) {
			return nil, false, badRequest("Unknown archetype: " + *lq.archetype)
		}
	}
	word := ""
	if !blank(lq.status) {
		if word = strings.ToUpper(strings.TrimSpace(*lq.status)); !lifecycle.IsStatus(word) {
			return nil, false, badRequest("Unknown status: " + *lq.status)
		}
	}
	if kind != "" && word != "" && !lifecycle.IsLegalStatus(kind, word) {
		return nil, false, badRequest("Unknown status: " + *lq.status)
	}
	closedAs := ""
	if !blank(lq.outcome) {
		o, ok := lifecycle.ParseOutcome(*lq.outcome)
		if !ok {
			return nil, false, badRequest("Unknown outcome: " + *lq.outcome + " — one of " + strings.Join(lifecycle.Outcomes, ", "))
		}
		closedAs = o
	}
	named := lq.projects
	if project != nil {
		named = []string{*project}
	}
	var chosen []string // the ids of the projects; none for all, unless in tree order
	slugs := map[string]string{}
	if tree || len(named) > 0 {
		projects, err := s.projectsNamed(ctx, named)
		if err != nil {
			return nil, false, err
		}
		for _, p := range projects {
			chosen = append(chosen, p.ID)
			slugs[p.ID] = p.Slug
		}
	}
	parentID, successorID := "", ""
	if !blank(lq.parent) {
		e, err := s.resolve(ctx, *lq.parent)
		if err != nil {
			return nil, false, err
		}
		parentID = e.ID
	}
	if !blank(lq.supersededBy) {
		e, err := s.resolve(ctx, *lq.supersededBy)
		if err != nil {
			return nil, false, err
		}
		successorID = e.ID
	}
	var rows []*row
	// A list in tree order with a filter or a limit reads only what these and the
	// order need of every item, and the items it answers whole at the end.
	narrow := tree && (kind != "" || word != "" || parentID != "" || closedAs != "" || successorID != "" || tag != "" ||
		lq.errorIssue != nil || holder != "" || holderID != "" || takeable || activeOnly || limit > 0)
	if narrow {
		rows, err = s.treeKeys(ctx, chosen, tag != "" || takeable)
	} else if tree {
		rows, err = s.treeOrder(ctx, chosen)
	} else {
		if limit == 0 && holderID == "" {
			limit = maxListLimit
		}
		// The database cuts the list too, unless what follows filters or orders it.
		var most *int64
		if limit > 0 && lq.order == nil && parentID == "" && closedAs == "" && successorID == "" && tag == "" && lq.errorIssue == nil &&
			holder == "" && !takeable && !activeOnly {
			n := int64(limit) + 1 // one more tells that the list was cut
			most = &n
		}
		rows, slugs, err = s.acrossProjects(ctx, chosen, kind, word, holderID, most)
	}
	if err != nil {
		return nil, false, err
	}
	needs := map[string][]need{}
	early := takeable || tree && !narrow // the filter needs them, or every row does
	if early && len(rows) > 0 {
		if tree {
			needs, err = projectNeeds(ctx, s.q(), chosen)
		} else {
			needs, err = needsOf(ctx, s.q(), idsOf(rows))
		}
		if err != nil {
			return nil, false, err
		}
	}
	// Every filter and the limit run on the rows; only the rows answered pay
	// for their summary and its excerpt.
	now := s.D.Clock()
	leftOut := func(r *row) bool {
		return kind != "" && r.Archetype != kind ||
			word != "" && r.Status != word ||
			parentID != "" && deref(r.Parent) != parentID ||
			closedAs != "" && deref(r.Outcome) != closedAs ||
			successorID != "" && deref(r.SupersededByEntityID) != successorID ||
			tag != "" && !hasTag(r.Tags, tag) ||
			lq.errorIssue != nil && deref(r.ErrorIssue) != *lq.errorIssue ||
			holder != "" && strings.TrimSpace(deref(r.Assignee)) != holder ||
			holderID != "" && !strings.EqualFold(deref(r.AssigneeID), holderID) ||
			takeable && !isTakeable(r, now, needs[r.ID]) ||
			activeOnly && (r.Status == lifecycle.Verified || r.Status == lifecycle.Done || r.Status == lifecycle.Dropped)
	}
	var kept []*row
	for _, r := range rows {
		if !leftOut(r) {
			kept = append(kept, r)
		}
	}
	if lq.order != nil {
		sort.SliceStable(kept, func(i, j int) bool { return backlogLess(kept[i], kept[j]) })
	}
	if cut = limit > 0 && len(kept) > limit; cut {
		kept = kept[:limit]
	}
	if narrow && len(kept) > 0 {
		if kept, err = s.whole(ctx, kept); err != nil {
			return nil, false, err
		}
		// One that changed since its keys were read may match no more.
		kept = slices.DeleteFunc(kept, leftOut)
	}
	if !early && len(kept) > 0 {
		if needs, err = needsOf(ctx, s.q(), idsOf(kept)); err != nil {
			return nil, false, err
		}
	}
	out = make([]Summary, len(kept))
	answered := make([]answer[Summary], len(kept))
	for i, r := range kept {
		out[i] = r.summary(slugs[r.ProjectID], now, needs[r.ID])
		answered[i] = answer[Summary]{r, &out[i]}
	}
	s.namedRows(ctx, slugs, rows, answered...)
	return out, cut, nil
}

// projectsNamed are the projects that named names, each once, or all of them
// when it names none; by slug.
func (s Service) projectsNamed(ctx context.Context, named []string) ([]store.Project, error) {
	if len(named) == 0 {
		return s.q().ListProjects(ctx)
	}
	var out []store.Project
	for _, n := range named {
		if blank(&n) {
			return nil, badRequest("project must not be blank")
		}
		p, err := s.resolveProject(ctx, n)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(out, func(o store.Project) bool { return o.ID == p.ID }) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b store.Project) int { return cmp.Or(cmp.Compare(a.Slug, b.Slug), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// isTakeable is Java Takeable: open, unassigned, unblocked, untagged epics
// and tickets with no open needs (an impossible need no longer holds the item
// out of the queue). It reads what the row's summary would answer as blocked
// and open needs without building the summary.
func isTakeable(r *row, now time.Time, needs []need) bool {
	statuses := []string{lifecycle.Reported, lifecycle.ReadyForDev, lifecycle.Implementing, lifecycle.Implemented, lifecycle.Verifying}
	return (r.Archetype == apigen.ArchetypeEpic.String() || r.Archetype == apigen.ArchetypeTicket.String()) &&
		strings.TrimSpace(deref(r.Assignee)) == "" && slices.Contains(statuses, r.Status) &&
		(lifecycle.RunsNoPhase(r.Archetype) || !blockOf(r.Entity, now, nil).blocked) &&
		!hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) && !hasTag(r.Tags, apigen.WorkTagCondition.String()) &&
		openNeeds(needs) == 0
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

// treeOrder is the rows of these projects together: each root oldest first,
// roots of one time by id, followed depth first by its descendants in position
// order; orphans last. They are list
// rows: a description is only the lead of an item the list excerpts.
func (s Service) treeOrder(ctx context.Context, projects []string) ([]*row, error) {
	q := s.q()
	read, err := q.ListProjectEntityRows(ctx, store.ListProjectEntityRowsParams{
		Excerpted: excerpted, Lead: leadLimit, Projects: projects,
	})
	if err != nil {
		return nil, err
	}
	es := make([]store.Entity, len(read))
	for i, e := range read {
		es[i] = listEntity(e)
	}
	byID, err := attach(ctx, q, es)
	if err != nil {
		return nil, err
	}
	rows := make([]*row, len(es))
	for i, e := range es {
		rows[i] = byID[e.ID]
	}
	return inTreeOrder(rows), nil
}

// treeKeys is treeOrder with rows that have only what the filters and the orders
// of a list read, and the number: the columns of ListProjectEntityKeys, and the
// tags when tagged.
func (s Service) treeKeys(ctx context.Context, projects []string, tagged bool) ([]*row, error) {
	q := s.q()
	read, err := q.ListProjectEntityKeys(ctx, projects)
	if err != nil {
		return nil, err
	}
	rows := make([]*row, len(read))
	for i, k := range read {
		rows[i] = &row{Parent: k.ParentID, Position: k.Position, Entity: store.Entity{ID: k.ID, ProjectID: k.ProjectID,
			Archetype: k.Archetype, Number: k.Number, Status: k.Status, Blocked: k.Blocked, AgentWaitingSince: k.AgentWaitingSince,
			AgentWaitingOn: k.AgentWaitingOn, TicketType: k.TicketType, Assignee: k.Assignee, AssigneeID: k.AssigneeID,
			SupersededByEntityID: k.SupersededByEntityID, Outcome: k.Outcome, ErrorIssue: k.ErrorIssue, Priority: k.Priority,
			CreatedAt: k.CreatedAt}}
	}
	if tagged {
		byID := make(map[string]*row, len(rows))
		for _, r := range rows {
			byID[r.ID] = r
		}
		tags, err := q.ListTags(ctx, idsOf(rows))
		if err != nil {
			return nil, err
		}
		for _, t := range tags {
			byID[t.EntityID].Tags = append(byID[t.EntityID].Tags, t.Tag)
		}
	}
	return inTreeOrder(rows), nil
}

// whole are the list rows of the items of keys, in their order; one that is gone
// is left out.
func (s Service) whole(ctx context.Context, keys []*row) ([]*row, error) {
	q := s.q()
	read, err := q.ListEntityRowsOf(ctx, store.ListEntityRowsOfParams{Excerpted: excerpted, Lead: leadLimit, Ids: idsOf(keys)})
	if err != nil {
		return nil, err
	}
	es := make([]store.Entity, len(read))
	for i, e := range read {
		es[i] = listEntity(store.ListProjectEntityRowsRow(e))
	}
	byID, err := attach(ctx, q, es)
	if err != nil {
		return nil, err
	}
	out := make([]*row, 0, len(keys))
	for _, k := range keys {
		if r := byID[k.ID]; r != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// inTreeOrder is rows, which come oldest first, in the order of treeOrder.
func inTreeOrder(rows []*row) []*row {
	kids := map[string][]*row{}
	for _, r := range rows {
		if r.Parent != nil {
			kids[*r.Parent] = append(kids[*r.Parent], r)
		}
	}
	for _, list := range kids {
		sort.SliceStable(list, func(i, j int) bool { return *list[i].Position < *list[j].Position })
	}
	out := make([]*row, 0, len(rows))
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
	for _, r := range rows {
		if r.Parent == nil {
			walk(r)
		}
	}
	for _, r := range rows {
		walk(r) // the ones no root leads to
	}
	return out
}

// acrossProjects are the list rows of these projects (none for every one) with
// this archetype, status and holder ("" for any), newest first, at most most of them (nil for all), and
// the slugs of their projects by id. The database filters: the app asks for the
// open issues on every page.
func (s Service) acrossProjects(ctx context.Context, chosen []string, archetype, status, assigneeID string, most *int64) ([]*row, map[string]string, error) {
	q := s.q()
	var es []store.Entity
	if archetype != "" && status != "" {
		read, err := q.ListEntityRowsByStatus(ctx, store.ListEntityRowsByStatusParams{
			Excerpted: excerpted, Lead: leadLimit, Archetype: archetype, Status: status, AssigneeID: optional(assigneeID), Projects: chosen, Most: most,
		})
		if err != nil {
			return nil, nil, err
		}
		for _, e := range read {
			es = append(es, listEntity(store.ListProjectEntityRowsRow(e)))
		}
	} else {
		read, err := q.ListEntityRows(ctx, store.ListEntityRowsParams{
			Excerpted: excerpted, Lead: leadLimit, Archetype: optional(archetype), Status: optional(status), AssigneeID: optional(assigneeID), Projects: chosen, Most: most,
		})
		if err != nil {
			return nil, nil, err
		}
		for _, e := range read {
			es = append(es, listEntity(store.ListProjectEntityRowsRow(e)))
		}
	}
	var projects []string
	for _, e := range es {
		if !slices.Contains(projects, e.ProjectID) {
			projects = append(projects, e.ProjectID)
		}
	}
	byID, err := attach(ctx, q, es)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]*row, len(es))
	for i, e := range es {
		rows[i] = byID[e.ID]
	}
	named, err := q.ProjectSlugs(ctx, projects)
	if err != nil {
		return nil, nil, err
	}
	slugs := make(map[string]string, len(named))
	for _, p := range named {
		slugs[p.ID] = p.Slug
	}
	return rows, slugs, nil
}

// optional is s, nil when it is empty.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func idsOf(rows []*row) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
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
		ReturnedAt: e.ReturnedAt, ReleaseDueAt: e.ReleaseDueAt, CreatedByAgentID: e.CreatedByAgentID, CreatedByWorkID: e.CreatedByWorkID,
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
		return forbidden("Deleting " + what + " takes qits:admin, qits:admin-agent, qits:desk-admin or the delivery desk.")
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
