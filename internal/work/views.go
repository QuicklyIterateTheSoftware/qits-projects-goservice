package work

import (
	"cmp"
	"context"
	"errors"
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

// references are the agents of an item of the project with this slug as the API
// answers them. This API names a repository by its id too, which the git host
// has for its name; "" when it is not known.
func (s Service) references(ctx context.Context, slug string, agents []workspaces.Agent) []WorkspaceRef {
	projectOf := func(a workspaces.Agent) string { return cmp.Or(a.Repository.ProjectSlug, slug) }
	names := map[string][]string{} // by project
	for _, a := range agents {
		if p, n := projectOf(a), a.Repository.Name; n != "" && !slices.Contains(names[p], n) {
			names[p] = append(names[p], n)
		}
	}
	ids := map[string]map[string]string{}
	for p, wanted := range names {
		ids[p] = s.D.RepositoryIDs(ctx, p, wanted...)
	}
	out := make([]WorkspaceRef, len(agents))
	for i, a := range agents {
		out[i] = WorkspaceRef{AgentID: a.AgentID, WorkspaceRowID: a.WorkspaceRowID,
			RepositoryID: ids[projectOf(a)][a.Repository.Name], RepositoryName: blankToNil(&a.Repository.Name),
			WorkspaceID: a.EntityID, Branch: a.WrapperBranch, Status: a.State}
	}
	return out
}

// dispatched: only epics and tickets get agents.
func dispatched(archetype string) bool {
	return archetype == apigen.ArchetypeTicket.String() || archetype == apigen.ArchetypeEpic.String()
}

// workspacesOf is GET /work/{qualifiedId}/workspaces: the agents that stood
// on e, in qits-workspaces' order; none for another archetype.
func (s Service) workspacesOf(ctx context.Context, e store.Entity) []WorkspaceRef {
	if !dispatched(e.Archetype) {
		return []WorkspaceRef{}
	}
	return s.references(ctx, s.slugOf(ctx, e.ProjectID), s.agentsFor(ctx, e))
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
	var items []workspaces.Item
	for _, r := range rows {
		if dispatched(r.Archetype.String()) {
			items = append(items, workspaces.Item{ID: r.ID, QualifiedID: deref(r.QualifiedID)})
		}
	}
	if len(items) == 0 {
		return out, nil
	}
	byID := workspaces.ByItem(s.D.Log, s.D.Agents().AgentsFor(ctx, items), items...)
	for _, r := range rows {
		if agents, ok := byID[r.ID]; ok {
			out = append(out, WorkWorkspaces{QualifiedID: r.QualifiedID, Workspaces: s.references(ctx, p.Slug, agents)})
		}
	}
	return out, nil
}

// signalOf is a work item's state for its agent.
func (s Service) signalOf(ctx context.Context, e store.Entity, b blockState) workspaces.Signal {
	return workspaces.Signal{WorkID: e.ID, QualifiedID: s.qualifiedIDOf(ctx, e), Title: e.Title, Status: e.Status, Blocked: b.blocked,
		BlockSource: b.source, BlockedBy: b.blockedBy}
}
