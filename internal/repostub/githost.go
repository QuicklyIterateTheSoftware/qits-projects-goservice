package repostub

import (
	"context"
	"errors"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// GithostRepositories adapts *githost.Client to app.Repositories.
type GithostRepositories struct {
	Client *githost.Client
}

// NewGithost wraps a githost client as app.Repositories.
func NewGithost(c *githost.Client) GithostRepositories {
	return GithostRepositories{Client: c}
}

func (g GithostRepositories) CreateWrapper(ctx context.Context, projectID, slug, upstream string) (app.RepositoryRow, error) {
	rec, err := g.Client.CreateWrapper(ctx, projectID, slug, upstream)
	if err != nil {
		return app.RepositoryRow{}, mapGithostError(err)
	}
	return toRow(rec, apigen.RepositoryArchetypeProject), nil
}

func (g GithostRepositories) EnsureAgentConfig(ctx context.Context, projectID, _ string) (app.RepositoryRow, bool, error) {
	rec, created, err := g.Client.EnsureAgentConfig(ctx, projectID)
	if err != nil {
		return app.RepositoryRow{}, false, mapGithostError(err)
	}
	return toRow(rec, apigen.RepositoryArchetypeAgentConfig), created, nil
}

func (g GithostRepositories) DeleteProjectRepositories(ctx context.Context, projectID, slug string) error {
	return mapGithostError(g.Client.DeleteProjectRepositories(ctx, projectID, slug))
}

// toRow is the git host's record of the repository that was asked for, of the
// archetype made. The repository exists by now, so a record that names none, or
// one docs/openapi.yml does not have, does not fail the answer.
func toRow(rec githost.RepositoryRecord, made apigen.RepositoryArchetype) app.RepositoryRow {
	row := app.RepositoryRow{
		ID:        rec.ID,
		BackupURL: rec.BackupURL,
		Component: rec.Component,
		ProjectID: rec.ProjectID,
		Name:      "", MainBranch: "", Archetype: made, LastBackup: nil, CloneURL: "",
	}
	if rec.Name != nil {
		row.Name = *rec.Name
	}
	if rec.MainBranch != nil && *rec.MainBranch != "" {
		row.MainBranch = *rec.MainBranch
	} else {
		row.MainBranch = "main"
	}
	if named := enum.Ptr(apigen.ParseRepositoryArchetype, rec.Archetype); named != nil && named.String() != "" {
		row.Archetype = *named
	}
	if rec.CloneURL != nil {
		row.CloneURL = *rec.CloneURL
	}
	if rec.LastBackup != nil && rec.LastBackup.At != nil {
		row.LastBackup = enum.JSON(*rec.LastBackup.At)
	}
	return row
}

func mapGithostError(err error) error {
	if err == nil {
		return nil
	}
	var se *githost.StatusError
	if errors.As(err, &se) {
		return &app.HTTPError{Status: se.Status, Message: se.Message, Code: se.Code}
	}
	return err
}
