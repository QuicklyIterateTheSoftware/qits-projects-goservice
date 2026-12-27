package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// How many repositories are read for their branches at once.
const branchReaders = 8

// projectsBySlug are all projects.
func (s Service) projectsBySlug(ctx context.Context) (map[string]store.Project, error) {
	rows, err := s.q().ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]store.Project, len(rows))
	for _, p := range rows {
		out[p.Slug] = p
	}
	return out, nil
}

// branchesEverywhere are the branches that the git host has of the item with
// this wrapper branch, in every repository of every project. The error names
// what could not be read; the branches of the others are there all the same.
func (s Service) branchesEverywhere(ctx context.Context, projects *itemProjects, wrapperBranch string) ([]app.ListedBranch, error) {
	all, err := s.q().ListProjects(ctx)
	if err != nil {
		return nil, err
	}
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
					if app.BranchOfItem(wrapperBranch, b.Name) {
						one := r.ListedBranch
						one.Branch = b.Name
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
