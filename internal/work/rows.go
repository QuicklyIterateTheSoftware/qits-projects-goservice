package work

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// row is a work item as the service reads it: the entity row, its criteria
// and tags, and its structural edge.
type row struct {
	store.Entity
	Criteria []string
	Tags     []string
	Parent   *string
	Position *int32
	// InspiredNumber is the number of the idea InspiredBy names, which
	// renders its logical id (qits-3611); nil when it names none.
	InspiredNumber *int64
}

// load reads the rows ids name, with their criteria, tags and edges. An id
// naming no row is left out.
func load(ctx context.Context, q *store.Queries, ids []string) (map[string]*row, error) {
	out := map[string]*row{}
	if len(ids) == 0 {
		return out, nil
	}
	es, err := q.ListEntities(ctx, ids)
	if err != nil {
		return nil, err
	}
	rows, err := attach(ctx, q, es)
	if err != nil {
		return nil, err
	}
	crit, err := q.ListCriteria(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range crit {
		if r := rows[c.EntityID]; r != nil {
			r.Criteria = append(r.Criteria, c.Text)
		}
	}
	return rows, nil
}

// attach reads the tags and edges of es. It leaves out the criteria, which no
// list row answers: load reads them.
func attach(ctx context.Context, q *store.Queries, es []store.Entity) (map[string]*row, error) {
	out := make(map[string]*row, len(es))
	ids := make([]string, 0, len(es))
	for _, e := range es {
		out[e.ID] = &row{Entity: e, Criteria: []string{}, Tags: []string{}}
		ids = append(ids, e.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	tags, err := q.ListTags(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		out[t.EntityID].Tags = append(out[t.EntityID].Tags, t.Tag)
	}
	edges, err := q.ListMembershipsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range edges {
		p, pos := m.ParentID, m.Position
		out[m.ChildID].Parent, out[m.ChildID].Position = &p, &pos
	}
	for _, r := range out {
		r.Tags = lifecycle.OrderTags(r.Tags)
	}
	var inspirations []string
	for _, r := range out {
		if r.InspiredBy != nil {
			inspirations = append(inspirations, *r.InspiredBy)
		}
	}
	if len(inspirations) > 0 {
		numbers, err := ideas.Numbers(ctx, q, inspirations)
		if err != nil {
			return nil, err
		}
		for _, r := range out {
			if r.InspiredBy == nil {
				continue
			}
			if n, ok := numbers[*r.InspiredBy]; ok {
				r.InspiredNumber = &n
			}
		}
	}
	return out, nil
}

// loadOne reads one row; nil when there is none.
func loadOne(ctx context.Context, q *store.Queries, id string) (*row, error) {
	rows, err := load(ctx, q, []string{id})
	if err != nil {
		return nil, err
	}
	return rows[id], nil
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	NeedRef = apigen.NeedRef
	Item    = apigen.TransitionedEntity
	Summary = apigen.EntitySummary
)

// need is what an item waits for, an item or something else (needs.go). id is
// of a needed item only, and no part of the answer.
type need struct {
	NeedRef
	id string
	// branch is the needed branch of a need of that kind.
	branch app.ItemBranch
}

// needsOf reads the needs of ids, keyed by the waiting item, in Java's
// order (created, then the needed id), those that are no items last.
func needsOf(ctx context.Context, q *store.Queries, ids []string) (map[string][]need, error) {
	rows, err := q.ListNeedsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string][]need{}
	for _, n := range rows {
		out[n.EntityID] = append(out[n.EntityID], needRef(n.NeededEntityID, n.Status, n.Title, n.Archetype, n.CurrentStatus, n.Number, n.ProjectSlug))
	}
	outside, err := q.ListOutsideNeedsOf(ctx, ids)
	return withOutside(out, outside), err
}

// projectNeeds are the needs of every item of these projects, by the item's id.
func projectNeeds(ctx context.Context, q *store.Queries, projects []string) (map[string][]need, error) {
	rows, err := q.ListProjectNeeds(ctx, projects)
	if err != nil {
		return nil, err
	}
	out := map[string][]need{}
	for _, n := range rows {
		out[n.EntityID] = append(out[n.EntityID], needRef(n.NeededEntityID, n.Status, n.Title, n.Archetype, n.CurrentStatus, n.Number, n.ProjectSlug))
	}
	outside, err := q.ListProjectOutsideNeeds(ctx, projects)
	return withOutside(out, outside), err
}

// needRef is a needed item, with the slug of its own project, which may be
// another one than the waiting item's; "" for one that is not known.
func needRef(id, wanted, title, archetype, current string, number int64, slug string) need {
	n := NeedRef{QualifiedID: qualify(slug, number), Title: title, Archetype: enum.Of(apigen.ParseArchetype, archetype), Status: wanted, CurrentStatus: current,
		Met: lifecycle.NeedReached(current, wanted), Kind: apigen.NeedKindItem, State: apigen.NeedStateOpen}
	switch {
	case n.Met:
		n.State = apigen.NeedStateMet
	case lifecycle.NeedImpossible(archetype, current, wanted):
		n.State = apigen.NeedStateImpossible
		if archetype == apigen.ArchetypeIssue.String() && current == lifecycle.Obsolete {
			n.Reason = "the issue was made obsolete"
		} else {
			n.Reason = "the " + strings.ToLower(archetype) + " was dropped"
		}
	}
	return need{NeedRef: n, id: id}
}

func unmet(needs []need) int {
	n := 0
	for _, x := range needs {
		if !x.Met {
			n++
		}
	}
	return n
}

func openNeeds(needs []need) int {
	n := 0
	for _, x := range needs {
		if x.State == apigen.NeedStateOpen {
			n++
		}
	}
	return n
}

// AgentWaitingReason is the reason of a block the agent's wait alone makes.
const AgentWaitingReason = "The agent ended its turn with nothing in flight and is waiting for a person."

// AgentWaitingDebounce is how long an agent waits before its wait reads as a
// block (Java qits.projects.agent-waiting.debounce, default 60 s).
const AgentWaitingDebounce = 60 * time.Second

// blockState is Java EntityBlockState: the explicit flag, an agent that waits
// for a person with nothing in flight past the debounce, or unmet needs on a
// non-closed item.
type blockState struct {
	blocked                              bool
	source, reason, blockedBy, waitingOn *string
	sources                              []string
}

func blockOf(e store.Entity, now time.Time, needs []need) blockState {
	if lifecycle.RunsNoPhase(e.Archetype) {
		return blockState{}
	}
	explicit := e.Blocked
	waiting := effectiveWait(e, now)
	var unmetList []need
	if !closed(e) {
		for _, n := range needs {
			if !n.Met {
				unmetList = append(unmetList, n)
			}
		}
	}
	hasUnmet := len(unmetList) > 0
	var sources []string
	if explicit {
		sources = append(sources, "EXPLICIT")
	}
	if waiting {
		sources = append(sources, "AGENT_WAITING")
	}
	if hasUnmet {
		sources = append(sources, "UNMET_NEEDS")
	}
	if len(sources) == 0 {
		return blockState{waitingOn: e.AgentWaitingOn}
	}
	str := func(s string) *string { return &s }
	var source, reason, blockedBy *string
	switch {
	case explicit && waiting:
		source, reason, blockedBy = str("BOTH"), e.BlockedReason, e.BlockedBy
	case explicit:
		source, reason, blockedBy = str("EXPLICIT"), e.BlockedReason, e.BlockedBy
	case waiting:
		source, reason = str("AGENT_WAITING"), str(AgentWaitingReason)
	default:
		source, reason = str("UNMET_NEEDS"), str("Waiting on unmet needs: "+describeNeeds(unmetList))
	}
	return blockState{blocked: true, source: source, sources: sources, reason: reason, blockedBy: blockedBy, waitingOn: e.AgentWaitingOn}
}

// BlockSource is whether e is blocked at now and by what: EXPLICIT,
// AGENT_WAITING or BOTH (Java EntityBlockState.of).
func BlockSource(e store.Entity, now time.Time) (bool, *string) {
	b := blockOf(e, now, nil)
	return b.blocked, b.source
}

// wire is r on the wire; slug renders the qualified ids ("" leaves them
// null).
func (r *row) wire(slug string, now time.Time, needs []need) Item {
	e := r.Entity
	it := Item{
		Archetype: enum.Of(apigen.ParseArchetype, e.Archetype), Number: e.Number,
		QualifiedID: qualify(slug, e.Number), Title: e.Title, Slug: e.Slug,
		Description: e.Description, Status: e.Status, TicketType: enum.Ptr(apigen.ParseTicketType, e.TicketType), Impetus: e.Impetus,
		Assignee: e.Assignee, AssigneeType: enum.Ptr(apigen.ParseAssigneeType, e.AssigneeType), AssigneeID: e.AssigneeID, CreatedBy: e.CreatedBy,
		Outcome: enum.Ptr(apigen.ParseWorkOutcome, e.Outcome), RepositoryID: e.RepositoryID, RepositoryName: nil, ImplementedAt: events.RawPtr(e.ImplementedAt),
		ImplementingAt: events.RawPtr(e.ImplementingAt), Position: r.Position,
		Priority: e.Priority, CreatedAt: events.Raw(e.CreatedAt), UpdatedAt: events.Raw(e.UpdatedAt),
		Tags: enum.All(apigen.ParseWorkTag, append([]string{}, r.Tags...)), ErrorIssue: enum.Or(e.ErrorIssue),
		ProjectSlug: nil, StatusBefore: nil, SupersededByQualifiedID: nil, ParentQualifiedID: nil, ChangedBy: nil,
	}
	if slug != "" {
		it.ProjectSlug = &slug
	}
	it.ReturnedAt = returnedAt(e)
	if e.InspiredBy != nil && r.InspiredNumber != nil {
		it.InspiredByQualifiedID = enum.Or(resolve.QualifiedIdea(slug, *r.InspiredNumber))
	}
	if !lifecycle.RunsNoPhase(e.Archetype) {
		b := blockOf(e, now, needs)
		it.Blocked, it.BlockSource, it.BlockSources, it.BlockReason, it.BlockedBy, it.WaitingOn =
			&b.blocked, enum.Or(b.source), b.sources, enum.Or(b.reason), enum.Or(b.blockedBy), enum.Or(b.waitingOn)
	}
	if lifecycle.SpecOf(e.Archetype).Permits(apigen.EntityPropertyAcceptanceCriteria) {
		it.AcceptanceCriteria = enum.JSON(append([]string{}, r.Criteria...))
	}
	return it
}

// answer is a row and its answer, which lacks some of the ids the row has.
type answer[T Item | Summary] struct {
	of *row
	as *T
}

// named reads the names of what the answers name by id: the qualified ids of a
// parent, a successor and a related item, and the repository's name. One that
// cannot be read stays null or absent, as without a slug.
func (s Service) named(ctx context.Context, answered ...answer[Item]) {
	refs := make([]itemRef, 0, 3*len(answered))
	related := make([]*string, len(answered))
	repositories := map[string][]repositoryRef{}
	for i, a := range answered {
		it := a.as
		refs = append(refs, itemRef{a.of.Parent, &it.ParentQualifiedID}, itemRef{a.of.SupersededByEntityID, &it.SupersededByQualifiedID},
			itemRef{a.of.RelatedTo, &related[i]})
		project := a.of.ProjectID
		repositories[project] = append(repositories[project], repositoryRef{it.RepositoryID, &it.RepositoryName})
	}
	s.qualifyAll(ctx, refs)
	for i, a := range answered {
		a.as.RelatedToQualifiedID = enum.Or(related[i])
	}
	for projectID, refs := range repositories {
		s.nameRepositories(ctx, s.slugOf(ctx, projectID), refs)
	}
}

// namedRows is named for list rows; slugs are those of their projects, by id.
// known are rows already read: what they name costs no query.
func (s Service) namedRows(ctx context.Context, slugs map[string]string, known []*row, answered ...answer[Summary]) {
	byID := make(map[string]*row, len(known))
	for _, r := range known {
		byID[r.ID] = r
	}
	var refs []itemRef
	repositories := map[string][]repositoryRef{}
	for _, a := range answered {
		it := a.as
		for _, ref := range []itemRef{{a.of.Parent, &it.ParentQualifiedID}, {a.of.SupersededByEntityID, &it.SupersededByQualifiedID}} {
			if ref.id == nil {
				continue
			}
			if r, ok := byID[*ref.id]; ok {
				*ref.to = qualify(slugs[r.ProjectID], r.Number)
			} else {
				refs = append(refs, ref)
			}
		}
		project := a.of.ProjectID
		repositories[project] = append(repositories[project], repositoryRef{it.RepositoryID, &it.RepositoryName})
	}
	s.qualifyAll(ctx, refs)
	for project, refs := range repositories {
		s.nameRepositories(ctx, slugs[project], refs)
	}
}

// repositoryRef is a repository's id in an answer, and where its name goes.
type repositoryRef struct {
	id *string
	to **string
}

// nameRepositories sets the names of the repositories of the project with this
// slug, read once for all of refs.
func (s Service) nameRepositories(ctx context.Context, slug string, refs []repositoryRef) {
	var ids []string
	for _, ref := range refs {
		if ref.id != nil && !slices.Contains(ids, *ref.id) {
			ids = append(ids, *ref.id)
		}
	}
	names := s.D.RepositoryNames(ctx, slug, ids...)
	for _, ref := range refs {
		if ref.id != nil {
			if name := names[*ref.id]; name != "" {
				*ref.to = &name
			}
		}
	}
}

// itemRef is an item's id in an answer, and where its qualified id goes.
type itemRef struct {
	id *string
	to **string
}

func (s Service) qualifyAll(ctx context.Context, refs []itemRef) {
	var ids []string
	for _, ref := range refs {
		if ref.id != nil {
			ids = append(ids, *ref.id)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := s.q().EntityNames(ctx, ids)
	if err != nil {
		s.D.Log.Warn("could not read the qualified ids an answer names", "error", err)
		return
	}
	names := make(map[string]*string, len(rows))
	for _, r := range rows {
		names[r.ID] = qualify(r.Slug, r.Number)
	}
	for _, ref := range refs {
		if ref.id != nil {
			*ref.to = names[*ref.id]
		}
	}
}

// withNeeds sets the needs and their unmet count.
func withNeeds(it *Item, needs []need) { it.Needs, it.UnmetNeeds = needsJSON(needs) }

// needsJSON are the needs as an answer has them, sent when there are none too,
// and their unmet count.
func needsJSON(needs []need) (json.RawMessage, *int32) {
	u := int32(unmet(needs))
	return enum.JSON(append([]need{}, needs...)), &u
}

// summary is r as a list row: the fields of r.wire a row answers, built
// without the rest of the item (the description, the criteria as JSON).
func (r *row) summary(slug string, now time.Time, needs []need) Summary {
	e := r.Entity
	s := Summary{
		Archetype: enum.Of(apigen.ParseArchetype, e.Archetype), ProjectSlug: nil, Number: e.Number, QualifiedID: qualify(slug, e.Number),
		Title: e.Title, Slug: e.Slug, Status: e.Status, TicketType: enum.Ptr(apigen.ParseTicketType, e.TicketType),
		Impetus: e.Impetus, Assignee: e.Assignee, AssigneeType: enum.Ptr(apigen.ParseAssigneeType, e.AssigneeType), AssigneeID: e.AssigneeID, CreatedBy: e.CreatedBy,
		Outcome: enum.Ptr(apigen.ParseWorkOutcome, e.Outcome), RepositoryID: e.RepositoryID, RepositoryName: nil, ImplementedAt: events.RawPtr(e.ImplementedAt),
		ImplementingAt: events.RawPtr(e.ImplementingAt), Position: r.Position, Priority: e.Priority,
		CreatedAt: events.Raw(e.CreatedAt), UpdatedAt: events.Raw(e.UpdatedAt), Tags: enum.All(apigen.ParseWorkTag, r.Tags),
		Excerpt: nil, StatusBefore: nil, SupersededByQualifiedID: nil, ParentQualifiedID: nil, ChangedBy: nil,
	}
	if slug != "" {
		s.ProjectSlug = &slug
	}
	s.ReturnedAt = returnedAt(e)
	if !lifecycle.RunsNoPhase(e.Archetype) {
		b := blockOf(e, now, needs)
		s.Blocked, s.BlockSource, s.BlockSources, s.BlockReason, s.BlockedBy, s.WaitingOn =
			&b.blocked, enum.Or(b.source), b.sources, enum.Or(b.reason), enum.Or(b.blockedBy), enum.Or(b.waitingOn)
	}
	if r.Archetype == apigen.ArchetypeTicket.String() || r.Archetype == apigen.ArchetypeEpic.String() {
		countExcerpt()
		s.Excerpt = Excerpt(lead(r.Description))
	}
	s.Needs, s.UnmetNeeds = needsJSON(needs)
	return s
}

// countExcerpt is called for every excerpt a list row computes; a test
// counts them (export_test.go).
var countExcerpt = func() {}

// lead is the first 2000 characters (code points) of a description, as
// Java's list reads it. Text that is not UTF-8 reads as []rune reads it.
func lead(d *string) string {
	if d == nil {
		return ""
	}
	s := *d
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	if len(s) <= leadLimit { // no more bytes than code points allowed
		return s
	}
	n := 0
	for i := range s {
		if n == leadLimit {
			return s[:i]
		}
		n++
	}
	return s
}

const leadLimit = 2000

func qualify(slug string, number int64) *string {
	if slug == "" {
		return nil
	}
	s := renderQualified(slug, number)
	return &s
}

func renderQualified(slug string, number int64) string {
	return slug + "-" + strconv.FormatInt(number, 10)
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func hasTag(tags []string, t string) bool { return slices.Contains(tags, t) }
