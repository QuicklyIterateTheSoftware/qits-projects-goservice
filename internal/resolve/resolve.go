// Package resolve finds the work item or the project a path names (Java
// EntityIdResolver), and the slug the events name a project by (Java
// ProjectSlugs). Every API that takes such a name reads it here.
package resolve

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

var qualifiedGrammar = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)-([0-9]{1,18})$`)

// ParseQualified splits "<slug>-<n>"; ok is false when s is not one.
func ParseQualified(s string) (slug string, number int64, ok bool) {
	m := qualifiedGrammar.FindStringSubmatch(s)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	return m[1], n, err == nil
}

// entityNotFound is the Java answer for a name that names no work item.
func entityNotFound(raw string) error {
	return app.Errorf(http.StatusNotFound, "Entity not found: %s", raw)
}

// Entity finds the work item raw names: its id, else its qualified id (Java
// EntityIdResolver.resolve). A name that names none is a 404.
func Entity(ctx context.Context, q *store.Queries, raw string) (store.Entity, error) {
	e, found, err := lookupEntity(ctx, q, raw)
	if err != nil {
		return store.Entity{}, err
	}
	if found {
		return e, nil
	}
	if rt := app.ReadThroughFrom(ctx); rt != nil {
		if _ = rt.EnsureEntity(ctx, strings.TrimSpace(raw)); true {
			if e, found, err = lookupEntity(ctx, q, raw); err != nil {
				return store.Entity{}, err
			} else if found {
				return e, nil
			}
		}
	}
	return store.Entity{}, entityNotFound(raw)
}

func lookupEntity(ctx context.Context, q *store.Queries, raw string) (store.Entity, bool, error) {
	named := strings.TrimSpace(raw)
	if named == "" {
		return store.Entity{}, false, nil
	}
	e, err := q.GetEntity(ctx, named)
	if err == nil {
		return e, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, false, err
	}
	slug, number, ok := ParseQualified(named)
	if !ok {
		return store.Entity{}, false, nil
	}
	p, err := q.GetProjectBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, false, nil
	}
	if err != nil {
		return store.Entity{}, false, err
	}
	e, err = q.GetEntityByNumber(ctx, store.GetEntityByNumberParams{ProjectID: p.ID, Number: number})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, false, nil
	}
	return e, err == nil, err
}

// Project finds a project by its slug, then its id (Java
// EntityIdResolver.resolveProject). A name that names none is a 404.
func Project(ctx context.Context, q *store.Queries, raw string) (store.Project, error) {
	named := strings.TrimSpace(raw)
	if named == "" {
		return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", raw)
	}
	p, found, err := lookupProject(ctx, q, named)
	if err != nil {
		return store.Project{}, err
	}
	if found {
		return p, nil
	}
	if rt := app.ReadThroughFrom(ctx); rt != nil {
		_ = rt.EnsureProject(ctx, named)
		if p, found, err = lookupProject(ctx, q, named); err != nil {
			return store.Project{}, err
		} else if found {
			return p, nil
		}
	}
	return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", named)
}

func lookupProject(ctx context.Context, q *store.Queries, named string) (store.Project, bool, error) {
	p, err := q.GetProjectBySlug(ctx, named)
	if err == nil {
		return p, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, false, err
	}
	p, err = q.GetProject(ctx, named)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, false, nil
	}
	return p, err == nil, err
}

// SlugOf is the project's slug; "" when it cannot be read.
func SlugOf(ctx context.Context, q *store.Queries, projectID string) string {
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return ""
	}
	return p.Slug
}

// SlugOrID is the project's slug, or its id when the slug cannot be read
// (Java ProjectSlugs.orId): what the events name a project by.
func SlugOrID(ctx context.Context, q *store.Queries, projectID string) string {
	if slug := SlugOf(ctx, q, projectID); slug != "" {
		return slug
	}
	return projectID
}

// Qualified is "<slug>-<number>", nil without a slug (Java
// QualifiedEntityIds.render).
func Qualified(slug string, number int64) *string {
	if slug == "" {
		return nil
	}
	s := slug + "-" + strconv.FormatInt(number, 10)
	return &s
}

var qualifiedIdeaGrammar = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)-i-([0-9]{1,18})$`)

// ParseQualifiedIdea splits an idea's logical id "<slug>-i-<n>" (qits-3611);
// ok is false when s is not one.
func ParseQualifiedIdea(s string) (slug string, number int64, ok bool) {
	m := qualifiedIdeaGrammar.FindStringSubmatch(s)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	return m[1], n, err == nil
}

// QualifiedIdea is an idea's logical id "<slug>-i-<number>", nil without a
// slug (qits-3611).
func QualifiedIdea(slug string, number int64) *string {
	if slug == "" {
		return nil
	}
	s := slug + "-i-" + strconv.FormatInt(number, 10)
	return &s
}

// IdeaID is the id of the idea raw names: its id, else its logical id
// "<slug>-i-<n>" (qits-3611). found is false when raw names no idea here.
func IdeaID(ctx context.Context, q *store.Queries, raw string) (id string, found bool, err error) {
	named := strings.TrimSpace(raw)
	if named == "" {
		return "", false, nil
	}
	i, err := q.GetIdea(ctx, named)
	if err == nil {
		return i.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}
	slug, number, ok := ParseQualifiedIdea(named)
	if !ok {
		return "", false, nil
	}
	p, err := q.GetProjectBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	id, err = q.GetIdeaIDByNumber(ctx, store.GetIdeaIDByNumberParams{ProjectID: p.ID, Number: number})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}
