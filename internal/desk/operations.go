package desk

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ *Service }

// EnsureFrontDesk answers POST /projects/api/projects/{projectId}/agent-container/ensure.
func (a API) EnsureFrontDesk(ctx context.Context, call apigen.EnsureFrontDeskCall) (apigen.EnsureFrontDeskAnswer, error) {
	return app.Refusals[apigen.EnsureFrontDeskAnswer]{403: apigen.EnsureFrontDesk403, 404: apigen.EnsureFrontDesk404, 409: apigen.EnsureFrontDesk409, 500: apigen.EnsureFrontDesk500, 503: apigen.EnsureFrontDesk503}.Of(a.ensureFrontDesk(ctx, call))
}

// StopFrontDesk answers POST /projects/api/projects/{projectId}/agent-container/stop.
func (a API) StopFrontDesk(ctx context.Context, call apigen.StopFrontDeskCall) (apigen.StopFrontDeskAnswer, error) {
	return app.Refusals[apigen.StopFrontDeskAnswer]{403: apigen.StopFrontDesk403, 404: apigen.StopFrontDesk404, 409: apigen.StopFrontDesk409, 500: apigen.StopFrontDesk500, 503: apigen.StopFrontDesk503}.Of(a.stopFrontDesk(ctx, call))
}

// GetFrontDesk answers GET /projects/api/projects/{projectId}/agent-container.
func (a API) GetFrontDesk(ctx context.Context, call apigen.GetFrontDeskCall) (apigen.GetFrontDeskAnswer, error) {
	return app.Refusals[apigen.GetFrontDeskAnswer]{403: apigen.GetFrontDesk403, 404: apigen.GetFrontDesk404, 409: apigen.GetFrontDesk409}.Of(a.getFrontDesk(ctx, call))
}

// DeleteFrontDesk answers DELETE /projects/api/projects/{projectId}/agent-container.
func (a API) DeleteFrontDesk(ctx context.Context, call apigen.DeleteFrontDeskCall) (apigen.DeleteFrontDeskAnswer, error) {
	return app.Refusals[apigen.DeleteFrontDeskAnswer]{403: apigen.DeleteFrontDesk403, 404: apigen.DeleteFrontDesk404, 409: apigen.DeleteFrontDesk409}.Of(a.deleteFrontDesk(ctx, call))
}

// ListAgents answers GET /projects/api/projects/{projectId}/agents.
func (a API) ListAgents(ctx context.Context, call apigen.ListAgentsCall) (apigen.ListAgentsAnswer, error) {
	return app.Refusals[apigen.ListAgentsAnswer]{403: apigen.ListAgents403, 404: apigen.ListAgents404, 503: apigen.ListAgents503}.Of(a.listAgents(ctx, call))
}

// StartAgent answers POST /projects/api/projects/{projectId}/agents/{name}/start.
func (a API) StartAgent(ctx context.Context, call apigen.StartAgentCall) (apigen.StartAgentAnswer, error) {
	return app.Refusals[apigen.StartAgentAnswer]{403: agentRefusal(apigen.StartAgent403), 404: agentRefusal(apigen.StartAgent404), 409: agentRefusal(apigen.StartAgent409), 500: agentRefusal(apigen.StartAgent500), 503: agentRefusal(apigen.StartAgent503)}.Of(a.startAgent(ctx, call))
}

// ListDeskTriggerMessages answers GET /projects/api/projects/{projectId}/desk-triggers.
func (a API) ListDeskTriggerMessages(ctx context.Context, call apigen.ListDeskTriggerMessagesCall) (apigen.ListDeskTriggerMessagesAnswer, error) {
	return app.Refusals[apigen.ListDeskTriggerMessagesAnswer]{400: apigen.ListDeskTriggerMessages400, 403: apigen.ListDeskTriggerMessages403, 404: apigen.ListDeskTriggerMessages404}.Of(a.listDeskTriggerMessages(ctx, call))
}

// ListLaunchPins answers GET /projects/api/pins.
func (a API) ListLaunchPins(ctx context.Context, call apigen.ListLaunchPinsCall) (apigen.ListLaunchPinsAnswer, error) {
	return app.Refusals[apigen.ListLaunchPinsAnswer]{}.Of(a.listLaunchPins(ctx, call))
}
