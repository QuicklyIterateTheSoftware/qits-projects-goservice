package work

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// projectRepositories are the repositories of one project as the githost lists
// them, read once, when the first is looked up. A name is one repository's in
// its project only, so every repository is looked up in here.
type projectRepositories struct {
	s         Service
	projectID string
	// slug and rows are the project's slug and repositories, once read.
	slug string
	rows []githost.Repository
}

func (s Service) repositoriesOf(projectID string) *projectRepositories {
	return &projectRepositories{s: s, projectID: projectID}
}

// read reads the project's repositories, unless they were.
func (p *projectRepositories) read(ctx context.Context) error {
	if p.rows != nil {
		return nil
	}
	project, err := p.s.q().GetProject(ctx, p.projectID)
	if err != nil {
		return err
	}
	rows, err := p.s.D.Githost.ProjectRepositories(ctx, project.Slug)
	if err != nil {
		return err
	}
	p.slug, p.rows = project.Slug, rows
	return nil
}

// wrapper is the project's wrapper repository; found is false when the githost
// lists the project's repositories without one.
func (p *projectRepositories) wrapper(ctx context.Context) (repo githost.Repository, found bool, err error) {
	if err := p.read(ctx); err != nil {
		return repo, false, err
	}
	return githost.Wrapper(p.rows, p.slug)
}

// names are the names of all the project's repositories by id, "" for one that
// has none.
func (p *projectRepositories) names() map[string]string {
	out := make(map[string]string, len(p.rows))
	for _, r := range p.rows {
		out[r.ID] = deref(r.Name)
	}
	return out
}

// find is the project's repository that r names; githost.ErrNotFound when r is
// another project's or none. It asks again a few times: any other error means
// that it is not known whose r is.
func (p *projectRepositories) find(ctx context.Context, r workspaces.Repository) (repo githost.Repository, err error) {
	if err := githost.Insist(ctx, func() error { return p.read(ctx) }); err != nil {
		return repo, err
	}
	for _, named := range []func(githost.Repository) bool{
		func(row githost.Repository) bool { return r.Name != "" && deref(row.Name) == r.Name },
		func(row githost.Repository) bool { return r.ID != "" && row.ID == r.ID },
	} {
		if i := slices.IndexFunc(p.rows, named); i >= 0 {
			return p.rows[i], nil
		}
	}
	// qits-4915: without the technical id, a repository of no known name is one whose owner is not known, an error.
	if r.ID == "" {
		return repo, errUnnamed
	}
	p.s.D.Log.Warn("the project has no repository as qits-workspaces names it; it is looked up by its technical id",
		"project", p.slug, "repository", shown(r))
	err = githost.Insist(ctx, func() (err error) { repo, err = p.s.D.Githost.Repository(ctx, r.ID); return err })
	switch {
	case err != nil:
		return githost.Repository{}, err
	case repo.ProjectSlug == "":
		return githost.Repository{}, errNoProject
	case repo.ProjectSlug != p.slug:
		return githost.Repository{}, githost.ErrNotFound
	}
	return repo, nil
}

// errUnnamed is no githost.ErrNotFound: nothing says that the repository is gone.
var errUnnamed = errors.New("qits-workspaces names a repository that the project does not have, and no id of it")

// errNoProject is no githost.ErrNotFound either: the repository may be the
// project's.
var errNoProject = errors.New("the git host does not say which project the repository belongs to")

// shown is r as a log names it.
func shown(r workspaces.Repository) string { return cmp.Or(r.Name, r.ID) }
