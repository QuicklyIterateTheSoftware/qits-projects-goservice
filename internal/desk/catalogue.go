package desk

import (
	"context"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// How often the keeper reads a project's harness report: hourly, and sooner
// again when there was none, as from a daemon that is not ready yet.
const (
	CatalogueInterval = time.Hour
	CatalogueRetry    = 5 * time.Minute
)

// readCatalogue records what the harnesses in the workspaces of the projects'
// agents can do. The leased desks' daemons were asked for it whenever they
// connected; a workspace's daemon has the same report, and qits-workspaces
// hands the question on (qits-4854).
func (s *Service) readCatalogue(ctx context.Context, now time.Time) {
	list, err := s.q().ListProjects(ctx)
	if err != nil {
		return // the sweep has said so
	}
	if s.catalogueDue == nil {
		s.catalogueDue = map[string]time.Time{}
	}
	for _, p := range list {
		if p.Slug == "" || now.Before(s.catalogueDue[p.ID]) || !s.runs(ctx, p.ID) {
			continue
		}
		wait := CatalogueRetry
		if s.readHarnesses(ctx, p) {
			wait = CatalogueInterval
		}
		s.catalogueDue[p.ID] = now.Add(wait)
	}
}

// readHarnesses records the report of the workspace that runs the project's
// agents; false when there was none.
func (s *Service) readHarnesses(ctx context.Context, p store.Project) bool {
	agents, err := s.Runner.ProjectAgents(ctx, p.Slug)
	if err != nil {
		s.D.Log.Warn("could not read where the project's agents run; the harness catalogue keeps what it has", "project", p.ID, "error", err)
		return false
	}
	for _, a := range agents {
		if a.RunState != Running || a.WorkspaceRowID == nil {
			continue
		}
		report, err := s.Runner.WorkspaceHarnesses(ctx, *a.WorkspaceRowID) // the project's agents share one
		if err != nil {
			s.D.Log.Warn("could not read a workspace's harness report; the catalogue keeps what it has", "project", p.ID,
				"workspace", *a.WorkspaceRowID, "error", err)
			return false
		}
		if len(report.Capabilities) == 0 {
			return false // its daemon has not probed them yet
		}
		if strings.TrimSpace(report.ReportedBy) == "" {
			report.ReportedBy = "project-agent/" + p.ID
		}
		n, err := agentconfig.Service{D: s.D}.Record(ctx, report)
		if err != nil {
			s.D.Log.Warn("could not record a workspace's harness report", "project", p.ID, "workspace", *a.WorkspaceRowID, "error", err)
			return false
		}
		s.D.Log.Info("recorded the harness report of the project's workspace", "project", p.ID, "workspace", *a.WorkspaceRowID, "reports", n)
		return true
	}
	return false
}
