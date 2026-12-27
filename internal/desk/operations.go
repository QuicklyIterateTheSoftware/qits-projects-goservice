package desk

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ *Service }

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

// GetDeskOpening answers GET /projects/api/projects/{projectId}/desk-opening.
func (a API) GetDeskOpening(ctx context.Context, call apigen.GetDeskOpeningCall) (apigen.GetDeskOpeningAnswer, error) {
	return app.Refusals[apigen.GetDeskOpeningAnswer]{403: apigen.GetDeskOpening403, 404: apigen.GetDeskOpening404}.Of(a.getDeskOpening(ctx, call))
}

// ListLaunchPins answers GET /projects/api/pins.
func (a API) ListLaunchPins(ctx context.Context, call apigen.ListLaunchPinsCall) (apigen.ListLaunchPinsAnswer, error) {
	return app.Refusals[apigen.ListLaunchPinsAnswer]{}.Of(a.listLaunchPins(ctx, call))
}
