package store_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestCatalogEntries(t *testing.T) {
	q := store.New(testkit.Database(t))
	if _, err := q.GetCatalogEntry(bg, "weather"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	entry := store.UpsertCatalogEntryParams{CatalogKey: "weather", DisplayName: "Weather", Url: "https://w", HeaderName: "Authorization",
		CredentialKey: "env.W", AllowedTools: "a\nb", CreatedAt: at(0)}
	for _, p := range []store.UpsertCatalogEntryParams{entry, {CatalogKey: "maps", DisplayName: "Maps", Url: "https://m", CreatedAt: at(1)}} {
		if err := q.UpsertCatalogEntry(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	entry.DisplayName, entry.UpdatedBy, entry.CreatedAt = "Weather 2", ptr("dev"), at(4)
	if err := q.UpsertCatalogEntry(bg, entry); err != nil {
		t.Fatal(err)
	}
	got, err := q.GetCatalogEntry(bg, "weather")
	if err != nil || got.DisplayName != "Weather 2" || got.AllowedTools != "a\nb" || !got.CreatedAt.Equal(at(0)) || !got.UpdatedAt.Equal(at(4)) {
		t.Fatal(got, err)
	}
	if l, _ := q.ListCatalogEntries(bg); len(l) != 2 || l[0].CatalogKey != "maps" {
		t.Fatal(l)
	}
	if err := q.DeleteCatalogEntry(bg, "maps"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListCatalogEntries(bg); len(l) != 1 {
		t.Fatal(l)
	}
}

func TestCredentials(t *testing.T) {
	q := store.New(testkit.Database(t))
	if _, err := q.GetCredentialValue(bg, "env.A"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	for _, p := range []store.UpsertCredentialParams{
		{CredentialKey: "env.B", Value: "secret-b", UpdatedAt: at(0)},
		{CredentialKey: "env.A", Value: "secret-a", UpdatedAt: at(1), UpdatedBy: ptr("dev")},
		{CredentialKey: "env.B", Value: "secret-b2", UpdatedAt: at(2), UpdatedBy: ptr("ops")},
	} {
		if err := q.UpsertCredential(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := q.GetCredentialValue(bg, "env.B"); err != nil || v != "secret-b2" {
		t.Fatal(v, err)
	}
	l, err := q.ListCredentialInfos(bg)
	if err != nil || len(l) != 2 || l[0].CredentialKey != "env.A" || *l[1].UpdatedBy != "ops" || !l[1].UpdatedAt.Equal(at(2)) {
		t.Fatal(l, err)
	}
	if n, err := q.DeleteCredential(bg, "env.A"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := q.DeleteCredential(bg, "env.A"); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestCapabilities(t *testing.T) {
	q := store.New(testkit.Database(t))
	report := func(id, harness, image string, n int) store.UpsertCapabilityParams {
		return store.UpsertCapabilityParams{ID: id, Harness: harness, ImageVersion: image, Models: "opus", ReportedBy: "d", ReportedAt: at(n)}
	}
	for _, p := range []store.UpsertCapabilityParams{
		report("c1", "CLAUDE", "1", 0), report("c2", "CLAUDE", "2", 3), report("k1", "KIMI", "1", 3),
		// The same harness and image again: the row keeps its id.
		report("c9", "CLAUDE", "1", 5),
	} {
		if err := q.UpsertCapability(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	l, err := q.ListCapabilitiesNewestFirst(bg)
	if err != nil || len(l) != 3 || l[0].ID != "c1" || !l[0].ReportedAt.Equal(at(5)) || l[1].ImageVersion != "2" {
		t.Fatal(l, err)
	}
	// Ties on the arrival go to the higher image version.
	if l[1].ID != "c2" || l[2].ID != "k1" {
		t.Fatal(l)
	}
}
