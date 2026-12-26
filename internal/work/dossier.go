package work

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/images"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The dossier of an epic or a ticket (qits-3392): a flat, ordered list of
// Markdown pages (Java WorkDossierController, DossierService), and the
// figures an epic's pages inline (Java WorkDossierAssetController,
// DossierAssetService).

// The shapes of the API, as docs/openapi.yml has them.
type (
	Page    = apigen.DossierPageDto
	Asset   = apigen.WorkDossierAssetEntry
	Inlined = apigen.WorkDossierAssetInlined
)

func pageOf(p store.DossierPage) Page {
	return Page{ID: p.ID, Slug: p.Slug, Title: p.Title, Position: p.Position,
		Body: p.Body, Version: p.Version, CreatedAt: events.Raw(p.CreatedAt), UpdatedAt: events.Raw(p.UpdatedAt)}
}

// pageSnapshot is the page as Jackson writes the Java DossierPage: the
// audit entry's snapshot.
func pageSnapshot(p store.DossierPage) string {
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
func page(ctx context.Context, q *store.Queries, owner store.Entity, key string) (store.DossierPage, error) {
	p, err := q.GetDossierPageBySlug(ctx, store.GetDossierPageBySlugParams{Owner: owner.ID, Slug: key})
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.DossierPage{}, err
	}
	p, err = q.GetDossierPage(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && ownerOf(p) != owner.ID) {
		return store.DossierPage{}, app.Errorf(http.StatusNotFound, "Dossier page not found: %s", key)
	}
	return p, err
}

func ownerOf(p store.DossierPage) string {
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

func (s Service) pages(ctx context.Context, owner store.Entity) ([]Page, error) {
	rows, err := s.q().ListDossierPages(ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Page, len(rows))
	for i, r := range rows {
		out[i] = pageOf(r)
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

// createPage is Java DossierService.create: the page, appended.
func (s Service) createPage(ctx context.Context, right access.Right, owner store.Entity, title string, body *string, by *string) (store.DossierPage, error) {
	var out store.DossierPage
	err := s.dossierWrite(ctx, right, owner, func(q *store.Queries) error {
		if err := s.requireWritable(ctx, q, owner); err != nil {
			return err
		}
		last, err := q.MaxDossierPosition(ctx, owner.ID)
		if err != nil {
			return err
		}
		now := s.D.Clock()
		id := newID()
		epic, ticket := ownerKeys(owner)
		out = store.DossierPage{ID: id, EpicID: epic, TicketID: ticket,
			Title: title, Position: last + 1, Body: deref(body), CreatedAt: now, UpdatedAt: now}
		key := ticketPageSlugKey
		if epic != nil {
			key = epicPageSlugKey
		}
		taken := func(q *store.Queries) ([]string, error) {
			existing, err := q.ListDossierPages(ctx, owner.ID)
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
				return q.InsertDossierPage(ctx, store.InsertDossierPageParams{ID: id, EpicID: epic, TicketID: ticket, Slug: slug,
					Title: title, Position: out.Position, Body: out.Body, CreatedAt: now})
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

// updatePage is Java DossierService.update: the version bumps on every
// write, the slug never moves.
func (s Service) updatePage(ctx context.Context, right access.Right, owner store.Entity, key string, title, body *string, version *int64, by *string) (store.DossierPage, error) {
	var out store.DossierPage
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
			p.Body = *body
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

func savePage(ctx context.Context, q *store.Queries, p store.DossierPage) error {
	return q.SaveDossierPage(ctx, store.SaveDossierPageParams{ID: p.ID, Title: p.Title, Body: p.Body, Position: p.Position,
		Version: p.Version, UpdatedAt: p.UpdatedAt})
}

// movePage is Java DossierService.move: the page to position, at most the
// last; the pages between shift by one. Only a page that moves takes a new
// version; the move is audited either way.
func (s Service) movePage(ctx context.Context, right access.Right, owner store.Entity, key string, position int64, by *string) (store.DossierPage, error) {
	var out store.DossierPage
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
		siblings, err := q.ListDossierPages(ctx, owner.ID)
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

// deletePage is Java DossierService.delete: the page goes, with the
// figures only it referenced, and the pages below it close the gap.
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
		if err := q.CloseDossierGapAfter(ctx, store.CloseDossierGapAfterParams{Owner: owner.ID, Position: p.Position}); err != nil {
			return err
		}
		return audit(ctx, q, s.D.Clock(), "DOSSIER_PAGE", p.ID, owner.ID, "DELETE", by, pageSnapshot(p))
	})
}

// --- figures ---

// figureReference is a figure's content URL in a page body, with or without
// a scheme and host in front: the old address /epics/{epicId}/..., which no
// route serves, or the route's own (qits-5256). Stored pages keep the old
// one, so both are read for good.
var figureReference = regexp.MustCompile(`/(epics|projects/api/work)/([A-Za-z0-9._~-]+)/dossier-assets/([A-Za-z0-9._~-]+)/content`)

// figuresNamed are the ids of the figures body names, each once. The old
// address counts only under the owner's id. In the route's address the item
// is not compared: whose figure it is, is for the caller to ask of the store.
func figuresNamed(owner store.Entity, body string) []string {
	var named []string
	for _, m := range figureReference.FindAllStringSubmatch(body, -1) {
		if m[1] == "epics" && m[2] != owner.ID {
			continue
		}
		if !slices.Contains(named, m[3]) {
			named = append(named, m[3])
		}
	}
	return named
}

// figureLink is where the figure's bytes are served, and the Markdown line that
// renders it. The address is the content route on this service's public origin,
// so that an agent needs nothing but the page (qits-5256). item is nameOf the
// epic: its qualified id, or its id while the project's slug cannot be read.
// The route takes both, and neither changes.
func (s Service) figureLink(item string, a store.DossierAsset) (url, markdown string) {
	url = s.D.Config.PublicURL + "/projects/api/work/" + item + "/dossier-assets/" + a.ID + "/content"
	return url, images.Markdown(&a.Label, url)
}

// syncAssets keeps an epic page's references to the figures its body names
// (Java DossierAssetService.syncReferences); a figure no page references
// any more is deleted. A ticket's pages reference no figure. It runs under
// dossierWrite's lock.
func syncAssets(ctx context.Context, q *store.Queries, owner store.Entity, pageID, body string) error {
	if owner.Archetype != apigen.ArchetypeEpic.String() {
		return nil
	}
	named := figuresNamed(owner, body)
	// Only the owner's own figures: another epic's figure named under this
	// epic's URL is no reference, and a stale cross-epic row is dropped below.
	if len(named) > 0 {
		own, err := q.AssetsHeldByEpic(ctx, store.AssetsHeldByEpicParams{EpicID: owner.ID, Ids: named})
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
		if err := q.InsertPageAsset(ctx, store.InsertPageAssetParams{PageID: pageID, AssetID: id}); err != nil {
			return err
		}
	}
	for _, id := range before {
		if slices.Contains(named, id) {
			continue
		}
		if err := q.DeletePageAsset(ctx, store.DeletePageAssetParams{PageID: pageID, AssetID: id}); err != nil {
			return err
		}
	}
	held, err := q.AssetsHeldByEpic(ctx, store.AssetsHeldByEpicParams{EpicID: owner.ID, Ids: before})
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
		if err := q.InsertPageAsset(ctx, store.InsertPageAssetParams{PageID: p.ID, AssetID: assetID}); err != nil {
			return false, err
		}
		named = true
	}
	return named, nil
}

// figureEpic is the epic raw names: only an epic's dossier inlines figures.
func (s Service) figureEpic(ctx context.Context, raw string) (store.Entity, error) {
	e, err := s.resolve(ctx, raw)
	if err != nil {
		return store.Entity{}, err
	}
	if e.Archetype != apigen.ArchetypeEpic.String() {
		return store.Entity{}, app.Errorf(http.StatusNotFound, "A %s's dossier inlines no figures: %s", strings.ToLower(lifecycle.Noun(e.Archetype)), raw)
	}
	return e, nil
}

func (s Service) assets(ctx context.Context, epic store.Entity) ([]Asset, error) {
	q := s.q()
	rows, err := q.ListDossierAssets(ctx, epic.ID)
	if err != nil {
		return nil, err
	}
	item := s.nameOf(ctx, epic)
	out := make([]Asset, len(rows))
	for i, a := range rows {
		pages, err := q.ListAssetPages(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		if pages == nil {
			pages = []string{}
		}
		url, markdown := s.figureLink(item, a)
		out[i] = Asset{ID: a.ID, Kind: a.Kind, MimeType: a.MimeType, Label: a.Label, URL: url,
			Markdown: markdown, PageIds: pages, CreatedAt: events.Raw(a.CreatedAt)}
	}
	return out, nil
}

// asset is the epic's figure; another epic's is absent here, not forbidden.
func (s Service) asset(ctx context.Context, epic store.Entity, id string) (store.DossierAsset, error) {
	a, err := s.q().GetDossierAsset(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && a.EpicID != epic.ID) {
		return store.DossierAsset{}, app.Errorf(http.StatusNotFound, "No such figure: %s", id)
	}
	return a, err
}

// inline is Java DossierFigures.inline: the room's sketch or design copied
// into the epic's dossier, keyed by its source id. An existing copy is
// answered as it is.
func (s Service) inline(ctx context.Context, right access.Right, epic store.Entity, sourceID, kind string) (Inlined, error) {
	kind = strings.ToUpper(kind)
	if kind != "IMAGE" && kind != "DESIGN" {
		return Inlined{}, badRequest("A figure is either an IMAGE (from the Sketch tab) or a DESIGN.")
	}
	f, err := s.D.Sources().Figure(ctx, epic.ID, sourceID, kind)
	if err != nil {
		return Inlined{}, err
	}
	var a store.DossierAsset
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		existing, err := q.GetDossierAsset(ctx, f.ID)
		switch {
		case err == nil && existing.EpicID != epic.ID:
			return app.Errorf(http.StatusNotFound, "No such figure: %s", f.ID)
		case err == nil:
			a = existing
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		label := f.Label
		if strings.TrimSpace(label) == "" {
			label = "Figure"
		}
		a = store.DossierAsset{ID: f.ID, EpicID: epic.ID, Kind: kind, MimeType: f.MimeType, Label: label, Bytes: f.Bytes,
			CreatedAt: s.D.Clock()}
		return q.InsertDossierAsset(ctx, store.InsertDossierAssetParams{ID: a.ID, EpicID: a.EpicID, Kind: a.Kind,
			MimeType: a.MimeType, Label: a.Label, Bytes: a.Bytes, CreatedAt: a.CreatedAt})
	})
	if err != nil {
		return Inlined{}, err
	}
	url, markdown := s.figureLink(s.nameOf(ctx, epic), a)
	return Inlined{ID: a.ID, Kind: a.Kind, MimeType: a.MimeType, Label: a.Label, URL: url, Markdown: markdown}, nil
}

// sandboxCSP is the policy a figure is served under (Java
// DossierAssetContent.SANDBOX_CSP).
const sandboxCSP = imagetype.SandboxCSP

// serveAsset writes a figure's bytes with its type and the sandbox headers.
func serveAsset(w http.ResponseWriter, a store.DossierAsset) {
	h := w.Header()
	h.Set("Content-Type", a.MimeType)
	h.Set("Content-Security-Policy", sandboxCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(a.Bytes)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
