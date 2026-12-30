package store_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

func attachPage(t *testing.T, q *store.Queries, attID, entityID, slug, body string) {
	t.Helper()
	raw := []byte(body)
	sum := sha256.Sum256(raw)
	if err := q.InsertEntityAttachment(bg, store.InsertEntityAttachmentParams{
		ID: attID, EntityID: entityID, Filename: slug + ".md", MimeType: "text/markdown",
		Size: int32(len(raw)), Sha256: hex.EncodeToString(sum[:]), Bytes: raw, CreatedAt: at(0),
	}); err != nil {
		t.Fatal(err)
	}
}

func dossierPage(id string, epic, ticket *string, slug string, position int32, attID string) store.InsertDossierPageParams {
	return store.InsertDossierPageParams{
		ID: id, EpicID: epic, TicketID: ticket, Slug: slug, Title: slug,
		Position: position, CreatedAt: at(int(position)), AttachmentID: attID,
	}
}

func TestDossiers(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("e", 1, 0))
	put(t, q, item("t", 2, 0))
	attachPage(t, q, "att-p1", "e", "one", "b1")
	attachPage(t, q, "att-p2", "e", "two", "b2")
	attachPage(t, q, "att-p3", "t", "one", "b3")
	attachPage(t, q, "att-p4", "e", "one", "b4")
	attachPage(t, q, "att-p5", "e", "five", "b5")
	for _, p := range []store.InsertDossierPageParams{
		dossierPage("p1", ptr("e"), nil, "one", 0, "att-p1"),
		dossierPage("p2", ptr("e"), nil, "two", 1, "att-p2"),
		dossierPage("p3", nil, ptr("t"), "one", 0, "att-p3"),
	} {
		if err := q.InsertDossierPage(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDossierPage(bg, dossierPage("p4", ptr("e"), nil, "one", 2, "att-p4")); code(err) != uniqueViolation {
		t.Fatal(err)
	}
	if err := q.InsertDossierPage(bg, dossierPage("p5", ptr("e"), ptr("t"), "five", 2, "att-p5")); code(err) != checkViolation {
		t.Fatal(err)
	}
	if err := q.InsertDossierPage(bg, dossierPage("p6", ptr("nope"), nil, "six", 2, "att-p4")); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierPages(bg, "e"); len(l) != 2 || l[0].ID != "p1" || l[0].Body != "b1" || l[0].Size != 2 || l[1].Version != 0 {
		t.Fatal(l)
	}
	if l, _ := q.ListDossierPagesMeta(bg, "e"); len(l) != 2 || l[0].ID != "p1" || l[0].AttachmentID != "att-p1" || l[0].Size != 2 {
		t.Fatal(l)
	}
	if p, err := q.GetDossierPageBySlug(bg, store.GetDossierPageBySlugParams{Owner: "t", Slug: "one"}); err != nil || p.ID != "p3" || p.Body != "b3" {
		t.Fatal(p, err)
	}
	if isPage, err := q.IsDossierPageAttachment(bg, "att-p1"); err != nil || !isPage {
		t.Fatal(isPage, err)
	}
	if isPage, err := q.IsDossierPageAttachment(bg, "att-p4"); err != nil || isPage {
		t.Fatal(isPage, err)
	}
	if n, _ := q.MaxDossierPosition(bg, "e"); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.MaxDossierPosition(bg, "nobody"); n != -1 {
		t.Fatal(n)
	}
	newBody := []byte("Updated body")
	sum := sha256.Sum256(newBody)
	if err := q.UpdateEntityAttachmentContent(bg, store.UpdateEntityAttachmentContentParams{
		ID: "att-p1", Bytes: newBody, Size: int32(len(newBody)), Sha256: hex.EncodeToString(sum[:]),
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.SaveDossierPage(bg, store.SaveDossierPageParams{ID: "p1", Title: "T", Position: 5, Version: 3, UpdatedAt: at(9)}); err != nil {
		t.Fatal(err)
	}
	if p, _ := q.GetDossierPage(bg, "p1"); p.Title != "T" || p.Body != "Updated body" || p.Size != int32(len(newBody)) || p.Position != 5 || p.Version != 3 || !p.UpdatedAt.Equal(at(9)) {
		t.Fatal(p)
	}
	if err := q.SetDossierPagePosition(bg, store.SetDossierPagePositionParams{ID: "p1", Position: 0}); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteDossierPage(bg, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteEntityAttachmentByID(bg, "att-p1"); err != nil {
		t.Fatal(err)
	}
	if err := q.CloseDossierGapAfter(bg, store.CloseDossierGapAfterParams{Owner: "e", Position: 0}); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierPages(bg, "e"); len(l) != 1 || l[0].Position != 0 {
		t.Fatal(l)
	}

	// Figures and regular attachments on entity_attachment.
	for _, a := range []store.InsertDossierFigureAttachmentParams{
		{ID: "b", EntityID: "e", Filename: "Z.png", MimeType: "image/png", Size: 1, Sha256: "00", Bytes: []byte{1}, CreatedAt: at(0), DossierKind: ptr("IMAGE"), DossierLabel: ptr("Z")},
		{ID: "a", EntityID: "e", Filename: "A.html", MimeType: "text/html", Size: 3, Sha256: "01", Bytes: []byte("<p>"), CreatedAt: at(0), DossierKind: ptr("DESIGN"), DossierLabel: ptr("A")},
	} {
		if err := q.InsertDossierFigureAttachment(bg, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDossierFigureAttachment(bg, store.InsertDossierFigureAttachmentParams{
		ID: "c", EntityID: "e", Filename: "c.gif", MimeType: "image/gif", Size: 0, Sha256: "02", Bytes: []byte{}, CreatedAt: at(0), DossierKind: ptr("GIF"), DossierLabel: ptr("C"),
	}); code(err) != checkViolation {
		t.Fatal(err)
	}
	// Regular attachment (dossier_kind IS NULL).
	if err := q.InsertEntityAttachment(bg, store.InsertEntityAttachmentParams{
		ID: "reg", EntityID: "e", Filename: "notes.txt", MimeType: "text/plain", Size: 2, Sha256: "03", Bytes: []byte("hi"), CreatedAt: at(0),
	}); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierAssets(bg, "e"); len(l) != 2 || l[0].ID != "a" {
		t.Fatal(l)
	}
	if a, _ := q.GetEntityAttachmentByID(bg, "b"); len(a.Bytes) != 1 {
		t.Fatal(a)
	}
	if err := q.InsertPageAsset(bg, store.InsertPageAssetParams{PageID: "p2", AttachmentID: "a"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListAssetPages(bg, "a"); len(l) != 1 || l[0] != "p2" {
		t.Fatal(l)
	}
	if l, _ := q.ListPageAssets(bg, "p2"); len(l) != 1 || l[0] != "a" {
		t.Fatal(l)
	}
	if yes, _ := q.AssetReferenced(bg, "a"); !yes {
		t.Fatal("a is referenced")
	}
	// AttachmentsHeldByEntity returns both figures and regular attachments;
	// DossierFiguresHeldByEntity returns only figures (dossier_kind IS NOT NULL).
	if l, _ := q.AttachmentsHeldByEntity(bg, store.AttachmentsHeldByEntityParams{EntityID: "e", Ids: []string{"a", "reg", "x"}}); len(l) != 2 {
		t.Fatal(l)
	}
	if l, _ := q.DossierFiguresHeldByEntity(bg, store.DossierFiguresHeldByEntityParams{EntityID: "e", Ids: []string{"a", "reg", "x"}}); len(l) != 1 || l[0] != "a" {
		t.Fatal(l)
	}
	if err := q.DeletePageAsset(bg, store.DeletePageAssetParams{PageID: "p2", AttachmentID: "a"}); err != nil {
		t.Fatal(err)
	}
	if yes, _ := q.AssetReferenced(bg, "a"); yes {
		t.Fatal("a is not referenced")
	}
	// DeleteDossierAsset deletes figures but refuses to touch regular attachments.
	if err := q.DeleteDossierAsset(bg, "a"); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteDossierAsset(bg, "reg"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetEntityAttachmentByID(bg, "reg"); err != nil {
		t.Fatalf("DeleteDossierAsset must not delete regular attachments: %v", err)
	}
	// Deleting the epic removes its pages and figures.
	if err := q.DeleteEntity(bg, "e"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierAssets(bg, "e"); len(l) != 0 {
		t.Fatal(l)
	}
}

// TestV0041DossierOnAttachmentsMigration verifies that V0041 losslessly migrates
// legacy dossier_page, dossier_asset, and dossier_page_asset rows into
// entity_attachment and dossier_page_attachment with exact counts and SHA-256
// checksums, while leaving legacy tables and dossier_page.body intact.
func TestV0041DossierOnAttachmentsMigration(t *testing.T) {
	pool, err := pgxpool.New(bg, pgtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, e.Name())
		}
	}
	slices.Sort(files)

	// Apply V0001..V0040.
	var v0041 string
	for _, name := range files {
		raw, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "V0041__") {
			v0041 = string(raw)
			break
		}
		if _, err := pool.Exec(bg, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if v0041 == "" {
		t.Fatal("V0041 migration not found")
	}

	// Seed project, epic, ticket, legacy dossier_page, dossier_asset, dossier_page_asset.
	if _, err := pool.Exec(bg, `
		insert into project (id, slug, name) values ('p1', 'alpha', 'Alpha');
		insert into entity (id, project_id, number, archetype, title, slug, slug_scope, status, created_at, updated_at) values
			('e1', 'p1', 1, 'EPIC', 'Epic', 'epic', 'p1', 'REPORTED', now(), now()),
			('t1', 'p1', 2, 'TICKET', 'Ticket', 'ticket', 'p1', 'REPORTED', now(), now());
	`); err != nil {
		t.Fatal(err)
	}
	epicBody := "# Scope\n\nUTF-8 café 🚀\n"
	emptyBody := ""
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}
	htmlBytes := []byte("<html><body><h1>Design</h1></body></html>")

	if _, err := pool.Exec(bg, `
		insert into dossier_page (id, epic_id, ticket_id, slug, title, position, body, version, created_at, updated_at) values
			('dp-epic', 'e1', null, 'scope', 'Scope', 0, $1, 2, now(), now()),
			('dp-ticket', null, 't1', 'empty-notes', 'Empty Notes', 0, $2, 0, now(), now())
	`, epicBody, emptyBody); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, `
		insert into dossier_asset (id, epic_id, kind, mime_type, label, bytes, created_at) values
			('fig-png', 'e1', 'IMAGE', 'image/png', 'Flow / Diagram', $1, now()),
			('fig-html', 'e1', 'DESIGN', 'text/html', '..', $2, now())
	`, pngBytes, htmlBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, `
		insert into dossier_page_asset (page_id, asset_id) values
			('dp-epic', 'fig-png'),
			('dp-epic', 'fig-html')
	`); err != nil {
		t.Fatal(err)
	}

	// Run V0041 in a single transaction (just as Flyway/migrator does).
	tx, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(bg, v0041); err != nil {
		_ = tx.Rollback(bg)
		t.Fatalf("V0041 failed: %v", err)
	}
	if err := tx.Commit(bg); err != nil {
		t.Fatal(err)
	}

	// Verify migrated pages and SHA-256 checksums.
	q := store.New(pool)
	epicPages, err := q.ListDossierPages(bg, "e1")
	if err != nil || len(epicPages) != 1 || epicPages[0].Body != epicBody || epicPages[0].Size != int32(len([]byte(epicBody))) {
		t.Fatalf("migrated epic page: %+v %v", epicPages, err)
	}
	ticketPages, err := q.ListDossierPages(bg, "t1")
	if err != nil || len(ticketPages) != 1 || ticketPages[0].Body != emptyBody || ticketPages[0].Size != 0 {
		t.Fatalf("migrated ticket page: %+v %v", ticketPages, err)
	}
	// Verify backing attachment SHA-256 and filename.
	attEpic, err := q.GetEntityAttachmentByID(bg, epicPages[0].AttachmentID)
	if err != nil {
		t.Fatal(err)
	}
	wantEpicSum := sha256.Sum256([]byte(epicBody))
	if attEpic.Filename != "scope.md" || attEpic.MimeType != "text/markdown" || attEpic.Sha256 != hex.EncodeToString(wantEpicSum[:]) {
		t.Fatalf("unexpected migrated epic attachment: %+v", attEpic)
	}

	// Verify migrated figures kept exact ids, sanitized filenames, and SHA-256.
	figPNG, err := q.GetEntityAttachmentByID(bg, "fig-png")
	if err != nil {
		t.Fatal(err)
	}
	wantPNGSum := sha256.Sum256(pngBytes)
	if figPNG.EntityID != "e1" || figPNG.Filename != "Flow - Diagram.png" || figPNG.Sha256 != hex.EncodeToString(wantPNGSum[:]) ||
		figPNG.DossierKind == nil || *figPNG.DossierKind != "IMAGE" || figPNG.DossierLabel == nil || *figPNG.DossierLabel != "Flow / Diagram" {
		t.Fatalf("unexpected migrated PNG figure: %+v", figPNG)
	}
	figHTML, err := q.GetEntityAttachmentByID(bg, "fig-html")
	if err != nil {
		t.Fatal(err)
	}
	wantHTMLSum := sha256.Sum256(htmlBytes)
	if figHTML.Filename != "figure.html" || figHTML.Sha256 != hex.EncodeToString(wantHTMLSum[:]) ||
		figHTML.DossierKind == nil || *figHTML.DossierKind != "DESIGN" {
		t.Fatalf("unexpected migrated HTML figure: %+v", figHTML)
	}

	// Verify dossier_page_attachment links.
	links, err := q.ListPageAssets(bg, "dp-epic")
	if err != nil || len(links) != 2 {
		t.Fatalf("migrated links: %v %v", links, err)
	}

	// Verify legacy tables and dossier_page.body remain intact.
	var legacyAssets, legacyLinks int
	var legacyBody string
	if err := pool.QueryRow(bg, "select count(*) from dossier_asset").Scan(&legacyAssets); err != nil || legacyAssets != 2 {
		t.Fatalf("legacy dossier_asset count=%d err=%v", legacyAssets, err)
	}
	if err := pool.QueryRow(bg, "select count(*) from dossier_page_asset").Scan(&legacyLinks); err != nil || legacyLinks != 2 {
		t.Fatalf("legacy dossier_page_asset count=%d err=%v", legacyLinks, err)
	}
	if err := pool.QueryRow(bg, "select body from dossier_page where id = 'dp-epic'").Scan(&legacyBody); err != nil || legacyBody != epicBody {
		t.Fatalf("legacy dossier_page.body=%q err=%v", legacyBody, err)
	}
}
