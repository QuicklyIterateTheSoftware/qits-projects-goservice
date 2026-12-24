package resolve_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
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
	// A name that is not one project's: the slugs tell which there are. An id
	// and a slug win over a name.
	for id, name := range map[string]string{"p-2": "Twin", "p-3": "Twin", "p-4": "alpha", "p-5": "Only one"} {
		if err := q.InsertProject(bg, store.InsertProjectParams{ID: id, Name: name, Slug: "s-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := resolve.Project(bg, q, " Only one "); err != nil || p.ID != "p-5" {
		t.Fatal(p, err)
	}
	if p, err := resolve.Project(bg, q, "alpha"); err != nil || p.ID != "p-1" {
		t.Fatal(p, err)
	}
	if _, err := resolve.Project(bg, q, "Twin"); status(err) != 409 || err.Error() != "'Twin' names more than one project: s-p-2, s-p-3. Use the slug." {
		t.Fatal(err)
	}
	if _, err := resolve.Project(bg, q, " "); status(err) != 404 {
		t.Fatal(err)
	}
	if _, err := resolve.Project(bg, q, "gamma"); err.Error() != "Project not found: gamma" {
		t.Fatal(err)
	}
	if resolve.SlugOrID(bg, q, "p-1") != "alpha" || resolve.SlugOrID(bg, q, "p-9") != "p-9" {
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
	for named, want := range map[string]string{"p-1": "p-1", "alpha": "p-1", "Alpha": "Alpha", "gone": "gone", "a b": "a b", "": ""} {
		if id, err := resolve.ProjectID(bg, q, named); err != nil || id != want {
			t.Fatal(named, id, err)
		}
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

func TestRepository(t *testing.T) {
	name, blank := "alpha-service", "r-1"
	gh := &testkit.Githost{Repos: []githost.Repository{{ID: "r-2", ProjectSlug: "alpha", Name: &blank},
		{ID: "r-1", ProjectSlug: "alpha", Name: &name}, {ID: "r-3", ProjectSlug: "beta"}}}
	for _, named := range []string{"r-1", " alpha-service "} {
		if r, err := resolve.Repository(bg, gh, "alpha", named); err != nil || r.ID != "r-1" {
			t.Fatal(named, r, err)
		}
	}
	if _, err := resolve.Repository(bg, gh, "alpha", "r-3"); status(err) != 404 || err.Error() != "The project has no repository r-3." {
		t.Fatal(err)
	}
	gh.Err = errors.New("down")
	if _, err := resolve.Repository(bg, gh, "alpha", "r-1"); !errors.Is(err, gh.Err) {
		t.Fatal(err)
	}
}

// What cannot be a name is a 404 without a read: the canceled context would
// fail any query, and the githost is never asked.
func TestWhatCannotBeAName(t *testing.T) {
	q := store.New(testkit.Database(t))
	gone, cancel := context.WithCancel(bg)
	cancel()
	gh := &testkit.Githost{}
	for _, raw := range []string{"", ".", "..", "../p-1", "a/b", "a%2Fb", "a?b", "a#b", "a\x00b", "a\nb", "\xff", "-a", "é", strings.Repeat("a", 256)} {
		if _, err := resolve.Entity(gone, q, raw); status(err) != 404 {
			t.Errorf("item %q: %v", raw, err)
		}
		if _, found, err := resolve.IdeaID(gone, q, raw); found || err != nil {
			t.Errorf("idea %q: %v", raw, err)
		}
		if _, err := resolve.Repository(bg, gh, "alpha", raw); status(err) != 404 {
			t.Errorf("repository %q: %v", raw, err)
		}
		if _, err := resolve.Repository(bg, gh, raw, "r-1"); status(err) != 404 {
			t.Errorf("repositories of %q: %v", raw, err)
		}
	}
	if len(gh.Asked) != 0 {
		t.Error("asked the githost", gh.Asked)
	}
	// A project's name is free text, on one line.
	for _, raw := range []string{"", "a\x00b", "a\nb", "\xff", strings.Repeat("a", 256)} {
		if _, err := resolve.Project(gone, q, raw); status(err) != 404 {
			t.Errorf("project %q: %v", raw, err)
		}
	}
}
