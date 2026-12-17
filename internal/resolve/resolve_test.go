package resolve_test

import (
	"context"
	"errors"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

var bg = context.Background()

func status(err error) int {
	var he *app.HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

func TestResolve(t *testing.T) {
	q := store.New(testkit.Database(t))
	if err := q.InsertProject(bg, store.InsertProjectParams{ID: "p-1", Name: "Alpha", Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertEntity(bg, store.InsertEntityParams{ID: "e-1", ProjectID: "p-1", Archetype: "EPIC", Number: 7,
		Title: "t", Slug: "t", SlugScope: "p-1", Status: "REPORTED"}); err != nil {
		t.Fatal(err)
	}
	for _, named := range []string{"e-1", " alpha-7 "} {
		if e, err := resolve.Entity(bg, q, named); err != nil || e.ID != "e-1" {
			t.Fatal(named, e, err)
		}
	}
	for _, named := range []string{"", "nope", "beta-7", "alpha-8"} {
		if _, err := resolve.Entity(bg, q, named); status(err) != 404 || err.Error() != "Entity not found: "+named {
			t.Fatal(named, err)
		}
	}
	for _, named := range []string{"alpha", "p-1"} {
		if p, err := resolve.Project(bg, q, named); err != nil || p.ID != "p-1" {
			t.Fatal(named, err)
		}
	}
	if _, err := resolve.Project(bg, q, " "); status(err) != 404 {
		t.Fatal(err)
	}
	if _, err := resolve.Project(bg, q, "gamma"); err.Error() != "Project not found: gamma" {
		t.Fatal(err)
	}
	if resolve.SlugOrID(bg, q, "p-1") != "alpha" || resolve.SlugOrID(bg, q, "p-2") != "p-2" {
		t.Fatal("slug")
	}
	if *resolve.Qualified("alpha", 7) != "alpha-7" || resolve.Qualified("", 7) != nil {
		t.Fatal("qualified")
	}
	gone, cancel := context.WithCancel(bg)
	cancel()
	if _, err := resolve.Entity(gone, q, "e-1"); err == nil || status(err) != 0 {
		t.Fatal(err)
	}
	if _, err := resolve.Project(gone, q, "alpha"); err == nil || status(err) != 0 {
		t.Fatal(err)
	}
}

// An idea is named by its id or its logical id <slug>-i-<n> (qits-3611).
func TestIdeaID(t *testing.T) {
	q := store.New(testkit.Database(t))
	if err := q.InsertProject(bg, store.InsertProjectParams{ID: "p-1", Name: "Alpha", Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertIdea(bg, store.InsertIdeaParams{ID: "i-1", ProjectID: "p-1", Number: 12, Title: "t", Status: "PLANNED"}); err != nil {
		t.Fatal(err)
	}
	for _, named := range []string{"i-1", " alpha-i-12 "} {
		if id, found, err := resolve.IdeaID(bg, q, named); err != nil || !found || id != "i-1" {
			t.Fatal(named, id, found, err)
		}
	}
	for _, named := range []string{"", "nope", "beta-i-12", "alpha-i-13", "alpha-12", "alpha-i-"} {
		if id, found, err := resolve.IdeaID(bg, q, named); err != nil || found {
			t.Fatal(named, id, found, err)
		}
	}
	if s, n, ok := resolve.ParseQualifiedIdea("my-proj-i-3"); !ok || s != "my-proj" || n != 3 {
		t.Fatal(s, n, ok)
	}
	if q := resolve.QualifiedIdea("alpha", 12); q == nil || *q != "alpha-i-12" {
		t.Fatal(q)
	}
	if resolve.QualifiedIdea("", 12) != nil {
		t.Fatal("no slug renders no logical id")
	}
}
