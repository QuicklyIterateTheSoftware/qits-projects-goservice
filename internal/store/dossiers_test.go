package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func dossierPage(id string, epic, ticket *string, slug string, position int32) store.InsertDossierPageParams {
	return store.InsertDossierPageParams{ID: id, EpicID: epic, TicketID: ticket, Slug: slug, Title: slug, Position: position,
		Body: "b", CreatedAt: at(int(position))}
}

func TestDossiers(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("e", 1, 0))
	put(t, q, item("t", 2, 0))
	for _, p := range []store.InsertDossierPageParams{
		dossierPage("p1", ptr("e"), nil, "one", 0), dossierPage("p2", ptr("e"), nil, "two", 1), dossierPage("p3", nil, ptr("t"), "one", 0),
	} {
		if err := q.InsertDossierPage(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDossierPage(bg, dossierPage("p4", ptr("e"), nil, "one", 2)); code(err) != uniqueViolation {
		t.Fatal(err)
	}
	if err := q.InsertDossierPage(bg, dossierPage("p5", ptr("e"), ptr("t"), "five", 2)); code(err) != checkViolation {
		t.Fatal(err)
	}
	if err := q.InsertDossierPage(bg, dossierPage("p6", ptr("nope"), nil, "six", 2)); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierPages(bg, "e"); len(l) != 2 || l[0].ID != "p1" || l[1].Version != 0 {
		t.Fatal(l)
	}
	if p, err := q.GetDossierPageBySlug(bg, store.GetDossierPageBySlugParams{Owner: "t", Slug: "one"}); err != nil || p.ID != "p3" {
		t.Fatal(p, err)
	}
	if n, _ := q.MaxDossierPosition(bg, "e"); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.MaxDossierPosition(bg, "nobody"); n != -1 {
		t.Fatal(n)
	}
	if err := q.SaveDossierPage(bg, store.SaveDossierPageParams{ID: "p1", Title: "T", Body: "B", Position: 5, Version: 3, UpdatedAt: at(9)}); err != nil {
		t.Fatal(err)
	}
	if p, _ := q.GetDossierPage(bg, "p1"); p.Title != "T" || p.Body != "B" || p.Position != 5 || p.Version != 3 || !p.UpdatedAt.Equal(at(9)) {
		t.Fatal(p)
	}
	if err := q.SetDossierPagePosition(bg, store.SetDossierPagePositionParams{ID: "p1", Position: 0}); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteDossierPage(bg, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := q.CloseDossierGapAfter(bg, store.CloseDossierGapAfterParams{Owner: "e", Position: 0}); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierPages(bg, "e"); len(l) != 1 || l[0].Position != 0 {
		t.Fatal(l)
	}

	for _, a := range []store.InsertDossierAssetParams{
		{ID: "b", EpicID: "e", Kind: "IMAGE", MimeType: "image/png", Label: "Z", Bytes: []byte{1}, CreatedAt: at(0)},
		{ID: "a", EpicID: "e", Kind: "DESIGN", MimeType: "text/html", Label: "A", Bytes: []byte("<p>"), CreatedAt: at(0)},
	} {
		if err := q.InsertDossierAsset(bg, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDossierAsset(bg, store.InsertDossierAssetParams{ID: "c", EpicID: "e", Kind: "GIF", Bytes: []byte{}, CreatedAt: at(0)}); code(err) != checkViolation {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierAssets(bg, "e"); len(l) != 2 || l[0].ID != "a" {
		t.Fatal(l)
	}
	if a, _ := q.GetDossierAsset(bg, "b"); len(a.Bytes) != 1 {
		t.Fatal(a)
	}
	if err := q.InsertPageAsset(bg, store.InsertPageAssetParams{PageID: "p2", AssetID: "a"}); err != nil {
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
	if l, _ := q.AssetsHeldByEpic(bg, store.AssetsHeldByEpicParams{EpicID: "e", Ids: []string{"a", "x"}}); len(l) != 1 {
		t.Fatal(l)
	}
	if err := q.DeletePageAsset(bg, store.DeletePageAssetParams{PageID: "p2", AssetID: "a"}); err != nil {
		t.Fatal(err)
	}
	if yes, _ := q.AssetReferenced(bg, "a"); yes {
		t.Fatal("a is not referenced")
	}
	if err := q.DeleteDossierAsset(bg, "a"); err != nil {
		t.Fatal(err)
	}
	// Deleting the epic removes its pages and figures.
	if err := q.DeleteEntity(bg, "e"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDossierAssets(bg, "e"); len(l) != 0 {
		t.Fatal(l)
	}
}
