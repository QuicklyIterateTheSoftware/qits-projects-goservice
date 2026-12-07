// Package work is the work items' APIs (qits-3391): create, read, list,
// patch, delete and rank epics, tickets, features, tasks and issues, and
// the archetype registry and schemas. It is the Java WorkController,
// WorkChildrenController, ProjectWorkController and WorkArchetypesController
// over WorkEntityDoors and WorkEntityService.
package work

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// UserNames reads a person's display name by their principal name (Java
// UserNames, which asks the idp). "" is none.
type UserNames func(ctx context.Context, principal string) string

// Service is the work items.
type Service struct {
	D *app.Deps
	// Names reads people's display names for the events; nil reads none,
	// so changedByName stays null (the idp's user API is not called yet).
	Names UserNames
}

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

// notFound is the Java answer for an id that names no work item.
func notFound(raw string) error { return app.Errorf(http.StatusNotFound, "Entity not found: %s", raw) }

var qualifiedGrammar = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)-([0-9]{1,18})$`)

// parseQualified splits "<slug>-<n>"; ok is false when s is not one.
func parseQualified(s string) (slug string, number int64, ok bool) {
	m := qualifiedGrammar.FindStringSubmatch(s)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	return m[1], n, err == nil
}

// resolve finds the work item raw names: its id, else its qualified id
// (Java EntityIdResolver.resolve).
func (s Service) resolve(ctx context.Context, raw string) (store.Entity, error) {
	q := s.q()
	named := strings.TrimSpace(raw)
	if named == "" {
		return store.Entity{}, notFound(raw)
	}
	e, err := q.GetEntity(ctx, named)
	if err == nil {
		return e, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, err
	}
	slug, number, ok := parseQualified(named)
	if !ok {
		return store.Entity{}, notFound(raw)
	}
	p, err := q.GetProjectBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, notFound(raw)
	}
	if err != nil {
		return store.Entity{}, err
	}
	e, err = q.GetEntityByNumber(ctx, store.GetEntityByNumberParams{ProjectID: p.ID, Number: number})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, notFound(raw)
	}
	return e, err
}

// entityID is the id named resolves to, or named itself when it names
// nothing, so the rule that reads it names it in its own words.
func (s Service) entityID(ctx context.Context, named *string) (*string, error) {
	if named == nil {
		return nil, nil
	}
	e, err := s.resolve(ctx, *named)
	if err != nil {
		var he *app.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return named, nil
		}
		return nil, err
	}
	return &e.ID, nil
}

// resolveProject finds a project by its slug, then its id (Java
// EntityIdResolver.resolveProject).
func (s Service) resolveProject(ctx context.Context, raw string) (store.Project, error) {
	named := strings.TrimSpace(raw)
	if named == "" {
		return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", raw)
	}
	q := s.q()
	p, err := q.GetProjectBySlug(ctx, named)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, err
	}
	p, err = q.GetProject(ctx, named)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", named)
	}
	return p, err
}

// slugOf is the project's slug; "" when it cannot be read.
func (s Service) slugOf(ctx context.Context, projectID string) string {
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return ""
	}
	return p.Slug
}

// slugOrID is the project's slug, or its id when the slug cannot be read
// (Java ProjectSlugs.orId): what the events name a project by.
func (s Service) slugOrID(ctx context.Context, projectID string) string {
	if slug := s.slugOf(ctx, projectID); slug != "" {
		return slug
	}
	return projectID
}

// requireProject: an agent or the desk bound to a project writes only its
// own project's work (Java EntitiesAgentAccess.requireProject).
func requireProject(c caller.Caller, projectID string) error {
	bound := c.IsBoundAgent(caller.Admin, caller.AdminAgent, caller.System) || c.IsDesk()
	if bound && !c.CoversProject(projectID) {
		if c.IsDesk() {
			return app.Errorf(http.StatusForbidden, "The delivery desk may write only the entities of its own project.")
		}
		return app.Errorf(http.StatusForbidden, "An agent may write only the entities of its own project.")
	}
	return nil
}

// requireIdeaWriter: a plain agent may not link work to an idea.
func requireIdeaWriter(c caller.Caller) error {
	if c.IsBoundAgent(caller.Admin, caller.AdminAgent, caller.System) && !c.HasAny(caller.Desk, caller.DeskAdmin) {
		return app.Errorf(http.StatusForbidden, "An agent may not link work to an idea (inspiredBy): file the work without it and ask"+
			" the delivery desk (@desk) to link the idea. Only the delivery desk and admins"+
			" write ideas.")
	}
	return nil
}

func isDeskCaller(c caller.Caller) bool { return c.HasAny(caller.Desk, caller.DeskAdmin) }

// changedBy is the caller's principal name; nil for none.
func changedBy(c caller.Caller) *string {
	n := c.Name()
	if n == "" {
		return nil
	}
	return &n
}

// displayName is Java CallerDisplayName: the token's name, then
// preferred_username, then the principal, then "someone".
func displayName(c caller.Caller) string {
	for _, claim := range []string{"name", "preferred_username"} {
		if v := c.Claim(claim); v != "" {
			return v
		}
	}
	if n := c.Name(); n != "" {
		return n
	}
	return "someone"
}

// userName is Names(principal), nil for none.
func (s Service) userName(ctx context.Context, principal *string) *string {
	if s.Names == nil || principal == nil {
		return nil
	}
	if n := s.Names(ctx, *principal); n != "" {
		return &n
	}
	return nil
}

// assignerName is Java UserNames.displayName over the caller's display
// name: the idp's name of a person when the display name fell back.
func (s Service) assignerName(ctx context.Context, c caller.Caller, principal *string) *string {
	shown := displayName(c)
	fellBack := shown == "someone" || (principal != nil && shown == *principal)
	if fellBack && principal != nil {
		if n := s.userName(ctx, principal); n != nil {
			return n
		}
	}
	return &shown
}

// auditRoot is the id the audit keys a row by: the row itself for a root,
// the topmost ancestor (the epic) for a feature or a task.
func auditRoot(ctx context.Context, q *store.Queries, id string) (string, error) {
	cursor := id
	for range 8 {
		m, err := q.GetMembership(ctx, cursor)
		if errors.Is(err, pgx.ErrNoRows) {
			return cursor, nil
		}
		if err != nil {
			return "", err
		}
		cursor = m.ParentID
	}
	return cursor, nil
}

// neededBy are the distinct audit roots of the items whose needs name id,
// but id itself (Java NeededBy).
func neededBy(ctx context.Context, q *store.Queries, id string) []string {
	rows, err := q.NeedersOf(ctx, []string{id})
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, r := range rows {
		root, err := auditRoot(ctx, q, r.EntityID)
		if err != nil || root == id {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o == root
		}
		if !dup {
			out = append(out, root)
		}
	}
	return out
}

func newID() string { return ids.New().String() }

// blankToNil is nil for a nil or blank string.
func blankToNil(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// hint tells the project's browsers that topics changed.
func (s Service) hint(projectID string, topics ...string) {
	for _, t := range topics {
		s.D.Hints.Hint(projectID, t)
	}
}

// publishAssigned announces an assignee change (Java EntityAssigned).
func (s Service) publishAssigned(ctx context.Context, c caller.Caller, e store.Entity, before *string) {
	if deref(before) == deref(e.Assignee) {
		return
	}
	by := changedBy(c)
	now := s.D.Clock()
	slug := s.slugOf(ctx, e.ProjectID)
	s.D.Publisher().Publish(ctx, events.NameEntityAssigned, now, events.EntityAssigned{
		EntityID: e.ID, ProjectID: s.slugOrID(ctx, e.ProjectID), Archetype: e.Archetype, Number: e.Number,
		QualifiedID: qualify(slug, e.Number), Title: e.Title, Status: e.Status, Assignee: e.Assignee,
		PreviousAssignee: before, Claimed: e.AssigneeClaimed, ChangedBy: by,
		ChangedByName: s.assignerName(ctx, c, by), AssignedAt: events.Instant(now),
		NeededBy: neededBy(ctx, s.q(), e.ID),
	})
}
