// Package ideas is the ideas' APIs (qits-3392): create, read, edit, rank,
// archive and unarchive a project's ideas (Java IdeaController,
// IdeaService, IdeaPriorityService), and the rules the work writes share:
// which idea a work item may name, and the status an idea derives from the
// work naming it (Java IdeaStatusRecompute).
package ideas

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// The derived statuses.
const (
	Planned = "PLANNED"
	Queued  = "QUEUED"
	Done    = "DONE"
)

// The description's limits (Java IdeaService.MAX_PARAGRAPHS, MAX_DESCRIPTION).
const (
	maxParagraphs  = 3
	maxDescription = 600
)

// lineBreak is Java's \R.
const lineBreak = `(?:\r\n|[\n\x{0B}\f\r\x{85}\x{2028}\x{2029}])`

// paragraphBreak is one or more blank lines (Java IdeaService.PARAGRAPH_BREAK).
var paragraphBreak = regexp.MustCompile(lineBreak + `[ \t]*` + lineBreak + `(?:[ \t]*` + lineBreak + `)*`)

// Service is the ideas.
type Service struct{ D *app.Deps }

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

func badRequest(msg string) error { return &app.HTTPError{Status: http.StatusBadRequest, Message: msg} }

// Idea is an idea on the wire (Java IdeaDto). QualifiedID is its logical
// id, "<project slug>-i-<n>" (qits-3611), and EnabledByQualifiedID the
// enabling idea's; each is null without a slug.
type Idea struct {
	ID                   string  `json:"id"`
	QualifiedID          *string `json:"qualifiedId"`
	ProjectID            string  `json:"projectId"`
	ProjectSlug          *string `json:"projectSlug"`
	Title                string  `json:"title"`
	Description          *string `json:"description"`
	EnabledBy            *string `json:"enabledBy"`
	EnabledByQualifiedID *string `json:"enabledByQualifiedId"`
	Status               string  `json:"status"`
	Archived             bool    `json:"archived"`
	ArchiveReason        *string `json:"archiveReason"`
	ArchivedAt           *string `json:"archivedAt"`
	Priority             *int32  `json:"priority"`
	CreatedAt            string  `json:"createdAt"`
	UpdatedAt            string  `json:"updatedAt"`
}

// numbers are idea numbers by id: what renders the logical id of an idea
// that is named, not read (enabledBy).
type numbers map[string]int64

// qualified is the logical id of the idea id names, nil when it is not in n.
func (n numbers) qualified(slug string, id *string) *string {
	if id == nil {
		return nil
	}
	num, ok := n[*id]
	if !ok {
		return nil
	}
	return resolve.QualifiedIdea(slug, num)
}

// numbersOf reads the numbers of the ideas ids name (nil ones skipped).
func numbersOf(ctx context.Context, q *store.Queries, ids ...*string) (numbers, error) {
	var named []string
	for _, id := range ids {
		if id != nil && !slices.Contains(named, *id) {
			named = append(named, *id)
		}
	}
	out := numbers{}
	if len(named) == 0 {
		return out, nil
	}
	rows, err := q.ListIdeaNumbers(ctx, named)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Number
	}
	return out, nil
}

// wire is i on the wire; slug is its project's, n holds its enabler's number.
func wire(i store.Idea, slug string, n numbers) Idea {
	var project *string
	if slug != "" {
		project = &slug
	}
	return Idea{ID: i.ID, QualifiedID: resolve.QualifiedIdea(slug, i.Number), ProjectID: i.ProjectID, ProjectSlug: project, Title: i.Title,
		Description: i.Description, EnabledBy: i.EnabledBy, EnabledByQualifiedID: n.qualified(slug, i.EnabledBy),
		Status: i.Status, Archived: i.Archived, ArchiveReason: i.ArchiveReason, ArchivedAt: events.InstantPtr(i.ArchivedAt),
		Priority: i.Priority, CreatedAt: events.Instant(i.CreatedAt), UpdatedAt: events.Instant(i.UpdatedAt)}
}

// wireOf is one idea on the wire with its project's slug and its enabler's
// number read.
func (s Service) wireOf(ctx context.Context, i store.Idea) (Idea, error) {
	q := s.q()
	n, err := numbersOf(ctx, q, i.EnabledBy)
	if err != nil {
		return Idea{}, err
	}
	return wire(i, resolve.SlugOf(ctx, q, i.ProjectID), n), nil
}

// Ref is another idea in brief (Java IdeaRef).
type Ref struct {
	ID          string  `json:"id"`
	QualifiedID *string `json:"qualifiedId"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	Archived    bool    `json:"archived"`
}

func ref(i store.Idea, slug string) Ref {
	return Ref{ID: i.ID, QualifiedID: resolve.QualifiedIdea(slug, i.Number), Title: i.Title, Status: i.Status, Archived: i.Archived}
}

// InspiredWork is a work item naming the idea (Java InspiredWork).
type InspiredWork struct {
	ID          string  `json:"id"`
	QualifiedID *string `json:"qualifiedId"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	Archetype   string  `json:"archetype"`
}

// Detail is one idea with the work it inspired and the ideas it enables
// (Java IdeaDetail).
type Detail struct {
	ID                   string         `json:"id"`
	QualifiedID          *string        `json:"qualifiedId"`
	ProjectID            string         `json:"projectId"`
	ProjectSlug          *string        `json:"projectSlug"`
	Title                string         `json:"title"`
	Description          *string        `json:"description"`
	EnabledBy            *string        `json:"enabledBy"`
	EnabledByQualifiedID *string        `json:"enabledByQualifiedId"`
	EnabledByIdea        *Ref           `json:"enabledByIdea"`
	Status               string         `json:"status"`
	Archived             bool           `json:"archived"`
	ArchiveReason        *string        `json:"archiveReason"`
	ArchivedAt           *string        `json:"archivedAt"`
	Priority             *int32         `json:"priority"`
	CreatedAt            string         `json:"createdAt"`
	UpdatedAt            string         `json:"updatedAt"`
	Inspired             []InspiredWork `json:"inspired"`
	Enables              []Ref          `json:"enables"`
}

// Ranked is one idea a drop renumbered (Java IdeaPriority).
type Ranked struct {
	ID          string  `json:"id"`
	QualifiedID *string `json:"qualifiedId"`
	Priority    int32   `json:"priority"`
}

// Change is one thing that happened to an idea, announced after its write
// (Java IdeaChange).
type Change struct {
	// Name is the event: IdeaCreated, IdeaUpdated, IdeaArchived or
	// IdeaUnarchived.
	Name         string
	Idea         store.Idea
	StatusBefore *string
	ChangedBy    *string
	At           time.Time
}

// Announce publishes each change, in order (Java IdeaEventAnnouncer). The
// project is named by its slug; changedByName is the person's username, null
// for nobody and when qits-idp does not say soon.
func Announce(ctx context.Context, d *app.Deps, changes []Change) {
	q := store.New(d.DB)
	for _, c := range changes {
		i := c.Idea
		var name *string
		if c.ChangedBy != nil {
			if n := d.Assignees.UserName(ctx, *c.ChangedBy); n != "" {
				name = &n
			}
		}
		slug := resolve.SlugOf(ctx, q, i.ProjectID)
		project := slug
		if project == "" {
			project = i.ProjectID
		}
		d.Publisher().Publish(ctx, c.Name, c.At, events.IdeaChanged{
			IdeaID: i.ID, QualifiedID: resolve.QualifiedIdea(slug, i.Number), ProjectID: project, Title: i.Title, Status: i.Status,
			StatusBefore: c.StatusBefore, Archived: i.Archived, ArchiveReason: i.ArchiveReason,
			ChangedBy: c.ChangedBy, ChangedByName: name, ChangedAt: events.Instant(c.At),
		})
	}
}

// Derive is the status an idea has when its work stands at statuses (Java
// IdeaStatusRecompute.derive): DROPPED work is not counted; none counted is
// PLANNED, every counted one DONE is DONE, else QUEUED.
func Derive(statuses []string) string {
	counted, done := 0, 0
	for _, s := range statuses {
		if s == "DROPPED" {
			continue
		}
		counted++
		if s == "DONE" {
			done++
		}
	}
	switch {
	case counted == 0:
		return Planned
	case done == counted:
		return Done
	}
	return Queued
}

// Recompute re-derives each named idea inside a work write's transaction
// (nil and repeated ids ignored, an id naming no idea skipped), writes the
// ones whose stored status moved, and answers an IdeaUpdated for each (Java
// IdeaStatusRecompute.recompute).
func Recompute(ctx context.Context, q *store.Queries, named []*string, by *string, now time.Time) ([]Change, error) {
	var seen []string
	var out []Change
	for _, id := range named {
		if id == nil || slices.Contains(seen, *id) {
			continue
		}
		seen = append(seen, *id)
		idea, err := q.GetIdeaForUpdate(ctx, *id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		statuses, err := q.StatusesInspiredBy(ctx, &idea.ID)
		if err != nil {
			return nil, err
		}
		derived := Derive(statuses)
		if derived == idea.Status {
			continue
		}
		before := idea.Status
		idea.Status, idea.UpdatedAt = derived, now
		if err := save(ctx, q, idea); err != nil {
			return nil, err
		}
		out = append(out, Change{Name: events.NameIdeaUpdated, Idea: idea, StatusBefore: &before, ChangedBy: by, At: now})
	}
	return out, nil
}

// RequireInspirable: a work item of projectID may name the idea named only
// when it is an idea of the same project, archived or not (Java
// IdeaService.requireInspirable). named is its id or its logical id
// (qits-3611); the answer is the idea, whose id the work stores. Called
// inside the work write.
func RequireInspirable(ctx context.Context, q *store.Queries, named, projectID string) (store.Idea, error) {
	id, found, err := resolve.IdeaID(ctx, q, named)
	if err != nil {
		return store.Idea{}, err
	}
	if !found {
		return store.Idea{}, badRequest("inspiredBy names no idea: " + named)
	}
	idea, err := q.GetIdea(ctx, id)
	if err != nil {
		return store.Idea{}, err
	}
	if idea.ProjectID != projectID {
		return store.Idea{}, badRequest("inspiredBy must name an idea of the same project: " + named + " is another project's")
	}
	return idea, nil
}

// Numbers are the numbers of the ideas ids name, by id: what renders the
// logical id of the idea a work item names (qits-3611).
func Numbers(ctx context.Context, q *store.Queries, ids []string) (map[string]int64, error) {
	named := make([]*string, len(ids))
	for i := range ids {
		named[i] = &ids[i]
	}
	return numbersOf(ctx, q, named...)
}

func save(ctx context.Context, q *store.Queries, i store.Idea) error {
	return q.SaveIdea(ctx, store.SaveIdeaParams{
		ID: i.ID, Title: i.Title, Description: i.Description, EnabledBy: i.EnabledBy, Status: i.Status,
		Archived: i.Archived, ArchiveReason: i.ArchiveReason, ArchivedAt: i.ArchivedAt, Priority: i.Priority,
		UpdatedAt: i.UpdatedAt,
	})
}

// inTx runs fn in one transaction.
func (s Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(s.q().WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// find is the idea named by its id or its logical id (qits-3611), or the
// Java 404.
func find(ctx context.Context, q *store.Queries, named string, lock bool) (store.Idea, error) {
	get := q.GetIdea
	if lock {
		get = q.GetIdeaForUpdate
	}
	id, found, err := resolve.IdeaID(ctx, q, named)
	if err != nil {
		return store.Idea{}, err
	}
	if !found {
		return store.Idea{}, app.Errorf(http.StatusNotFound, "Idea not found: %s", named)
	}
	i, err := get(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Idea{}, app.Errorf(http.StatusNotFound, "Idea not found: %s", named)
	}
	return i, err
}

// requireTitle is the title rule (Java IdeaService.requireTitle).
func requireTitle(title *string) error {
	if wording.Blank(title) {
		return badRequest("title is required")
	}
	if why := wording.LineRefusal(*title, "title"); why != "" {
		return badRequest("title " + why)
	}
	return nil
}

// normaliseDescription is the description to store: nil for a blank one,
// else the stripped text within the limits (Java
// IdeaService.normaliseDescription).
func normaliseDescription(d *string) (*string, error) {
	if wording.Blank(d) {
		return nil, nil
	}
	trimmed := wording.Strip(*d)
	if n := len([]rune(trimmed)); n > maxDescription {
		return nil, app.Errorf(http.StatusBadRequest, "description has %d characters; at most %d keeps an idea short", n, maxDescription)
	}
	paragraphs := 0
	for _, block := range paragraphBreak.Split(trimmed, -1) {
		if wording.Strip(block) != "" {
			paragraphs++
		}
	}
	if paragraphs > maxParagraphs {
		return nil, app.Errorf(http.StatusBadRequest,
			"description has %d paragraphs; at most %d (a paragraph is a block separated by a blank line)", paragraphs, maxParagraphs)
	}
	return &trimmed, nil
}

// enablerID is the id of the idea target names, by its id or its logical id
// (qits-3611): a 400 when it is blank or names none.
func enablerID(ctx context.Context, q *store.Queries, target string) (string, error) {
	if wording.Strip(target) == "" {
		return "", badRequest("enabledBy must not be blank; null clears it")
	}
	id, found, err := resolve.IdeaID(ctx, q, target)
	if err != nil {
		return "", err
	}
	if !found {
		return "", badRequest("enabledBy names no idea: " + target)
	}
	return id, nil
}

// requireEnabler is the enabledBy rule, inside the write: target (an idea's
// id, which the caller named as named) is an idea of idea's project, not
// idea itself, enabled by none, and idea enables no other idea (Java
// IdeaService.requireEnabler).
func requireEnabler(ctx context.Context, q *store.Queries, idea store.Idea, target, named string) error {
	if target == idea.ID {
		return badRequest("an idea cannot be enabled by itself")
	}
	t, err := q.GetIdea(ctx, target)
	if errors.Is(err, pgx.ErrNoRows) {
		return badRequest("enabledBy names no idea: " + named)
	}
	if err != nil {
		return err
	}
	if t.ProjectID != idea.ProjectID {
		return badRequest("enabledBy must name an idea of the same project: " + named + " is another project's")
	}
	if t.EnabledBy != nil {
		return badRequest("enabledBy is one layer deep: idea " + named + " is itself enabled by " + *t.EnabledBy)
	}
	enables, err := q.IdeaEnablesAny(ctx, &idea.ID)
	if err != nil {
		return err
	}
	if enables {
		return badRequest("enabledBy is one layer deep: idea " + idea.ID + " already enables other ideas, so it is not enabled by one")
	}
	return nil
}

// rankable: neither archived nor DONE (Java IdeaPriorityService.isRankable).
func rankable(i store.Idea) bool { return !i.Archived && i.Status != Done }

// requireRankable is the 409 for a priority written on an idea that takes
// no part in an order.
func requireRankable(i store.Idea) error {
	if rankable(i) {
		return nil
	}
	state := i.Status
	if i.Archived {
		state = "archived"
	}
	return app.Errorf(http.StatusConflict, "The priority of idea %s is not written: it is %s, and an archived or DONE idea takes no part in an order",
		i.ID, state)
}

// order is the listing's order: priority descending, null last, then
// oldest first, then the id (Java IdeaPriorityService.ORDER).
func order(a, b store.Idea) int {
	switch {
	case a.Priority != nil && b.Priority == nil:
		return -1
	case a.Priority == nil && b.Priority != nil:
		return 1
	case a.Priority != nil && *a.Priority != *b.Priority:
		return cmp.Compare(*b.Priority, *a.Priority)
	}
	if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

// list is GET /ideas: the project's ideas in rank order.
func (s Service) list(ctx context.Context, project string, archived bool, status *string) ([]Idea, error) {
	p, err := resolve.Project(ctx, s.q(), project)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListProjectIdeas(ctx, store.ListProjectIdeasParams{ProjectID: p.ID, IncludeArchived: archived, Status: status})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, order)
	enablers := make([]*string, len(rows))
	for i, r := range rows {
		enablers[i] = r.EnabledBy
	}
	n, err := numbersOf(ctx, s.q(), enablers...)
	if err != nil {
		return nil, err
	}
	out := make([]Idea, len(rows))
	for i, r := range rows {
		out[i] = wire(r, p.Slug, n)
	}
	return out, nil
}

// get is GET /ideas/{id}.
func (s Service) get(ctx context.Context, id string) (Detail, error) {
	q := s.q()
	i, err := find(ctx, q, id, false)
	if err != nil {
		return Detail{}, err
	}
	slug := resolve.SlugOf(ctx, q, i.ProjectID)
	var enabler *Ref
	if i.EnabledBy != nil {
		e, err := q.GetIdea(ctx, *i.EnabledBy)
		switch {
		case err == nil:
			r := ref(e, slug)
			enabler = &r
		case !errors.Is(err, pgx.ErrNoRows):
			return Detail{}, err
		}
	}
	work, err := q.ListInspiredBy(ctx, &i.ID)
	if err != nil {
		return Detail{}, err
	}
	inspired := make([]InspiredWork, len(work))
	for n, w := range work {
		inspired[n] = InspiredWork{ID: w.ID, QualifiedID: resolve.Qualified(slug, w.Number), Title: w.Title, Status: w.Status, Archetype: w.Archetype}
	}
	enabled, err := q.ListIdeasEnabledBy(ctx, &i.ID)
	if err != nil {
		return Detail{}, err
	}
	enables := make([]Ref, len(enabled))
	for n, e := range enabled {
		enables[n] = ref(e, slug)
	}
	var enablerQID *string
	if enabler != nil {
		enablerQID = enabler.QualifiedID
	}
	w := wire(i, slug, nil)
	return Detail{ID: w.ID, QualifiedID: w.QualifiedID, ProjectID: w.ProjectID, ProjectSlug: w.ProjectSlug, Title: w.Title, Description: w.Description,
		EnabledBy: w.EnabledBy, EnabledByQualifiedID: enablerQID, EnabledByIdea: enabler, Status: w.Status, Archived: w.Archived, ArchiveReason: w.ArchiveReason, ArchivedAt: w.ArchivedAt,
		Priority: w.Priority, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, Inspired: inspired, Enables: enables}, nil
}

// create is Java IdeaService.create: a new idea of projectID, PLANNED.
func (s Service) create(ctx context.Context, projectID string, title, description, enabledBy, by *string) (store.Idea, error) {
	if err := requireTitle(title); err != nil {
		return store.Idea{}, err
	}
	body, err := normaliseDescription(description)
	if err != nil {
		return store.Idea{}, err
	}
	var enabler *string
	if enabledBy != nil {
		id, err := enablerID(ctx, s.q(), *enabledBy)
		if err != nil {
			return store.Idea{}, err
		}
		enabler = &id
	}
	// The number is taken outside the write, so a create that fails leaves
	// a gap rather than handing its number on (qits-3611).
	number, err := s.q().NextIdeaNumber(ctx, projectID)
	if err != nil {
		return store.Idea{}, err
	}
	now := s.D.Clock()
	idea := store.Idea{ID: ids.New().String(), ProjectID: projectID, Number: number, Title: *title, Description: body,
		EnabledBy: enabler, Status: Planned, CreatedAt: now, UpdatedAt: now}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if enabler != nil {
			if err := requireEnabler(ctx, q, idea, *enabler, wording.Strip(*enabledBy)); err != nil {
				return err
			}
		}
		return q.InsertIdea(ctx, store.InsertIdeaParams{ID: idea.ID, ProjectID: idea.ProjectID, Number: idea.Number,
			Title: idea.Title, Description: idea.Description, EnabledBy: idea.EnabledBy, Status: idea.Status, CreatedAt: now})
	})
	if err != nil {
		return store.Idea{}, err
	}
	Announce(ctx, s.D, []Change{{Name: events.NameIdeaCreated, Idea: idea, ChangedBy: by, At: now}})
	return idea, nil
}

// update is Java IdeaService.update: the edit, in one transaction. The row
// is written, and its updatedAt moved, only when the edit changes it; the
// change is announced either way, as Java does.
func (s Service) update(ctx context.Context, id string, e edit, by *string) (store.Idea, error) {
	if e.title != nil {
		if err := requireTitle(e.title); err != nil {
			return store.Idea{}, err
		}
	}
	var body *string
	if e.description != nil {
		var err error
		if body, err = normaliseDescription(e.description); err != nil {
			return store.Idea{}, err
		}
	}
	now := s.D.Clock()
	var out store.Idea
	err := s.inTx(ctx, func(q *store.Queries) error {
		idea, err := find(ctx, q, id, true)
		if err != nil {
			return err
		}
		before := idea
		if e.writesPriority() {
			if err := requireRankable(idea); err != nil {
				return err
			}
			idea.Priority = e.priority
		}
		if e.title != nil {
			idea.Title = *e.title
		}
		switch {
		case e.clearDescription:
			idea.Description = nil
		case e.description != nil:
			idea.Description = body
		}
		switch {
		case e.clearEnabledBy:
			idea.EnabledBy = nil
		case e.enabledBy != nil:
			target, err := enablerID(ctx, q, *e.enabledBy)
			if err != nil {
				return err
			}
			if idea.EnabledBy != nil && target == *idea.EnabledBy {
				break
			}
			if err := requireEnabler(ctx, q, idea, target, wording.Strip(*e.enabledBy)); err != nil {
				return err
			}
			idea.EnabledBy = &target
		}
		out = idea
		if same(before, idea) {
			return nil
		}
		out.UpdatedAt = now
		return save(ctx, q, out)
	})
	if err != nil {
		return store.Idea{}, err
	}
	Announce(ctx, s.D, []Change{{Name: events.NameIdeaUpdated, Idea: out, ChangedBy: by, At: now}})
	return out, nil
}

// same is true when b writes nothing a has not got.
func same(a, b store.Idea) bool {
	eq := func(x, y *string) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	ep := func(x, y *int32) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	return a.Title == b.Title && eq(a.Description, b.Description) && eq(a.EnabledBy, b.EnabledBy) && ep(a.Priority, b.Priority)
}

// archive is Java IdeaService.archive: hidden with the reason, unranked;
// the status stays.
func (s Service) archive(ctx context.Context, id string, reason, by *string) (store.Idea, error) {
	if wording.Blank(reason) {
		return store.Idea{}, badRequest("reason is required to archive an idea")
	}
	now := s.D.Clock()
	var out store.Idea
	err := s.inTx(ctx, func(q *store.Queries) error {
		idea, err := find(ctx, q, id, true)
		if err != nil {
			return err
		}
		stripped := wording.Strip(*reason)
		idea.Archived, idea.ArchiveReason, idea.ArchivedAt, idea.Priority, idea.UpdatedAt = true, &stripped, &now, nil, now
		out = idea
		return save(ctx, q, idea)
	})
	if err != nil {
		return store.Idea{}, err
	}
	Announce(ctx, s.D, []Change{{Name: events.NameIdeaArchived, Idea: out, ChangedBy: by, At: now}})
	return out, nil
}

// unarchive is Java IdeaService.unarchive. An idea that is not archived is
// answered as it is, unwritten and unannounced.
func (s Service) unarchive(ctx context.Context, id string, by *string) (store.Idea, error) {
	now := s.D.Clock()
	var out store.Idea
	was := false
	err := s.inTx(ctx, func(q *store.Queries) error {
		idea, err := find(ctx, q, id, true)
		if err != nil {
			return err
		}
		out, was = idea, idea.Archived
		if !was {
			return nil
		}
		out.Archived, out.ArchiveReason, out.ArchivedAt, out.UpdatedAt = false, nil, nil, now
		return save(ctx, q, out)
	})
	if err != nil {
		return store.Idea{}, err
	}
	if was {
		Announce(ctx, s.D, []Change{{Name: events.NameIdeaUnarchived, Idea: out, ChangedBy: by, At: now}})
	}
	return out, nil
}

// reprioritize is Java IdeaPriorityService.reprioritize: the idea moved
// directly above or below the anchor among its project's rankable ideas,
// and it and every rankable idea above it renumbered (SiblingPriorities.drop).
func (s Service) reprioritize(ctx context.Context, id, anchorID string, below bool, by *string) ([]Ranked, error) {
	now := s.D.Clock()
	var out []Ranked
	var changes []Change
	err := s.inTx(ctx, func(q *store.Queries) error {
		item, err := find(ctx, q, id, true)
		if err != nil {
			return err
		}
		if err := requireRankable(item); err != nil {
			return err
		}
		aid, found, err := resolve.IdeaID(ctx, q, anchorID)
		if err != nil {
			return err
		}
		if !found {
			return badRequest("The anchor names no idea: " + anchorID)
		}
		anchor, err := q.GetIdea(ctx, aid)
		if err != nil {
			return err
		}
		if anchor.ID == item.ID {
			return badRequest("The anchor is the idea itself: an idea is not moved relative to itself")
		}
		if anchor.ProjectID != item.ProjectID || !rankable(anchor) {
			return badRequest("The anchor " + anchor.ID + " is not a rankable idea beside " + item.ID +
				": it must be an idea of the same project, neither archived nor DONE")
		}
		all, err := q.ListProjectIdeas(ctx, store.ListProjectIdeasParams{ProjectID: item.ProjectID})
		if err != nil {
			return err
		}
		// The rows the drop orders: every rankable idea but the moved one,
		// in the order rule, the read order breaking ties.
		var rows []store.Idea
		for _, i := range all {
			if rankable(i) && i.ID != item.ID {
				rows = append(rows, i)
			}
		}
		slices.SortStableFunc(rows, order)
		at := slices.IndexFunc(rows, func(i store.Idea) bool { return i.ID == anchor.ID })
		if below {
			at++
		}
		rows = slices.Insert(rows, at, item)
		// The floor is the highest priority below the drop, 0 when none is ranked.
		var highest *int32
		for _, r := range rows[at+1:] {
			if r.Priority != nil && (highest == nil || *r.Priority > *highest) {
				highest = r.Priority
			}
		}
		var floor int32
		if highest != nil {
			floor = *highest
		}
		slug := resolve.SlugOf(ctx, q, item.ProjectID)
		for j := 0; j <= at; j++ {
			p := floor + int32(at+1-j)
			idea := rows[j]
			out = append(out, Ranked{ID: idea.ID, QualifiedID: resolve.QualifiedIdea(slug, idea.Number), Priority: p})
			if idea.Priority != nil && *idea.Priority == p {
				continue
			}
			idea.Priority, idea.UpdatedAt = &p, now
			if err := save(ctx, q, idea); err != nil {
				return err
			}
			changes = append(changes, Change{Name: events.NameIdeaUpdated, Idea: idea, ChangedBy: by, At: now})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	Announce(ctx, s.D, changes)
	return out, nil
}

// ReconcileAll re-derives every idea's stored status once at boot (Java
// IdeaStatusReconcile): each one that moved is written, named in a warning
// with both statuses, and announced as an IdeaUpdated. It answers how
// many moved.
func (s Service) ReconcileAll(ctx context.Context) (int, error) {
	idsOf, err := s.q().ListIdeaIDs(ctx)
	if err != nil {
		return 0, err
	}
	named := make([]*string, len(idsOf))
	for i := range idsOf {
		named[i] = &idsOf[i]
	}
	var changes []Change
	if err := s.inTx(ctx, func(q *store.Queries) error {
		changes, err = Recompute(ctx, q, named, nil, s.D.Clock())
		return err
	}); err != nil {
		return 0, err
	}
	for _, c := range changes {
		s.D.Log.Warn("an idea's stored status did not match its work; fixed", "idea", c.Idea.ID,
			"stored", *c.StatusBefore, "derived", c.Idea.Status)
	}
	Announce(ctx, s.D, changes)
	return len(changes), nil
}
