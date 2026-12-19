package store_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func surfaceRow(key, prompt string, n int) store.UpsertSurfaceConfigurationParams {
	return store.UpsertSurfaceConfigurationParams{SurfaceKey: key, Harness: "CLAUDE", PermissionMode: "SKIP_PERMISSIONS",
		RemoteControl: true, ActivityTracking: true, SystemPrompt: prompt, DisabledPlugins: []string{}, CreatedAt: at(n)}
}

func TestSurfaceConfigurations(t *testing.T) {
	q := store.New(testkit.Database(t))
	if _, err := q.GetSurfaceConfiguration(bg, "project.work"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	for _, p := range []store.UpsertSurfaceConfigurationParams{surfaceRow("project.work", "a", 0), surfaceRow("epic.chat", "b", 1)} {
		if err := q.UpsertSurfaceConfiguration(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	// A second write keeps created_at and replaces the rest.
	again := surfaceRow("project.work", "c", 5)
	again.UpdatedBy = ptr("dev")
	again.Model = "opus"
	again.DisabledPlugins = []string{"a", "b"}
	if err := q.UpsertSurfaceConfiguration(bg, again); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetSurfaceConfiguration(bg, "project.work")
	if err != nil || row.SystemPrompt != "c" || row.Model != "opus" || *row.UpdatedBy != "dev" ||
		len(row.DisabledPlugins) != 2 || row.DisabledPlugins[0] != "a" || row.DisabledPlugins[1] != "b" ||
		!row.CreatedAt.Equal(at(0)) || !row.UpdatedAt.Equal(at(5)) {
		t.Fatal(row, err)
	}
	if l, _ := q.ListSurfaceConfigurations(bg); len(l) != 2 || l[0].SurfaceKey != "epic.chat" {
		t.Fatal(l)
	}
	bad := surfaceRow("x", "", 0)
	bad.Harness = "GPT"
	if err := q.UpsertSurfaceConfiguration(bg, bad); code(err) != checkViolation {
		t.Fatal("an unknown harness is refused", err)
	}
	bad = surfaceRow("x", "", 0)
	bad.PermissionMode = "ASK"
	if err := q.UpsertSurfaceConfiguration(bg, bad); code(err) != checkViolation {
		t.Fatal("an unknown permission mode is refused", err)
	}
}

func TestMcpAttachments(t *testing.T) {
	q := store.New(testkit.Database(t))
	attach := store.InsertMcpAttachmentParams{ID: "a1", SurfaceKey: "project.work", ServerKey: "qits", Position: 1, ReadOnly: true, AllowedTools: "x"}
	if err := q.InsertMcpAttachment(bg, attach); code(err) != foreignKeyViolation {
		t.Fatal("an attachment needs its surface", err)
	}
	for i, k := range []string{"project.work", "epic.chat"} {
		if err := q.UpsertSurfaceConfiguration(bg, surfaceRow(k, "", i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []store.InsertMcpAttachmentParams{
		attach,
		{ID: "a0", SurfaceKey: "project.work", ServerKey: "other", Position: 0, NarrowProject: true},
		{ID: "a2", SurfaceKey: "epic.chat", ServerKey: "qits", Position: 0},
	} {
		if err := q.InsertMcpAttachment(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	twice := attach
	twice.ID = "a3"
	if err := q.InsertMcpAttachment(bg, twice); code(err) != uniqueViolation {
		t.Fatal("a server is attached once per surface", err)
	}
	if l, _ := q.ListSurfaceMcpAttachments(bg, "project.work"); len(l) != 2 || l[0].ID != "a0" || !l[0].NarrowProject || l[1].AllowedTools != "x" || !l[1].ReadOnly {
		t.Fatal(l)
	}
	if l, _ := q.ListMcpAttachments(bg); len(l) != 3 || l[0].SurfaceKey != "epic.chat" || l[1].ID != "a0" {
		t.Fatal(l)
	}
	if err := q.DeleteSurfaceMcpAttachments(bg, "project.work"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListMcpAttachments(bg); len(l) != 1 {
		t.Fatal(l)
	}
}

func TestExternalAttachments(t *testing.T) {
	q := store.New(testkit.Database(t))
	for i, k := range []string{"project.work", "epic.chat"} {
		if err := q.UpsertSurfaceConfiguration(bg, surfaceRow(k, "", i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []store.InsertExternalAttachmentParams{
		{ID: "e1", SurfaceKey: "project.work", CatalogKey: "weather", Position: 1},
		{ID: "e0", SurfaceKey: "project.work", CatalogKey: "maps", Position: 0},
		{ID: "e2", SurfaceKey: "epic.chat", CatalogKey: "weather", Position: 0},
	} {
		if err := q.InsertExternalAttachment(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertExternalAttachment(bg, store.InsertExternalAttachmentParams{ID: "e3", SurfaceKey: "epic.chat", CatalogKey: "weather"}); code(err) != uniqueViolation {
		t.Fatal("an entry is attached once per surface", err)
	}
	if l, _ := q.ListSurfaceExternalAttachments(bg, "project.work"); len(l) != 2 || l[0].CatalogKey != "maps" {
		t.Fatal(l)
	}
	if l, _ := q.ListExternalAttachments(bg); len(l) != 3 || l[0].SurfaceKey != "epic.chat" {
		t.Fatal(l)
	}
	if l, _ := q.ListCatalogKeyAttachments(bg, "weather"); len(l) != 2 || l[0].SurfaceKey != "epic.chat" || l[1].SurfaceKey != "project.work" {
		t.Fatal(l)
	}
	if err := q.DeleteSurfaceExternalAttachments(bg, "project.work"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListExternalAttachments(bg); len(l) != 1 || l[0].ID != "e2" {
		t.Fatal(l)
	}
}

func TestSurfaceRevisions(t *testing.T) {
	q := store.New(testkit.Database(t))
	if _, err := q.LatestSurfaceChange(bg); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("no revision, no change", err)
	}
	// No foreign key: a surface without a row keeps its trail.
	for _, p := range []store.InsertSurfaceRevisionParams{
		{ID: "r1", SurfaceKey: "project.work", ChangedAt: at(1), Snapshot: "{}"},
		{ID: "r2", SurfaceKey: "project.work", ChangedBy: ptr("dev"), ChangedAt: at(2), Snapshot: "{}"},
		{ID: "r3", SurfaceKey: "project.work", ChangedAt: at(2), Snapshot: "{}"},
		{ID: "r4", SurfaceKey: "epic.chat", ChangedAt: at(9), Snapshot: "{}"},
	} {
		if err := q.InsertSurfaceRevision(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	// The guide's own keys do not count.
	if err := q.InsertSurfaceRevision(bg, store.InsertSurfaceRevisionParams{ID: "r5", SurfaceKey: "guide.desk", ChangedAt: at(20),
		Snapshot: "{}"}); err != nil {
		t.Fatal(err)
	}
	if latest, err := q.LatestSurfaceChange(bg); err != nil || !latest.Equal(at(9)) {
		t.Fatal(latest, err)
	}
	l, err := q.ListSurfaceRevisions(bg, "project.work")
	if err != nil || len(l) != 3 || l[0].ID != "r3" || l[1].ID != "r2" || *l[1].ChangedBy != "dev" || l[2].ChangedBy != nil {
		t.Fatal(l, err)
	}
}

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
