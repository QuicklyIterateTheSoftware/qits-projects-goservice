package work

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The audit and the workspaces of work items (Java WorkAuditController,
// WorkWorkspacesController, ProjectWorkWorkspacesController).

// The shapes of the API, as docs/openapi.yml has them.
type (
	AuditEntry     = apigen.AuditEntryDto
	WorkspaceRef   = apigen.WorkspaceReferenceDto
	WorkWorkspaces = apigen.WorkEntityWorkspaces
)

// auditOf is GET /work/{qualifiedId}/audit: a root's whole subtree, a
// feature's or a task's own entries. A name that resolves to nothing is
// read as an audit root key, so history outlives a delete; only a
// qualified id that names nothing is a 404.
func (s Service) auditOf(ctx context.Context, named string) ([]AuditEntry, error) {
	q := s.q()
	var entries []store.AuditEntry
	e, err := s.resolve(ctx, named)
	var he *app.HTTPError
	switch {
	case errors.As(err, &he) && he.Status == http.StatusNotFound:
		trimmed := strings.TrimSpace(named)
		if trimmed == "" {
			return nil, err
		}
		if _, _, ok := resolve.ParseQualified(trimmed); ok && !uuidShape.MatchString(trimmed) {
			return nil, err
		}
		entries, err = q.ListAuditOfRoot(ctx, trimmed)
	case err != nil:
		return nil, err
	case lifecycle.SpecOf(e.Archetype).MayBeRoot:
		entries, err = q.ListAuditOfRoot(ctx, e.ID)
	default:
		entries, err = q.ListAuditOfEntity(ctx, store.ListAuditOfEntityParams{EntityType: e.Archetype, EntityID: e.ID})
	}
	if err != nil {
		return nil, err
	}
	out := make([]AuditEntry, len(entries))
	for i, a := range entries {
		out[i] = AuditEntry{ID: a.ID, EntityType: enum.Of(apigen.ParseAuditEntityType, a.EntityType),
			Operation: enum.Of(apigen.ParseAuditOperation, a.Operation), ChangedBy: a.ChangedBy, ChangedAt: events.Raw(a.ChangedAt), Snapshot: a.Snapshot}
	}
	return out, nil
}

func reference(a workspaces.Agent) WorkspaceRef {
	return WorkspaceRef{AgentID: a.AgentID, WorkspaceRowID: a.WorkspaceRowID, RepositoryID: a.RepositoryID, RepositoryName: nil,
		WorkspaceID: a.EntityID, Branch: a.WrapperBranch, Status: a.State}
}

// dispatched: only epics and tickets get agents.
func dispatched(archetype string) bool {
	return archetype == lifecycle.Ticket || archetype == lifecycle.Epic
}

// workspacesOf is GET /work/{qualifiedId}/workspaces: the agents that stood
// on e, in qits-workspaces' order; none for another archetype.
func (s Service) workspacesOf(ctx context.Context, e store.Entity) []WorkspaceRef {
	out := []WorkspaceRef{}
	if !dispatched(e.Archetype) {
		return out
	}
	for _, a := range s.D.Agents().AgentsFor(ctx, []string{e.ID}) {
		if a.WorkID != nil && *a.WorkID == e.ID {
			out = append(out, reference(a))
		}
	}
	s.nameWorkspaces(ctx, e.ProjectID, out)
	return out
}

// nameWorkspaces sets the repositories' names on workspaces of the project.
func (s Service) nameWorkspaces(ctx context.Context, projectID string, workspaces ...[]WorkspaceRef) {
	var refs []repositoryRef
	for _, ws := range workspaces {
		for i := range ws {
			refs = append(refs, repositoryRef{&ws[i].RepositoryID, &ws[i].RepositoryName})
		}
	}
	s.nameRepositories(ctx, projectID, refs)
}

// projectWorkspaces is GET /projects/{project}/work/workspaces: one entry
// per epic or ticket that has agents, in the listing's tree order.
func (s Service) projectWorkspaces(ctx context.Context, project string) ([]WorkWorkspaces, error) {
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return nil, err
	}
	rows, err := s.list(ctx, p.ID, listQuery{})
	if err != nil {
		return nil, err
	}
	out := []WorkWorkspaces{}
	var asked []string
	for _, r := range rows {
		if dispatched(r.Archetype.String()) {
			asked = append(asked, r.ID)
		}
	}
	if len(asked) == 0 {
		return out, nil
	}
	byID := map[string][]WorkspaceRef{}
	for _, a := range s.D.Agents().AgentsFor(ctx, asked) {
		if a.WorkID != nil && slices.Contains(asked, *a.WorkID) {
			byID[*a.WorkID] = append(byID[*a.WorkID], reference(a))
		}
	}
	s.nameWorkspaces(ctx, p.ID, slices.Collect(maps.Values(byID))...)
	for _, r := range rows {
		if refs, ok := byID[r.ID]; ok {
			out = append(out, WorkWorkspaces{QualifiedID: r.QualifiedID, Workspaces: refs})
		}
	}
	return out, nil
}

// signalOf is a work item's state for its agent.
func signalOf(e store.Entity, b blockState) workspaces.Signal {
	return workspaces.Signal{WorkID: e.ID, Title: e.Title, Status: e.Status, Blocked: b.blocked,
		BlockSource: b.source, BlockedBy: b.blockedBy}
}
