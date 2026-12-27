package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// How many repositories are read for their branches at once.
const branchReaders = 8

// How long all of them are read: in the move, whose caller waits, and in a pass.
var sweepAtMove, sweepInPass = 20 * time.Second, time.Minute

// branchesEverywhere are the branches that the git host has of the item with
// this wrapper branch, and of this external one unless it is "", in every repository of every project that is not
// archived, the item's own project first. The error names what could not be read
// within limit; the branches of the others are there all the same.
func (s Service) branchesEverywhere(ctx context.Context, projects *itemProjects, wrapperBranch, external string, limit time.Duration) ([]app.ListedBranch, error) {
	ctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	all, err := s.q().ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(all, func(a, b store.Project) int {
		switch projects.own.projectID {
		case a.ID:
			return -1
		case b.ID:
			return 1
		}
		return 0
	})
	type repository struct {
		app.ListedBranch
		slug string
	}
	var repos []repository
	var failures []error
	for _, p := range all {
		in := projects.own
		if p.ID != in.projectID {
			in = projects.other(p.ID)
		}
		if err := githost.Insist(ctx, func() error { return in.read(ctx) }); err != nil {
			failures = append(failures, fmt.Errorf("the repositories of %s: %w", p.Slug, err))
			continue
		}
		for _, r := range in.rows {
			if r.Archived { // nothing is released there
				continue
			}
			repos = append(repos, repository{app.ListedBranch{ProjectID: p.ID, RepositoryID: r.ID, Repository: cmp.Or(deref(r.Name), r.ID)}, p.Slug})
		}
	}
	found := make([][]app.ListedBranch, len(repos))
	unread := make([]error, len(repos))
	slots := make(chan struct{}, branchReaders)
	var reads sync.WaitGroup
	for i, r := range repos {
		slots <- struct{}{}
		reads.Go(func() {
			defer func() { <-slots }()
			unread[i] = githost.Insist(ctx, func() error {
				branches, err := s.D.Githost.ListBranches(ctx, r.slug, r.Repository)
				if err != nil {
					return fmt.Errorf("the branches of %s/%s: %w", r.slug, r.Repository, err)
				}
				for _, b := range branches {
					if app.BranchOfItem(wrapperBranch, b.Name) || app.BranchOfItem(external, b.Name) {
						one := r.ListedBranch
						one.Branch, one.Commit = b.Name, b.Sha
						found[i] = append(found[i], one)
					}
				}
				return nil
			})
		})
	}
	reads.Wait()
	var out []app.ListedBranch
	for _, f := range found {
		out = append(out, f...)
	}
	return out, errors.Join(append(failures, unread...)...)
}
