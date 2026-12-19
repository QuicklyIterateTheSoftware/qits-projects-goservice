package store_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func project(id, slug string) store.InsertProjectParams {
	return store.InsertProjectParams{ID: id, Name: "name " + id, Slug: slug}
}

func putProject(t *testing.T, q *store.Queries, p store.InsertProjectParams) {
	t.Helper()
	if err := q.InsertProject(bg, p); err != nil {
		t.Fatal(err)
	}
}

// A new project reads back as written, by id and by slug, with the
// configuration defaults of a wrapper that declares nothing.
func TestAProjectRoundTrips(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, store.InsertProjectParams{
		ID: "p1", Name: "Qits", Slug: "qits", Description: ptr("the platform"),
		DnsDomain: ptr("qits.example"), DnsType: ptr("A"), DnsValue: ptr("10.0.0.1"), AnnouncedAt: ptr(at(1)),
	})
	p, err := q.GetProject(bg, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Qits" || p.Slug != "qits" || *p.Description != "the platform" || *p.DnsDomain != "qits.example" ||
		*p.DnsType != "A" || *p.DnsValue != "10.0.0.1" || !p.AnnouncedAt.Equal(at(1)) {
		t.Fatalf("%+v", p)
	}
	if !p.SupportsEnvironments || p.FrontDeskLifecycle != "ON_DEMAND" || p.DeliveryEnabled || p.DeliveryEnabledAt != nil ||
		p.DeliveryStartRefined || len(p.DeliveryApproves) != 0 || p.ReleaseFeatureFreeze != nil || p.CausationID != nil ||
		string(p.StandingAgents) != "[]" {
		t.Fatalf("defaults: %+v %s", p, p.StandingAgents)
	}
	bySlug, err := q.GetProjectBySlug(bg, "qits")
	if err != nil || bySlug.ID != "p1" {
		t.Fatal(bySlug, err)
	}
	if _, err := q.GetProject(bg, "nope"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("an unknown id: %v", err)
	}
	if _, err := q.GetProjectBySlug(bg, "nope"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("an unknown slug: %v", err)
	}
}

// A slug names one project; the dns record is all three fields or none,
// of a known type.
func TestProjectRefusals(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p1", "qits"))
	if taken, err := q.ProjectSlugTaken(bg, "qits"); err != nil || !taken {
		t.Fatal(taken, err)
	}
	if taken, err := q.ProjectSlugTaken(bg, "other"); err != nil || taken {
		t.Fatal(taken, err)
	}
	if err := q.InsertProject(bg, project("p2", "qits")); code(err) != uniqueViolation {
		t.Fatalf("a second slug qits: %v", err)
	}
	if err := q.InsertProject(bg, project("p1", "other")); code(err) != uniqueViolation {
		t.Fatalf("a second id p1: %v", err)
	}
	half := project("p3", "half")
	half.DnsDomain = ptr("half.example")
	if err := q.InsertProject(bg, half); code(err) != checkViolation {
		t.Fatalf("half a dns record: %v", err)
	}
	mx := project("p4", "mx")
	mx.DnsDomain, mx.DnsType, mx.DnsValue = ptr("mx.example"), ptr("MX"), ptr("mail")
	if err := q.InsertProject(bg, mx); code(err) != checkViolation {
		t.Fatalf("an MX record: %v", err)
	}
}

// The list is ordered by slug, whatever the order of the writes.
func TestProjectsListBySlug(t *testing.T) {
	q := store.New(testkit.Database(t))
	if got, err := q.ListProjects(bg); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	putProject(t, q, project("a", "zeta"))
	putProject(t, q, project("b", "alpha"))
	putProject(t, q, project("c", "mid"))
	got, err := q.ListProjects(bg)
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, p := range got {
		slugs = append(slugs, p.Slug)
	}
	if !slices.Equal(slugs, []string{"alpha", "mid", "zeta"}) {
		t.Fatal(slugs)
	}
}

// An update changes the name and the description and nothing else; a
// delete reports whether it found the project.
func TestProjectUpdateAndDelete(t *testing.T) {
	q := store.New(testkit.Database(t))
	in := project("p1", "qits")
	in.Description = ptr("old")
	putProject(t, q, in)
	p, err := q.UpdateProject(bg, store.UpdateProjectParams{ID: "p1", Name: "New", Description: nil})
	if err != nil || p.Name != "New" || p.Description != nil || p.Slug != "qits" {
		t.Fatal(p, err)
	}
	if _, err := q.UpdateProject(bg, store.UpdateProjectParams{ID: "nope", Name: "x"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("an unknown project: %v", err)
	}
	if n, err := q.DeleteProject(bg, "p1"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := q.DeleteProject(bg, "p1"); err != nil || n != 0 {
		t.Fatalf("a second delete: %d %v", n, err)
	}
}

// The configuration reconcile writes every field, and only known front
// desk lifecycles.
func TestProjectConfig(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p1", "qits"))
	cfg := store.SetProjectConfigParams{
		ID: "p1", SupportsEnvironments: false, FrontDeskLifecycle: "ALWAYS_ON", DeliveryEnabled: true,
		DeliveryEnabledAt: ptr(at(3)), DeliveryStartRefined: true, DeliveryApproves: []string{"IMPLEMENTED", "VERIFIED"},
		ReleaseFeatureFreeze: ptr(int32(4)), StandingAgents: []byte(`[{"name":"dev","description":"d","surface":"project.agent"}]`),
	}
	if err := q.SetProjectConfig(bg, cfg); err != nil {
		t.Fatal(err)
	}
	p, _ := q.GetProject(bg, "p1")
	if p.SupportsEnvironments || p.FrontDeskLifecycle != "ALWAYS_ON" || !p.DeliveryEnabled || !p.DeliveryEnabledAt.Equal(at(3)) ||
		!p.DeliveryStartRefined || !slices.Equal(p.DeliveryApproves, []string{"IMPLEMENTED", "VERIFIED"}) || *p.ReleaseFeatureFreeze != 4 ||
		string(p.StandingAgents) == "[]" {
		t.Fatalf("%+v %s", p, p.StandingAgents)
	}
	cfg.FrontDeskLifecycle = "SOMETIMES"
	if err := q.SetProjectConfig(bg, cfg); code(err) != checkViolation {
		t.Fatalf("an unknown lifecycle: %v", err)
	}
}

// ProjectSlugs answers the slugs of the asked projects only, and nothing
// for ids it does not know.
func TestProjectSlugs(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("a", "alpha"))
	putProject(t, q, project("b", "beta"))
	putProject(t, q, project("c", "gamma"))
	rows, err := q.ProjectSlugs(bg, []string{"a", "c", "unknown"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.ID] = r.Slug
	}
	if len(got) != 2 || got["a"] != "alpha" || got["c"] != "gamma" {
		t.Fatal(got)
	}
	if rows, err := q.ProjectSlugs(bg, nil); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
