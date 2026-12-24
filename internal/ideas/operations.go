package ideas

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// ListIdeas answers GET /projects/api/ideas.
func (a API) ListIdeas(ctx context.Context, call apigen.ListIdeasCall) (apigen.ListIdeasAnswer, error) {
	return app.Refusals[apigen.ListIdeasAnswer]{400: apigen.ListIdeas400, 404: apigen.ListIdeas404, 409: apigen.ListIdeas409}.Of(a.listIdeas(ctx, call))
}

// GetIdea answers GET /projects/api/ideas/{id}.
func (a API) GetIdea(ctx context.Context, call apigen.GetIdeaCall) (apigen.GetIdeaAnswer, error) {
	return app.Refusals[apigen.GetIdeaAnswer]{404: apigen.GetIdea404}.Of(a.getIdea(ctx, call))
}

// CreateIdea answers POST /projects/api/ideas.
func (a API) CreateIdea(ctx context.Context, call apigen.CreateIdeaCall) (apigen.CreateIdeaAnswer, error) {
	return app.Refusals[apigen.CreateIdeaAnswer]{400: apigen.CreateIdea400, 403: apigen.CreateIdea403, 404: apigen.CreateIdea404, 409: apigen.CreateIdea409, 413: apigen.CreateIdea413}.Of(a.createIdea(ctx, call))
}

// PatchIdea answers PATCH /projects/api/ideas/{id}.
func (a API) PatchIdea(ctx context.Context, call apigen.PatchIdeaCall) (apigen.PatchIdeaAnswer, error) {
	return app.Refusals[apigen.PatchIdeaAnswer]{400: apigen.PatchIdea400, 403: apigen.PatchIdea403, 404: apigen.PatchIdea404, 409: apigen.PatchIdea409, 413: apigen.PatchIdea413}.Of(a.patchIdea(ctx, call))
}

// ReprioritizeIdea answers PUT /projects/api/ideas/{id}/priority.
func (a API) ReprioritizeIdea(ctx context.Context, call apigen.ReprioritizeIdeaCall) (apigen.ReprioritizeIdeaAnswer, error) {
	return app.Refusals[apigen.ReprioritizeIdeaAnswer]{400: apigen.ReprioritizeIdea400, 403: apigen.ReprioritizeIdea403, 404: apigen.ReprioritizeIdea404, 409: apigen.ReprioritizeIdea409, 413: apigen.ReprioritizeIdea413}.Of(a.reprioritizeIdea(ctx, call))
}

// ArchiveIdea answers POST /projects/api/ideas/{id}/archive.
func (a API) ArchiveIdea(ctx context.Context, call apigen.ArchiveIdeaCall) (apigen.ArchiveIdeaAnswer, error) {
	return app.Refusals[apigen.ArchiveIdeaAnswer]{400: apigen.ArchiveIdea400, 403: apigen.ArchiveIdea403, 404: apigen.ArchiveIdea404, 413: apigen.ArchiveIdea413}.Of(a.archiveIdea(ctx, call))
}

// UnarchiveIdea answers POST /projects/api/ideas/{id}/unarchive.
func (a API) UnarchiveIdea(ctx context.Context, call apigen.UnarchiveIdeaCall) (apigen.UnarchiveIdeaAnswer, error) {
	return app.Refusals[apigen.UnarchiveIdeaAnswer]{403: apigen.UnarchiveIdea403, 404: apigen.UnarchiveIdea404}.Of(a.unarchiveIdea(ctx, call))
}
