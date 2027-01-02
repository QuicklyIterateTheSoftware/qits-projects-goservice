package work

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

func badRequest(msg string) error { return &app.HTTPError{Status: http.StatusBadRequest, Message: msg} }
func conflict(msg string) error   { return &app.HTTPError{Status: http.StatusConflict, Message: msg} }
func forbidden(msg string) error  { return &app.HTTPError{Status: http.StatusForbidden, Message: msg} }

// text is the member's string value; nil when absent or not a string.
func text(body ojson.Object, name string) *string {
	v, ok := body.Get(name)
	if !ok {
		return nil
	}
	s, ok := ojson.Text(v)
	if !ok {
		return nil
	}
	return &s
}

func archetypeOf(v json.RawMessage, present bool) (string, error) {
	s, ok := ojson.Text(v)
	if !present || !ok || strings.TrimSpace(s) == "" {
		return "", badRequest("archetype is required: EPIC, TICKET, FEATURE, TASK or ISSUE")
	}
	a := strings.ToUpper(strings.TrimSpace(s))
	if !lifecycle.IsArchetype(a) {
		return "", badRequest("Unknown archetype: " + s)
	}
	return a, nil
}

// namesIdea: inspiredBy is present and neither null nor a blank string.
func namesIdea(v json.RawMessage, present bool) bool {
	if !present || ojson.Kind(v) == "null" {
		return false
	}
	s, isText := ojson.Text(v)
	return !isText || strings.TrimSpace(s) != ""
}

// maxNamed is how many items one request may name: a transition's entries,
// or an item's needs.
const maxNamed = 200

func tooMany(what string, n int) error {
	return badRequest("Too many " + what + ": " + strconv.Itoa(n) + " — at most " + strconv.Itoa(maxNamed) + " per request")
}

// statedNeeds resolves what each need names. projectID is the item's project
// and selfID the item, "" for one that is not made yet.
func (s Service) statedNeeds(ctx context.Context, projectID, selfID string, entries []needEntry) ([]stated, error) {
	if entries == nil {
		return nil, nil
	}
	if len(entries) > maxNamed {
		return nil, tooMany("needs", len(entries))
	}
	out := make([]stated, 0, len(entries))
	outside := s.outsideNeeds(projectID, selfID)
	for _, e := range entries {
		if e.outside != nil {
			o, err := outside.resolve(ctx, *e.outside)
			if err != nil {
				return nil, err
			}
			out = append(out, stated{outside: &o})
			continue
		}
		st := stated{named: e.item, status: e.status}
		if e.item != nil && strings.TrimSpace(*e.item) != "" {
			found, err := s.resolve(ctx, strings.TrimSpace(*e.item))
			var he *app.HTTPError
			switch {
			case err == nil:
				st.id = &found.ID
			case errors.As(err, &he):
			default:
				return nil, err
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// needRefusals are Java NeedService.refusals; selfID "" at create, where
// no cycle is possible.
func (s Service) needRefusals(ctx context.Context, selfID string, needs []stated) ([]string, error) {
	if len(needs) == 0 {
		return nil, nil
	}
	q := s.q()
	var idsNamed []string
	for _, n := range needs {
		if n.id != nil {
			idsNamed = append(idsNamed, *n.id)
		}
	}
	items, err := q.ListEntities(ctx, idsNamed)
	if err != nil {
		return nil, err
	}
	byID := map[string]store.Entity{}
	for _, e := range items {
		byID[e.ID] = e
	}
	// A need the item has already can be stated again, whatever became of it.
	var present []string
	if selfID != "" {
		held, err := q.ListNeedsOf(ctx, []string{selfID})
		if err != nil {
			return nil, err
		}
		for _, n := range held {
			present = append(present, n.NeededEntityID)
		}
	}
	var refused []string
	var valid []string
	seen := map[string]bool{}
	var twice []string
	for i, n := range needs {
		where := "needs[" + strconv.Itoa(i) + "]"
		if o := n.outside; o != nil {
			switch {
			case o.refusal != "":
				refused = append(refused, where+o.refusal)
			case seen[o.row.Key] && !slices.Contains(twice, o.words()):
				twice = append(twice, o.words())
			}
			seen[o.row.Key] = true
			continue
		}
		named := "null"
		if n.named != nil {
			named = *n.named
		}
		item, ok := store.Entity{}, false
		if n.id != nil {
			item, ok = byID[*n.id]
		}
		itemOK, statuses := false, lifecycle.Lifecycle
		wanted := ""
		if ok && n.status != nil && slices.Contains(lifecycle.NeedableAt(item.Archetype), *n.status) {
			wanted = *n.status
		}
		switch {
		case !ok:
			refused = append(refused, where+".item "+named+" is not a work item")
		case item.ID == selfID:
			refused = append(refused, where+".item "+named+" is this item itself")
		case lifecycle.NeedImpossible(item.Archetype, item.Status, wanted) && !slices.Contains(present, item.ID):
			if item.Archetype == apigen.ArchetypeIssue.String() && item.Status == lifecycle.Obsolete {
				refused = append(refused, where+".item "+named+" is an OBSOLETE issue, which nobody resolves any more")
			} else {
				refused = append(refused, where+".item "+named+" is a DROPPED "+strings.ToLower(item.Archetype)+", which cannot reach "+wanted)
			}
			statuses = lifecycle.NeedableAt(item.Archetype)
		default:
			itemOK, statuses = true, lifecycle.NeedableAt(item.Archetype)
			if seen[item.ID] {
				if !slices.Contains(twice, named) {
					twice = append(twice, named)
				}
			}
			seen[item.ID] = true
		}
		statusOK := n.status != nil && slices.Contains(statuses, *n.status)
		switch {
		case statusOK:
		case itemOK && item.Archetype == apigen.ArchetypeIssue.String():
			refused = append(refused, where+".status "+deref2(n.status)+": an issue is needed at "+lifecycle.Resolved)
		default:
			refused = append(refused, where+".status "+deref2(n.status)+" is not a status of the walk ("+
				strings.Join(lifecycle.Walk, ", ")+") or DROPPED")
		}
		if itemOK && statusOK && !slices.Contains(valid, item.ID) {
			valid = append(valid, item.ID)
		}
	}
	for _, named := range twice {
		refused = append(refused, "needs names "+named+" twice")
	}
	if selfID != "" && len(valid) > 0 {
		cycle, err := s.cycle(ctx, selfID, valid)
		if err != nil {
			return nil, err
		}
		if cycle != "" {
			refused = append(refused, cycle)
		}
	}
	return refused, nil
}

func deref2(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

// cycle is the shortest cycle the stated needs would close, found breadth
// first through the items of every project; "" for none.
func (s Service) cycle(ctx context.Context, selfID string, stated []string) (string, error) {
	q := s.q()
	cameFrom := map[string]string{}
	var level []string
	reach := func(from, to string) {
		if _, seen := cameFrom[to]; !seen {
			cameFrom[to] = from
			level = append(level, to)
		}
	}
	for _, id := range stated {
		reach(selfID, id)
	}
	for len(level) > 0 && !slices.Contains(level, selfID) {
		at := level
		level = nil
		rows, err := q.ListNeedsOf(ctx, at)
		if err != nil {
			return "", err
		}
		next := map[string][]string{}
		for _, r := range rows {
			next[r.EntityID] = append(next[r.EntityID], r.NeededEntityID)
		}
		for _, from := range at {
			for _, to := range next[from] {
				reach(from, to)
			}
		}
	}
	if len(level) == 0 {
		return "", nil
	}
	path := []string{selfID}
	for step := cameFrom[selfID]; step != selfID; step = cameFrom[step] {
		path = append(path, step)
	}
	path = append(path, selfID)
	slices.Reverse(path)
	names := s.qualifiedWorks(ctx, path)
	words := make([]string, len(path))
	for i, id := range path {
		if words[i] = names[id]; words[i] == "" {
			words[i] = id
		}
	}
	return "needs would close a cycle: " + strings.Join(words, " → "), nil
}

// repositoryIn is the id of the repository named, by its id or its name: it
// must be the githost's and in the item's project (Java
// WorkEntityDoors.requireRepositoryIn). nil names none.
func (s Service) repositoryIn(ctx context.Context, named *string, projectID string) (*string, error) {
	if named == nil {
		return nil, nil
	}
	if !resolve.IsToken(*named) {
		return nil, app.Errorf(http.StatusNotFound, "Repository not found: %s", *named)
	}
	unknown := app.Errorf(http.StatusNotFound, "Repository not found: %s", *named)
	p, err := s.q().GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unknown
	}
	if err != nil {
		return nil, err
	}
	own, err := resolve.Repository(ctx, s.D.Githost, p.Slug, *named)
	var refused *app.HTTPError
	switch {
	case err == nil:
		return &own.ID, nil
	case !errors.As(err, &refused):
		return nil, err
	case !githost.IsID(*named):
		return nil, unknown // no project is asked for a name of another's
	}
	switch _, err := s.D.Githost.Repository(ctx, *named); {
	case errors.Is(err, githost.ErrNotFound):
		return nil, unknown
	case err != nil:
		return nil, err
	}
	return nil, badRequest("Repository " + *named + " is not in this entity's project")
}

// create is POST /work (Java WorkEntityDoors.create): 201 and the item.
func (s Service) create(ctx context.Context, c caller.Caller, body ojson.Object) (Item, error) {
	av, apresent := body.Get("archetype")
	archetype, err := archetypeOf(av, apresent)
	if err != nil {
		return Item{}, err
	}
	if archetype == apigen.ArchetypeIssue.String() && !isDeskCaller(c) && !c.Has(caller.System) {
		if err := s.requireIssueOfHolder(ctx, c, text(body, wireRelatedTo)); err != nil {
			return Item{}, err
		}
	}
	spec := lifecycle.SpecOf(archetype)
	var projectID, under string
	var parent *store.Entity
	if spec.MayBeRoot {
		if p := text(body, wireProject); p != nil && strings.TrimSpace(*p) != "" {
			proj, err := s.resolveProject(ctx, *p)
			if err != nil {
				return Item{}, err
			}
			projectID, under = proj.ID, proj.ID
		}
	} else if p := text(body, wireParent); p != nil && strings.TrimSpace(*p) != "" {
		found, err := s.resolve(ctx, *p)
		if err != nil {
			return Item{}, err
		}
		parent = &found
		projectID, under = found.ProjectID, found.ID
	}
	var right access.Right
	if parent != nil {
		if right, err = s.items().Allow(ctx, c, projectID, access.Below(parent.ID)); err != nil {
			return Item{}, err
		}
	} else if projectID != "" {
		if err := access.RequireCreate(c, projectID); err != nil {
			return Item{}, err
		}
	}
	if v, ok := body.Get(wireInspiredBy); namesIdea(v, ok) {
		if err := access.RequireIdeaWriter(c); err != nil {
			return Item{}, err
		}
	}
	refused := createRefusals(archetype, body)
	var needs []stated
	nv, npresent := body.Get(wireNeeds)
	if lifecycle.HasNeeds(archetype) && len(needsShapeRefusals(nv)) == 0 {
		if needs, err = s.statedNeeds(ctx, projectID, "", needEntries(nv, npresent)); err != nil {
			return Item{}, err
		}
		if needs != nil && projectID != "" {
			more, err := s.needRefusals(ctx, "", needs)
			if err != nil {
				return Item{}, err
			}
			refused = append(refused, more...)
		}
	}
	if pk := lifecycle.ParentKind(archetype); parent != nil && parent.Archetype != pk {
		article := "a "
		if pk == apigen.ArchetypeEpic.String() {
			article = "an "
		}
		refused = append(refused, "a "+archetype+"'s parent must be "+article+pk+": "+deref(text(body, wireParent))+" is a "+parent.Archetype)
	}
	if len(refused) > 0 {
		return Item{}, badRequest(strings.Join(refused, "; "))
	}
	relatedTo, err := s.entityID(ctx, text(body, wireRelatedTo))
	if err != nil {
		return Item{}, err
	}
	w := newRow{
		right: right,
		title: text(body, "title"), description: text(body, "description"), impetus: text(body, "impetus"),
		ticketType: text(body, "ticketType"), repositoryID: text(body, "repositoryId"),
		inspiredBy: text(body, wireInspiredBy), relatedTo: relatedTo, errorIssue: text(body, wireErrorIssue),
	}
	if v, ok := body.Get("acceptanceCriteria"); ok {
		w.criteria, _ = stringItems(v)
	}
	tv, tpresent := body.Get(wireTags)
	w.tags = tagsOf(tv, tpresent)
	if w.repositoryID, err = s.repositoryIn(ctx, w.repositoryID, projectID); err != nil {
		return Item{}, err
	}
	if projectID != "" {
		h := statedHolderOf(body, text(body, wireAssignee), text(body, wireAssigneeType), text(body, wireAssigneeID))
		if why := h.refusal(); why != "" {
			return Item{}, badRequest(why)
		}
		switch {
		case !h.any && autoAdvancesOnCreate(archetype, w.criteria):
			w.autoReady = true
		case !h.any && autoAssignsRefiner(archetype, w.ticketType):
			w.holder = holderChange{verdict: setNameOnly, to: assignees.Holder{Name: RefinerAssignee}}
		case h.typ == nil && h.id == nil && isRefinerName(h.name):
			w.holder = holderChange{verdict: setNameOnly, to: assignees.Holder{Name: RefinerAssignee}}
		default:
			if w.holder, err = s.find(ctx, h.against(held{}), h, held{}, projectID); err != nil {
				return Item{}, err
			}
		}
	}
	made, err := s.insert(ctx, c, archetype, under, w, needs)
	if err != nil {
		return Item{}, err
	}
	s.hint(made.ProjectID, hints.TopicOf(archetype))
	var itemNeeds []need
	if len(needs) > 0 {
		all, err := needsOf(ctx, s.q(), []string{made.ID})
		if err != nil {
			return Item{}, err
		}
		itemNeeds = all[made.ID]
	}
	it := made.wire(s.slugOf(ctx, made.ProjectID), s.D.Clock(), itemNeeds)
	s.named(ctx, answer[Item]{made, &it})
	return it, nil
}

// newRow is what a create writes.
type newRow struct {
	title, description, impetus, ticketType, repositoryID *string
	inspiredBy, relatedTo, errorIssue                     *string
	criteria, tags                                        []string
	holder                                                holderChange
	autoReady                                             bool
	// right is what lets the caller put the item below its parent.
	right access.Right
	// also, when set, runs in the item's transaction, with the item's id.
	also func(q *store.Queries, id string) error
}

// intake are the create's required texts, in Java's order and words.
var intake = []struct {
	prop  apigen.EntityProperty
	label string
}{
	{apigen.EntityPropertyTitle, "title"}, {apigen.EntityPropertyImpetus, "impetus"},
	{apigen.EntityPropertyTicketType, "type"}, {apigen.EntityPropertyRepositoryID, "repositoryId"},
}

// insert is Java WorkEntityService.create: the row, its edge and its
// audit entry in one transaction, then EntityAssigned and EntityCreated.
func (s Service) insert(ctx context.Context, c caller.Caller, archetype, under string, w newRow, needs []stated) (*row, error) {
	spec := lifecycle.SpecOf(archetype)
	if spec.MayBeRoot && strings.TrimSpace(under) == "" {
		return nil, badRequest("projectId is required")
	}
	values := map[apigen.EntityProperty]*string{
		apigen.EntityPropertyTitle: w.title, apigen.EntityPropertyImpetus: w.impetus,
		apigen.EntityPropertyTicketType: w.ticketType, apigen.EntityPropertyRepositoryID: w.repositoryID,
	}
	for _, f := range intake {
		if slices.Contains(spec.RequiredAtCreate, f.prop) && blankToNil(values[f.prop]) == nil {
			return nil, badRequest(f.label + " is required")
		}
	}
	if w.ticketType != nil && !slices.Contains(lifecycle.TicketTypes, *w.ticketType) {
		return nil, badRequest("Unknown ticket type: " + *w.ticketType)
	}
	q := s.q()
	projectID, rootID := under, ""
	var rootNumber int64
	var parentID string
	if !spec.MayBeRoot {
		pk := lifecycle.ParentKind(archetype)
		p, err := q.GetEntity(ctx, under)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.Archetype != pk) {
			return nil, app.Errorf(http.StatusNotFound, "%s not found: %s", lifecycle.Noun(pk), under)
		}
		if err != nil {
			return nil, err
		}
		root, err := auditRoot(ctx, q, p.ID)
		if err != nil {
			return nil, err
		}
		owner := p
		if root != p.ID {
			if owner, err = q.GetEntity(ctx, root); err != nil {
				return nil, err
			}
		}
		if owner.Archetype == apigen.ArchetypeEpic.String() {
			if err := s.requireReported(ctx, owner); err != nil {
				return nil, err
			}
		}
		projectID, rootID, parentID = p.ProjectID, root, p.ID
		rootNumber = owner.Number
	}
	number, err := q.NextEntityNumber(ctx, projectID)
	if err != nil {
		return nil, err
	}
	by := changedBy(c)
	now := s.D.Clock()
	id := newID()
	r := &row{Entity: store.Entity{
		ID: id, ProjectID: projectID, Archetype: archetype, Number: number, Title: deref(w.title),
		SlugScope: under, Description: w.description, Status: lifecycle.Initial(archetype),
		DispatchContinues: true, TicketType: w.ticketType, Impetus: w.impetus, RepositoryID: w.repositoryID,
		CreatedAt: now, UpdatedAt: now,
	}, Criteria: []string{}, Tags: []string{}}
	w.holder.apply(&r.Entity, now)
	if w.criteria != nil {
		if why := criteriaRefusals("acceptanceCriteria", w.criteria); len(why) > 0 {
			return nil, badRequest(strings.Join(why, "; "))
		}
		r.Criteria = w.criteria
	}
	if w.tags != nil {
		r.Tags = w.tags
	}
	if spec.Permits(apigen.EntityPropertyCreatedBy) {
		r.CreatedBy = by
		if a := agentOf(c); a != "" {
			r.CreatedByAgentID, r.CreatedByWorkID = &a, s.authorWork(ctx, c)
		}
	}
	if w.inspiredBy != nil {
		idea, err := ideas.RequireInspirable(ctx, q, *w.inspiredBy, projectID)
		if err != nil {
			return nil, err
		}
		r.InspiredBy, r.InspiredNumber = &idea.ID, &idea.Number
	}
	if w.relatedTo != nil {
		rel, err := q.GetEntity(ctx, *w.relatedTo)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err != nil || rel.ID == id {
			return nil, badRequest("relatedTo must name another work item: " + *w.relatedTo)
		}
		if archetype == apigen.ArchetypeIssue.String() {
			if err := s.requireIssueRelatedNeedsMet(ctx, q, rel); err != nil {
				return nil, err
			}
		}
		r.RelatedTo = w.relatedTo
	}
	if w.errorIssue != nil {
		if archetype != apigen.ArchetypeTicket.String() {
			return nil, badRequest(errorIssueNotPermitted(archetype))
		}
		if !errorIssueShape.MatchString(*w.errorIssue) {
			return nil, badRequest(errorIssueMalformed(*w.errorIssue))
		}
		r.ErrorIssue = w.errorIssue
	}
	if err := requireShortIssue(r.Entity); err != nil {
		return nil, err
	}
	if err := requireTextLength("impetus", r.Impetus, lifecycle.ImpetusLimit); err != nil {
		return nil, err
	}
	if r.Archetype != apigen.ArchetypeIssue.String() {
		if err := requireTextLength("description", r.Description, lifecycle.DescriptionLimit); err != nil {
			return nil, err
		}
	}
	if w.autoReady {
		ok, err := s.canCreateReadyForDev(ctx, q, r, c)
		if err != nil {
			return nil, err
		}
		if ok {
			r.Status = lifecycle.ReadyForDev
		}
	}
	if v := lifecycle.Validate(archetype, present(r), r.Status, true); len(v) > 0 {
		return nil, badRequest(strings.Join(v, "; "))
	}
	var ideaChanges []ideas.Change
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := w.right.Still(ctx, q); err != nil {
			return err
		}
		slug, err := insertWithFreeSlug(ctx, q, slugify(r.Title, id, archetype), under, entitySlugKey, slugsInScope(ctx, under),
			func(q *store.Queries, slug string) error {
				return q.InsertEntity(ctx, store.InsertEntityParams{
					ID: r.ID, ProjectID: r.ProjectID, Archetype: r.Archetype, Number: r.Number, Title: r.Title, Slug: slug,
					SlugScope: r.SlugScope, Description: r.Description, Status: r.Status, TicketType: r.TicketType,
					Impetus: r.Impetus, Assignee: r.Assignee, AssigneeClaimed: r.AssigneeClaimed, AssigneeType: r.AssigneeType,
					AssigneeID: r.AssigneeID, CreatedBy: r.CreatedBy, CreatedByAgentID: r.CreatedByAgentID, CreatedByWorkID: r.CreatedByWorkID,
					RepositoryID: r.RepositoryID, InspiredBy: r.InspiredBy, RelatedTo: r.RelatedTo, ErrorIssue: r.ErrorIssue,
					Priority: 0, CreatedAt: now, UpdatedAt: now,
				})
			})
		if err != nil {
			return err
		}
		r.Slug = slug
		if err := beginHold(ctx, q, r.Entity); err != nil {
			return err
		}
		if err := writeCriteria(ctx, q, id, r.Criteria); err != nil {
			return err
		}
		if err := writeTags(ctx, q, id, r.Tags); err != nil {
			return err
		}
		if parentID != "" {
			max, err := q.MaxPosition(ctx, parentID)
			if err != nil {
				return err
			}
			pos := max + 1
			if err := q.InsertMembership(ctx, store.InsertMembershipParams{
				ID: id, ParentID: parentID, ChildID: id, Position: pos, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return err
			}
			r.Parent, r.Position = &parentID, &pos
		}
		root := rootID
		if root == "" {
			root = id
		}
		if err := auditRow(ctx, q, now, r, root, "CREATE", by); err != nil {
			return err
		}
		if len(needs) > 0 {
			if err := writeNeeds(ctx, q, id, needs, now); err != nil {
				return err
			}
		}
		if w.also != nil {
			if err := w.also(q, id); err != nil {
				return err
			}
		}
		ideaChanges, err = ideas.Recompute(ctx, q, []*string{r.InspiredBy}, by, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	ideas.Announce(ctx, s.D, ideaChanges)
	s.publishAssigned(ctx, c, r.Entity, held{})
	defer s.readStatedNeeds(ctx, id, needs) // after the item's EntityCreated
	root := rootID
	if root == "" {
		root, rootNumber = id, number
	}
	slug := s.slugOf(ctx, projectID)
	s.D.Publisher().Publish(ctx, events.NameEntityCreated, now, events.EntityCreated{
		EntityID: id, RootEntityID: root, RootQualifiedID: qualify(slug, rootNumber), ProjectID: s.slugOrID(ctx, projectID), Archetype: archetype,
		Number: number, QualifiedID: qualify(slug, number), Title: r.Title, Status: r.Status,
		ChangedBy: by, ChangedByName: s.userName(ctx, by), CreatedAt: events.Instant(now),
	})
	return r, nil
}

// present are the registry properties the row holds (Java EntityState.of).
func present(r *row) map[apigen.EntityProperty]bool {
	e := r.Entity
	has := func(p *string) bool { return p != nil && strings.TrimSpace(*p) != "" }
	return map[apigen.EntityProperty]bool{
		apigen.EntityPropertyTitle: strings.TrimSpace(e.Title) != "", apigen.EntityPropertySlug: true,
		apigen.EntityPropertyDescription: has(e.Description), apigen.EntityPropertyStatus: e.Status != "",
		apigen.EntityPropertyTicketType: e.TicketType != nil, apigen.EntityPropertyImpetus: has(e.Impetus),
		apigen.EntityPropertyAssignee: has(e.Assignee), apigen.EntityPropertyCreatedBy: has(e.CreatedBy),
		apigen.EntityPropertySupersededBy: has(e.SupersededByEntityID), apigen.EntityPropertyRepositoryID: has(e.RepositoryID),
		apigen.EntityPropertyImplementedAt: e.ImplementedAt != nil, apigen.EntityPropertyImplementingAt: e.ImplementingAt != nil,
		apigen.EntityPropertyAcceptanceCriteria: len(r.Criteria) > 0, apigen.EntityPropertyRelatedTo: has(e.RelatedTo),
	}
}

// requireShortIssue: an issue's description holds at most 280 characters.
func requireShortIssue(e store.Entity) error {
	if e.Archetype == apigen.ArchetypeIssue.String() && e.Description != nil && utf8.RuneCountInString(*e.Description) > lifecycle.IssueDescriptionLimit {
		return badRequest("An issue's description holds at most 280 characters. Put the analysis on the related work item.")
	}
	return nil
}

// textLengthRefusal returns an error message when value exceeds limit UTF-8
// runes, pointing callers to work item attachments; "" when within limit.
func textLengthRefusal(field string, value *string, limit int) string {
	if value == nil {
		return ""
	}
	if n := utf8.RuneCountInString(*value); n > limit {
		return field + " is too long (" + strconv.Itoa(n) + " characters, limit " + strconv.Itoa(limit) +
			"): attach large content as a work item file attachment (POST /projects/api/work/{qualifiedId}/attachments) instead."
	}
	return ""
}

func requireTextLength(field string, value *string, limit int) error {
	if msg := textLengthRefusal(field, value, limit); msg != "" {
		return badRequest(msg)
	}
	return nil
}

// requireIssueRelatedNeedsMet refuses an issue about an item that still waits
// on open needs: the issue belongs on what it waits on, or later. An impossible
// need no longer holds the item, so an agent reassessing it may file an issue.
func (s Service) requireIssueRelatedNeedsMet(ctx context.Context, q *store.Queries, rel store.Entity) error {
	all, err := needsOf(ctx, q, []string{rel.ID})
	if err != nil {
		return err
	}
	var open []need
	for _, n := range all[rel.ID] {
		if n.State == apigen.NeedStateOpen {
			open = append(open, n)
		}
	}
	if len(open) == 0 {
		return nil
	}
	return conflict("An issue cannot concern " + s.nameOf(ctx, rel) + " while it waits on " + describeNeeds(open) +
		": file it once those needs are met, or about the item it waits on.")
}
