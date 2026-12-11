// Package pitches is the pitch APIs (qits-3392): a named agent's HTML mock
// of one screenshot, and its versions (Java PitchController, Pitches).
package pitches

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// MaxHTML is the largest HTML a version holds, in UTF-8 bytes (Java
// qits.projects.pitch-max-bytes, 4 MiB).
const MaxHTML = 4194304

// latest names the newest version.
const latest = "latest"

// The values of the enumerations, in Java's declaration order.
var (
	kinds     = []string{"DATA", "NO_DATA", "PENDING", "ERROR"}
	viewports = []string{"PHONE", "TABLET", "DESKTOP"}
	schemes   = []string{"LIGHT", "DARK"}
)

// The changes PitchChanged names.
const (
	changeCreated      = "CREATED"
	changeVersionAdded = "VERSION_ADDED"
	changeArchived     = "ARCHIVED"
)

// Service is the pitches.
type Service struct{ D *app.Deps }

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

func badRequest(msg string) error { return &app.HTTPError{Status: http.StatusBadRequest, Message: msg} }

// Summary is a pitch without its versions (Java PitchSummary).
type Summary struct {
	ID              string  `json:"id"`
	Agent           string  `json:"agent"`
	RepositoryID    string  `json:"repositoryId"`
	RepositoryName  *string `json:"repositoryName"`
	Route           string  `json:"route"`
	Screenshot      string  `json:"screenshot"`
	Kind            string  `json:"kind"`
	Viewport        string  `json:"viewport"`
	ColorScheme     *string `json:"colorScheme"`
	ManifestVersion string  `json:"manifestVersion"`
	Title           string  `json:"title"`
	Note            *string `json:"note"`
	LatestVersion   int32   `json:"latestVersion"`
	ArchivedAt      *string `json:"archivedAt"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// VersionSummary is one version without its HTML (Java PitchVersionSummary).
type VersionSummary struct {
	Number    int32   `json:"number"`
	HTMLBytes int32   `json:"htmlBytes"`
	Note      *string `json:"note"`
	CreatedAt string  `json:"createdAt"`
}

// Detail is a pitch with every version, oldest first (Java PitchDetail).
type Detail struct {
	Summary
	Versions []VersionSummary `json:"versions"`
}

// Version is one version with its HTML (Java PitchVersionDto).
type Version struct {
	Number    int32   `json:"number"`
	HTML      string  `json:"html"`
	HTMLBytes int32   `json:"htmlBytes"`
	Note      *string `json:"note"`
	CreatedAt string  `json:"createdAt"`
}

func summary(p store.Pitch, latest int32, name *string) Summary {
	return Summary{ID: p.ID, Agent: p.AgentName, RepositoryID: p.RepositoryID, RepositoryName: name, Route: p.Route,
		Screenshot: p.Screenshot, Kind: p.Kind, Viewport: p.Viewport, ColorScheme: p.ColorScheme,
		ManifestVersion: p.ManifestVersion, Title: p.Title, Note: p.Note, LatestVersion: latest,
		ArchivedAt: events.InstantPtr(p.ArchivedAt), CreatedAt: events.Instant(p.CreatedAt), UpdatedAt: events.Instant(p.UpdatedAt)}
}

var uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// pitchID is id as a UUID in lower case, or the Java 404.
func pitchID(id string) (string, error) {
	if !uuidShape.MatchString(id) {
		return "", notFound(id)
	}
	return strings.ToLower(id), nil
}

func notFound(id string) error { return app.Errorf(http.StatusNotFound, "No such pitch: %s", id) }

// get is the pitch, or the Java 404.
func get(ctx context.Context, q *store.Queries, id string, lock bool) (store.Pitch, error) {
	read := q.GetPitch
	if lock {
		read = q.GetPitchForUpdate
	}
	p, err := read(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) && !lock {
		if rt := app.ReadThroughFrom(ctx); rt != nil {
			_ = rt.EnsurePitch(ctx, id)
			p, err = read(ctx, id)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Pitch{}, notFound(id)
	}
	return p, err
}

// agentName is the named agent the caller is in project; ok is false when
// it is none (Java PitchController.caller).
func (s Service) agentName(ctx context.Context, c caller.Caller, project string) (string, bool) {
	subject := strings.TrimSpace(c.Subject())
	if subject == "" || c.Claim(caller.ClaimProject) != project {
		return "", false
	}
	return s.D.Named().Resolve(ctx, project, subject)
}

// owns: the caller is the pitch's agent (Java PitchController.isOwner).
func (s Service) owns(ctx context.Context, c caller.Caller, p store.Pitch) bool {
	name, ok := s.agentName(ctx, c, p.ProjectID)
	return ok && name == p.AgentName
}

// repository is the project's repository named by its name, else its id
// (Java PitchController.repository).
func (s Service) repository(ctx context.Context, projectID, named string) (githost.Repository, error) {
	named = strings.TrimSpace(named)
	rows, err := s.D.Githost.ProjectRepositories(ctx, projectID)
	if err != nil {
		return githost.Repository{}, err
	}
	if i := slices.IndexFunc(rows, func(r githost.Repository) bool { return r.Name != nil && *r.Name == named }); i >= 0 {
		return rows[i], nil
	}
	if i := slices.IndexFunc(rows, func(r githost.Repository) bool { return r.ID == named }); i >= 0 {
		return rows[i], nil
	}
	return githost.Repository{}, app.Errorf(http.StatusNotFound, "The project has no repository %s.", named)
}

// repositoryName is the repository's name; nil when it answers to none.
func (s Service) repositoryName(ctx context.Context, id string) (*string, error) {
	r, err := s.D.Githost.Repository(ctx, id)
	if errors.Is(err, githost.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.Name, nil
}

// Filter narrows a listing; a nil member does not narrow.
type Filter struct {
	Agent, Repository, Route, Screenshot *string
	Archived                             bool
}

// list is GET /pitches.
func (s Service) list(ctx context.Context, c caller.Caller, project string, f Filter) ([]Summary, error) {
	if wording.Blank(&project) {
		return nil, badRequest("project is required.")
	}
	q := s.q()
	p, err := resolve.Project(ctx, q, project)
	if err != nil {
		return nil, err
	}
	if err := access.RequireProject(c, p.ID); err != nil {
		return nil, err
	}
	var repoID *string
	if f.Repository != nil {
		r, err := s.repository(ctx, p.ID, *f.Repository)
		if err != nil {
			return nil, err
		}
		repoID = &r.ID
	}
	rows, err := q.SearchPitches(ctx, store.SearchPitchesParams{ProjectID: p.ID, AgentName: f.Agent, RepositoryID: repoID,
		Route: f.Route, Screenshot: f.Screenshot, IncludeArchived: f.Archived})
	if err != nil {
		return nil, err
	}
	pitchIDs := make([]string, len(rows))
	for i, r := range rows {
		pitchIDs[i] = r.ID
	}
	newest, err := q.LatestPitchVersions(ctx, pitchIDs)
	if err != nil {
		return nil, err
	}
	latestOf := map[string]int32{}
	for _, n := range newest {
		latestOf[n.PitchID] = n.Latest
	}
	repos, err := s.D.Githost.ProjectRepositories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	names := map[string]*string{}
	for _, r := range repos {
		names[r.ID] = r.Name
	}
	out := make([]Summary, len(rows))
	for i, r := range rows {
		out[i] = summary(r, latestOf[r.ID], names[r.RepositoryID])
	}
	return out, nil
}

// detail is the pitch with its versions.
func (s Service) detail(ctx context.Context, p store.Pitch) (Detail, error) {
	infos, err := s.q().ListPitchVersionInfos(ctx, p.ID)
	if err != nil {
		return Detail{}, err
	}
	versions := make([]VersionSummary, len(infos))
	var newest int32
	for i, v := range infos {
		versions[i] = VersionSummary{Number: v.Number, HTMLBytes: v.HtmlBytes, Note: v.Note, CreatedAt: events.Instant(v.CreatedAt)}
		newest = v.Number
	}
	name, err := s.repositoryName(ctx, p.RepositoryID)
	if err != nil {
		return Detail{}, err
	}
	return Detail{Summary: summary(p, newest, name), Versions: versions}, nil
}

// readable is the pitch id names, the caller's project's.
func (s Service) readable(ctx context.Context, c caller.Caller, id string) (store.Pitch, error) {
	pid, err := pitchID(id)
	if err != nil {
		return store.Pitch{}, err
	}
	p, err := get(ctx, s.q(), pid, false)
	if err != nil {
		return store.Pitch{}, err
	}
	return p, access.RequireProject(c, p.ProjectID)
}

// version is GET /pitches/{id}/versions/{number}.
func (s Service) version(ctx context.Context, c caller.Caller, id, number string) (Version, error) {
	p, err := s.readable(ctx, c, id)
	if err != nil {
		return Version{}, err
	}
	wanted := int32(0)
	if number != latest {
		n, err := strconv.ParseInt(number, 10, 32)
		if err != nil || n < 1 {
			return Version{}, badRequest("A version is a number from 1 or '" + latest + "', not '" + number + "'.")
		}
		wanted = int32(n)
	}
	q := s.q()
	if wanted == 0 {
		if wanted, err = q.LatestPitchVersion(ctx, p.ID); err != nil {
			return Version{}, err
		}
	}
	v, err := q.GetPitchVersion(ctx, store.GetPitchVersionParams{PitchID: p.ID, Number: wanted})
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, app.Errorf(http.StatusNotFound, "Pitch %s has no version %s", p.ID, number)
	}
	if err != nil {
		return Version{}, err
	}
	return Version{Number: v.Number, HTML: v.Html, HTMLBytes: v.HtmlBytes, Note: v.Note, CreatedAt: events.Instant(v.CreatedAt)}, nil
}

// measure is the HTML's UTF-8 length, refused when blank or too large.
func measure(html *string) (int32, error) {
	if wording.Blank(html) {
		return 0, badRequest("A pitch needs its HTML: html is empty.")
	}
	n := len(*html)
	if n > MaxHTML {
		return 0, app.Errorf(http.StatusRequestEntityTooLarge, "The pitch's HTML is %d bytes, larger than %d.", n, MaxHTML)
	}
	return int32(n), nil
}

func required(v *string, field string) (string, error) {
	if wording.Blank(v) {
		return "", badRequest(field + " is required.")
	}
	return *v, nil
}

// enum is v as one of values (Java Pitches.parse): nil when blank and not
// required.
func enum(v *string, field string, values []string, mandatory bool) (*string, error) {
	list := strings.Join(values, ", ")
	if wording.Blank(v) {
		if mandatory {
			return nil, badRequest(field + " is required: " + list + ".")
		}
		return nil, nil
	}
	up := strings.ToUpper(wording.Strip(*v))
	if !slices.Contains(values, up) {
		return nil, badRequest(field + " must be one of " + list + ", not '" + *v + "'.")
	}
	return &up, nil
}

func blankToNil(v *string) *string {
	if wording.Blank(v) {
		return nil
	}
	return v
}

// create is POST /pitches.
func (s Service) create(ctx context.Context, c caller.Caller, body map[string]*string) (Detail, error) {
	if body == nil {
		return Detail{}, badRequest("A pitch needs a body.")
	}
	if wording.Blank(body["project"]) {
		return Detail{}, badRequest("project is required.")
	}
	q := s.q()
	p, err := resolve.Project(ctx, q, *body["project"])
	if err != nil {
		return Detail{}, err
	}
	if err := access.RequireProject(c, p.ID); err != nil {
		return Detail{}, err
	}
	agent, ok := s.agentName(ctx, c, p.ID)
	if !ok {
		return Detail{}, &app.HTTPError{Status: http.StatusForbidden, Message: "Only a named agent pitches."}
	}
	if wording.Blank(body["repository"]) {
		return Detail{}, badRequest("repository is required.")
	}
	repo, err := s.repository(ctx, p.ID, *body["repository"])
	if err != nil {
		return Detail{}, err
	}
	row := store.Pitch{ID: ids.New().String(), ProjectID: p.ID, AgentName: agent, RepositoryID: repo.ID,
		Note: blankToNil(body["note"]), CreatedBy: strings.TrimSpace(c.Subject())}
	if row.Route, err = required(body["route"], "route"); err != nil {
		return Detail{}, err
	}
	if row.Screenshot, err = required(body["screenshot"], "screenshot"); err != nil {
		return Detail{}, err
	}
	kind, err := enum(body["kind"], "kind", kinds, true)
	if err != nil {
		return Detail{}, err
	}
	viewport, err := enum(body["viewport"], "viewport", viewports, true)
	if err != nil {
		return Detail{}, err
	}
	row.Kind, row.Viewport = *kind, *viewport
	if row.ColorScheme, err = enum(body["colorScheme"], "colorScheme", schemes, false); err != nil {
		return Detail{}, err
	}
	if row.ManifestVersion, err = required(body["manifestVersion"], "manifestVersion"); err != nil {
		return Detail{}, err
	}
	if row.Title, err = required(body["title"], "title"); err != nil {
		return Detail{}, err
	}
	n, err := measure(body["html"])
	if err != nil {
		return Detail{}, err
	}
	now := s.D.Clock()
	row.CreatedAt, row.UpdatedAt = now, now
	first := store.PitchVersion{PitchID: row.ID, Number: 1, Html: *body["html"], HtmlBytes: n, Note: blankToNil(body["versionNote"]), CreatedAt: now}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.InsertPitch(ctx, store.InsertPitchParams{ID: row.ID, ProjectID: row.ProjectID, AgentName: row.AgentName,
			RepositoryID: row.RepositoryID, Route: row.Route, Screenshot: row.Screenshot, Kind: row.Kind, Viewport: row.Viewport,
			ColorScheme: row.ColorScheme, ManifestVersion: row.ManifestVersion, Title: row.Title, Note: row.Note,
			CreatedBy: row.CreatedBy, CreatedAt: now}); err != nil {
			return err
		}
		return insertVersion(ctx, q, first)
	})
	if err != nil {
		return Detail{}, err
	}
	s.announce(ctx, row, changeCreated, 1)
	return Detail{Summary: summary(row, 1, repo.Name), Versions: []VersionSummary{{Number: 1, HTMLBytes: n, Note: first.Note,
		CreatedAt: events.Instant(now)}}}, nil
}

func insertVersion(ctx context.Context, q *store.Queries, v store.PitchVersion) error {
	return q.InsertPitchVersion(ctx, store.InsertPitchVersionParams{PitchID: v.PitchID, Number: v.Number, Html: v.Html,
		HtmlBytes: v.HtmlBytes, Note: v.Note, CreatedAt: v.CreatedAt})
}

// addVersion is POST /pitches/{id}/versions.
func (s Service) addVersion(ctx context.Context, c caller.Caller, id string, body map[string]*string) (VersionSummary, error) {
	p, err := s.readable(ctx, c, id)
	if err != nil {
		return VersionSummary{}, err
	}
	if !s.owns(ctx, c, p) {
		return VersionSummary{}, &app.HTTPError{Status: http.StatusForbidden, Message: "Only the pitch's agent may change it."}
	}
	if body == nil {
		return VersionSummary{}, badRequest("A version needs a body.")
	}
	n, err := measure(body["html"])
	if err != nil {
		return VersionSummary{}, err
	}
	var v store.PitchVersion
	err = s.inTx(ctx, func(q *store.Queries) error {
		row, err := get(ctx, q, p.ID, true)
		if err != nil {
			return err
		}
		if row.ArchivedAt != nil {
			return app.Errorf(http.StatusConflict, "Pitch %s is archived and takes no new version.", p.ID)
		}
		newest, err := q.LatestPitchVersion(ctx, p.ID)
		if err != nil {
			return err
		}
		now := s.D.Clock()
		v = store.PitchVersion{PitchID: p.ID, Number: newest + 1, Html: *body["html"], HtmlBytes: n, Note: blankToNil(body["note"]), CreatedAt: now}
		if err := insertVersion(ctx, q, v); err != nil {
			return err
		}
		return q.TouchPitch(ctx, store.TouchPitchParams{ID: p.ID, UpdatedAt: now})
	})
	if err != nil {
		return VersionSummary{}, err
	}
	if row, err := get(ctx, s.q(), p.ID, false); err == nil {
		s.announce(ctx, row, changeVersionAdded, v.Number)
	}
	return VersionSummary{Number: v.Number, HTMLBytes: v.HtmlBytes, Note: v.Note, CreatedAt: events.Instant(v.CreatedAt)}, nil
}

// archive is POST /pitches/{id}/archive: idempotent.
func (s Service) archive(ctx context.Context, c caller.Caller, id string) (Detail, error) {
	p, err := s.readable(ctx, c, id)
	if err != nil {
		return Detail{}, err
	}
	if !c.HasAny(caller.Admin, caller.AdminAgent, caller.DeskAdmin) && !s.owns(ctx, c, p) {
		return Detail{}, &app.HTTPError{Status: http.StatusForbidden, Message: "Only the pitch's agent, an admin or the desk-admin may archive it."}
	}
	archived := false
	err = s.inTx(ctx, func(q *store.Queries) error {
		row, err := get(ctx, q, p.ID, true)
		if err != nil || row.ArchivedAt != nil {
			return err
		}
		archived = true
		return q.ArchivePitch(ctx, store.ArchivePitchParams{ID: p.ID, ArchivedAt: ptr(s.D.Clock())})
	})
	if err != nil {
		return Detail{}, err
	}
	row, err := get(ctx, s.q(), p.ID, false)
	if err != nil {
		return Detail{}, err
	}
	d, err := s.detail(ctx, row)
	if err != nil {
		return Detail{}, err
	}
	if archived {
		s.announce(ctx, row, changeArchived, d.LatestVersion)
	}
	return d, nil
}

func ptr[T any](v T) *T { return &v }

// announce publishes PitchChanged (Java PitchEventAnnouncer); changedAt is
// the row's updatedAt.
func (s Service) announce(ctx context.Context, p store.Pitch, change string, version int32) {
	s.D.Publisher().Publish(ctx, events.NamePitchChanged, p.UpdatedAt, events.PitchChanged{
		ProjectID: resolve.SlugOrID(ctx, s.q(), p.ProjectID), PitchID: p.ID, AgentName: p.AgentName,
		RepositoryID: p.RepositoryID, Route: p.Route, Screenshot: p.Screenshot, Change: change, Version: version,
		ChangedAt: events.Instant(p.UpdatedAt),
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
