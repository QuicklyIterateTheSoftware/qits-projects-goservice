package work

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// A database that does not answer fails every dossier read and write with
// its error, never with an empty answer.
func TestDossierWithoutADatabase(t *testing.T) {
	cfg, err := pgxpool.ParseConfig(pgtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := Service{D: &app.Deps{DB: pool}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	epic := store.Entity{ID: "e", Archetype: apigen.ArchetypeEpic.String()}
	q := s.q()
	for name, err := range map[string]error{
		"owned":      func() error { _, err := s.owned(gone, "e"); return err }(),
		"pages":      func() error { _, err := s.pages(gone, epic, true); return err }(),
		"pagesMeta":  func() error { _, err := s.pages(gone, epic, false); return err }(),
		"assets":     func() error { _, err := s.assets(gone, epic); return err }(),
		"asset":      func() error { _, err := s.asset(gone, epic, "a"); return err }(),
		"page":       func() error { _, err := page(gone, q, epic, "k"); return err }(),
		"writable":   s.requireWritable(gone, q, epic),
		"syncAssets": syncAssets(gone, q, epic, "p", ""),
		"createPage": func() error { _, err := s.createPage(gone, access.Right{}, epic, "t", nil, nil); return err }(),
		"updatePage": func() error { _, err := s.updatePage(gone, access.Right{}, epic, "k", nil, nil, nil, nil); return err }(),
		"movePage":   func() error { _, err := s.movePage(gone, access.Right{}, epic, "k", 0, nil); return err }(),
		"deletePage": s.deletePage(gone, access.Right{}, epic, "k", nil),
		"inline":     func() error { _, err := s.inline(gone, access.Right{}, epic, "s", "IMAGE"); return err }(),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if (staleWrite{msg: "m"}).Error() != "m" || ownerOf(dossierPageRow{TicketID: ptr("t")}) != "t" {
		t.Fatal("helpers")
	}
}

func ptr[T any](v T) *T { return &v }
