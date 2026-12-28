package work

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

func (s Service) reportWorkAgentWaiting(ctx context.Context, call apigen.ReportWorkAgentWaitingCall) (none apigen.ReportWorkAgentWaitingAnswer, _ error) {
	const shape = "an agent-waiting report must be a JSON object"
	f, err := app.BodyOr(call.Body, shape)
	if err != nil {
		return none, err
	}
	waiting, err := app.Member[bool](f.Waiting, "", "waiting")
	if err != nil {
		return none, badRequest(shape)
	}
	if waiting == nil {
		return none, badRequest("waiting is required: true or false.")
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	if err := s.reportWaiting(ctx, e.ID, *waiting, f); err != nil {
		return none, err
	}
	return apigen.ReportWorkAgentWaiting204(), nil
}

// platformWide: qits:admin, qits:admin-agent or qits:system, which reach
// every project.
func platformWide(c caller.Caller) bool {
	return c.HasAny(caller.Admin, caller.AdminAgent, caller.System)
}
