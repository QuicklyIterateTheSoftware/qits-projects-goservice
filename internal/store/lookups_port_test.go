package store_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// A credential is named by the catalog entries that carry its key, in key
// order; one no entry names is named by none (the delete refusal of Java
// AgentSurfaceDefaults' credential door reads this).
func TestCatalogKeysNamingACredential(t *testing.T) {
	q := store.New(testkit.Database(t))
	for _, p := range []store.UpsertCatalogEntryParams{
		{CatalogKey: "weather", DisplayName: "Weather", Url: "https://w", CredentialKey: "env.W", CreatedAt: at(0)},
		{CatalogKey: "alerts", DisplayName: "Alerts", Url: "https://a", CredentialKey: "env.W", CreatedAt: at(1)},
		{CatalogKey: "maps", DisplayName: "Maps", Url: "https://m", CredentialKey: "env.M", CreatedAt: at(2)},
		{CatalogKey: "open", DisplayName: "Open", Url: "https://o", CreatedAt: at(3)},
	} {
		if err := q.UpsertCatalogEntry(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	for key, want := range map[string][]string{"env.W": {"alerts", "weather"}, "env.M": {"maps"}, "env.X": nil} {
		got, err := q.ListCatalogKeysNamingCredential(bg, key)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v %v", key, got, err)
		}
	}
}

// The newest line of a source for an item whose cause matches, admitted for
// an event older than the cut, in any window; none is ErrNoRows.
func TestLatestDeskTriggerLineOfItem(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	w := "00000000-0000-4000-8000-000000000001"
	if _, err := q.OpenDeskTriggerWindow(bg, store.OpenDeskTriggerWindowParams{ID: w, ProjectID: "p", OpenedAt: at(0), ClosesAt: at(60)}); err != nil {
		t.Fatal(err)
	}
	for i, l := range []struct {
		source, item, cause string
		occurred            int
	}{
		{"s", "a", "ready:1", 10},
		{"s", "a", "ready:2", 20},
		{"s", "a", "blocked", 25},
		{"s", "b", "ready:3", 30},
		{"o", "a", "ready:4", 40},
		{"s", "a", "ready:5", 50},
	} {
		id := "00000000-0000-4000-8000-0000000000e" + string(rune('0'+i))
		if n, err := q.AdmitDeskTriggerEvent(bg, store.AdmitDeskTriggerEventParams{ID: id, WindowID: w, Source: l.source,
			ItemRef: l.item, ItemID: ptr(l.item), Cause: ptr(l.cause), EventID: id, OccurredAt: at(l.occurred),
			AdmittedAt: at(l.occurred + 1)}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	latest := func(source, item, cause string, before int) (string, error) {
		l, err := q.LatestDeskTriggerLineOfItem(bg, store.LatestDeskTriggerLineOfItemParams{Source: source, ItemID: ptr(item),
			Cause: ptr(cause), Before: at(before)})
		if err != nil {
			return "", err
		}
		return *l.Cause, nil
	}
	for _, c := range []struct {
		source, item, cause string
		before              int
		want                string
	}{
		{"s", "a", "ready:%", 45, "ready:2"},
		{"s", "a", "ready:%", 59, "ready:5"},
		{"s", "a", "%", 30, "blocked"},
		{"s", "b", "ready:%", 59, "ready:3"},
		{"o", "a", "ready:%", 59, "ready:4"},
	} {
		if got, err := latest(c.source, c.item, c.cause, c.before); err != nil || got != c.want {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
	for _, c := range [][2]string{{"s", "a"}, {"s", "c"}, {"x", "a"}} {
		if _, err := latest(c[0], c[1], "ready:%", 10); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("%v: %v", c, err)
		}
	}
	gone, cancel := context.WithCancel(bg)
	cancel()
	if _, err := q.LatestDeskTriggerLineOfItem(gone, store.LatestDeskTriggerLineOfItemParams{Source: "s"}); err == nil || errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

// The agent configuration and dispatch reads fail on a database that does
// not answer, never with an empty answer.
func TestAgentConfigurationAndDispatchReadsWithoutADatabase(t *testing.T) {
	q := store.New(testkit.Database(t))
	gone, cancel := context.WithCancel(bg)
	cancel()
	one := func(_ any, err error) error { return err }
	calls := map[string]func() error{
		"DeleteCredential":                func() error { return one(q.DeleteCredential(gone, "k")) },
		"ListCapabilitiesNewestFirst":     func() error { return one(q.ListCapabilitiesNewestFirst(gone)) },
		"ListCatalogEntries":              func() error { return one(q.ListCatalogEntries(gone)) },
		"ListCatalogKeyAttachments":       func() error { return one(q.ListCatalogKeyAttachments(gone, "k")) },
		"ListCatalogKeysNamingCredential": func() error { return one(q.ListCatalogKeysNamingCredential(gone, "k")) },
		"ListCredentialInfos":             func() error { return one(q.ListCredentialInfos(gone)) },
		"ListExternalAttachments":         func() error { return one(q.ListExternalAttachments(gone)) },
		"ListMcpAttachments":              func() error { return one(q.ListMcpAttachments(gone)) },
		"ListSurfaceConfigurations":       func() error { return one(q.ListSurfaceConfigurations(gone)) },
		"ListSurfaceExternalAttachments":  func() error { return one(q.ListSurfaceExternalAttachments(gone, "s")) },
		"ListSurfaceMcpAttachments":       func() error { return one(q.ListSurfaceMcpAttachments(gone, "s")) },
		"ListSurfaceRevisions":            func() error { return one(q.ListSurfaceRevisions(gone, "s")) },
		"ListAgentWaitingBetween": func() error {
			return one(q.ListAgentWaitingBetween(gone, store.ListAgentWaitingBetweenParams{}))
		},
		"ListPreApprovedAtRefinedWithNeeds": func() error { return one(q.ListPreApprovedAtRefinedWithNeeds(gone)) },
		"ListVerifiedToReconcile":           func() error { return one(q.ListVerifiedToReconcile(gone, "x")) },
	}
	for name, call := range calls {
		if err := call(); err == nil || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every list outside the work tables that the database stops while it runs
// (a lock wait that times out) is an error, never a short answer: the
// counterpart of TestAListTheDatabaseStopsIsAnError for the ideas, pitches,
// dossiers, refinements, desks, desk triggers and agent configuration.
func TestTheOtherListsTheDatabaseStopsAreErrors(t *testing.T) {
	pool := testkit.Database(t)
	conn, err := pool.Acquire(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	q := store.New(conn)
	one := func(_ any, err error) error { return err }
	ids := []string{"00000000-0000-4000-8000-000000000001"}
	s := ptr(ids[0])
	lists := map[string]func() error{
		"DeleteNamedAgents":     func() error { return one(q.DeleteNamedAgents(bg, "p")) },
		"ListDeskTriggerEvents": func() error { return one(q.ListDeskTriggerEvents(bg, ids)) },
		"ListDeskTriggerWindows": func() error {
			return one(q.ListDeskTriggerWindows(bg, store.ListDeskTriggerWindowsParams{ProjectID: "p", Limit: 5}))
		},
		"ListFrontDeskTokenIDs":          func() error { return one(q.ListFrontDeskTokenIDs(bg)) },
		"ListFrontDesks":                 func() error { return one(q.ListFrontDesks(bg)) },
		"ListFrontDesksWithLease":        func() error { return one(q.ListFrontDesksWithLease(bg)) },
		"ListNamedAgentTokenIDs":         func() error { return one(q.ListNamedAgentTokenIDs(bg)) },
		"ListNamedAgents":                func() error { return one(q.ListNamedAgents(bg, "p")) },
		"ListProjectsWithPendingPrompts": func() error { return one(q.ListProjectsWithPendingPrompts(bg)) },

		"ListDueDeskTriggerWindowIDs":         func() error { return one(q.ListDueDeskTriggerWindowIDs(bg, at(0))) },
		"ListLiveDeskTriggerLines":            func() error { return one(q.ListLiveDeskTriggerLines(bg, "00000000-0000-4000-8000-000000000001")) },
		"ListOpenDeskTriggerWindowIDs":        func() error { return one(q.ListOpenDeskTriggerWindowIDs(bg)) },
		"ListOwedDeskTriggerWindows":          func() error { return one(q.ListOwedDeskTriggerWindows(bg)) },
		"ListUnconfirmedDeskTriggerWindowIDs": func() error { return one(q.ListUnconfirmedDeskTriggerWindowIDs(bg)) },

		"AssetsHeldByEpic":  func() error { return one(q.AssetsHeldByEpic(bg, store.AssetsHeldByEpicParams{EpicID: "e", Ids: ids})) },
		"ListAssetPages":    func() error { return one(q.ListAssetPages(bg, ids[0])) },
		"ListDossierAssets": func() error { return one(q.ListDossierAssets(bg, "e")) },
		"ListDossierPages":  func() error { return one(q.ListDossierPages(bg, "e")) },
		"ListPageAssets":    func() error { return one(q.ListPageAssets(bg, ids[0])) },

		"ListIdeaIDs":        func() error { return one(q.ListIdeaIDs(bg)) },
		"ListIdeaNumbers":    func() error { return one(q.ListIdeaNumbers(bg, ids)) },
		"ListIdeasEnabledBy": func() error { return one(q.ListIdeasEnabledBy(bg, s)) },
		"ListInspiredBy":     func() error { return one(q.ListInspiredBy(bg, s)) },
		"ListProjectIdeas":   func() error { return one(q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectID: "p"})) },
		"StatusesInspiredBy": func() error { return one(q.StatusesInspiredBy(bg, s)) },

		"LatestPitchVersions":   func() error { return one(q.LatestPitchVersions(bg, ids)) },
		"ListPitchVersionInfos": func() error { return one(q.ListPitchVersionInfos(bg, ids[0])) },
		"SearchPitches":         func() error { return one(q.SearchPitches(bg, store.SearchPitchesParams{ProjectID: "p"})) },

		"ListDesigns":                 func() error { return one(q.ListDesigns(bg, 1)) },
		"ListProjectRefinements":      func() error { return one(q.ListProjectRefinements(bg, "p")) },
		"ListPromptAttachments":       func() error { return one(q.ListPromptAttachments(bg, 1)) },
		"ListRefinementTokenIDs":      func() error { return one(q.ListRefinementTokenIDs(bg)) },
		"ListRefinements":             func() error { return one(q.ListRefinements(bg)) },
		"ListRefinementsWithoutToken": func() error { return one(q.ListRefinementsWithoutToken(bg)) },

		"ListCapabilitiesNewestFirst":     func() error { return one(q.ListCapabilitiesNewestFirst(bg)) },
		"ListCatalogEntries":              func() error { return one(q.ListCatalogEntries(bg)) },
		"ListCatalogKeyAttachments":       func() error { return one(q.ListCatalogKeyAttachments(bg, "k")) },
		"ListCatalogKeysNamingCredential": func() error { return one(q.ListCatalogKeysNamingCredential(bg, "k")) },
		"ListCredentialInfos":             func() error { return one(q.ListCredentialInfos(bg)) },
		"ListExternalAttachments":         func() error { return one(q.ListExternalAttachments(bg)) },
		"ListMcpAttachments":              func() error { return one(q.ListMcpAttachments(bg)) },
		"ListSurfaceConfigurations":       func() error { return one(q.ListSurfaceConfigurations(bg)) },
		"ListSurfaceExternalAttachments":  func() error { return one(q.ListSurfaceExternalAttachments(bg, "s")) },
		"ListSurfaceMcpAttachments":       func() error { return one(q.ListSurfaceMcpAttachments(bg, "s")) },
		"ListSurfaceRevisions":            func() error { return one(q.ListSurfaceRevisions(bg, "s")) },

		"ListAgentWaitingBetween": func() error {
			return one(q.ListAgentWaitingBetween(bg, store.ListAgentWaitingBetweenParams{After: ptr(at(0)), UpTo: ptr(at(1))}))
		},
		"ListPreApprovedAtRefinedWithNeeds": func() error { return one(q.ListPreApprovedAtRefinedWithNeeds(bg)) },
		"ListVerifiedToReconcile":           func() error { return one(q.ListVerifiedToReconcile(bg, "x")) },
	}
	// Each list runs once first, so its statement is prepared and the lock
	// stops it while it runs, not while it is prepared.
	for name, list := range lists {
		if err := list(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := conn.Exec(bg, "set lock_timeout = '100ms'"); err != nil {
		t.Fatal(err)
	}
	locker, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = locker.Rollback(bg) }()
	if _, err := locker.Exec(bg, "lock table entity, work_need, idea, pitch, pitch_version, dossier_page, dossier_asset, "+
		"dossier_page_asset, refinement, refinement_design, refinement_prompt_attachment, front_desk, named_agent, "+
		"desk_trigger_window, desk_trigger_event, agent_harness_capability, agent_mcp_catalog_entry, "+
		"agent_mcp_credential, agent_surface_configuration, agent_surface_configuration_revision, "+
		"agent_surface_mcp_attachment, agent_surface_external_mcp_attachment in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	for name, list := range lists {
		if err := list(); code(err) != "55P03" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
