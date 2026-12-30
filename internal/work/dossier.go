package work

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/images"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The dossier of an epic or a ticket (qits-3392, unified on entity_attachment
// in qits-5883): a flat, ordered list of Markdown pages stored in
// entity_attachment, and the figures its pages inline.

// The shapes of the API, as docs/openapi.yml has them.
type (
	Page    = apigen.DossierPageDto
	Asset   = apigen.WorkDossierAssetEntry
	Inlined = apigen.WorkDossierAssetInlined
)

// dossierPageRow is a dossier page joined with its backing entity_attachment.
type dossierPageRow struct {
	ID           string
	EpicID       *string
	TicketID     *string
	Slug         string
	Title        string
	Position     int32
	Body         string
	Size         int32
	AttachmentID string
	Version      int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
	CausationID  *string
}

func fromListPageRow(r store.ListDossierPagesRow) dossierPageRow {
	return dossierPageRow{
		ID: r.ID, EpicID: r.EpicID, TicketID: r.TicketID, Slug: r.Slug, Title: r.Title,
		Position: r.Position, Body: r.Body, Size: r.Size, AttachmentID: r.AttachmentID,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, CausationID: r.CausationID,
	}
}

func fromListPageMetaRow(r store.ListDossierPagesMetaRow) dossierPageRow {
	return dossierPageRow{
		ID: r.ID, EpicID: r.EpicID, TicketID: r.TicketID, Slug: r.Slug, Title: r.Title,
		Position: r.Position, Size: r.Size, AttachmentID: r.AttachmentID,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, CausationID: r.CausationID,
	}
}

func fromGetPageRow(r store.GetDossierPageRow) dossierPageRow {
	return dossierPageRow{
		ID: r.ID, EpicID: r.EpicID, TicketID: r.TicketID, Slug: r.Slug, Title: r.Title,
		Position: r.Position, Body: r.Body, Size: r.Size, AttachmentID: r.AttachmentID,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, CausationID: r.CausationID,
	}
}

func fromGetPageBySlugRow(r store.GetDossierPageBySlugRow) dossierPageRow {
	return dossierPageRow{
		ID: r.ID, EpicID: r.EpicID, TicketID: r.TicketID, Slug: r.Slug, Title: r.Title,
		Position: r.Position, Body: r.Body, Size: r.Size, AttachmentID: r.AttachmentID,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, CausationID: r.CausationID,
	}
}

func pageOf(p dossierPageRow) Page {
	return Page{
		ID: p.ID, Slug: p.Slug, Title: p.Title, Position: p.Position,
		Body: p.Body, Size: p.Size, Large: int(p.Size) > AttachmentLargeBytes, AttachmentID: p.AttachmentID,
		Version: p.Version, CreatedAt: events.Raw(p.CreatedAt), UpdatedAt: events.Raw(p.UpdatedAt),
	}
}

// pageSnapshot is the page as Jackson writes the Java DossierPage: the
// audit entry's snapshot.
func pageSnapshot(p dossierPageRow) string {
	raw, _ := ojson.Marshal(ojson.New().Set("id", p.ID).Set("causationId", p.CausationID).Set("epicId", p.EpicID).
		Set("ticketId", p.TicketID).Set("slug", p.Slug).Set("title", p.Title).Set("position", p.Position).
		Set("body", p.Body).Set("version", p.Version).Set("createdAt", events.Instant(p.CreatedAt)).
		Set("updatedAt", events.Instant(p.UpdatedAt)))
	return string(raw)
}

// staleWrite is the 409 of a write with an old version; its body carries
// the page as it stands.
type staleWrite struct {
	msg     string
	current Page
}

func (s staleWrite) Error() string { return s.msg }

// owned is the epic or ticket raw names, the owner of a dossier.
func (s Service) owned(ctx context.Context, raw string) (store.Entity, error) {
	e, err := s.resolve(ctx, raw)
	if err != nil {
		return store.Entity{}, err
	}
	if e.Archetype != apigen.ArchetypeEpic.String() && e.Archetype != apigen.ArchetypeTicket.String() {
		return store.Entity{}, app.Errorf(http.StatusNotFound, "A %s has no dossier: %s", strings.ToLower(lifecycle.Noun(e.Archetype)), raw)
	}
	return e, nil
}

// writable is owned, the owner the caller's to change.
func (s Service) writable(ctx context.Context, c caller.Caller, raw string) (store.Entity, access.Right, error) {
	e, err := s.owned(ctx, raw)
	if err != nil {
		return store.Entity{}, access.Right{}, err
	}
	right, err := s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	return e, right, err
}

// page is the owner's page key names: its slug, else its id.
func page(ctx context.Context, q *store.Queries, owner store.Entity, key string) (dossierPageRow, error) {
	bySlug, err := q.GetDossierPageBySlug(ctx, store.GetDossierPageBySlugParams{Owner: owner.ID, Slug: key})
	if err == nil {
		return fromGetPageBySlugRow(bySlug), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return dossierPageRow{}, err
	}
	byID, err := q.GetDossierPage(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return dossierPageRow{}, app.Errorf(http.StatusNotFound, "Dossier page not found: %s", key)
	}
	if err != nil {
		return dossierPageRow{}, err
	}
	p := fromGetPageRow(byID)
	if ownerOf(p) != owner.ID {
		return dossierPageRow{}, app.Errorf(http.StatusNotFound, "Dossier page not found: %s", key)
	}
	return p, nil
}

func ownerOf(p dossierPageRow) string {
	if p.EpicID != nil {
		return *p.EpicID
	}
	return deref(p.TicketID)
}

// requireWritable re-reads the owner in the write: an epic's dossier is
// written only at REPORTED (Java DossierService.requireWritable).
func (s Service) requireWritable(ctx context.Context, q *store.Queries, owner store.Entity) error {
	row, err := q.GetEntity(ctx, owner.ID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Archetype != owner.Archetype) {
		return app.Errorf(http.StatusNotFound, "%s not found: %s", lifecycle.Noun(owner.Archetype), s.nameOf(ctx, owner))
	}
	if err != nil {
		return err
	}
	if row.Archetype == apigen.ArchetypeEpic.String() {
		return s.requireReported(ctx, row)
	}
	return nil
}

func (s Service) pages(ctx context.Context, owner store.Entity, includeBody bool) ([]Page, error) {
	if !includeBody {
		rows, err := s.q().ListDossierPagesMeta(ctx, owner.ID)
		if err != nil {
			return nil, err
		}
		out := make([]Page, len(rows))
		for i, r := range rows {
			out[i] = pageOf(fromListPageMetaRow(r))
		}
		return out, nil
	}
	rows, err := s.q().ListDossierPages(ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Page, len(rows))
	for i, r := range rows {
		out[i] = pageOf(fromListPageRow(r))
	}
	return out, nil
}

// dossierWrite runs fn in one transaction and tells the browsers. The
// owner's row is locked before fn reads anything, so the writes to one
// dossier run one after another: a write that drops a figure sees every page
// that names it (qits-5256), and a write never puts back an older body.
func (s Service) dossierWrite(ctx context.Context, right access.Right, owner store.Entity, fn func(q *store.Queries) error) error {
	if err := s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		// An owner that is gone is requireWritable's to refuse.
		if _, err := q.GetEntityForUpdate(ctx, owner.ID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return fn(q)
	}); err != nil {
		return err
	}
	s.hint(owner.ProjectID, hints.TopicOf(owner.Archetype))
	return nil
}

func ownerKeys(owner store.Entity) (epic, ticket *string) {
	id := owner.ID
	if owner.Archetype == apigen.ArchetypeEpic.String() {
		return &id, nil
	}
	return nil, &id
}

// createPage creates a dossier page backed by an entity_attachment (<slug>.md, text/markdown).
func (s Service) createPage(ctx context.Context, right access.Right, owner store.Entity, title string, body *string, by *string) (dossierPageRow, error) {
	var out dossierPageRow
	err := s.dossierWrite(ctx, right, owner, func(q *store.Queries) error {
		if err := s.requireWritable(ctx, q, owner); err != nil {
			return err
		}
		bodyText := deref(body)
		raw := []byte(bodyText)
		if len(raw) > AttachmentMaxBytes {
			return app.Errorf(http.StatusRequestEntityTooLarge,
				"Dossier page exceeds the 10 MiB per-file limit (%d bytes, limit %d bytes).", len(raw), AttachmentMaxBytes)
		}
		if err := checkAttachmentQuota(ctx, q, owner.ID, 1, int64(len(raw))); err != nil {
			return err
		}
		last, err := q.MaxDossierPosition(ctx, owner.ID)
		if err != nil {
			return err
		}
		now := s.D.Clock()
		id := newID()
		attID := newID()
		sum := sha256.Sum256(raw)
		sha := hex.EncodeToString(sum[:])
		epic, ticket := ownerKeys(owner)
		out = dossierPageRow{
			ID: id, EpicID: epic, TicketID: ticket,
			Title: title, Position: last + 1, Body: bodyText, Size: int32(len(raw)), AttachmentID: attID,
			CreatedAt: now, UpdatedAt: now,
		}
		key := ticketPageSlugKey
		if epic != nil {
			key = epicPageSlugKey
		}
		taken := func(q *store.Queries) ([]string, error) {
			existing, err := q.ListDossierPagesMeta(ctx, owner.ID)
			if err != nil {
				return nil, err
			}
			slugs := make([]string, len(existing))
			for i, p := range existing {
				slugs[i] = p.Slug
			}
			return slugs, nil
		}
		if out.Slug, err = insertWithFreeSlug(ctx, q, slugify(title, id, "page"), owner.ID, key, taken,
			func(q *store.Queries, slug string) error {
				if err := q.InsertEntityAttachment(ctx, store.InsertEntityAttachmentParams{
					ID: attID, EntityID: owner.ID, Filename: slug + ".md", MimeType: "text/markdown",
					Size: int32(len(raw)), Sha256: sha, Bytes: raw, UploadedBy: by, CreatedAt: now,
				}); err != nil {
					return err
				}
				return q.InsertDossierPage(ctx, store.InsertDossierPageParams{
					ID: id, EpicID: epic, TicketID: ticket, Slug: slug,
					Title: title, Position: out.Position, CreatedAt: now, AttachmentID: attID,
				})
			}); err != nil {
			return err
		}
		if err := syncAssets(ctx, q, owner, id, out.Body); err != nil {
			return err
		}
		return audit(ctx, q, now, "DOSSIER_PAGE", id, owner.ID, "CREATE", by, pageSnapshot(out))
	})
	return out, err
}

// updatePage updates title and/or body (in place on the backing entity_attachment);
// the version bumps on every write, the slug and attachmentId never move.
func (s Service) updatePage(ctx context.Context, right access.Right, owner store.Entity, key string, title, body *string, version *int64, by *string) (dossierPageRow, error) {
	var out dossierPageRow
	err := s.dossierWrite(ctx, right, owner, func(q *store.Queries) error {
		p, err := page(ctx, q, owner, key)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, owner); err != nil {
			return err
		}
		if version == nil {
			return badRequest("A write to a dossier page must carry its version.")
		}
		if p.Version != *version {
			return staleWrite{msg: "This page was written since you read it (version " + itoa(p.Version) + ", you sent " +
				itoa(*version) + ").", current: pageOf(p)}
		}
		if title != nil {
			if strings.TrimSpace(*title) == "" {
				return badRequest("title is required")
			}
			p.Title = *title
		}
		if body != nil {
			raw := []byte(*body)
			if len(raw) > AttachmentMaxBytes {
				return app.Errorf(http.StatusRequestEntityTooLarge,
					"Dossier page exceeds the 10 MiB per-file limit (%d bytes, limit %d bytes).", len(raw), AttachmentMaxBytes)
			}
			delta := int64(len(raw)) - int64(p.Size)
			if err := checkAttachmentQuota(ctx, q, owner.ID, 0, delta); err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			if err := q.UpdateEntityAttachmentContent(ctx, store.UpdateEntityAttachmentContentParams{
				ID: p.AttachmentID, Bytes: raw, Size: int32(len(raw)), Sha256: hex.EncodeToString(sum[:]),
			}); err != nil {
				return err
			}
			p.Body = *body
			p.Size = int32(len(raw))
			if err := syncAssets(ctx, q, owner, p.ID, p.Body); err != nil {
				return err
			}
		}
		p.Version++
		p.UpdatedAt = s.D.Clock()
		out = p
		if err := savePage(ctx, q, p); err != nil {
			return err
		}
		return audit(ctx, q, p.UpdatedAt, "DOSSIER_PAGE", p.ID, owner.ID, "UPDATE", by, pageSnapshot(p))
	})
	return out, err
}

func savePage(ctx context.Context, q *store.Queries, p dossierPageRow) error {
	return q.SaveDossierPage(ctx, store.SaveDossierPageParams{
		ID: p.ID, Title: p.Title, Position: p.Position, Version: p.Version, UpdatedAt: p.UpdatedAt,
	})
}

// movePage is Java DossierService.move: the page to position, at most the
// last; the pages between shift by one. Only a page that moves takes a new
// version; the move is audited either way.
func (s Service) movePage(ctx context.Context, right access.Right, owner store.Entity, key string, position int64, by *string) (dossierPageRow, error) {
	var out dossierPageRow
	err := s.dossierWrite(ctx, right, owner, func(q *store.Queries) error {
		p, err := page(ctx, q, owner, key)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, owner); err != nil {
			return err
		}
		if position < 0 {
			return badRequest("A position cannot be negative: " + itoa(position))
		}
		siblings, err := q.ListDossierPagesMeta(ctx, owner.ID)
		if err != nil {
			return err
		}
		target := int32(min(position, int64(len(siblings)-1)))
		now := s.D.Clock()
		if from := p.Position; target != from {
			for _, sib := range siblings {
				to := sib.Position
				switch {
				case sib.ID == p.ID:
					continue
				case from < target && sib.Position > from && sib.Position <= target:
					to--
				case from > target && sib.Position >= target && sib.Position < from:
					to++
				default:
					continue
				}
				if err := q.SetDossierPagePosition(ctx, store.SetDossierPagePositionParams{ID: sib.ID, Position: to}); err != nil {
					return err
				}
			}
			p.Position, p.Version, p.UpdatedAt = target, p.Version+1, now
			if err := savePage(ctx, q, p); err != nil {
				return err
			}
		}
		out = p
		return audit(ctx, q, now, "DOSSIER_PAGE", p.ID, owner.ID, "UPDATE", by, pageSnapshot(p))
	})
	return out, err
}

// deletePage deletes the page, cleans up unreferenced inlined figures (never
// regular attachments), removes the backing entity_attachment, and closes the gap.
func (s Service) deletePage(ctx context.Context, right access.Right, owner store.Entity, key string, by *string) error {
	return s.dossierWrite(ctx, right, owner, func(q *store.Queries) error {
		p, err := page(ctx, q, owner, key)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, owner); err != nil {
			return err
		}
		if err := syncAssets(ctx, q, owner, p.ID, ""); err != nil {
			return err
		}
		if err := q.DeleteDossierPage(ctx, p.ID); err != nil {
			return err
		}
		if err := q.DeleteEntityAttachmentByID(ctx, p.AttachmentID); err != nil {
			return err
		}
		if err := q.CloseDossierGapAfter(ctx, store.CloseDossierGapAfterParams{Owner: owner.ID, Position: p.Position}); err != nil {
			return err
		}
		return audit(ctx, q, s.D.Clock(), "DOSSIER_PAGE", p.ID, owner.ID, "DELETE", by, pageSnapshot(p))
	})
}

// --- figures & linked attachments ---

// figureReference matches all three content URL spellings in a page body, with
// or without a scheme and host in front:
//  1. /epics/{ownerID}/dossier-assets/{id}/content (legacy)
//  2. /projects/api/work/{item}/dossier-assets/{id}/content (compatibility alias)
//  3. /projects/api/work/{item}/attachments/{id}/content (canonical, figures and regular attachments)
var figureReference = regexp.MustCompile(`/(epics|projects/api/work)/([A-Za-z0-9._~-]+)/(dossier-assets|attachments)/([A-Za-z0-9._~-]+)/content`)

// figuresNamed are the attachment/figure ids body names, each once. The legacy
// /epics/{ownerID}/dossier-assets/... address counts only under the owner's id.
// In /projects/api/work/{item}/... addresses, ownership is verified against the store.
func figuresNamed(owner store.Entity, body string) []string {
	var named []string
	for _, m := range figureReference.FindAllStringSubmatch(body, -1) {
		if m[1] == "epics" && (m[3] != "dossier-assets" || m[2] != owner.ID) {
			continue
		}
		if !slices.Contains(named, m[4]) {
			named = append(named, m[4])
		}
	}
	return named
}

// figureLink is where the figure's bytes are served (/attachments/{id}/content),
// and the Markdown line that renders it.
func (s Service) figureLink(item, id, label string) (url, markdown string) {
	url = s.D.Config.PublicURL + attachmentContentPath(item, id)
	return url, images.Markdown(&label, url)
}

// syncAssets keeps a page's references in dossier_page_attachment to any
// attachment owned by the work item (epic or ticket). Only unreferenced inlined
// figures (dossier_kind IS NOT NULL) are auto-deleted; regular attachments
// (dossier_kind IS NULL) are never auto-deleted. Runs under dossierWrite's lock.
func syncAssets(ctx context.Context, q *store.Queries, owner store.Entity, pageID, body string) error {
	named := figuresNamed(owner, body)
	// Only the owner's own attachments: another item's attachment named under
	// this item's URL is no reference, and a stale cross-item row is dropped below.
	if len(named) > 0 {
		own, err := q.AttachmentsHeldByEntity(ctx, store.AttachmentsHeldByEntityParams{EntityID: owner.ID, Ids: named})
		if err != nil {
			return err
		}
		named = own
	}
	before, err := q.ListPageAssets(ctx, pageID)
	if err != nil {
		return err
	}
	for _, id := range named {
		if slices.Contains(before, id) {
			continue
		}
		if err := q.InsertPageAsset(ctx, store.InsertPageAssetParams{PageID: pageID, AttachmentID: id}); err != nil {
			return err
		}
	}
	for _, id := range before {
		if slices.Contains(named, id) {
			continue
		}
		if err := q.DeletePageAsset(ctx, store.DeletePageAssetParams{PageID: pageID, AttachmentID: id}); err != nil {
			return err
		}
	}
	if len(before) == 0 {
		return nil
	}
	// Only auto-delete unreferenced inlined figures (dossier_kind IS NOT NULL).
	held, err := q.DossierFiguresHeldByEntity(ctx, store.DossierFiguresHeldByEntityParams{EntityID: owner.ID, Ids: before})
	if err != nil {
		return err
	}
	for _, id := range held {
		used, err := q.AssetReferenced(ctx, id)
		if err != nil {
			return err
		}
		if !used {
			used, err = relinkAsset(ctx, q, owner, pageID, id)
		}
		if err != nil {
			return err
		}
		if !used {
			if err := q.DeleteDossierAsset(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// relinkAsset adds the missing references to a figure from the owner's pages
// other than pageID whose bodies name it, and tells whether there are any. A
// page can name a figure without a reference: a version that did not know the
// address it uses saved it (qits-5256).
func relinkAsset(ctx context.Context, q *store.Queries, owner store.Entity, pageID, assetID string) (bool, error) {
	pages, err := q.ListDossierPages(ctx, owner.ID)
	if err != nil {
		return false, err
	}
	named := false
	for _, p := range pages {
		if p.ID == pageID || !slices.Contains(figuresNamed(owner, p.Body), assetID) {
			continue
		}
		if err := q.InsertPageAsset(ctx, store.InsertPageAssetParams{PageID: p.ID, AttachmentID: assetID}); err != nil {
			return false, err
		}
		named = true
	}
	return named, nil
}

func (s Service) assets(ctx context.Context, owner store.Entity) ([]Asset, error) {
	q := s.q()
	rows, err := q.ListDossierAssets(ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	item := s.nameOf(ctx, owner)
	out := make([]Asset, len(rows))
	for i, a := range rows {
		pages, err := q.ListAssetPages(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		if pages == nil {
			pages = []string{}
		}
		kind := deref(a.DossierKind)
		label := deref(a.DossierLabel)
		url, markdown := s.figureLink(item, a.ID, label)
		out[i] = Asset{
			ID: a.ID, Kind: kind, MimeType: a.MimeType, Label: label, URL: url,
			Markdown: markdown, PageIds: pages, CreatedAt: events.Raw(a.CreatedAt),
		}
	}
	return out, nil
}

// asset is the owner's inlined figure; another item's or a non-figure is absent here, not forbidden.
func (s Service) asset(ctx context.Context, owner store.Entity, id string) (store.EntityAttachment, error) {
	a, err := s.q().GetEntityAttachmentByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (a.EntityID != owner.ID || a.DossierKind == nil)) {
		return store.EntityAttachment{}, app.Errorf(http.StatusNotFound, "No such figure: %s", id)
	}
	return a, err
}

// inline copies a refinement room's sketch (IMAGE) or design (DESIGN) into
// entity_attachment for an epic or ticket, keyed by its source id. An existing
// copy for the same item is answered as it is; a cross-item id returns 404.
func (s Service) inline(ctx context.Context, right access.Right, owner store.Entity, sourceID, kind string) (Inlined, error) {
	kind = strings.ToUpper(kind)
	if kind != "IMAGE" && kind != "DESIGN" {
		return Inlined{}, badRequest("A figure is either an IMAGE (from the Sketch tab) or a DESIGN.")
	}
	f, err := s.D.Sources().Figure(ctx, owner.ID, sourceID, kind)
	if err != nil {
		return Inlined{}, err
	}
	var (
		outID, outKind, outMime, outLabel string
		inserted                          bool
	)
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		if _, err := q.GetEntityForUpdate(ctx, owner.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound(s.nameOf(ctx, owner))
			}
			return err
		}
		existing, err := q.GetEntityAttachmentByID(ctx, f.ID)
		switch {
		case err == nil && existing.EntityID != owner.ID:
			return app.Errorf(http.StatusNotFound, "No such figure: %s", f.ID)
		case err == nil:
			outID = existing.ID
			outKind = deref(existing.DossierKind)
			if outKind == "" {
				outKind = kind
			}
			outMime = existing.MimeType
			outLabel = deref(existing.DossierLabel)
			if outLabel == "" {
				outLabel = existing.Filename
			}
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if len(f.Bytes) > AttachmentMaxBytes {
			return app.Errorf(http.StatusRequestEntityTooLarge,
				"Figure exceeds the 10 MiB per-file limit (%d bytes, limit %d bytes).", len(f.Bytes), AttachmentMaxBytes)
		}
		if err := checkAttachmentQuota(ctx, q, owner.ID, 1, int64(len(f.Bytes))); err != nil {
			return err
		}
		label := f.Label
		if strings.TrimSpace(label) == "" {
			label = "Figure"
		}
		sum := sha256.Sum256(f.Bytes)
		now := s.D.Clock()
		outID, outKind, outMime, outLabel = f.ID, kind, f.MimeType, label
		inserted = true
		return q.InsertDossierFigureAttachment(ctx, store.InsertDossierFigureAttachmentParams{
			ID:           outID,
			EntityID:     owner.ID,
			Filename:     figureFilename(outLabel, outMime),
			MimeType:     outMime,
			Size:         int32(len(f.Bytes)),
			Sha256:       hex.EncodeToString(sum[:]),
			Bytes:        f.Bytes,
			CreatedAt:    now,
			DossierKind:  &outKind,
			DossierLabel: &outLabel,
		})
	})
	if err != nil {
		return Inlined{}, err
	}
	if inserted {
		s.hint(owner.ProjectID, hints.TopicOf(owner.Archetype))
	}
	url, markdown := s.figureLink(s.nameOf(ctx, owner), outID, outLabel)
	return Inlined{ID: outID, Kind: outKind, MimeType: outMime, Label: outLabel, URL: url, Markdown: markdown}, nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
