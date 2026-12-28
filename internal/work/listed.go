package work

import (
	"cmp"
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The delivery ledger names a branch's repository by the project's slug and the
// repository's name (qits-4928). The rows of this service, and the calls to the
// git host, have the ids.

// projectOf is the project of a row of the ledger; pgx.ErrNoRows when it is
// deleted.
func (s Service) projectOf(ctx context.Context, b app.ListedBranch) (store.Project, error) {
	if b.ProjectSlug != "" {
		return s.q().GetProjectBySlug(ctx, b.ProjectSlug)
	}
	return s.q().GetProject(ctx, b.ProjectID)
}

// idOf is the id of the project's repository that the ledger names so; "" when
// the project has none of that name: it is deleted, or was renamed a moment ago
// and qits-release follows. The repositories must have been read.
func (p *projectRepositories) idOf(name string) string {
	for _, r := range p.rows {
		if cmp.Or(deref(r.Name), r.ID) == name {
			return r.ID
		}
	}
	return ""
}

// locate is rows with the ids of their projects and repositories, without those
// of deleted projects. RepositoryID is "" where the project has no repository of
// the name. The rows of a project that cannot be read are left out, and unread
// is told. The own project's repositories must have been read.
func (p *itemProjects) locate(ctx context.Context, e store.Entity, rows []app.ListedBranch, unread func(error, string)) []app.ListedBranch {
	var out []app.ListedBranch
	of := map[string]*projectRepositories{} // by the slug or the id; nil for one that is left out
	for _, r := range rows {
		name := cmp.Or(r.ProjectSlug, r.ProjectID)
		in, asked := of[name]
		if !asked {
			err := githost.Insist(ctx, func() error {
				project, err := p.s.projectOf(ctx, r)
				if errors.Is(err, pgx.ErrNoRows) {
					return githost.ErrNotFound
				}
				if err != nil {
					return err
				}
				if in = p.own; project.ID != p.own.projectID {
					in = p.other(project.ID)
				}
				return in.read(ctx)
			})
			switch {
			case errors.Is(err, githost.ErrNotFound):
				in = nil
				p.s.D.Log.Info("the release ledger names branches of an item in a project that is deleted", "item", e.ID, "project", name)
			case err != nil:
				in = nil
				unread(err, "The repositories of project `"+name+"` could not be read from the git host, so no release was asked for there.")
			}
			of[name] = in
		}
		if in == nil {
			continue
		}
		r.ProjectID, r.RepositoryID = in.projectID, in.idOf(r.Repository)
		out = append(out, r)
	}
	return out
}

// isGivenUp tells whether b is one of the item's given-up branches. Those are
// stored with their repository's id, so the git host is asked for its name now,
// and only when one has b's name. A deleted repository keeps the name it had.
func (s Service) isGivenUp(ctx context.Context, given []store.GivenUpBranch, b app.ListedBranch) (bool, error) {
	for _, g := range given {
		if g.Branch != b.Branch {
			continue
		}
		repo, err := s.D.Githost.Repository(ctx, g.RepositoryID)
		if errors.Is(err, githost.ErrNotFound) {
			if g.Repository == b.Repository {
				return true, nil
			}
			continue
		}
		if err != nil {
			return false, &assignees.Unavailable{System: "the git host", Err: err}
		}
		if cmp.Or(deref(repo.Name), repo.ID) != b.Repository {
			continue
		}
		slug := b.ProjectSlug
		if slug == "" {
			project, err := s.projectOf(ctx, b)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return false, err
			}
			slug = project.Slug
		}
		if slug != "" && slug == repo.ProjectSlug {
			return true, nil
		}
	}
	return false, nil
}
