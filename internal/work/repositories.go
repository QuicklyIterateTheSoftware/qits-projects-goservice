package work

import (
	"cmp"
	"context"
	"errors"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// projectRepositories finds the repositories qits-workspaces names in one
// project: a name is one repository's in its project only. The project's
// repositories are read once, when the first name is looked up.
type projectRepositories struct {
	s         Service
	projectID string
	byName    map[string]githost.Repository
}

func (s Service) repositoriesOf(projectID string) *projectRepositories {
	return &projectRepositories{s: s, projectID: projectID}
}

// find is the githost's row of r; githost.ErrNotFound when it has none. It
// asks again a few times: an error means that it is not known whose r is.
func (p *projectRepositories) find(ctx context.Context, r workspaces.Repository) (repo githost.Repository, err error) {
	if r.Name != "" {
		if err := p.read(ctx); err != nil {
			return repo, err
		}
		if repo, ok := p.byName[r.Name]; ok {
			return repo, nil
		}
		p.s.D.Log.Warn("the project has no repository of the name qits-workspaces gives; it is looked up by its technical id",
			"project", p.projectID, "repository", r.Name)
	}
	// qits-4915: without the technical id, a repository of no known name is one whose owner is not known, an error.
	if r.ID == "" {
		return repo, errUnnamed
	}
	err = githost.Insist(ctx, func() (err error) { repo, err = p.s.D.Githost.Repository(ctx, r.ID); return err })
	return repo, err
}

func (p *projectRepositories) read(ctx context.Context) error {
	if p.byName != nil {
		return nil
	}
	var rows []githost.Repository
	err := githost.Insist(ctx, func() (err error) { rows, err = p.s.D.Githost.ProjectRepositories(ctx, p.projectID); return err })
	if err != nil {
		return err
	}
	p.byName = map[string]githost.Repository{}
	for _, r := range rows {
		if r.Name != nil {
			p.byName[*r.Name] = r
		}
	}
	return nil
}

// errUnnamed is no githost.ErrNotFound: nothing says that the repository is gone.
var errUnnamed = errors.New("qits-workspaces names a repository that the project does not have, and no id of it")

// shown is r as a log names it.
func shown(r workspaces.Repository) string { return cmp.Or(r.Name, r.ID) }
