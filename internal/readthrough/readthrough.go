// Package readthrough migrates projects, ideas, work items, comments, active
// dossiers and active pitches from the retiring Java qits-projects-service on
// cache miss (qits-3397, owner ruling 2026-12-09: no database copy; Go sits in
// front of Java and reads through it, keeping dossiers and pitches only for
// items not yet VERIFIED).
package readthrough

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// Migrator reads missing rows from Java qits-projects-service and persists
// them idempotently into the Go service's Postgres database.
type Migrator struct {
	BaseURL string
	HTTP    *http.Client
	DB      *db.Pool
	Log     *slog.Logger

	mu       sync.Mutex
	inFlight map[string]struct{}
}

// New constructs a read-through Migrator against Java qits-projects-service.
func New(base string, tokens httpx.TokenSource, pool *db.Pool, log *slog.Logger) *Migrator {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	if log == nil {
		log = slog.Default()
	}
	return &Migrator{
		BaseURL:  base,
		HTTP:     &http.Client{Transport: t, Timeout: 60 * time.Second},
		DB:       pool,
		Log:      log,
		inFlight: map[string]struct{}{},
	}
}

func (m *Migrator) enter(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inFlight == nil {
		m.inFlight = map[string]struct{}{}
	}
	if _, ok := m.inFlight[key]; ok {
		return false
	}
	m.inFlight[key] = struct{}{}
	return true
}

func (m *Migrator) leave(key string) {
	m.mu.Lock()
	delete(m.inFlight, key)
	m.mu.Unlock()
}

type javaProject struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	Slug               string  `json:"slug"`
	Description        *string `json:"description"`
	FrontDeskLifecycle string  `json:"frontDeskLifecycle"`
	DNS                *struct {
		Domain string `json:"domain"`
		Type   string `json:"type"`
		Value  string `json:"value"`
	} `json:"dns"`
	Delivery *struct {
		Enabled      bool     `json:"enabled"`
		StartRefined bool     `json:"startRefined"`
		Approves     []string `json:"approves"`
	} `json:"delivery"`
}

// EnsureProject fetches a project by id or slug from Java and inserts it.
func (m *Migrator) EnsureProject(ctx context.Context, idOrSlug string) error {
	idOrSlug = strings.TrimSpace(idOrSlug)
	if idOrSlug == "" || !m.enter("project:"+idOrSlug) {
		return nil
	}
	defer m.leave("project:" + idOrSlug)

	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/projects/"+url.PathEscape(idOrSlug))
	if err == nil && status == http.StatusOK {
		var wrap struct {
			Project javaProject `json:"project"`
		}
		if json.Unmarshal(body, &wrap) == nil && wrap.Project.ID != "" {
			return m.upsertProject(ctx, wrap.Project)
		}
	}
	// Fallback: list projects (handles lookup by slug when Java GET /projects/{id} takes UUID).
	status, body, err = m.do(ctx, http.MethodGet, "/projects/api/projects")
	if err != nil || status != http.StatusOK {
		return err
	}
	var listed struct {
		Entries []struct {
			Project javaProject `json:"project"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil
	}
	for _, entry := range listed.Entries {
		if entry.Project.ID == idOrSlug || entry.Project.Slug == idOrSlug {
			return m.upsertProject(ctx, entry.Project)
		}
	}
	return nil
}

func (m *Migrator) upsertProject(ctx context.Context, p javaProject) error {
	var dnsDomain, dnsType, dnsValue *string
	if p.DNS != nil && p.DNS.Domain != "" && p.DNS.Type != "" && p.DNS.Value != "" {
		d, t, v := p.DNS.Domain, p.DNS.Type, p.DNS.Value
		dnsDomain, dnsType, dnsValue = &d, &t, &v
	}
	lifecycle := p.FrontDeskLifecycle
	if lifecycle != "ALWAYS_ON" && lifecycle != "ON_DEMAND" {
		lifecycle = "ON_DEMAND"
	}
	deliveryEnabled := false
	deliveryStartRefined := false
	approves := []string{}
	if p.Delivery != nil {
		deliveryEnabled = p.Delivery.Enabled
		deliveryStartRefined = p.Delivery.StartRefined
		if p.Delivery.Approves != nil {
			approves = p.Delivery.Approves
		}
	}
	_, err := m.DB.Exec(ctx, `
		insert into project (
			id, name, slug, description, dns_domain, dns_type, dns_value,
			front_desk_lifecycle, delivery_enabled, delivery_start_refined, delivery_approves
		) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		on conflict (id) do nothing`,
		p.ID, p.Name, p.Slug, p.Description, dnsDomain, dnsType, dnsValue,
		lifecycle, deliveryEnabled, deliveryStartRefined, approves,
	)
	return err
}

type javaIdea struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"projectId"`
	Title         string  `json:"title"`
	Description   *string `json:"description"`
	EnabledBy     *string `json:"enabledBy"`
	Status        string  `json:"status"`
	Archived      bool    `json:"archived"`
	ArchiveReason *string `json:"archiveReason"`
	ArchivedAt    *string `json:"archivedAt"`
	Priority      *int32  `json:"priority"`
	CreatedAt     string  `json:"createdAt"`
	UpdatedAt     string  `json:"updatedAt"`
}

// EnsureIdea fetches one idea (and any enabling idea) from Java and inserts it.
func (m *Migrator) EnsureIdea(ctx context.Context, ideaID string) error {
	ideaID = strings.TrimSpace(ideaID)
	if ideaID == "" || !m.enter("idea:"+ideaID) {
		return nil
	}
	defer m.leave("idea:" + ideaID)

	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/ideas/"+url.PathEscape(ideaID))
	if err != nil || status != http.StatusOK {
		return err
	}
	var wrap struct {
		Idea javaIdea `json:"idea"`
	}
	_ = json.Unmarshal(body, &wrap)
	i := wrap.Idea
	if i.ID == "" {
		if err := json.Unmarshal(body, &i); err != nil || i.ID == "" {
			return nil
		}
	}
	if i.ProjectID != "" {
		_ = m.EnsureProject(ctx, i.ProjectID)
	}
	if i.EnabledBy != nil && *i.EnabledBy != "" && *i.EnabledBy != i.ID {
		_ = m.EnsureIdea(ctx, *i.EnabledBy)
	}
	st := i.Status
	if st != "PLANNED" && st != "QUEUED" && st != "DONE" {
		st = "PLANNED"
	}
	createdAt := parseTime(i.CreatedAt)
	updatedAt := parseTime(i.UpdatedAt)
	var archivedAt *time.Time
	if i.ArchivedAt != nil && *i.ArchivedAt != "" {
		t := parseTime(*i.ArchivedAt)
		archivedAt = &t
	}
	// The idea takes its project's next number (qits-3611); one it already
	// holds is kept, and the number taken is then a gap.
	_, err = m.DB.Exec(ctx, `
		with n as (
			insert into idea_number_sequence (project_id, next_number) values ($2, 2)
			on conflict (project_id) do update set next_number = idea_number_sequence.next_number + 1
			returning next_number - 1 as number
		)
		insert into idea (
			id, project_id, number, title, description, enabled_by, status,
			archived, archive_reason, archived_at, priority, created_at, updated_at
		) select $1, $2, n.number, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12 from n
		on conflict (id) do nothing`,
		i.ID, i.ProjectID, i.Title, i.Description, i.EnabledBy, st,
		i.Archived, i.ArchiveReason, archivedAt, i.Priority, createdAt, updatedAt,
	)
	return err
}

type javaEntity struct {
	ID                 string    `json:"id"`
	Archetype          string    `json:"archetype"`
	ProjectID          string    `json:"projectId"`
	Number             int64     `json:"number"`
	Title              string    `json:"title"`
	Slug               string    `json:"slug"`
	SlugScope          string    `json:"slugScope"`
	Description        *string   `json:"description"`
	Status             string    `json:"status"`
	TicketType         *string   `json:"ticketType"`
	Impetus            *string   `json:"impetus"`
	Assignee           *string   `json:"assignee"`
	CreatedBy          *string   `json:"createdBy"`
	SupersededBy       *string   `json:"supersededBy"`
	Outcome            *string   `json:"outcome"`
	RepositoryID       *string   `json:"repositoryId"`
	ImplementedAt      *string   `json:"implementedAt"`
	ImplementingAt     *string   `json:"implementingAt"`
	Parent             *string   `json:"parent"`
	Position           *int32    `json:"position"`
	Priority           int32     `json:"priority"`
	CreatedAt          string    `json:"createdAt"`
	UpdatedAt          string    `json:"updatedAt"`
	Blocked            *bool     `json:"blocked"`
	BlockedBy          *string   `json:"blockedBy"`
	BlockReason        *string   `json:"blockReason"`
	InspiredBy         *string   `json:"inspiredBy"`
	RelatedTo          *string   `json:"relatedTo"`
	ErrorIssue         *string   `json:"errorIssue"`
	Tags               []string  `json:"tags"`
	AcceptanceCriteria *[]string `json:"acceptanceCriteria"`
	Needs              *[]struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"needs"`
}

// isNotYetVerified reports whether an item's dossier should be migrated
// (owner ruling 2026-12-09: keep dossiers only for items not yet VERIFIED).
func isNotYetVerified(status string) bool {
	switch status {
	case "VERIFIED", "DONE", "DROPPED", "RESOLVED", "OBSOLETE":
		return false
	default:
		return true
	}
}

// EnsureEntity fetches a work item (by UUID or qualified id) from Java along
// with its prerequisites, comments, and—when not yet VERIFIED—its dossier.
func (m *Migrator) EnsureEntity(ctx context.Context, idOrQualified string) error {
	idOrQualified = strings.TrimSpace(idOrQualified)
	if idOrQualified == "" || !m.enter("entity:"+idOrQualified) {
		return nil
	}
	defer m.leave("entity:" + idOrQualified)

	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/work/"+url.PathEscape(idOrQualified))
	if err != nil || status != http.StatusOK {
		return err
	}
	var wrap struct {
		Entity javaEntity `json:"entity"`
	}
	_ = json.Unmarshal(body, &wrap)
	e := wrap.Entity
	if e.ID == "" {
		if err := json.Unmarshal(body, &e); err != nil || e.ID == "" {
			return nil
		}
	}
	if e.ID != idOrQualified {
		if !m.enter("entity:" + e.ID) {
			return nil
		}
		defer m.leave("entity:" + e.ID)
	}

	if e.ProjectID != "" {
		_ = m.EnsureProject(ctx, e.ProjectID)
	}
	if e.InspiredBy != nil && *e.InspiredBy != "" {
		_ = m.EnsureIdea(ctx, *e.InspiredBy)
	}
	if e.Parent != nil && *e.Parent != "" && *e.Parent != e.ID {
		_ = m.EnsureEntity(ctx, *e.Parent)
	}
	if e.SupersededBy != nil && *e.SupersededBy != "" && *e.SupersededBy != e.ID {
		_ = m.EnsureEntity(ctx, *e.SupersededBy)
	}
	if e.RelatedTo != nil && *e.RelatedTo != "" && *e.RelatedTo != e.ID {
		_ = m.EnsureEntity(ctx, *e.RelatedTo)
	}

	slugScope := e.SlugScope
	if slugScope == "" {
		if e.Parent != nil && *e.Parent != "" {
			slugScope = *e.Parent
		} else {
			slugScope = e.ProjectID
		}
	}
	slug := e.Slug
	if slug == "" {
		slug = e.ID
	}
	createdAt := parseTime(e.CreatedAt)
	updatedAt := parseTime(e.UpdatedAt)
	blocked := e.Blocked != nil && *e.Blocked
	var implementedAt, implementingAt *time.Time
	if e.ImplementedAt != nil && *e.ImplementedAt != "" {
		t := parseTime(*e.ImplementedAt)
		implementedAt = &t
	}
	if e.ImplementingAt != nil && *e.ImplementingAt != "" {
		t := parseTime(*e.ImplementingAt)
		implementingAt = &t
	}

	_, err = m.DB.Exec(ctx, `
		insert into entity (
			id, project_id, archetype, number, title, slug, slug_scope, description, status,
			blocked, blocked_by, blocked_reason, ticket_type, impetus, assignee, created_by,
			superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at,
			inspired_by, related_to, error_issue, priority, created_at, updated_at
		) values (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, $11, $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21,
			$22, $23, $24, $25, $26, $27
		) on conflict (id) do nothing`,
		e.ID, e.ProjectID, e.Archetype, e.Number, e.Title, slug, slugScope, e.Description, e.Status,
		blocked, e.BlockedBy, e.BlockReason, e.TicketType, e.Impetus, e.Assignee, e.CreatedBy,
		e.SupersededBy, e.Outcome, e.RepositoryID, implementedAt, implementingAt,
		e.InspiredBy, e.RelatedTo, e.ErrorIssue, e.Priority, createdAt, updatedAt,
	)
	if err != nil {
		m.Log.Warn("read-through entity insert failed", "entity", e.ID, "error", err)
		return err
	}
	_, _ = m.DB.Exec(ctx, `
		insert into entity_number_sequence (project_id, next_number) values ($1, $2)
		on conflict (project_id) do update set next_number = greatest(entity_number_sequence.next_number, excluded.next_number)`,
		e.ProjectID, e.Number+1,
	)
	if e.AcceptanceCriteria != nil {
		for idx, text := range *e.AcceptanceCriteria {
			if strings.TrimSpace(text) == "" {
				continue
			}
			_, _ = m.DB.Exec(ctx, `
				insert into entity_acceptance_criterion (entity_id, position, text)
				values ($1, $2, $3) on conflict do nothing`,
				e.ID, idx, text,
			)
		}
	}
	for _, tag := range e.Tags {
		_, _ = m.DB.Exec(ctx, `
			insert into entity_tag (entity_id, tag) values ($1, $2) on conflict do nothing`,
			e.ID, tag,
		)
	}
	if e.Parent != nil && *e.Parent != "" && *e.Parent != e.ID {
		pos := int32(0)
		if e.Position != nil {
			pos = *e.Position
		}
		_, _ = m.DB.Exec(ctx, `
			insert into entity_membership (id, kind, parent_id, child_id, position, created_at, updated_at)
			values ($1, 'STRUCTURAL', $2, $1, $3, $4, $5) on conflict do nothing`,
			e.ID, *e.Parent, pos, createdAt, updatedAt,
		)
	}
	if e.Needs != nil {
		for _, n := range *e.Needs {
			if n.ID == "" || n.ID == e.ID {
				continue
			}
			_ = m.EnsureEntity(ctx, n.ID)
			_, _ = m.DB.Exec(ctx, `
				insert into work_need (entity_id, needed_entity_id, status, created_at)
				values ($1, $2, $3, $4) on conflict do nothing`,
				e.ID, n.ID, n.Status, createdAt,
			)
		}
	}

	m.migrateComments(ctx, e.ID)
	if isNotYetVerified(e.Status) && (e.Archetype == "EPIC" || e.Archetype == "TICKET") {
		m.migrateDossier(ctx, e)
	}
	return nil
}

func (m *Migrator) migrateComments(ctx context.Context, entityID string) {
	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/work/"+url.PathEscape(entityID)+"/comments")
	if err != nil || status != http.StatusOK {
		return
	}
	type javaComment struct {
		ID        string  `json:"id"`
		EntityID  string  `json:"entityId"`
		Author    *string `json:"author"`
		Body      string  `json:"body"`
		CreatedAt string  `json:"createdAt"`
		UpdatedAt string  `json:"updatedAt"`
	}
	var wrap struct {
		Comments []javaComment `json:"comments"`
		Entries  []struct {
			Comment javaComment `json:"comment"`
		} `json:"entries"`
	}
	if json.Unmarshal(body, &wrap) != nil {
		return
	}
	comments := wrap.Comments
	for _, entry := range wrap.Entries {
		if entry.Comment.ID != "" {
			comments = append(comments, entry.Comment)
		}
	}
	for _, c := range comments {
		if c.ID == "" {
			continue
		}
		_, _ = m.DB.Exec(ctx, `
			insert into entity_comment (id, entity_id, author, body, created_at, updated_at)
			values ($1, $2, $3, $4, $5, $6) on conflict (id) do nothing`,
			c.ID, entityID, c.Author, c.Body, parseTime(c.CreatedAt), parseTime(c.UpdatedAt),
		)
	}
}

func (m *Migrator) migrateDossier(ctx context.Context, e javaEntity) {
	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/work/"+url.PathEscape(e.ID)+"/dossier")
	if err != nil || status != http.StatusOK {
		return
	}
	var wrap struct {
		Pages []struct {
			ID        string  `json:"id"`
			EpicID    *string `json:"epicId"`
			TicketID  *string `json:"ticketId"`
			Slug      string  `json:"slug"`
			Title     string  `json:"title"`
			Position  int32   `json:"position"`
			Body      string  `json:"body"`
			Version   int64   `json:"version"`
			CreatedAt string  `json:"createdAt"`
			UpdatedAt string  `json:"updatedAt"`
		} `json:"pages"`
	}
	if json.Unmarshal(body, &wrap) != nil {
		return
	}
	for _, p := range wrap.Pages {
		epicID, ticketID := p.EpicID, p.TicketID
		if epicID == nil && ticketID == nil {
			if e.Archetype == "EPIC" {
				id := e.ID
				epicID = &id
			} else {
				id := e.ID
				ticketID = &id
			}
		}
		_, _ = m.DB.Exec(ctx, `
			insert into dossier_page (id, epic_id, ticket_id, slug, title, position, body, version, created_at, updated_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) on conflict (id) do nothing`,
			p.ID, epicID, ticketID, p.Slug, p.Title, p.Position, p.Body, p.Version, parseTime(p.CreatedAt), parseTime(p.UpdatedAt),
		)
	}
	if e.Archetype != "EPIC" {
		return
	}
	status, body, err = m.do(ctx, http.MethodGet, "/projects/api/work/"+url.PathEscape(e.ID)+"/dossier-assets")
	if err != nil || status != http.StatusOK {
		return
	}
	var assets struct {
		Assets []struct {
			ID        string   `json:"id"`
			Kind      string   `json:"kind"`
			MimeType  string   `json:"mimeType"`
			Label     string   `json:"label"`
			PageIDs   []string `json:"pageIds"`
			CreatedAt string   `json:"createdAt"`
		} `json:"assets"`
	}
	if json.Unmarshal(body, &assets) != nil {
		return
	}
	for _, a := range assets.Assets {
		st, raw, err := m.do(ctx, http.MethodGet, "/projects/api/work/"+url.PathEscape(e.ID)+"/dossier-assets/"+url.PathEscape(a.ID)+"/content")
		if err != nil || st != http.StatusOK {
			continue
		}
		_, _ = m.DB.Exec(ctx, `
			insert into dossier_asset (id, epic_id, kind, mime_type, label, bytes, created_at)
			values ($1, $2, $3, $4, $5, $6, $7) on conflict (id) do nothing`,
			a.ID, e.ID, a.Kind, a.MimeType, a.Label, raw, parseTime(a.CreatedAt),
		)
		for _, pid := range a.PageIDs {
			_, _ = m.DB.Exec(ctx, `
				insert into dossier_page_asset (page_id, asset_id) values ($1, $2) on conflict do nothing`,
				pid, a.ID,
			)
		}
	}
}

// EnsurePitch fetches one pitch and its versions from Java and inserts them
// when the pitch is not archived.
func (m *Migrator) EnsurePitch(ctx context.Context, pitchID string) error {
	pitchID = strings.TrimSpace(pitchID)
	if pitchID == "" || !m.enter("pitch:"+pitchID) {
		return nil
	}
	defer m.leave("pitch:" + pitchID)

	status, body, err := m.do(ctx, http.MethodGet, "/projects/api/pitches/"+url.PathEscape(pitchID))
	if err != nil || status != http.StatusOK {
		return err
	}
	type javaPitch struct {
		ID              string  `json:"id"`
		ProjectID       string  `json:"projectId"`
		Agent           string  `json:"agent"`
		RepositoryID    string  `json:"repositoryId"`
		Route           string  `json:"route"`
		Screenshot      string  `json:"screenshot"`
		Kind            string  `json:"kind"`
		Viewport        string  `json:"viewport"`
		ColorScheme     *string `json:"colorScheme"`
		ManifestVersion string  `json:"manifestVersion"`
		Title           string  `json:"title"`
		Note            *string `json:"note"`
		ArchivedAt      *string `json:"archivedAt"`
		CreatedBy       string  `json:"createdBy"`
		CreatedAt       string  `json:"createdAt"`
		UpdatedAt       string  `json:"updatedAt"`
		Versions        []struct {
			Number    int32   `json:"number"`
			HTMLBytes int32   `json:"htmlBytes"`
			Note      *string `json:"note"`
			CreatedAt string  `json:"createdAt"`
		} `json:"versions"`
	}
	var wrap struct {
		Pitch javaPitch `json:"pitch"`
	}
	_ = json.Unmarshal(body, &wrap)
	p := wrap.Pitch
	if p.ID == "" {
		if err := json.Unmarshal(body, &p); err != nil || p.ID == "" {
			return nil
		}
	}
	if p.ArchivedAt != nil && *p.ArchivedAt != "" {
		return nil
	}
	if p.ProjectID != "" {
		_ = m.EnsureProject(ctx, p.ProjectID)
	}
	createdBy := p.CreatedBy
	if createdBy == "" {
		createdBy = "readthrough"
	}
	_, err = m.DB.Exec(ctx, `
		insert into pitch (
			id, project_id, agent_name, repository_id, route, screenshot, kind, viewport,
			color_scheme, manifest_version, title, note, created_by, created_at, updated_at
		) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		on conflict (id) do nothing`,
		p.ID, p.ProjectID, p.Agent, p.RepositoryID, p.Route, p.Screenshot, p.Kind, p.Viewport,
		p.ColorScheme, p.ManifestVersion, p.Title, p.Note, createdBy, parseTime(p.CreatedAt), parseTime(p.UpdatedAt),
	)
	if err != nil {
		m.Log.Warn("read-through pitch insert failed", "pitch", p.ID, "error", err)
		return err
	}
	for _, v := range p.Versions {
		st, vbody, err := m.do(ctx, http.MethodGet, fmt.Sprintf("/projects/api/pitches/%s/versions/%d", url.PathEscape(p.ID), v.Number))
		if err != nil || st != http.StatusOK {
			continue
		}
		type javaPitchVersion struct {
			HTML      string  `json:"html"`
			HTMLBytes int32   `json:"htmlBytes"`
			Note      *string `json:"note"`
			CreatedAt string  `json:"createdAt"`
		}
		var vw struct {
			Version javaPitchVersion `json:"version"`
		}
		_ = json.Unmarshal(vbody, &vw)
		pv := vw.Version
		if pv.HTML == "" && pv.HTMLBytes == 0 {
			if json.Unmarshal(vbody, &pv) != nil {
				continue
			}
		}
		_, _ = m.DB.Exec(ctx, `
			insert into pitch_version (pitch_id, number, html, html_bytes, note, created_at)
			values ($1, $2, $3, $4, $5, $6) on conflict do nothing`,
			p.ID, v.Number, pv.HTML, pv.HTMLBytes, pv.Note, parseTime(pv.CreatedAt),
		)
	}
	return nil
}

func (m *Migrator) do(ctx context.Context, method, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, m.BaseURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := m.HTTP.Do(req)
	if err != nil {
		m.Log.Warn("read-through call to Java qits-projects failed", "path", path, "error", err)
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return 0, nil, err
	}
	return res.StatusCode, raw, nil
}

func parseTime(raw string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}
