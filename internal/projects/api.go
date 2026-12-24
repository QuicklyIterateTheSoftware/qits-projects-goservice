package projects

import (
	"context"
	"net/http"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const prefix = "/projects/api"

func (s Service) createProject(ctx context.Context, call apigen.CreateProjectCall) (none apigen.CreateProjectAnswer, _ error) {
	// The platform's one delivery desk creates projects, no other desk
	// does (qits-5058). Deleting one stays an admin's.
	if c := caller.From(ctx); c.IsDesk() && !c.IsPlatformDesk() {
		return none, app.Errorf(http.StatusForbidden, "Only the platform's delivery desk, an admin or an admin agent creates a project.")
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.Create(ctx, req)
	if err != nil {
		return none, err
	}
	return apigen.CreateProject200(out), nil
}

func (s Service) getProject(ctx context.Context, call apigen.GetProjectCall) (none apigen.GetProjectAnswer, _ error) {
	p, err := s.Get(ctx, call.ID())
	if err != nil {
		return none, err
	}
	return apigen.GetProject200(apigen.Response6{Project: Wire(p)}), nil
}

func (s Service) getProjectDelivery(ctx context.Context, call apigen.GetProjectDeliveryCall) (none apigen.GetProjectDeliveryAnswer, _ error) {
	p, err := s.Get(ctx, call.ProjectID())
	if err != nil {
		return none, err
	}
	return apigen.GetProjectDelivery200(Wire(p).Delivery), nil
}

func (s Service) listProjects(ctx context.Context, call apigen.ListProjectsCall) (none apigen.ListProjectsAnswer, _ error) {
	ps, err := store.New(s.D.DB).ListProjects(ctx)
	if err != nil {
		return none, err
	}
	entries := make([]apigen.Entry2, 0, len(ps))
	for _, p := range ps {
		entries = append(entries, apigen.Entry2{Project: Wire(p)})
	}
	return apigen.ListProjects200(apigen.Response5{Entries: entries}), nil
}

func (s Service) updateProject(ctx context.Context, call apigen.UpdateProjectCall) (none apigen.UpdateProjectAnswer, _ error) {
	id := call.ID()
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	if req.Name != nil && isBlank(*req.Name) {
		return none, app.Errorf(http.StatusBadRequest, "name must not be blank")
	}
	if err := s.requireDeskProject(ctx, caller.From(ctx), id); err != nil {
		return none, err
	}
	p, err := s.Update(ctx, id, req.Name, req.Description)
	if err != nil {
		return none, err
	}
	return apigen.UpdateProject200(apigen.Response{Project: Wire(p)}), nil
}

func (s Service) ensureAgentConfigRepository(ctx context.Context, call apigen.EnsureAgentConfigRepositoryCall) (none apigen.EnsureAgentConfigRepositoryAnswer, _ error) {
	id := call.ProjectID()
	if err := s.requireCallerProject(ctx, caller.From(ctx), id); err != nil {
		return none, err
	}
	row, created, err := s.EnsureAgentConfig(ctx, id)
	if err != nil {
		return none, err
	}
	if created {
		return apigen.EnsureAgentConfigRepository201(row.RepositoryDto), nil
	}
	return apigen.EnsureAgentConfigRepository200(row.RepositoryDto), nil
}

func (s Service) reconcileProject(ctx context.Context, call apigen.ReconcileProjectCall) (none apigen.ReconcileProjectAnswer, _ error) {
	id := call.ProjectID()
	if err := s.requireDeskProject(ctx, caller.From(ctx), id); err != nil {
		return none, err
	}
	out, err := s.Reconcile(ctx, id)
	if err != nil {
		return none, err
	}
	return apigen.ReconcileProject200(out), nil
}

func (s Service) deleteProject(ctx context.Context, call apigen.DeleteProjectCall) (none apigen.DeleteProjectAnswer, _ error) {
	if err := s.Delete(ctx, call.ID()); err != nil {
		return none, err
	}
	return apigen.DeleteProject200(apigen.Response7{Success: true}), nil
}

// StreamProjectEvents answers GET /projects/api/projects/{projectId}/events.
func (a API) StreamProjectEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("projectId")
	if _, err := a.Get(r.Context(), id); err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	a.Hub.Stream(w, r, id)
}

func isBlank(s string) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
	}
	return true
}
