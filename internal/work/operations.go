package work

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// CreateWork answers POST /projects/api/work.
func (a API) CreateWork(ctx context.Context, call apigen.CreateWorkCall) (apigen.CreateWorkAnswer, error) {
	return app.Refusals[apigen.CreateWorkAnswer]{400: apigen.CreateWork400, 403: apigen.CreateWork403, 404: apigen.CreateWork404, 409: apigen.CreateWork409, 413: apigen.CreateWork413, 503: apigen.CreateWork503}.Of(a.createWork(ctx, call))
}

// GetWork answers GET /projects/api/work/{qualifiedId}.
func (a API) GetWork(ctx context.Context, call apigen.GetWorkCall) (apigen.GetWorkAnswer, error) {
	return app.Refusals[apigen.GetWorkAnswer]{404: apigen.GetWork404}.Of(a.getWork(ctx, call))
}

// PatchWork answers PATCH /projects/api/work/{qualifiedId}.
func (a API) PatchWork(ctx context.Context, call apigen.PatchWorkCall) (apigen.PatchWorkAnswer, error) {
	return app.Refusals[apigen.PatchWorkAnswer]{400: apigen.PatchWork400, 403: apigen.PatchWork403, 404: apigen.PatchWork404, 409: apigen.PatchWork409, 413: apigen.PatchWork413, 503: apigen.PatchWork503}.Of(a.patchWork(ctx, call))
}

// DeleteWork answers DELETE /projects/api/work/{qualifiedId}.
func (a API) DeleteWork(ctx context.Context, call apigen.DeleteWorkCall) (apigen.DeleteWorkAnswer, error) {
	return app.Refusals[apigen.DeleteWorkAnswer]{403: apigen.DeleteWork403, 404: apigen.DeleteWork404, 409: apigen.DeleteWork409, 500: apigen.DeleteWork500, 503: apigen.DeleteWork503}.Of(a.deleteWork(ctx, call))
}

// ReprioritizeWork answers PUT /projects/api/work/{qualifiedId}/priority.
func (a API) ReprioritizeWork(ctx context.Context, call apigen.ReprioritizeWorkCall) (apigen.ReprioritizeWorkAnswer, error) {
	return app.Refusals[apigen.ReprioritizeWorkAnswer]{400: apigen.ReprioritizeWork400, 403: apigen.ReprioritizeWork403, 404: apigen.ReprioritizeWork404, 409: apigen.ReprioritizeWork409, 413: apigen.ReprioritizeWork413, 503: apigen.ReprioritizeWork503}.Of(a.reprioritizeWork(ctx, call))
}

// GiveUpWorkBranch answers POST /projects/api/work/{qualifiedId}/given-up-branches.
func (a API) GiveUpWorkBranch(ctx context.Context, call apigen.GiveUpWorkBranchCall) (apigen.GiveUpWorkBranchAnswer, error) {
	return app.Refusals[apigen.GiveUpWorkBranchAnswer]{400: apigen.GiveUpWorkBranch400, 403: apigen.GiveUpWorkBranch403, 404: apigen.GiveUpWorkBranch404, 409: apigen.GiveUpWorkBranch409, 413: apigen.GiveUpWorkBranch413, 502: apigen.GiveUpWorkBranch502, 503: apigen.GiveUpWorkBranch503}.Of(a.giveUpWorkBranch(ctx, call))
}

// SweepStaleBranches answers POST /projects/api/work/stale-branches/sweep.
func (a API) SweepStaleBranches(ctx context.Context, call apigen.SweepStaleBranchesCall) (apigen.SweepStaleBranchesAnswer, error) {
	return app.Refusals[apigen.SweepStaleBranchesAnswer]{400: apigen.SweepStaleBranches400, 409: apigen.SweepStaleBranches409, 413: apigen.SweepStaleBranches413, 502: apigen.SweepStaleBranches502, 503: apigen.SweepStaleBranches503}.Of(a.sweepStaleBranches(ctx, call))
}

// ListWorkChildren answers GET /projects/api/work/{qualifiedId}/children.
func (a API) ListWorkChildren(ctx context.Context, call apigen.ListWorkChildrenCall) (apigen.ListWorkChildrenAnswer, error) {
	return app.Refusals[apigen.ListWorkChildrenAnswer]{404: apigen.ListWorkChildren404}.Of(a.listWorkChildren(ctx, call))
}

// CreateWorkChild answers POST /projects/api/work/{qualifiedId}/children.
func (a API) CreateWorkChild(ctx context.Context, call apigen.CreateWorkChildCall) (apigen.CreateWorkChildAnswer, error) {
	return app.Refusals[apigen.CreateWorkChildAnswer]{400: apigen.CreateWorkChild400, 403: apigen.CreateWorkChild403, 404: apigen.CreateWorkChild404, 409: apigen.CreateWorkChild409, 413: apigen.CreateWorkChild413, 503: apigen.CreateWorkChild503}.Of(a.createWorkChild(ctx, call))
}

// ListProjectWork answers GET /projects/api/projects/{project}/work.
func (a API) ListProjectWork(ctx context.Context, call apigen.ListProjectWorkCall) (apigen.ListProjectWorkAnswer, error) {
	return app.Refusals[apigen.ListProjectWorkAnswer]{400: apigen.ListProjectWork400, 404: apigen.ListProjectWork404, 409: apigen.ListProjectWork409}.Of(a.listProjectWork(ctx, call))
}

// ListWork answers GET /projects/api/work.
func (a API) ListWork(ctx context.Context, call apigen.ListWorkCall) (apigen.ListWorkAnswer, error) {
	return app.Refusals[apigen.ListWorkAnswer]{400: apigen.ListWork400, 404: apigen.ListWork404, 409: apigen.ListWork409}.Of(a.listWork(ctx, call))
}

// ListWrapperClosings answers GET /projects/api/projects/{project}/wrapper-closings.
func (a API) ListWrapperClosings(ctx context.Context, call apigen.ListWrapperClosingsCall) (apigen.ListWrapperClosingsAnswer, error) {
	return app.Refusals[apigen.ListWrapperClosingsAnswer]{404: apigen.ListWrapperClosings404, 409: apigen.ListWrapperClosings409, 502: apigen.ListWrapperClosings502, 503: apigen.ListWrapperClosings503}.Of(a.listWrapperClosings(ctx, call))
}

// ListProjectWorkBriefs answers GET /projects/api/projects/{project}/work/briefs.
func (a API) ListProjectWorkBriefs(ctx context.Context, call apigen.ListProjectWorkBriefsCall) (apigen.ListProjectWorkBriefsAnswer, error) {
	return app.Refusals[apigen.ListProjectWorkBriefsAnswer]{400: apigen.ListProjectWorkBriefs400, 404: apigen.ListProjectWorkBriefs404, 409: apigen.ListProjectWorkBriefs409}.Of(a.listProjectWorkBriefs(ctx, call))
}

// ListOrphanedWork answers GET /projects/api/projects/{project}/work/orphaned.
func (a API) ListOrphanedWork(ctx context.Context, call apigen.ListOrphanedWorkCall) (apigen.ListOrphanedWorkAnswer, error) {
	return app.Refusals[apigen.ListOrphanedWorkAnswer]{404: apigen.ListOrphanedWork404, 409: apigen.ListOrphanedWork409, 503: apigen.ListOrphanedWork503}.Of(a.listOrphanedWork(ctx, call))
}

// GetWorkQueue answers GET /projects/api/work/queue.
func (a API) GetWorkQueue(ctx context.Context, call apigen.GetWorkQueueCall) (apigen.GetWorkQueueAnswer, error) {
	return app.Refusals[apigen.GetWorkQueueAnswer]{}.Of(a.getWorkQueue(ctx, call))
}

// SetWorkStatus answers POST /projects/api/work/{qualifiedId}/status.
func (a API) SetWorkStatus(ctx context.Context, call apigen.SetWorkStatusCall) (apigen.SetWorkStatusAnswer, error) {
	return app.Refusals[apigen.SetWorkStatusAnswer]{400: apigen.SetWorkStatus400, 403: apigen.SetWorkStatus403, 404: apigen.SetWorkStatus404, 409: apigen.SetWorkStatus409, 413: apigen.SetWorkStatus413, 500: apigen.SetWorkStatus500, 503: apigen.SetWorkStatus503}.Of(a.setWorkStatus(ctx, call))
}

// PutWork answers PUT /projects/api/work/{qualifiedId}.
func (a API) PutWork(ctx context.Context, call apigen.PutWorkCall) (apigen.PutWorkAnswer, error) {
	return app.Refusals[apigen.PutWorkAnswer]{400: apigen.PutWork400, 403: apigen.PutWork403, 404: apigen.PutWork404, 409: apigen.PutWork409, 413: apigen.PutWork413, 500: apigen.PutWork500, 503: apigen.PutWork503}.Of(a.putWork(ctx, call))
}

// TransitionWork answers POST /projects/api/work/transition.
func (a API) TransitionWork(ctx context.Context, call apigen.TransitionWorkCall) (apigen.TransitionWorkAnswer, error) {
	return app.Refusals[apigen.TransitionWorkAnswer]{400: apigen.TransitionWork400, 403: apigen.TransitionWork403, 404: apigen.TransitionWork404, 409: apigen.TransitionWork409, 413: apigen.TransitionWork413, 500: apigen.TransitionWork500, 503: apigen.TransitionWork503}.Of(a.transitionWork(ctx, call))
}

// ListWorkComments answers GET /projects/api/work/{qualifiedId}/comments.
func (a API) ListWorkComments(ctx context.Context, call apigen.ListWorkCommentsCall) (apigen.ListWorkCommentsAnswer, error) {
	return app.Refusals[apigen.ListWorkCommentsAnswer]{404: apigen.ListWorkComments404}.Of(a.listWorkComments(ctx, call))
}

// AddWorkComment answers POST /projects/api/work/{qualifiedId}/comments.
func (a API) AddWorkComment(ctx context.Context, call apigen.AddWorkCommentCall) (apigen.AddWorkCommentAnswer, error) {
	return app.Refusals[apigen.AddWorkCommentAnswer]{400: invalid(apigen.AddWorkComment400), 403: apigen.AddWorkComment403, 404: apigen.AddWorkComment404, 409: apigen.AddWorkComment409, 413: apigen.AddWorkComment413}.Of(a.addWorkComment(ctx, call))
}

// EditWorkComment answers PATCH /projects/api/work/{qualifiedId}/comments/{commentId}.
func (a API) EditWorkComment(ctx context.Context, call apigen.EditWorkCommentCall) (apigen.EditWorkCommentAnswer, error) {
	return app.Refusals[apigen.EditWorkCommentAnswer]{400: apigen.EditWorkComment400, 403: apigen.EditWorkComment403, 404: apigen.EditWorkComment404, 409: apigen.EditWorkComment409, 413: apigen.EditWorkComment413}.Of(a.editWorkComment(ctx, call))
}

// DeleteWorkComment answers DELETE /projects/api/work/{qualifiedId}/comments/{commentId}.
func (a API) DeleteWorkComment(ctx context.Context, call apigen.DeleteWorkCommentCall) (apigen.DeleteWorkCommentAnswer, error) {
	return app.Refusals[apigen.DeleteWorkCommentAnswer]{403: apigen.DeleteWorkComment403, 404: apigen.DeleteWorkComment404, 409: apigen.DeleteWorkComment409}.Of(a.deleteWorkComment(ctx, call))
}

// SetWorkQueue answers PATCH /projects/api/work/queue.
func (a API) SetWorkQueue(ctx context.Context, call apigen.SetWorkQueueCall) (apigen.SetWorkQueueAnswer, error) {
	return app.Refusals[apigen.SetWorkQueueAnswer]{400: apigen.SetWorkQueue400, 403: apigen.SetWorkQueue403, 413: apigen.SetWorkQueue413}.Of(a.setWorkQueue(ctx, call))
}

// ListWorkLoads answers GET /projects/api/work/loads.
func (a API) ListWorkLoads(ctx context.Context, call apigen.ListWorkLoadsCall) (apigen.ListWorkLoadsAnswer, error) {
	return a.listWorkLoads(ctx, call)
}

// ListWorkers answers GET /projects/api/workers.
func (a API) ListWorkers(ctx context.Context, call apigen.ListWorkersCall) (apigen.ListWorkersAnswer, error) {
	return app.Refusals[apigen.ListWorkersAnswer]{503: apigen.ListWorkers503}.Of(a.listWorkers(ctx, call))
}

// CreateWorker answers POST /projects/api/workers.
func (a API) CreateWorker(ctx context.Context, call apigen.CreateWorkerCall) (apigen.CreateWorkerAnswer, error) {
	return app.Refusals[apigen.CreateWorkerAnswer]{400: apigen.CreateWorker400, 403: apigen.CreateWorker403, 404: apigen.CreateWorker404, 409: apigen.CreateWorker409, 413: apigen.CreateWorker413, 503: apigen.CreateWorker503}.Of(a.createWorker(ctx, call))
}

// EndWorker answers POST /projects/api/workers/{workerId}/end.
func (a API) EndWorker(ctx context.Context, call apigen.EndWorkerCall) (apigen.EndWorkerAnswer, error) {
	return app.Refusals[apigen.EndWorkerAnswer]{400: apigen.EndWorker400, 403: apigen.EndWorker403, 404: apigen.EndWorker404, 413: apigen.EndWorker413, 503: apigen.EndWorker503}.Of(a.endWorker(ctx, call))
}

// TransitionWorker answers POST /projects/api/workers/{workerId}/transition.
func (a API) TransitionWorker(ctx context.Context, call apigen.TransitionWorkerCall) (apigen.TransitionWorkerAnswer, error) {
	return app.Refusals[apigen.TransitionWorkerAnswer]{400: apigen.TransitionWorker400, 403: apigen.TransitionWorker403, 404: apigen.TransitionWorker404, 409: apigen.TransitionWorker409, 413: apigen.TransitionWorker413, 503: apigen.TransitionWorker503}.Of(a.transitionWorker(ctx, call))
}

// SetWorkBlocked answers POST /projects/api/work/{qualifiedId}/blocked.
func (a API) SetWorkBlocked(ctx context.Context, call apigen.SetWorkBlockedCall) (apigen.SetWorkBlockedAnswer, error) {
	return app.Refusals[apigen.SetWorkBlockedAnswer]{400: apigen.SetWorkBlocked400, 403: apigen.SetWorkBlocked403, 404: apigen.SetWorkBlocked404, 409: apigen.SetWorkBlocked409, 413: apigen.SetWorkBlocked413, 503: apigen.SetWorkBlocked503}.Of(a.setWorkBlocked(ctx, call))
}

// GetWorkAudit answers GET /projects/api/work/{qualifiedId}/audit.
func (a API) GetWorkAudit(ctx context.Context, call apigen.GetWorkAuditCall) (apigen.GetWorkAuditAnswer, error) {
	return app.Refusals[apigen.GetWorkAuditAnswer]{404: apigen.GetWorkAudit404}.Of(a.getWorkAudit(ctx, call))
}

// ListWorkWorkspaces answers GET /projects/api/work/{qualifiedId}/workspaces.
func (a API) ListWorkWorkspaces(ctx context.Context, call apigen.ListWorkWorkspacesCall) (apigen.ListWorkWorkspacesAnswer, error) {
	return app.Refusals[apigen.ListWorkWorkspacesAnswer]{404: apigen.ListWorkWorkspaces404}.Of(a.listWorkWorkspaces(ctx, call))
}

// ListProjectWorkWorkspaces answers GET /projects/api/projects/{project}/work/workspaces.
func (a API) ListProjectWorkWorkspaces(ctx context.Context, call apigen.ListProjectWorkWorkspacesCall) (apigen.ListProjectWorkWorkspacesAnswer, error) {
	return app.Refusals[apigen.ListProjectWorkWorkspacesAnswer]{400: apigen.ListProjectWorkWorkspaces400, 404: apigen.ListProjectWorkWorkspaces404, 409: apigen.ListProjectWorkWorkspaces409}.Of(a.listProjectWorkWorkspaces(ctx, call))
}

// ListWorkArchetypes answers GET /projects/api/work/archetypes.
func (a API) ListWorkArchetypes(ctx context.Context, call apigen.ListWorkArchetypesCall) (apigen.ListWorkArchetypesAnswer, error) {
	return app.Refusals[apigen.ListWorkArchetypesAnswer]{}.Of(a.listWorkArchetypes(ctx, call))
}

// GetWorkArchetypeSchema answers GET /projects/api/work/archetypes/{archetype}/schemas/{door}.
func (a API) GetWorkArchetypeSchema(ctx context.Context, call apigen.GetWorkArchetypeSchemaCall) (apigen.GetWorkArchetypeSchemaAnswer, error) {
	return app.Refusals[apigen.GetWorkArchetypeSchemaAnswer]{404: apigen.GetWorkArchetypeSchema404}.Of(a.getWorkArchetypeSchema(ctx, call))
}

// ReportWorkAgentWaiting answers POST /projects/api/work/{qualifiedId}/agent-waiting.
func (a API) ReportWorkAgentWaiting(ctx context.Context, call apigen.ReportWorkAgentWaitingCall) (apigen.ReportWorkAgentWaitingAnswer, error) {
	return app.Refusals[apigen.ReportWorkAgentWaitingAnswer]{400: apigen.ReportWorkAgentWaiting400, 404: apigen.ReportWorkAgentWaiting404, 409: apigen.ReportWorkAgentWaiting409, 413: apigen.ReportWorkAgentWaiting413}.Of(a.reportWorkAgentWaiting(ctx, call))
}

// ListWorkDossier answers GET /projects/api/work/{qualifiedId}/dossier.
func (a API) ListWorkDossier(ctx context.Context, call apigen.ListWorkDossierCall) (apigen.ListWorkDossierAnswer, error) {
	return app.Refusals[apigen.ListWorkDossierAnswer]{404: apigen.ListWorkDossier404}.Of(a.listWorkDossier(ctx, call))
}

// CreateWorkDossierPage answers POST /projects/api/work/{qualifiedId}/dossier.
func (a API) CreateWorkDossierPage(ctx context.Context, call apigen.CreateWorkDossierPageCall) (apigen.CreateWorkDossierPageAnswer, error) {
	return app.Refusals[apigen.CreateWorkDossierPageAnswer]{400: invalid(apigen.CreateWorkDossierPage400), 403: apigen.CreateWorkDossierPage403, 404: apigen.CreateWorkDossierPage404, 409: apigen.CreateWorkDossierPage409, 413: apigen.CreateWorkDossierPage413, 503: apigen.CreateWorkDossierPage503}.Of(a.createWorkDossierPage(ctx, call))
}

// GetWorkDossierPage answers GET /projects/api/work/{qualifiedId}/dossier/{page}.
func (a API) GetWorkDossierPage(ctx context.Context, call apigen.GetWorkDossierPageCall) (apigen.GetWorkDossierPageAnswer, error) {
	return app.Refusals[apigen.GetWorkDossierPageAnswer]{404: apigen.GetWorkDossierPage404}.Of(a.getWorkDossierPage(ctx, call))
}

// PutWorkDossierPage answers PUT /projects/api/work/{qualifiedId}/dossier/{page}.
func (a API) PutWorkDossierPage(ctx context.Context, call apigen.PutWorkDossierPageCall) (apigen.PutWorkDossierPageAnswer, error) {
	return app.Refusals[apigen.PutWorkDossierPageAnswer]{400: apigen.PutWorkDossierPage400, 403: apigen.PutWorkDossierPage403, 404: apigen.PutWorkDossierPage404, 409: conflicts(apigen.PutWorkDossierPage409), 413: apigen.PutWorkDossierPage413, 503: apigen.PutWorkDossierPage503}.Of(a.putWorkDossierPage(ctx, call))
}

// MoveWorkDossierPage answers POST /projects/api/work/{qualifiedId}/dossier/{page}/move.
func (a API) MoveWorkDossierPage(ctx context.Context, call apigen.MoveWorkDossierPageCall) (apigen.MoveWorkDossierPageAnswer, error) {
	return app.Refusals[apigen.MoveWorkDossierPageAnswer]{400: apigen.MoveWorkDossierPage400, 403: apigen.MoveWorkDossierPage403, 404: apigen.MoveWorkDossierPage404, 409: apigen.MoveWorkDossierPage409, 413: apigen.MoveWorkDossierPage413, 503: apigen.MoveWorkDossierPage503}.Of(a.moveWorkDossierPage(ctx, call))
}

// DeleteWorkDossierPage answers DELETE /projects/api/work/{qualifiedId}/dossier/{page}.
func (a API) DeleteWorkDossierPage(ctx context.Context, call apigen.DeleteWorkDossierPageCall) (apigen.DeleteWorkDossierPageAnswer, error) {
	return app.Refusals[apigen.DeleteWorkDossierPageAnswer]{403: apigen.DeleteWorkDossierPage403, 404: apigen.DeleteWorkDossierPage404, 409: apigen.DeleteWorkDossierPage409, 503: apigen.DeleteWorkDossierPage503}.Of(a.deleteWorkDossierPage(ctx, call))
}

// InlineWorkDossierAsset answers POST /projects/api/work/{qualifiedId}/dossier-assets.
func (a API) InlineWorkDossierAsset(ctx context.Context, call apigen.InlineWorkDossierAssetCall) (apigen.InlineWorkDossierAssetAnswer, error) {
	return app.Refusals[apigen.InlineWorkDossierAssetAnswer]{400: invalid(apigen.InlineWorkDossierAsset400), 403: apigen.InlineWorkDossierAsset403, 404: apigen.InlineWorkDossierAsset404, 409: apigen.InlineWorkDossierAsset409, 413: apigen.InlineWorkDossierAsset413, 503: apigen.InlineWorkDossierAsset503}.Of(a.inlineWorkDossierAsset(ctx, call))
}

// ListWorkDossierAssets answers GET /projects/api/work/{qualifiedId}/dossier-assets.
func (a API) ListWorkDossierAssets(ctx context.Context, call apigen.ListWorkDossierAssetsCall) (apigen.ListWorkDossierAssetsAnswer, error) {
	return app.Refusals[apigen.ListWorkDossierAssetsAnswer]{404: apigen.ListWorkDossierAssets404}.Of(a.listWorkDossierAssets(ctx, call))
}

// ListAllOrphanedWork answers GET /projects/api/work/orphaned.
func (a API) ListAllOrphanedWork(ctx context.Context, call apigen.ListAllOrphanedWorkCall) (apigen.ListAllOrphanedWorkAnswer, error) {
	return app.Refusals[apigen.ListAllOrphanedWorkAnswer]{400: apigen.ListAllOrphanedWork400, 404: apigen.ListAllOrphanedWork404, 409: apigen.ListAllOrphanedWork409, 503: apigen.ListAllOrphanedWork503}.Of(a.listAllOrphanedWork(ctx, call))
}

// ListAllWrapperClosings answers GET /projects/api/wrapper-closings.
func (a API) ListAllWrapperClosings(ctx context.Context, call apigen.ListAllWrapperClosingsCall) (apigen.ListAllWrapperClosingsAnswer, error) {
	return app.Refusals[apigen.ListAllWrapperClosingsAnswer]{400: apigen.ListAllWrapperClosings400, 404: apigen.ListAllWrapperClosings404, 409: apigen.ListAllWrapperClosings409, 502: apigen.ListAllWrapperClosings502, 503: apigen.ListAllWrapperClosings503}.Of(a.listAllWrapperClosings(ctx, call))
}
