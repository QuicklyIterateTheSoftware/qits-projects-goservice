package work

import (
	"context"
	"net/http"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

func (s Service) dispatchWork(ctx context.Context, call apigen.DispatchWorkCall) (none apigen.DispatchWorkAnswer, _ error) {
	if err := refuseDeskAdminAlone(caller.From(ctx)); err != nil {
		return none, err
	}
	const shape = "a dispatch must be a JSON object: {\"mode\": \"FLOW\"} or {\"mode\": \"PHASE\"}"
	req, err := app.BodyOr(call.Body, shape)
	if err != nil {
		return none, err
	}
	asked, err := app.Member[string](req.Mode, "", "mode")
	if err != nil {
		return none, badRequest(shape)
	}
	// The 400 first, before the item is looked up (Java WorkDispatchController.dispatch).
	mode, err := parseMode(asked)
	if err != nil {
		return none, err
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	out, err := s.press(ctx, caller.From(ctx), e, mode, &req.Rule)
	if err != nil {
		return none, err
	}
	return apigen.DispatchWork200(apigen.WorkDispatchAnswer{Dispatch: out}), nil
}

func (s Service) getWorkDispatch(ctx context.Context, call apigen.GetWorkDispatchCall) (none apigen.GetWorkDispatchAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	if err := requireDispatchReader(caller.From(ctx), e.ProjectID); err != nil {
		return none, err
	}
	out, err := s.dispatchState(ctx, e)
	if err != nil {
		return none, err
	}
	return apigen.GetWorkDispatch200(apigen.WorkDispatchState{State: out}), nil
}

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

// refuseDeskAdminAlone is Java WorkDispatchController.refuseDeskAdminAlone
// (qits-3459): qits:desk-admin presses only beside qits:desk, as the
// delivery desk; a caller holding a wider role is judged by that role.
func refuseDeskAdminAlone(c caller.Caller) error {
	if c.Has(caller.DeskAdmin) && !c.Has(caller.Desk) && !platformWide(c) {
		return app.Errorf(http.StatusForbidden, "qits:desk-admin dispatches only beside qits:desk, as its project's delivery desk.")
	}
	return nil
}

// requireDispatchReader is Java WorkDispatchController.state's binding
// (qits-3459): every caller but a platform-wide one reads the dispatch
// state of its own project's items only, and an agent without the project
// claim that of every project's. The item is resolved first, so an
// unknown one is still a 404.
func requireDispatchReader(c caller.Caller, projectID string) error {
	if !platformWide(c) && !c.IsFreeAgent() && !c.CoversProject(projectID) {
		return app.Errorf(http.StatusForbidden, "This token may read the dispatch state of its own project's items only.")
	}
	return nil
}
