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

// SetNamedAgentHarness answers PUT /projects/api/projects/{projectId}/agents/{name}/harness.
func (a API) SetNamedAgentHarness(ctx context.Context, call apigen.SetNamedAgentHarnessCall) (apigen.SetNamedAgentHarnessAnswer, error) {
	return app.Refusals[apigen.SetNamedAgentHarnessAnswer]{400: apigen.SetNamedAgentHarness400, 403: apigen.SetNamedAgentHarness403, 404: apigen.SetNamedAgentHarness404, 409: apigen.SetNamedAgentHarness409, 413: apigen.SetNamedAgentHarness413}.Of(a.setNamedAgentHarness(ctx, call))
}

// ListDeskTriggerMessages answers GET /projects/api/projects/{projectId}/desk-triggers.
func (a API) ListDeskTriggerMessages(ctx context.Context, call apigen.ListDeskTriggerMessagesCall) (apigen.ListDeskTriggerMessagesAnswer, error) {
	return app.Refusals[apigen.ListDeskTriggerMessagesAnswer]{400: apigen.ListDeskTriggerMessages400, 403: apigen.ListDeskTriggerMessages403, 404: apigen.ListDeskTriggerMessages404}.Of(a.listDeskTriggerMessages(ctx, call))
}

// GetDeskOpening answers GET /projects/api/projects/{projectId}/desk-opening.
func (a API) GetDeskOpening(ctx context.Context, call apigen.GetDeskOpeningCall) (apigen.GetDeskOpeningAnswer, error) {
	return app.Refusals[apigen.GetDeskOpeningAnswer]{403: apigen.GetDeskOpening403, 404: apigen.GetDeskOpening404}.Of(a.getDeskOpening(ctx, call))
}

// GetFrontDeskConversation answers GET /projects/api/projects/{projectId}/front-desk/conversation.
func (a API) GetFrontDeskConversation(ctx context.Context, call apigen.GetFrontDeskConversationCall) (apigen.GetFrontDeskConversationAnswer, error) {
	return app.Refusals[apigen.GetFrontDeskConversationAnswer]{403: apigen.GetFrontDeskConversation403, 404: apigen.GetFrontDeskConversation404}.Of(a.getConversation(ctx, call))
}

// RequestNewFrontDeskConversation answers POST /projects/api/projects/{projectId}/front-desk/conversation.
func (a API) RequestNewFrontDeskConversation(ctx context.Context, call apigen.RequestNewFrontDeskConversationCall) (apigen.RequestNewFrontDeskConversationAnswer, error) {
	return app.Refusals[apigen.RequestNewFrontDeskConversationAnswer]{400: apigen.RequestNewFrontDeskConversation400, 403: apigen.RequestNewFrontDeskConversation403, 404: apigen.RequestNewFrontDeskConversation404, 409: apigen.RequestNewFrontDeskConversation409}.Of(a.requestNewConversation(ctx, call))
}

// ChooseFrontDeskHarness answers PUT /projects/api/projects/{projectId}/front-desk/harness.
func (a API) ChooseFrontDeskHarness(ctx context.Context, call apigen.ChooseFrontDeskHarnessCall) (apigen.ChooseFrontDeskHarnessAnswer, error) {
	return app.Refusals[apigen.ChooseFrontDeskHarnessAnswer]{400: apigen.ChooseFrontDeskHarness400, 403: apigen.ChooseFrontDeskHarness403, 404: apigen.ChooseFrontDeskHarness404, 409: apigen.ChooseFrontDeskHarness409}.Of(a.chooseHarness(ctx, call))
}

// CancelNewFrontDeskConversation answers DELETE /projects/api/projects/{projectId}/front-desk/conversation.
func (a API) CancelNewFrontDeskConversation(ctx context.Context, call apigen.CancelNewFrontDeskConversationCall) (apigen.CancelNewFrontDeskConversationAnswer, error) {
	return app.Refusals[apigen.CancelNewFrontDeskConversationAnswer]{403: apigen.CancelNewFrontDeskConversation403, 404: apigen.CancelNewFrontDeskConversation404}.Of(a.cancelNewConversation(ctx, call))
}

// ListLaunchPins answers GET /projects/api/pins.
func (a API) ListLaunchPins(ctx context.Context, call apigen.ListLaunchPinsCall) (apigen.ListLaunchPinsAnswer, error) {
	return app.Refusals[apigen.ListLaunchPinsAnswer]{}.Of(a.listLaunchPins(ctx, call))
}
