// Package refinement is the refinement rooms (Java refinementhost and its
// APIs): one room per REPORTED epic or ticket, whichever project it is of, a
// session beside the platform's one front desk (qits-5404), with its prompt
// draft, prompt images and HTML designs.
//
// qits-workspaces runs the session (qits-4854) and mints its token.
package refinement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-integrations-golib/live"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Java's settings, at their shipped values.
const (
	// SessionsMax is how many rooms of all projects may want their session at
	// once (qits.projects.refinement-sessions-max): they share one workspace.
	SessionsMax = 4
	// SessionsFull names the refusal of a room beyond SessionsMax.
	SessionsFull = "REFINEMENT_SESSIONS_FULL"
	// TokenKind is the context kind of a room's token at qits-idp.
	TokenKind = "refinement"
)

// The topics of a room's hints (Java RefinementChangeHint.Topic, lower case
// with hyphens).
const (
	TopicProcess           = "process"
	TopicPromptDraft       = "prompt-draft"
	TopicPromptAttachments = "prompt-attachments"
	TopicDesigns           = "designs"
)

// kindOf is what part of the room a topic is (RoomChange.Kind); git-status and
// files tell nothing.
var kindOf = map[string]string{
	TopicProcess: "SESSION", "agent-activity": "CHAT", "commands": "CHAT",
	TopicPromptDraft: "DRAFT", TopicPromptAttachments: "IMAGES", TopicDesigns: "DESIGNS",
}

// Rooms is the refinement rooms' service.
type Rooms struct{ D *app.Deps }

// Attach wires the rooms into d: the figures an epic's dossier inlines, the
// discard of a closed or deleted item's room, and the room events each
// debounced hint announces. main and the test kit call it before serving.
func Attach(d *app.Deps) {
	r := Rooms{D: d}
	d.Figures = r
	d.Refinements = r
	if d.RoomHints == nil {
		d.RoomHints = &hints.Hub{}
	}
	d.RoomHints.OnEmit = r.announceHint
}

// Room is a refinement room's row.
type Room = store.Refinement

func (r Rooms) q() *store.Queries { return store.New(r.D.DB) }

func (r Rooms) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := r.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(r.q().WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func conflict(format string, args ...any) error {
	return app.Errorf(http.StatusConflict, format, args...)
}

// noRoom is the 404 of a room id that names none.
func noRoom(raw string) error { return app.Errorf(http.StatusNotFound, "No refinement %s", raw) }

// get is the room with id (Java RefinementService.get).
func (r Rooms) get(ctx context.Context, id int64) (Room, error) {
	room, err := r.q().GetRefinement(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Room{}, noRoom(strconv.FormatInt(id, 10))
	}
	return room, err
}

// ofEntity is the room of a work item; pgx.ErrNoRows when it has none.
func (r Rooms) ofEntity(ctx context.Context, entityID string) (Room, error) {
	return r.q().GetRefinementByEntity(ctx, entityID)
}

// find is the room raw names: by its own id, or by its work item, as every
// route of a work item names one.
func (r Rooms) find(ctx context.Context, raw string) (Room, error) {
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return r.get(ctx, id)
	}
	e, err := resolve.Entity(ctx, r.q(), raw)
	if err != nil {
		return Room{}, err
	}
	room, err := r.ofEntity(ctx, e.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Room{}, app.Errorf(http.StatusNotFound, "No refinement is open for %s", raw)
	}
	return room, err
}

// reach is the room raw names, the caller bound to its entity (Java
// RefinementAccess.reach): 404 before 403, so an unknown id answers 404.
func (r Rooms) reach(ctx context.Context, c caller.Caller, raw string) (Room, error) {
	room, err := r.find(ctx, raw)
	if err != nil {
		return Room{}, err
	}
	item, err := r.claimed(ctx, c, room.EntityID)
	if err != nil {
		return Room{}, err
	}
	return room, access.RequireEntity(c, item.ID, item.QualifiedID)
}

// claimed is the item by the ids the caller's entity claim may name it by. The
// qualified id is read only when the claim does not name the id, and an error
// says that it could not be read: the caller may be bound to this item.
func (r Rooms) claimed(ctx context.Context, c caller.Caller, entityID string) (workspaces.Item, error) {
	named := workspaces.Item{ID: entityID}
	if bound, ok := c.BoundEntity(); !ok || bound == entityID {
		return named, nil
	}
	e, err := r.q().GetEntity(ctx, entityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return named, nil
	}
	if err != nil {
		return named, err
	}
	return resolve.Item(ctx, r.q(), e)
}

// reachWrite is reach, the room's item also the caller's to change (Java
// RefinementAccess.reachWrite).
func (r Rooms) reachWrite(ctx context.Context, c caller.Caller, raw string) (Room, error) {
	room, err := r.reach(ctx, c, raw)
	if err != nil {
		return Room{}, err
	}
	_, err = access.Items{D: r.D}.Allow(ctx, c, room.ProjectID, access.Change(room.EntityID))
	return room, err
}

// Wanted is the rule whether the room wants its agent, which the limit of
// SessionsMax and the desk go by.
func Wanted(d config.Desk, room Room, now time.Time) bool {
	up := room.SessionState != nil && *room.SessionState != "STOPPED"
	return d.RoomWanted(room.LastDemandAt, room.ReadySince, up, now)
}

// wanted: the room wants its session (Java RefinementSessions.wantsRunning).
func (r Rooms) wanted(room Room, now time.Time) bool {
	return Wanted(r.D.Config.Desk, room, now)
}

// running are the rooms of all projects that want their session, oldest first.
func (r Rooms) running(ctx context.Context, now time.Time) ([]store.ListRoomsRow, error) {
	rooms, err := r.q().ListRooms(ctx)
	if err != nil {
		return nil, err
	}
	var out []store.ListRoomsRow
	for _, room := range rooms {
		if r.wanted(room.Refinement, now) {
			out = append(out, room)
		}
	}
	return out, nil
}

// project is the room's project (Java ProjectService.get).
func (r Rooms) project(ctx context.Context, id string) (store.Project, error) {
	p, err := r.q().GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", id)
	}
	return p, err
}

// refuseBeyondCap refuses a room while SessionsMax others want their session
// (Java RefinementService.refuseBeyondCap). self, when set, is not counted.
func (r Rooms) refuseBeyondCap(ctx context.Context, self *int64, now time.Time) error {
	all, err := r.running(ctx, now)
	if err != nil {
		return err
	}
	var names []string
	for _, room := range all {
		if self != nil && room.Refinement.ID == *self {
			continue
		}
		name := room.Refinement.EntityID
		if q := resolve.Qualified(room.Slug, room.Number); q != nil && room.Number > 0 {
			name = *q
		}
		names = append(names, name)
	}
	if len(names) < SessionsMax {
		return nil
	}
	return &app.HTTPError{Status: http.StatusConflict, Code: SessionsFull, Message: fmt.Sprintf("The platform already has %d"+
		" refinement rooms running (%s), the most qits.projects.refinement-sessions-max allows. Stop one of them, then"+
		" open this one.", len(names), strings.Join(names, ", "))}
}

// nameOf is the item's qualified id, or its id when it has none.
func (r Rooms) nameOf(ctx context.Context, e store.Entity) string {
	if item := resolve.ItemIn(store.Project{Slug: resolve.SlugOf(ctx, r.q(), e.ProjectID)}, e); item.QualifiedID != "" {
		return item.QualifiedID
	}
	return e.ID
}

// qualified is the entity's qualified id; nil when the entity cannot be
// read, has no number or its project no slug (Java
// RefinementSessions.qualifiedIdOf).
func (r Rooms) qualified(ctx context.Context, entityID, slug string) *string {
	e, err := r.q().GetEntity(ctx, entityID)
	if err != nil || e.Number < 1 || strings.TrimSpace(slug) == "" {
		return nil
	}
	return resolve.Qualified(slug, e.Number)
}

var unlabelled = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// label is refining-<slug>, anything else a hyphen, at most 64 characters
// (Java RefinementService.label).
func label(slug string) string {
	l := unlabelled.ReplaceAllString("refining-"+slug, "-")
	if len(l) > 64 {
		return l[:64]
	}
	return l
}

// open is the item's room, opened when it has none (Java
// RefinementService.findOrCreate). An open room is asked for again when it
// is wanted or the cap leaves room for it.
func (r Rooms) open(ctx context.Context, e store.Entity) (Room, error) {
	existing, err := r.ofEntity(ctx, e.ID)
	switch {
	case err == nil:
		room := existing
		now := r.D.Clock()
		others, err := r.running(ctx, now)
		if err != nil {
			return Room{}, err
		}
		beside := 0
		for _, o := range others {
			if o.Refinement.ID != room.ID {
				beside++
			}
		}
		if r.wanted(room, now) || beside < SessionsMax {
			return r.stamp(ctx, room, now)
		}
		return room, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return Room{}, err
	}
	noun := strings.ToLower(e.Archetype)
	if e.Archetype != apigen.ArchetypeEpic.String() && e.Archetype != apigen.ArchetypeTicket.String() {
		return Room{}, conflict("A %s runs no phase of its own, so it is not refined on its own — only an epic or a"+
			" ticket opens a refinement. Refine the epic it belongs to.", noun)
	}
	if e.Status != lifecycle.Reported {
		end := "Move it back to REPORTED to reopen its scope."
		if lifecycle.IsTerminal(e.Status) {
			end = lifecycle.Finality(e.Status) + "."
		}
		return Room{}, conflict("%s %s is %s — only a REPORTED %s can be refined. %s", lifecycle.Noun(e.Archetype),
			r.nameOf(ctx, e), e.Status, noun, end)
	}
	item, err := resolve.Item(ctx, r.q(), e)
	if err != nil {
		return Room{}, err
	}
	// An agent that cannot be read is not an agent that is absent: the guard below must not open a
	// room beside one that may be running.
	read, err := r.D.Agents().ReadAgents(ctx, []workspaces.Item{item})
	if err != nil {
		r.D.Log.Warn("could not read the agents of a work item, so no refinement room is opened", "item", e.ID, "error", err)
		return Room{}, &app.HTTPError{Status: http.StatusServiceUnavailable,
			Message: fmt.Sprintf("The agents of %s %s could not be read from qits-workspaces, so it is not known whether one"+
				" works it; no refinement room was opened. Try again.", strings.ToLower(lifecycle.Noun(e.Archetype)), r.nameOf(ctx, e))}
	}
	agents, err := workspaces.OnItem(r.D.Log, read, item)
	if err != nil {
		return Room{}, err
	}
	for _, a := range agents {
		if a.State != nil && *a.State == "ACTIVE" {
			return Room{}, conflict("%s %s has an agent of its own working it (%s, on %s), so a refinement room will"+
				" not be opened beside it — two authors on one draft would overwrite each other. Let that run finish, or"+
				" discard the agent, then refine.", lifecycle.Noun(e.Archetype), r.nameOf(ctx, e), a.AgentID, text(a.WrapperBranch))
		}
	}
	p, err := r.project(ctx, e.ProjectID)
	if err != nil {
		return Room{}, err
	}
	wrapper, err := r.wrapper(ctx, p)
	if err != nil {
		return Room{}, err
	}
	now := r.D.Clock()
	if err := r.refuseBeyondCap(ctx, nil, now); err != nil {
		return Room{}, err
	}
	room, err := r.q().InsertRefinement(ctx, store.InsertRefinementParams{EntityID: e.ID, ProjectID: p.ID,
		RepositoryID: wrapper, Label: label(e.Slug), CreatedAt: now})
	if errors.Is(err, pgx.ErrNoRows) {
		// Two opens raced: the unique entity key decided, and this one adopts the winner.
		won, err := r.ofEntity(ctx, e.ID)
		if err != nil {
			return Room{}, err
		}
		return won, nil
	}
	if err != nil {
		return Room{}, err
	}
	r.D.Log.Info("opened a refinement room as a session beside the platform's front desk", "refinement", room.ID,
		"entity", e.ID, "project", p.ID)
	r.announce(ctx, room, "ROOM")
	r.D.Desks().RoomsChanged(ctx, room.ProjectID)
	return room, nil
}

// text is s, "null" for nil, as Java writes a null into a string.
func text(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

// wrapper is the id of the project's wrapper repository, <slug>-<slug>,
// read from the githost; a project without one is refused.
func (r Rooms) wrapper(ctx context.Context, p store.Project) (string, error) {
	repos, err := r.D.Githost.ProjectRepositories(ctx, p.Slug)
	if err != nil {
		return "", err
	}
	wrapper, found, err := githost.Wrapper(repos, p.Slug)
	if err == nil && !found {
		err = conflict("Project %s has no wrapper repository (%s), so there is nothing to refine against.", p.Slug, githost.WrapperName(p.Slug))
	}
	return wrapper.ID, err
}

// ensure asks for the room's session (Java RefinementService.ensure): a
// room not wanted yet must fit under the cap.
func (r Rooms) ensure(ctx context.Context, room Room) (Room, error) {
	now := r.D.Clock()
	if !r.wanted(room, now) {
		if _, err := r.project(ctx, room.ProjectID); err != nil {
			return Room{}, err
		}
		if err := r.refuseBeyondCap(ctx, &room.ID, now); err != nil {
			return Room{}, err
		}
	}
	return r.stamp(ctx, room, now)
}

// stamp records that the room's session was asked for now.
func (r Rooms) stamp(ctx context.Context, room Room, now time.Time) (Room, error) {
	if err := r.q().SetRefinementDemand(ctx, store.SetRefinementDemandParams{ID: room.ID, LastDemandAt: &now}); err != nil {
		return Room{}, err
	}
	r.D.RoomHints.Hint(strconv.FormatInt(room.ID, 10), TopicProcess)
	r.D.Desks().RoomsChanged(ctx, room.ProjectID)
	return r.get(ctx, room.ID)
}

// stop lets the room's session go; the room, its draft and its designs stay.
func (r Rooms) stop(ctx context.Context, room Room) (Room, error) {
	if err := r.q().SetRefinementDemand(ctx, store.SetRefinementDemandParams{ID: room.ID}); err != nil {
		return Room{}, err
	}
	r.D.RoomHints.Hint(strconv.FormatInt(room.ID, 10), TopicProcess)
	r.D.Desks().RoomsChanged(ctx, room.ProjectID)
	return r.get(ctx, room.ID)
}

// discard deletes the room (its draft, images and designs with it; Java
// RefinementService.discard).
func (r Rooms) discard(ctx context.Context, room Room) error {
	if _, err := r.q().DeleteRefinement(ctx, room.ID); err != nil {
		return err
	}
	r.announce(ctx, room, "ROOM")
	r.D.Desks().RoomsChanged(ctx, room.ProjectID)
	r.D.Log.Info("discarded a refinement room", "refinement", room.ID, "entity", room.EntityID)
	return nil
}

// DiscardOf discards the item's room, when it has one (Java
// EntityResolutions): when the item is DONE or DROPPED, and before its
// delete.
func (r Rooms) DiscardOf(ctx context.Context, entityID string) {
	room, err := r.ofEntity(ctx, entityID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			r.D.Log.Warn("could not read the refinement room of a work item", "entity", entityID, "error", err)
		}
		return
	}
	r.D.Log.Info("discarding the refinement room of a closed or deleted work item", "entity", entityID, "refinement", room.ID)
	if err := r.discard(ctx, room); err != nil {
		r.D.Log.Warn("could not discard a refinement room", "refinement", room.ID, "error", err)
	}
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	Dto = apigen.RefinementDto
)

// view is the room as the APIs answer it (Java RefinementService.view).
func (r Rooms) view(ctx context.Context, room Room) Dto {
	slug := resolve.SlugOf(ctx, r.q(), room.ProjectID)
	qualified := r.qualified(ctx, room.EntityID, slug)
	var agent *string
	if qualified != nil {
		agent = r.D.Desks().RoomAgent(ctx, room.ProjectID, *qualified)
	}
	return r.dto(room, slug, qualified, agent)
}

// dto is the room with the names read for it; slug is "" when its project has none.
func (r Rooms) dto(room Room, slug string, qualified, agent *string) Dto {
	now := r.D.Clock()
	status := "STOPPED"
	switch {
	case room.SessionState != nil:
		status = *room.SessionState
	case r.wanted(room, now):
		status = "STARTING"
	}
	var project, repository *string
	if slug != "" {
		wrapper := githost.WrapperName(slug)
		project, repository = &slug, &wrapper
	}
	return Dto{ID: room.ID, QualifiedID: qualified,
		ProjectSlug: project, RepositoryName: repository, Label: room.Label, RuntimeStatus: status, RuntimeError: room.SessionDetail,
		CreatedAt: events.Raw(room.CreatedAt), SessionID: room.SessionID, CommandID: room.SessionCommandID,
		AgentID: enum.Or(agent), AgentActivity: nil}
}

// list is the project's rooms the caller sees, oldest first (Java
// ProjectRefinementsController). An unknown project is a 404.
func (r Rooms) list(ctx context.Context, c caller.Caller, projectID string) ([]Dto, error) {
	if _, err := r.project(ctx, projectID); err != nil {
		return nil, err
	}
	rooms, err := r.q().ListProjectRefinements(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return r.views(ctx, c, rooms)
}

// listAll is the rooms of every project the caller sees, oldest first (qits-5418): those that the lists of
// the single projects have.
func (r Rooms) listAll(ctx context.Context, c caller.Caller) ([]Dto, error) {
	rooms, err := r.q().ListRefinements(ctx)
	if err != nil {
		return nil, err
	}
	return r.views(ctx, c, rooms)
}

// views are those of rooms the caller sees. What they name is read once for all of them. A room whose
// project is gone is in no list.
func (r Rooms) views(ctx context.Context, c caller.Caller, rooms []Room) ([]Dto, error) {
	out := []Dto{}
	if len(rooms) == 0 {
		return out, nil
	}
	var projects, items []string
	for _, room := range rooms {
		projects, items = append(projects, room.ProjectID), append(items, room.EntityID)
	}
	named, err := r.q().ProjectSlugs(ctx, projects)
	if err != nil {
		return nil, err
	}
	slugs := map[string]string{}
	for _, p := range named {
		slugs[p.ID] = p.Slug
	}
	entities, err := r.q().EntityNames(ctx, items)
	if err != nil {
		return nil, err
	}
	qualified := map[string]string{}
	for _, e := range entities {
		if e.Number > 0 {
			qualified[e.ID] = *resolve.Qualified(e.Slug, e.Number)
		}
	}
	var seen []Room
	var ids []string
	for _, room := range rooms {
		id, named := qualified[room.EntityID]
		if _, there := slugs[room.ProjectID]; !there || !access.SeesEntity(c, room.EntityID, id) {
			continue
		}
		seen = append(seen, room)
		if named {
			ids = append(ids, id)
		}
	}
	agents := r.D.Desks().RoomAgents(ctx, ids)
	for _, room := range seen {
		var item, agent *string
		if id, ok := qualified[room.EntityID]; ok {
			item = &id
			if a, ok := agents[id]; ok {
				agent = &a
			}
		}
		out = append(out, r.dto(room, slugs[room.ProjectID], item, agent))
	}
	return out, nil
}

// announceHint tells the room change a debounced hint stands for.
func (r Rooms) announceHint(key, topic string) {
	kind, ok := kindOf[topic]
	id, err := strconv.ParseInt(key, 10, 64)
	if !ok || err != nil {
		return
	}
	go func() {
		ctx := context.Background()
		if room, err := r.q().GetRefinement(ctx, id); err == nil {
			r.publish(ctx, room, kind)
		}
	}()
}

// announce tells the open pages of the change, off the request.
func (r Rooms) announce(ctx context.Context, room Room, kind string) {
	ctx = context.WithoutCancel(ctx)
	go r.publish(ctx, room, kind)
}

func (r Rooms) publish(ctx context.Context, room Room, kind string) {
	q := r.q()
	slug := resolve.SlugOf(ctx, q, room.ProjectID)
	project := slug
	if project == "" {
		project = room.ProjectID
	}
	changed := RoomChange{EventID: ids.New().String(), ProjectID: project, WorkID: room.EntityID,
		QualifiedID: r.qualified(ctx, room.EntityID, slug), RefinementID: room.ID, Kind: kind, ChangedAt: events.Instant(r.D.Clock())}
	r.D.TellLive(live.Frame{Kind: LiveKind, ID: strconv.FormatInt(room.ID, 10) + "/" + kind, Row: changed, Scope: room.EntityID})
}

// LiveKind is the kind of a room's rows on GET /projects/api/live. A row is a
// RoomChange; its scope is the id of the room's work item.
const LiveKind = "room"

// RoomChange says that a refinement room opened or went (kind ROOM), or that
// its session, chat, draft, images or designs changed. The project is named by
// its slug, or its id when the slug cannot be read.
type RoomChange struct {
	EventID      string  `json:"eventId"`
	ProjectID    string  `json:"projectId"`
	WorkID       string  `json:"workId"`
	QualifiedID  *string `json:"qualifiedId"`
	RefinementID int64   `json:"refinementId"`
	Kind         string  `json:"kind"`
	ChangedAt    string  `json:"changedAt"`
}

// Followed is the work item whose room a page follows, and that item's project
// as RoomChange names it.
type Followed struct{ Item, Project string }

// Sees tells whether the page of f, opened by c, is told of the row: all of
// the item's room, and of the project's other rooms that c may read what a
// list of them shows, that one opened, went or changed its session.
func (f Followed) Sees(c caller.Caller, frame live.Frame) bool {
	if frame.Kind != LiveKind {
		return false
	}
	if frame.Scope == f.Item {
		return true
	}
	room, ok := frame.Row.(RoomChange)
	if !ok || room.ProjectID != f.Project || (room.Kind != "ROOM" && room.Kind != "SESSION") {
		return false
	}
	qualified := ""
	if room.QualifiedID != nil {
		qualified = *room.QualifiedID
	}
	return access.SeesEntity(c, room.WorkID, qualified)
}

// Followed is the work item whose room raw names and c may read, as
// reach has it, but an item without a room is no refusal: who follows it hears
// that its room opened.
func (r Rooms) Followed(ctx context.Context, c caller.Caller, raw string) (Followed, error) {
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		room, err := r.reach(ctx, c, raw)
		if err != nil {
			return Followed{}, err
		}
		return Followed{room.EntityID, resolve.SlugOrID(ctx, r.q(), room.ProjectID)}, nil
	}
	e, err := resolve.Entity(ctx, r.q(), raw)
	if err != nil {
		return Followed{}, err
	}
	item, err := r.claimed(ctx, c, e.ID)
	if err != nil {
		return Followed{}, err
	}
	if err := access.RequireEntity(c, item.ID, item.QualifiedID); err != nil {
		return Followed{}, err
	}
	return Followed{e.ID, resolve.SlugOrID(ctx, r.q(), e.ProjectID)}, nil
}
