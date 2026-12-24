// Package resolve finds the work item, the project or the repository a caller names (Java
// EntityIdResolver), and the slug the events name a project by (Java
// ProjectSlugs). Every API that takes such a name reads it here.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// token is what an id, a slug, a qualified id and a repository's name look
// like. Nothing else is looked up by one or put into the path of a request.
var token = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

// IsToken tells whether s can be an id, a slug or a repository's name.
func IsToken(s string) bool { return token.MatchString(s) }

// title is what a project's name looks like: free text on one line.
var title = regexp.MustCompile(`^[^\pC\x{2028}\x{2029}\x{FFFD}]{1,255}$`)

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

// EntityNotFound is the answer for a name that names no work item: the Java message, and a code.
func EntityNotFound(raw string) error {
	return &app.HTTPError{Status: http.StatusNotFound, Message: "Entity not found: " + raw, Missing: app.NoSuchEntity}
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
	return store.Entity{}, EntityNotFound(raw)
}

func lookupEntity(ctx context.Context, q *store.Queries, raw string) (store.Entity, bool, error) {
	named := strings.TrimSpace(raw)
	if !IsToken(named) {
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

// Item is e as qits-workspaces names it: by its id and its qualified id. An
// error says that the qualified id could not be read, so that no agent of e is
// taken for another item's.
func Item(ctx context.Context, q *store.Queries, e store.Entity) (workspaces.Item, error) {
	p, err := q.GetProject(ctx, e.ProjectID)
	if err != nil {
		return workspaces.Item{}, fmt.Errorf("the project of work item %s could not be read: %w", e.ID, err)
	}
	return ItemIn(p, e), nil
}

// ItemIn is Item for an item of p.
func ItemIn(p store.Project, e store.Entity) workspaces.Item {
	i := workspaces.Item{ID: e.ID}
	if named := Qualified(p.Slug, e.Number); named != nil && e.Number >= 1 {
		i.QualifiedID = *named
	}
	return i
}

// Project finds a project by its id, its slug or its name, in this order: an
// id always means the same project. A name that names none is a 404, a name of
// more than one a 409.
func Project(ctx context.Context, q *store.Queries, raw string) (store.Project, error) {
	named := strings.TrimSpace(raw)
	p, found, err := lookupProject(ctx, q, named)
	if err != nil {
		return store.Project{}, err
	}
	if found {
		return p, nil
	}
	return store.Project{}, app.Errorf(http.StatusNotFound, "Project not found: %s", named)
}

// ProjectID is the id of the project named names by its id or its slug, in
// this order; named itself when it names none, whose answer is the caller's.
func ProjectID(ctx context.Context, q *store.Queries, named string) (string, error) {
	p, found, err := projectByToken(ctx, q, named)
	if err != nil || !found {
		return named, err
	}
	return p.ID, nil
}

func projectByToken(ctx context.Context, q *store.Queries, named string) (store.Project, bool, error) {
	if !IsToken(named) {
		return store.Project{}, false, nil
	}
	for _, read := range []func(context.Context, string) (store.Project, error){q.GetProject, q.GetProjectBySlug} {
		if p, err := read(ctx, named); !errors.Is(err, pgx.ErrNoRows) {
			return p, err == nil, err
		}
	}
	return store.Project{}, false, nil
}

func lookupProject(ctx context.Context, q *store.Queries, named string) (store.Project, bool, error) {
	if p, found, err := projectByToken(ctx, q, named); found || err != nil {
		return p, found, err
	}
	if !title.MatchString(named) {
		return store.Project{}, false, nil
	}
	list, err := q.ListProjectsByName(ctx, named)
	switch {
	case err != nil || len(list) == 0:
		return store.Project{}, false, err
	case len(list) == 1:
		return list[0], true, nil
	}
	slugs := make([]string, len(list))
	for i, p := range list {
		slugs[i] = p.Slug
	}
	return store.Project{}, false, app.Errorf(http.StatusConflict, "'%s' names more than one project: %s. Use the slug.",
		named, strings.Join(slugs, ", "))
}

// projectPaths is where an operation's path names a project.
const projectPaths = "/projects/api/projects/{"

// ProjectPath puts the project's id into the path of an operation below
// /projects/{projectId}, so its handler and its checks see the id, whatever
// the caller wrote. A name that names none stays when it could be an id: what
// the operation answers for an unknown id is its own. Any other is a 404 here.
func ProjectPath(d *app.Deps, op apicall.Operation, next http.Handler) http.Handler {
	_, path, _ := strings.Cut(op.Pattern, " ")
	rest, ok := strings.CutPrefix(path, projectPaths)
	param, _, _ := strings.Cut(rest, "}")
	if !ok || param == "project" { // those operations call Project themselves
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		named := strings.TrimSpace(r.PathValue(param))
		p, found, err := lookupProject(r.Context(), store.New(d.DB), named)
		if err == nil && !found && !IsToken(named) {
			err = app.Errorf(http.StatusNotFound, "Project not found: %s", named)
		}
		if err != nil {
			app.WriteError(w, r, d.Log, err)
			return
		}
		if found {
			r.SetPathValue(param, p.ID)
		}
		next.ServeHTTP(w, r)
	})
}

// Repository finds a repository of the project with this slug by its id or its
// name in the githost, which owns the rows.
func Repository(ctx context.Context, repositories app.Githost, slug, raw string) (githost.Repository, error) {
	named := strings.TrimSpace(raw)
	unknown := app.Errorf(http.StatusNotFound, "The project has no repository %s.", named)
	if !IsToken(named) || !IsToken(slug) {
		return githost.Repository{}, unknown
	}
	rows, err := repositories.ProjectRepositories(ctx, slug)
	if err != nil {
		return githost.Repository{}, err
	}
	for _, names := range []func(githost.Repository) bool{
		func(r githost.Repository) bool { return r.ID == named },
		func(r githost.Repository) bool { return r.Name != nil && *r.Name == named },
	} {
		if i := slices.IndexFunc(rows, names); i >= 0 {
			return rows[i], nil
		}
	}
	return githost.Repository{}, unknown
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
	if !IsToken(named) {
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
