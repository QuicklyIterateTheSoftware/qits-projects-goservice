package projects

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct {
	Service
	// Hub is the projects' event streams.
	Hub *hints.Hub
}

// CreateProject answers POST /projects/api/projects.
func (a API) CreateProject(ctx context.Context, call apigen.CreateProjectCall) (apigen.CreateProjectAnswer, error) {
	return app.Refusals[apigen.CreateProjectAnswer]{400: apigen.CreateProject400, 401: apigen.CreateProject401, 403: apigen.CreateProject403, 404: apigen.CreateProject404, 409: apigen.CreateProject409, 413: apigen.CreateProject413, 422: apigen.CreateProject422, 500: apigen.CreateProject500, 503: apigen.CreateProject503}.Of(a.createProject(ctx, call))
}

// GetProject answers GET /projects/api/projects/{id}.
func (a API) GetProject(ctx context.Context, call apigen.GetProjectCall) (apigen.GetProjectAnswer, error) {
	return app.Refusals[apigen.GetProjectAnswer]{404: apigen.GetProject404}.Of(a.getProject(ctx, call))
}

// GetProjectDelivery answers GET /projects/api/projects/{projectId}/delivery.
func (a API) GetProjectDelivery(ctx context.Context, call apigen.GetProjectDeliveryCall) (apigen.GetProjectDeliveryAnswer, error) {
	return app.Refusals[apigen.GetProjectDeliveryAnswer]{404: apigen.GetProjectDelivery404}.Of(a.getProjectDelivery(ctx, call))
}

// ListProjects answers GET /projects/api/projects.
func (a API) ListProjects(ctx context.Context, call apigen.ListProjectsCall) (apigen.ListProjectsAnswer, error) {
	return app.Refusals[apigen.ListProjectsAnswer]{}.Of(a.listProjects(ctx, call))
}

// UpdateProject answers PUT /projects/api/projects/{id}.
func (a API) UpdateProject(ctx context.Context, call apigen.UpdateProjectCall) (apigen.UpdateProjectAnswer, error) {
	return app.Refusals[apigen.UpdateProjectAnswer]{400: apigen.UpdateProject400, 403: apigen.UpdateProject403, 404: apigen.UpdateProject404, 413: apigen.UpdateProject413}.Of(a.updateProject(ctx, call))
}

// EnsureAgentConfigRepository answers POST /projects/api/projects/{projectId}/agent-config-repository.
func (a API) EnsureAgentConfigRepository(ctx context.Context, call apigen.EnsureAgentConfigRepositoryCall) (apigen.EnsureAgentConfigRepositoryAnswer, error) {
	return app.Refusals[apigen.EnsureAgentConfigRepositoryAnswer]{400: apigen.EnsureAgentConfigRepository400, 401: apigen.EnsureAgentConfigRepository401, 403: apigen.EnsureAgentConfigRepository403, 404: apigen.EnsureAgentConfigRepository404, 409: apigen.EnsureAgentConfigRepository409, 422: apigen.EnsureAgentConfigRepository422}.Of(a.ensureAgentConfigRepository(ctx, call))
}

// ReconcileProject answers POST /projects/api/projects/{projectId}/reconcile.
func (a API) ReconcileProject(ctx context.Context, call apigen.ReconcileProjectCall) (apigen.ReconcileProjectAnswer, error) {
	return app.Refusals[apigen.ReconcileProjectAnswer]{403: apigen.ReconcileProject403, 404: apigen.ReconcileProject404, 500: apigen.ReconcileProject500, 503: apigen.ReconcileProject503}.Of(a.reconcileProject(ctx, call))
}

// DeleteProject answers DELETE /projects/api/projects/{id}.
func (a API) DeleteProject(ctx context.Context, call apigen.DeleteProjectCall) (apigen.DeleteProjectAnswer, error) {
	return app.Refusals[apigen.DeleteProjectAnswer]{400: apigen.DeleteProject400, 401: apigen.DeleteProject401, 403: apigen.DeleteProject403, 404: apigen.DeleteProject404, 409: apigen.DeleteProject409, 422: apigen.DeleteProject422, 503: apigen.DeleteProject503}.Of(a.deleteProject(ctx, call))
}
