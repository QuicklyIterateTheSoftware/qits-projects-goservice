package refinement

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Rooms }

// ListProjectRefinements answers GET /projects/api/projects/{projectId}/refinements.
func (a API) ListProjectRefinements(ctx context.Context, call apigen.ListProjectRefinementsCall) (apigen.ListProjectRefinementsAnswer, error) {
	return app.Refusals[apigen.ListProjectRefinementsAnswer]{403: apigen.ListProjectRefinements403, 404: apigen.ListProjectRefinements404, 409: apigen.ListProjectRefinements409}.Of(a.listProjectRefinements(ctx, call))
}

// ListRefinements answers GET /projects/api/refinements.
func (a API) ListRefinements(ctx context.Context, call apigen.ListRefinementsCall) (apigen.ListRefinementsAnswer, error) {
	return app.Refusals[apigen.ListRefinementsAnswer]{403: apigen.ListRefinements403, 404: apigen.ListRefinements404, 409: apigen.ListRefinements409}.Of(a.listRefinements(ctx, call))
}

// StartWorkRefinement answers POST /projects/api/work/{qualifiedId}/refinement.
func (a API) StartWorkRefinement(ctx context.Context, call apigen.StartWorkRefinementCall) (apigen.StartWorkRefinementAnswer, error) {
	return app.Refusals[apigen.StartWorkRefinementAnswer]{403: apigen.StartWorkRefinement403, 404: apigen.StartWorkRefinement404, 409: apigen.StartWorkRefinement409, 500: apigen.StartWorkRefinement500, 503: apigen.StartWorkRefinement503}.Of(a.startWorkRefinement(ctx, call))
}

// GetWorkRefinement answers GET /projects/api/work/{qualifiedId}/refinement.
func (a API) GetWorkRefinement(ctx context.Context, call apigen.GetWorkRefinementCall) (apigen.GetWorkRefinementAnswer, error) {
	return app.Refusals[apigen.GetWorkRefinementAnswer]{403: apigen.GetWorkRefinement403, 404: apigen.GetWorkRefinement404, 409: apigen.GetWorkRefinement409}.Of(a.getWorkRefinement(ctx, call))
}

// GetRefinement answers GET /projects/api/refinements/{id}.
func (a API) GetRefinement(ctx context.Context, call apigen.GetRefinementCall) (apigen.GetRefinementAnswer, error) {
	return app.Refusals[apigen.GetRefinementAnswer]{403: apigen.GetRefinement403, 404: apigen.GetRefinement404, 409: apigen.GetRefinement409}.Of(a.getRefinement(ctx, call))
}

// EnsureRefinementSession answers POST /projects/api/refinements/{id}/ensure.
func (a API) EnsureRefinementSession(ctx context.Context, call apigen.EnsureRefinementSessionCall) (apigen.EnsureRefinementSessionAnswer, error) {
	return app.Refusals[apigen.EnsureRefinementSessionAnswer]{403: apigen.EnsureRefinementSession403, 404: apigen.EnsureRefinementSession404, 409: apigen.EnsureRefinementSession409, 500: apigen.EnsureRefinementSession500, 503: apigen.EnsureRefinementSession503}.Of(a.ensureRefinementSession(ctx, call))
}

// StopRefinementSession answers POST /projects/api/refinements/{id}/stop.
func (a API) StopRefinementSession(ctx context.Context, call apigen.StopRefinementSessionCall) (apigen.StopRefinementSessionAnswer, error) {
	return app.Refusals[apigen.StopRefinementSessionAnswer]{403: apigen.StopRefinementSession403, 404: apigen.StopRefinementSession404, 409: apigen.StopRefinementSession409, 500: apigen.StopRefinementSession500, 503: apigen.StopRefinementSession503}.Of(a.stopRefinementSession(ctx, call))
}

// EnsureRefinementContainer answers POST /projects/api/refinements/{id}/ensure-container.
func (a API) EnsureRefinementContainer(ctx context.Context, call apigen.EnsureRefinementContainerCall) (apigen.EnsureRefinementContainerAnswer, error) {
	return app.Refusals[apigen.EnsureRefinementContainerAnswer]{403: apigen.EnsureRefinementContainer403, 404: apigen.EnsureRefinementContainer404, 409: apigen.EnsureRefinementContainer409, 500: apigen.EnsureRefinementContainer500, 503: apigen.EnsureRefinementContainer503}.Of(a.ensureRefinementContainer(ctx, call))
}

// DiscardRefinement answers POST /projects/api/refinements/{id}/discard.
func (a API) DiscardRefinement(ctx context.Context, call apigen.DiscardRefinementCall) (apigen.DiscardRefinementAnswer, error) {
	return app.Refusals[apigen.DiscardRefinementAnswer]{403: apigen.DiscardRefinement403, 404: apigen.DiscardRefinement404, 500: apigen.DiscardRefinement500, 503: apigen.DiscardRefinement503}.Of(a.discardRefinement(ctx, call))
}

// ListRefinementDesigns answers GET /projects/api/refinements/{id}/designs.
func (a API) ListRefinementDesigns(ctx context.Context, call apigen.ListRefinementDesignsCall) (apigen.ListRefinementDesignsAnswer, error) {
	return app.Refusals[apigen.ListRefinementDesignsAnswer]{403: apigen.ListRefinementDesigns403, 404: apigen.ListRefinementDesigns404}.Of(a.listRefinementDesigns(ctx, call))
}

// AddRefinementDesign answers POST /projects/api/refinements/{id}/designs.
func (a API) AddRefinementDesign(ctx context.Context, call apigen.AddRefinementDesignCall) (apigen.AddRefinementDesignAnswer, error) {
	return app.Refusals[apigen.AddRefinementDesignAnswer]{400: apigen.AddRefinementDesign400, 403: apigen.AddRefinementDesign403, 404: apigen.AddRefinementDesign404, 413: apigen.AddRefinementDesign413, 503: apigen.AddRefinementDesign503}.Of(a.addRefinementDesign(ctx, call))
}

// GetRefinementDesign answers GET /projects/api/refinements/{id}/designs/{designId}.
func (a API) GetRefinementDesign(ctx context.Context, call apigen.GetRefinementDesignCall) (apigen.GetRefinementDesignAnswer, error) {
	return app.Refusals[apigen.GetRefinementDesignAnswer]{403: apigen.GetRefinementDesign403, 404: apigen.GetRefinementDesign404}.Of(a.getRefinementDesign(ctx, call))
}

// UpdateRefinementDesign answers PUT /projects/api/refinements/{id}/designs/{designId}.
func (a API) UpdateRefinementDesign(ctx context.Context, call apigen.UpdateRefinementDesignCall) (apigen.UpdateRefinementDesignAnswer, error) {
	return app.Refusals[apigen.UpdateRefinementDesignAnswer]{400: apigen.UpdateRefinementDesign400, 403: apigen.UpdateRefinementDesign403, 404: apigen.UpdateRefinementDesign404, 413: apigen.UpdateRefinementDesign413, 503: apigen.UpdateRefinementDesign503}.Of(a.updateRefinementDesign(ctx, call))
}

// DeleteRefinementDesign answers DELETE /projects/api/refinements/{id}/designs/{designId}.
func (a API) DeleteRefinementDesign(ctx context.Context, call apigen.DeleteRefinementDesignCall) (apigen.DeleteRefinementDesignAnswer, error) {
	return app.Refusals[apigen.DeleteRefinementDesignAnswer]{403: apigen.DeleteRefinementDesign403, 404: apigen.DeleteRefinementDesign404}.Of(a.deleteRefinementDesign(ctx, call))
}

// GetRefinementPromptDraft answers GET /projects/api/refinements/{id}/prompt-draft.
func (a API) GetRefinementPromptDraft(ctx context.Context, call apigen.GetRefinementPromptDraftCall) (apigen.GetRefinementPromptDraftAnswer, error) {
	return app.Refusals[apigen.GetRefinementPromptDraftAnswer]{403: apigen.GetRefinementPromptDraft403, 404: apigen.GetRefinementPromptDraft404}.Of(a.getRefinementPromptDraft(ctx, call))
}

// SaveRefinementPromptDraft answers PUT /projects/api/refinements/{id}/prompt-draft.
func (a API) SaveRefinementPromptDraft(ctx context.Context, call apigen.SaveRefinementPromptDraftCall) (apigen.SaveRefinementPromptDraftAnswer, error) {
	return app.Refusals[apigen.SaveRefinementPromptDraftAnswer]{400: apigen.SaveRefinementPromptDraft400, 403: apigen.SaveRefinementPromptDraft403, 404: apigen.SaveRefinementPromptDraft404, 413: apigen.SaveRefinementPromptDraft413}.Of(a.saveRefinementPromptDraft(ctx, call))
}

// DeleteRefinementPromptDraft answers DELETE /projects/api/refinements/{id}/prompt-draft.
func (a API) DeleteRefinementPromptDraft(ctx context.Context, call apigen.DeleteRefinementPromptDraftCall) (apigen.DeleteRefinementPromptDraftAnswer, error) {
	return app.Refusals[apigen.DeleteRefinementPromptDraftAnswer]{403: apigen.DeleteRefinementPromptDraft403, 404: apigen.DeleteRefinementPromptDraft404}.Of(a.deleteRefinementPromptDraft(ctx, call))
}

// ListRefinementPromptAttachments answers GET /projects/api/refinements/{id}/prompt-attachments.
func (a API) ListRefinementPromptAttachments(ctx context.Context, call apigen.ListRefinementPromptAttachmentsCall) (apigen.ListRefinementPromptAttachmentsAnswer, error) {
	return app.Refusals[apigen.ListRefinementPromptAttachmentsAnswer]{403: apigen.ListRefinementPromptAttachments403, 404: apigen.ListRefinementPromptAttachments404}.Of(a.listRefinementPromptAttachments(ctx, call))
}

// AddRefinementPromptAttachment answers POST /projects/api/refinements/{id}/prompt-attachments.
func (a API) AddRefinementPromptAttachment(ctx context.Context, call apigen.AddRefinementPromptAttachmentCall) (apigen.AddRefinementPromptAttachmentAnswer, error) {
	return app.Refusals[apigen.AddRefinementPromptAttachmentAnswer]{400: apigen.AddRefinementPromptAttachment400, 403: apigen.AddRefinementPromptAttachment403, 404: apigen.AddRefinementPromptAttachment404, 413: apigen.AddRefinementPromptAttachment413}.Of(a.addRefinementPromptAttachment(ctx, call))
}

// ReplaceRefinementPromptAttachment answers PUT /projects/api/refinements/{id}/prompt-attachments/{attachmentId}.
func (a API) ReplaceRefinementPromptAttachment(ctx context.Context, call apigen.ReplaceRefinementPromptAttachmentCall) (apigen.ReplaceRefinementPromptAttachmentAnswer, error) {
	return app.Refusals[apigen.ReplaceRefinementPromptAttachmentAnswer]{400: apigen.ReplaceRefinementPromptAttachment400, 403: apigen.ReplaceRefinementPromptAttachment403, 404: apigen.ReplaceRefinementPromptAttachment404, 413: apigen.ReplaceRefinementPromptAttachment413}.Of(a.replaceRefinementPromptAttachment(ctx, call))
}

// DeleteRefinementPromptAttachment answers DELETE /projects/api/refinements/{id}/prompt-attachments/{attachmentId}.
func (a API) DeleteRefinementPromptAttachment(ctx context.Context, call apigen.DeleteRefinementPromptAttachmentCall) (apigen.DeleteRefinementPromptAttachmentAnswer, error) {
	return app.Refusals[apigen.DeleteRefinementPromptAttachmentAnswer]{403: apigen.DeleteRefinementPromptAttachment403, 404: apigen.DeleteRefinementPromptAttachment404}.Of(a.deleteRefinementPromptAttachment(ctx, call))
}
