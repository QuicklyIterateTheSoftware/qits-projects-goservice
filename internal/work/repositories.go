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
// gone or another project's, so that nothing of it is this project's to
// release. Any other error means that it is not known now which one r is, and
// that the caller has to try later: the git host did not answer, a few times,
// or qits-workspaces does not know the repository or still has a name it lost.
func (p *projectRepositories) find(ctx context.Context, r workspaces.Repository) (repo githost.Repository, err error) {
	if r.Gone {
		return repo, githost.ErrNotFound
	}
	if err := githost.Insist(ctx, func() error { return p.read(ctx) }); err != nil {
		return repo, err
	}
	// Before the name: two projects may each have a repository of one name.
	if r.ProjectSlug != "" && r.ProjectSlug != p.slug {
		return repo, githost.ErrNotFound
	}
	if r.Name == "" {
		return repo, errUnnamed
	}
	if i := slices.IndexFunc(p.rows, func(row githost.Repository) bool { return deref(row.Name) == r.Name }); i >= 0 {
		return p.rows[i], nil
	}
	return repo, errUnlisted
}

// The two reasons why it is not known which repository is meant. They are no
// githost.ErrNotFound: nothing says that the repository is gone.
var (
	errUnnamed  = errors.New("qits-workspaces does not know the repository's name now")
	errUnlisted = errors.New("the project has no repository of the name qits-workspaces has: renamed or deleted a moment ago, or another project's")
)

// shown is r as a log names it.
func shown(r workspaces.Repository) string {
	switch {
	case r.Gone:
		return "(deleted)"
	case r == workspaces.Repository{}:
		return "(not known)"
	}
	return cmp.Or(r.ProjectSlug, "?") + "/" + cmp.Or(r.Name, "?")
}
