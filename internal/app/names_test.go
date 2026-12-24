package app_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The names of a project's repositories are asked for once while they are
// known, again for an id nobody looked up, and never fail an answer.
func TestRepositoryNames(t *testing.T) {
	ctx, name := context.Background(), "alpha-service"
	gh := &testkit.Githost{Repos: []githost.Repository{{ID: "a", ProjectSlug: "p", Name: &name}, {ID: "bare", ProjectSlug: "p"},
		{ID: "far", ProjectSlug: "q", Name: &name}}}
	d := &app.Deps{Githost: gh, Log: slog.New(slog.DiscardHandler)}
	ask := func(want string, asked int, ids ...string) {
		t.Helper()
		got := ""
		if len(ids) > 0 {
			got = d.RepositoryNames(ctx, "p", ids...)[ids[0]]
		}
		if got != want || len(gh.Asked) != asked {
			t.Fatalf("%v: %q after %v", ids, got, gh.Asked)
		}
	}
	ask("", 0)
	ask(name, 1, "a")
	ask(name, 1, "a", "bare")
	ask("", 1, "bare")
	ask("", 2, "far")  // another project's
	ask("", 3, "gone") // looked up again only for a new id
	ask("", 3, "far")
	ask("", 3, "gone")
	made := "alpha-new"
	gh.Repos = append(gh.Repos, githost.Repository{ID: "new", ProjectSlug: "p", Name: &made})
	ask(made, 4, "new", "a")
	// A githost that fails is left alone for a while; what is known stays.
	gh.Err = errors.New("down")
	ask("", 5, "newer")
	ask(name, 5, "a", "newest")
	// A caller that left says nothing of the githost.
	d, gh.Asked = &app.Deps{Githost: gh, Log: slog.New(slog.DiscardHandler)}, nil
	gone, leave := context.WithCancel(ctx)
	leave()
	if got := d.RepositoryNames(gone, "p", "a"); len(got) != 0 {
		t.Fatal(got)
	}
	gh.Err = nil
	ask(name, 2, "a")
	if got := (&app.Deps{}).RepositoryNames(ctx, "p", "a"); got != nil {
		t.Fatal(got)
	}
}
