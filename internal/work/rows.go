package work

import (
	"context"
	"slices"
	"strconv"
	"time"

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
	return attach(ctx, q, es)
}

// attach reads the criteria, tags and edges of es.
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
	crit, err := q.ListCriteria(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range crit {
		out[c.EntityID].Criteria = append(out[c.EntityID].Criteria, c.Text)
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

// NeedRef is one need on the wire (Java NeedRef).
type NeedRef struct {
	ID            string  `json:"id"`
	QualifiedID   *string `json:"qualifiedId"`
	Title         string  `json:"title"`
	Archetype     string  `json:"archetype"`
	Status        string  `json:"status"`
	CurrentStatus string  `json:"currentStatus"`
	Met           bool    `json:"met"`
	number        int64
	projectID     string
}

// needsOf reads the needs of ids, keyed by the waiting item, in Java's
// order (created, then the needed id).
func needsOf(ctx context.Context, q *store.Queries, ids []string) (map[string][]NeedRef, error) {
	rows, err := q.ListNeedsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string][]NeedRef{}
	for _, n := range rows {
		out[n.EntityID] = append(out[n.EntityID], needRef(n.NeededEntityID, n.Status, n.Title, n.Archetype, n.CurrentStatus, n.Number, n.ProjectID))
	}
	return out, nil
}

func projectNeeds(ctx context.Context, q *store.Queries, projectID string) (map[string][]NeedRef, error) {
	rows, err := q.ListProjectNeeds(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := map[string][]NeedRef{}
	for _, n := range rows {
		out[n.EntityID] = append(out[n.EntityID], needRef(n.NeededEntityID, n.Status, n.Title, n.Archetype, n.CurrentStatus, n.Number, n.ProjectID))
	}
	return out, nil
}

func needRef(id, wanted, title, archetype, current string, number int64, projectID string) NeedRef {
	return NeedRef{ID: id, Title: title, Archetype: archetype, Status: wanted, CurrentStatus: current,
		Met: lifecycle.NeedReached(current, wanted), number: number, projectID: projectID}
}

func unmet(needs []NeedRef) int {
	n := 0
	for _, x := range needs {
		if !x.Met {
			n++
		}
	}
	return n
}

// Item is a work item on the wire (Java TransitionedEntity). The fields
// with omitempty are Java's NON_NULL ones.
type Item struct {
	ID           string  `json:"id"`
	Archetype    string  `json:"archetype"`
	ProjectID    string  `json:"projectId"`
	ProjectSlug  *string `json:"projectSlug"`
	Number       int64   `json:"number"`
	QualifiedID  *string `json:"qualifiedId"`
	Title        string  `json:"title"`
	Slug         string  `json:"slug"`
	SlugScope    string  `json:"slugScope"`
	Description  *string `json:"description"`
	Status       string  `json:"status"`
	StatusBefore *string `json:"statusBefore"`
	TicketType   *string `json:"ticketType"`
	Impetus      *string `json:"impetus"`
	Assignee     *string `json:"assignee"`
	// AssigneeType is USER or AGENT, AssigneeID that user's or agent's id;
	// both nil for nobody, and for a name from before the ids.
	AssigneeType *string `json:"assigneeType"`
	AssigneeID   *string `json:"assigneeId"`
	CreatedBy    *string `json:"createdBy"`
	SupersededBy *string `json:"supersededBy"`
	// The qualified ids of the item SupersededBy names and of the parent.
	SupersededByQualifiedID *string   `json:"supersededByQualifiedId"`
	ParentQualifiedID       *string   `json:"parentQualifiedId"`
	Outcome                 *string   `json:"outcome"`
	RepositoryID            *string   `json:"repositoryId"`
	ImplementedAt           *string   `json:"implementedAt"`
	ImplementingAt          *string   `json:"implementingAt"`
	Parent                  *string   `json:"parent"`
	Position                *int32    `json:"position"`
	Priority                int32     `json:"priority"`
	CreatedAt               string    `json:"createdAt"`
	UpdatedAt               string    `json:"updatedAt"`
	ChangedBy               *string   `json:"changedBy"`
	Blocked                 *bool     `json:"blocked,omitempty"`
	AcceptanceCriteria      *[]string `json:"acceptanceCriteria,omitempty"`
	BlockSource             *string   `json:"blockSource,omitempty"`
	BlockReason             *string   `json:"blockReason,omitempty"`
	BlockedBy               *string   `json:"blockedBy,omitempty"`
	WaitingOn               *string   `json:"waitingOn,omitempty"`
	InspiredBy              *string   `json:"inspiredBy,omitempty"`
	// InspiredByQualifiedID is the inspiring idea's logical id,
	// "<project slug>-i-<n>" (qits-3611).
	InspiredByQualifiedID *string    `json:"inspiredByQualifiedId,omitempty"`
	Tags                  []string   `json:"tags"`
	RelatedTo             *string    `json:"relatedTo,omitempty"`
	ErrorIssue            *string    `json:"errorIssue,omitempty"`
	Needs                 *[]NeedRef `json:"needs,omitempty"`
	UnmetNeeds            *int       `json:"unmetNeeds,omitempty"`
}

// Summary is a list row (Java EntitySummary).
type Summary struct {
	ID                      string     `json:"id"`
	Archetype               string     `json:"archetype"`
	ProjectID               string     `json:"projectId"`
	ProjectSlug             *string    `json:"projectSlug"`
	Number                  int64      `json:"number"`
	QualifiedID             *string    `json:"qualifiedId"`
	Title                   string     `json:"title"`
	Excerpt                 *string    `json:"excerpt"`
	Slug                    string     `json:"slug"`
	SlugScope               string     `json:"slugScope"`
	Status                  string     `json:"status"`
	StatusBefore            *string    `json:"statusBefore"`
	TicketType              *string    `json:"ticketType"`
	Impetus                 *string    `json:"impetus"`
	Assignee                *string    `json:"assignee"`
	AssigneeType            *string    `json:"assigneeType"`
	AssigneeID              *string    `json:"assigneeId"`
	CreatedBy               *string    `json:"createdBy"`
	SupersededBy            *string    `json:"supersededBy"`
	SupersededByQualifiedID *string    `json:"supersededByQualifiedId"`
	ParentQualifiedID       *string    `json:"parentQualifiedId"`
	Outcome                 *string    `json:"outcome"`
	RepositoryID            *string    `json:"repositoryId"`
	ImplementedAt           *string    `json:"implementedAt"`
	ImplementingAt          *string    `json:"implementingAt"`
	Parent                  *string    `json:"parent"`
	Position                *int32     `json:"position"`
	Priority                int32      `json:"priority"`
	CreatedAt               string     `json:"createdAt"`
	UpdatedAt               string     `json:"updatedAt"`
	ChangedBy               *string    `json:"changedBy"`
	Blocked                 *bool      `json:"blocked,omitempty"`
	BlockSource             *string    `json:"blockSource,omitempty"`
	BlockReason             *string    `json:"blockReason,omitempty"`
	BlockedBy               *string    `json:"blockedBy,omitempty"`
	WaitingOn               *string    `json:"waitingOn,omitempty"`
	Tags                    []string   `json:"tags"`
	Needs                   *[]NeedRef `json:"needs,omitempty"`
	UnmetNeeds              *int       `json:"unmetNeeds,omitempty"`

	createdAt  time.Time
	ticketType string
}

// AgentWaitingReason is the reason of a block the agent's wait alone makes.
const AgentWaitingReason = "The agent ended its turn with nothing in flight and is waiting for a person."

// AgentWaitingDebounce is how long an agent waits before its wait reads as a
// block (Java qits.projects.agent-waiting.debounce, default 60 s).
const AgentWaitingDebounce = 60 * time.Second

// blockState is Java EntityBlockState: the explicit flag, or an agent that
// waits for a person with nothing in flight, past the debounce.
type blockState struct {
	blocked                              bool
	source, reason, blockedBy, waitingOn *string
}

func blockOf(e store.Entity, now time.Time) blockState {
	derived := e.AgentWaitingSince != nil && e.AgentWaitingOn == nil && !now.Before(e.AgentWaitingSince.Add(AgentWaitingDebounce))
	str := func(s string) *string { return &s }
	switch {
	case e.Blocked && derived:
		return blockState{true, str("BOTH"), e.BlockedReason, e.BlockedBy, e.AgentWaitingOn}
	case e.Blocked:
		return blockState{true, str("EXPLICIT"), e.BlockedReason, e.BlockedBy, e.AgentWaitingOn}
	case derived:
		return blockState{true, str("AGENT_WAITING"), str(AgentWaitingReason), nil, e.AgentWaitingOn}
	}
	return blockState{waitingOn: e.AgentWaitingOn}
}

// BlockSource is whether e is blocked at now and by what: EXPLICIT,
// AGENT_WAITING or BOTH (Java EntityBlockState.of).
func BlockSource(e store.Entity, now time.Time) (bool, *string) {
	b := blockOf(e, now)
	return b.blocked, b.source
}

// wire is r on the wire; slug renders the qualified ids ("" leaves them
// null).
func (r *row) wire(slug string, now time.Time) Item {
	e := r.Entity
	it := Item{
		ID: e.ID, Archetype: e.Archetype, ProjectID: e.ProjectID, Number: e.Number,
		QualifiedID: qualify(slug, e.Number), Title: e.Title, Slug: e.Slug, SlugScope: e.SlugScope,
		Description: e.Description, Status: e.Status, TicketType: e.TicketType, Impetus: e.Impetus,
		Assignee: e.Assignee, AssigneeType: e.AssigneeType, AssigneeID: e.AssigneeID, CreatedBy: e.CreatedBy, SupersededBy: e.SupersededByEntityID,
		Outcome: e.Outcome, RepositoryID: e.RepositoryID, ImplementedAt: events.InstantPtr(e.ImplementedAt),
		ImplementingAt: events.InstantPtr(e.ImplementingAt), Parent: r.Parent, Position: r.Position,
		Priority: e.Priority, CreatedAt: events.Instant(e.CreatedAt), UpdatedAt: events.Instant(e.UpdatedAt),
		InspiredBy: e.InspiredBy, Tags: append([]string{}, r.Tags...), RelatedTo: e.RelatedTo, ErrorIssue: e.ErrorIssue,
	}
	if slug != "" {
		it.ProjectSlug = &slug
	}
	if e.InspiredBy != nil && r.InspiredNumber != nil {
		it.InspiredByQualifiedID = resolve.QualifiedIdea(slug, *r.InspiredNumber)
	}
	if !lifecycle.RunsNoPhase(e.Archetype) {
		b := blockOf(e, now)
		it.Blocked, it.BlockSource, it.BlockReason, it.BlockedBy, it.WaitingOn = &b.blocked, b.source, b.reason, b.blockedBy, b.waitingOn
	}
	if lifecycle.SpecOf(e.Archetype).Permits(lifecycle.PropAcceptanceCriteria) {
		c := append([]string{}, r.Criteria...)
		it.AcceptanceCriteria = &c
	}
	return it
}

// named reads the qualified ids of the items the answer names by id: a parent
// and a successor. One that cannot be read stays null, as without a slug.
func (s Service) named(ctx context.Context, answered ...*Item) {
	refs := make([]itemRef, 0, 2*len(answered))
	for _, it := range answered {
		refs = append(refs, itemRef{it.Parent, &it.ParentQualifiedID}, itemRef{it.SupersededBy, &it.SupersededByQualifiedID})
	}
	s.qualifyAll(ctx, refs)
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

// withNeeds sets the needs and their unmet count, qualified with slug.
func (it *Item) withNeeds(needs []NeedRef, slug string) {
	n := qualifyNeeds(needs, slug)
	u := unmet(n)
	it.Needs, it.UnmetNeeds = &n, &u
}

func qualifyNeeds(needs []NeedRef, slug string) []NeedRef {
	out := make([]NeedRef, len(needs))
	for i, n := range needs {
		n.QualifiedID = qualify(slug, n.number)
		out[i] = n
	}
	return out
}

// summary is r as a list row.
func (r *row) summary(slug string, now time.Time, needs []NeedRef) Summary {
	it := r.wire(slug, now)
	s := Summary{
		ID: it.ID, Archetype: it.Archetype, ProjectID: it.ProjectID, ProjectSlug: it.ProjectSlug, Number: it.Number, QualifiedID: it.QualifiedID,
		Title: it.Title, Slug: it.Slug, SlugScope: it.SlugScope, Status: it.Status, TicketType: it.TicketType,
		Impetus: it.Impetus, Assignee: it.Assignee, AssigneeType: it.AssigneeType, AssigneeID: it.AssigneeID, CreatedBy: it.CreatedBy, SupersededBy: it.SupersededBy,
		Outcome: it.Outcome, RepositoryID: it.RepositoryID, ImplementedAt: it.ImplementedAt,
		ImplementingAt: it.ImplementingAt, Parent: it.Parent, Position: it.Position, Priority: it.Priority,
		CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt, Blocked: it.Blocked, BlockSource: it.BlockSource,
		BlockReason: it.BlockReason, BlockedBy: it.BlockedBy, WaitingOn: it.WaitingOn, Tags: it.Tags,
		createdAt: r.CreatedAt,
	}
	if r.TicketType != nil {
		s.ticketType = *r.TicketType
	}
	if r.Archetype == lifecycle.Ticket || r.Archetype == lifecycle.Epic {
		s.Excerpt = Excerpt(lead(r.Description))
	}
	n := qualifyNeeds(needs, slug)
	u := unmet(n)
	s.Needs, s.UnmetNeeds = &n, &u
	return s
}

// lead is the first 2000 characters of a description, as Java's list
// reads it.
func lead(d *string) string {
	if d == nil {
		return ""
	}
	rs := []rune(*d)
	if len(rs) > 2000 {
		rs = rs[:2000]
	}
	return string(rs)
}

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

func hasTag(tags []string, t string) bool { return slices.Contains(tags, t) }
