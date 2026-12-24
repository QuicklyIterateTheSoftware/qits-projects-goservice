// Package repostub stands in for the githost's repository writes until
// qits-3396 calls them. Creating a project answers the wrapper row the
// githost would create, without creating it; ensuring a project's agent
// configuration repository answers it as created, without creating it;
// deleting one removes nothing. Each is logged, so a run that reaches them
// can be told apart.
package repostub

import (
	"context"
	"log/slog"
	"net/url"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// Stub is the stand-in.
type Stub struct {
	// GithostURL is the githost's origin; the wrapper's clone address is
	// <GithostURL>/git/<slug>/<name>.
	GithostURL string
	Log        *slog.Logger
}

// CreateWrapper answers the wrapper row, as the githost would make it.
func (s Stub) CreateWrapper(_ context.Context, projectID, slug, upstream string) (app.RepositoryRow, error) {
	name := slug + "-" + slug
	row := app.RepositoryRow{ID: ids.New().String(), RepositoryDto: apigen.RepositoryDto{
		Name: name, MainBranch: "main", Archetype: apigen.RepositoryArchetypeProject,
		CloneURL:  s.GithostURL + "/git/" + url.PathEscape(slug) + "/" + url.PathEscape(name),
		BackupURL: nil, Component: nil, LastBackup: nil,
	}}
	if upstream != "" {
		row.BackupURL = &upstream
	}
	s.log().Warn("no wrapper repository was created: the githost writes come with qits-3396", "project", projectID, "name", name)
	return row, nil
}

// AgentConfigName is the name of a project's agent configuration
// repository (Java RepositoryService.AGENT_CONFIG_NAME).
const AgentConfigName = "qits-agent-config"

// EnsureAgentConfig answers the row the githost would create, as created,
// without creating or seeding it: the stub keeps no rows, so it never
// finds an existing one.
func (s Stub) EnsureAgentConfig(_ context.Context, projectID, slug string) (app.RepositoryRow, bool, error) {
	row := app.RepositoryRow{ID: ids.New().String(), RepositoryDto: apigen.RepositoryDto{
		Name: AgentConfigName, MainBranch: "main", Archetype: apigen.RepositoryArchetypeAgentConfig,
		CloneURL:  s.GithostURL + "/git/" + url.PathEscape(slug) + "/" + AgentConfigName,
		BackupURL: nil, Component: nil, LastBackup: nil,
	}}
	s.log().Warn("no agent configuration repository was created: the githost writes come with qits-3396", "project", projectID)
	return row, true, nil
}

// DeleteProjectRepositories removes nothing.
func (s Stub) DeleteProjectRepositories(_ context.Context, projectID, _ string) error {
	s.log().Warn("no repository was deleted: the githost writes come with qits-3396", "project", projectID)
	return nil
}

func (s Stub) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
