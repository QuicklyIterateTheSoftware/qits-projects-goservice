package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What the doors, the trigger sweep and the named agents ask of a project's
// agents while qits-workspaces runs them. Each answers in the words the
// desk's daemon does, so nobody who asks has to know which side runs them.

// runs: qits-workspaces has the project's agents.
func (s *Service) runs(ctx context.Context, projectID string) bool {
	row, ok, err := s.deskOf(ctx, projectID)
	return err == nil && ok && row.OnWorkspaces && s.Runner != nil
}

// remember keeps who the agents are.
func (s *Service) remember(ctx context.Context, projectID string, running []workspaces.RunningAgent) {
	err := s.inTx(ctx, func(q *store.Queries) error {
		names := make([]string, 0, len(running))
		for _, a := range running {
			names = append(names, a.Name)
			if err := q.SaveRunnerAgent(ctx, store.SaveRunnerAgentParams{ProjectID: projectID, Name: a.Name, AgentID: a.AgentID,
				TokenSubject: a.TokenSubject}); err != nil {
				return err
			}
		}
		return q.DeleteRunnerAgentsBut(ctx, store.DeleteRunnerAgentsButParams{ProjectID: projectID, Names: names})
	})
	if err != nil {
		s.D.Log.Warn("could not keep who the project's agents are; the next pass does", "project", projectID, "error", err)
	}
}

// running are the project's agents by name, as they are now.
func (s *Service) running(ctx context.Context, projectID string) (map[string]workspaces.RunningAgent, error) {
	list, err := s.Runner.ProjectAgents(ctx, resolve.SlugOrID(ctx, s.q(), projectID))
	if err != nil {
		return nil, err
	}
	s.remember(ctx, projectID, list)
	out := map[string]workspaces.RunningAgent{}
	for _, a := range list {
		out[a.Name] = a
	}
	return out, nil
}

// RoomAgent is the agent at qits-workspaces that runs the refinement session
// of the item with this qualified id; nil while that service runs none.
func (s *Service) RoomAgent(ctx context.Context, projectID, qualifiedID string) *string {
	if !s.runs(ctx, projectID) {
		return nil
	}
	a, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: projectID, Name: roomAgent(qualifiedID)})
	if err != nil {
		return nil
	}
	return &a.AgentID
}

const notThere = "qits-workspaces has not started this agent yet."

// tell hands the agent name text.
func (s *Service) tell(ctx context.Context, projectID, name, text string) error {
	a, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: projectID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotThere
	}
	if err != nil {
		return err
	}
	return s.Runner.PromptProjectAgent(ctx, a.AgentID, text)
}

var errNotThere = errors.New(notThere)

// told is what a door answers of a prompt. qits-workspaces keeps it until
// the agent's session took it, so it is queued, also for an idle agent.
func told(err error) Reply {
	var refused *workspaces.Refused
	switch {
	case err == nil:
		return Reply{Status: http.StatusOK, Verbatim: []byte(`{"commandId":null,"state":null,"delivered":false,"queued":true,"position":null}`)}
	case errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusConflict):
		return Reply{Status: refused.Status, Message: refused.Message}
	}
	return Reply{Status: http.StatusServiceUnavailable, Message: "The project's agent could not be told: " + err.Error()}
}

// PromptDesk tells the project's desk text, wherever it runs.
func (s *Service) PromptDesk(ctx context.Context, projectID, text string) Reply {
	if s.runs(ctx, projectID) {
		return told(s.tell(ctx, projectID, DeskAgent.Name, text))
	}
	return s.relay(ctx, projectID, http.MethodPost, deskPrompt, textBody(text), false)
}

// lastAnswer is the agent's last answer as the desk's daemon words it.
func (s *Service) lastAnswer(ctx context.Context, projectID, name string) Reply {
	running, err := s.running(ctx, projectID)
	if err != nil {
		return Reply{Status: http.StatusServiceUnavailable, Message: "The project's agents could not be read: " + err.Error()}
	}
	a, ok := running[name]
	if !ok {
		return Reply{Status: http.StatusServiceUnavailable, Message: notThere}
	}
	answer, err := s.Runner.ProjectAgentAnswer(ctx, resolve.SlugOrID(ctx, s.q(), projectID), name)
	if err != nil {
		return Reply{Status: http.StatusServiceUnavailable, Message: "The agent's answer could not be read: " + err.Error()}
	}
	raw, err := json.Marshal(map[string]*string{"commandId": a.CommandID, "sessionId": answer.SessionID, "state": a.Activity,
		"text": answer.Text, "at": answer.At})
	if err != nil {
		return Reply{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	return Reply{Status: http.StatusOK, Verbatim: raw}
}

// stateOf is a running agent's state as the named agents' door words it.
func stateOf(a workspaces.RunningAgent) string {
	switch {
	case a.RunState == Stopped:
		return agentStopped
	case a.StartRefusal != nil:
		return agentFailed
	case a.RunState != Running || a.CommandID == nil:
		return agentStarting
	case busy(text(a.Activity)):
		return agentBusy
	}
	return agentIdle
}

// runnerPrompt, runnerTurn: the trigger sweep's prompt and its confirmation.
// The message's own confirmation replaces the search of the transcript: a
// window is taken once its agent has nothing unheard any more. Nothing has to
// press Enter there.
func (p Prompter) runnerPrompt(ctx context.Context, projectID, msg string) desktriggers.Outcome {
	err := p.S.tell(ctx, projectID, DeskAgent.Name, msg)
	var refused *workspaces.Refused
	switch {
	case err == nil:
		return desktriggers.Outcome{Kind: desktriggers.PromptQueued}
	case errors.As(err, &refused) && refused.Status == http.StatusBadRequest:
		return desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Status: http.StatusBadRequest, Detail: refused.Message}
	case errors.As(err, &refused):
		return desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: int32(refused.Status), Detail: refused.Message}
	}
	// It may have been taken before the call broke off. It is said again:
	// a doubled message costs a turn, a lost one is worse (qits-4770).
	return desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: err.Error()}
}

func (p Prompter) runnerTurn(ctx context.Context, projectID string) desktriggers.Reading {
	running, err := p.S.running(ctx, projectID)
	if err != nil {
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: err.Error()}
	}
	a, ok := running[DeskAgent.Name]
	switch {
	case !ok:
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: notThere}
	case a.MessageUnheard:
		r := desktriggers.Reading{Kind: desktriggers.TurnAnswered, Queued: true, KeptCommandID: text(a.CommandID)}
		// An idle session that does not take it is an outage the sweep files; one that is not up yet is not idle.
		if state := stateOf(a); state == agentIdle {
			r.IdleSince = a.WaitingSince
		}
		return r
	}
	now := p.S.D.Clock()
	return desktriggers.Reading{Kind: desktriggers.TurnAnswered, TakenAt: &now, KeptCommandID: text(a.CommandID)}
}

// runnerRest goes by what qits-workspaces itself delivers its agents' messages
// by: waitingSince, which it sets when a turn ends and clears when one begins.
// The activity says it only of a session that was started anew and has had no
// turn yet; after a turn it also reads WAITING, once the harness reminds of its
// idle prompt, or BUSY, while background work of the desk goes on.
func (p Prompter) runnerRest(ctx context.Context, projectID string) desktriggers.Rest {
	running, err := p.S.running(ctx, projectID)
	a, ok := running[DeskAgent.Name]
	if err != nil || !ok || a.MessageUnheard {
		return desktriggers.Rest{}
	}
	switch stateOf(a) {
	case agentIdle, agentBusy: // its session is up
		return desktriggers.Rest{Idle: a.WaitingSince != nil || text(a.Activity) == daemon.ActivityIdle, Since: a.WaitingSince}
	}
	return desktriggers.Rest{}
}

// runnerViews are the desk and every named agent, in their order.
func (s *Service) runnerViews(ctx context.Context, projectID string) ([]AgentView, error) {
	running, err := s.running(ctx, projectID)
	if err != nil {
		return nil, app.Errorf(http.StatusServiceUnavailable, "The project's agents could not be read: %s", err.Error())
	}
	out := make([]AgentView, 0, len(Agents))
	for _, a := range Agents {
		v := AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, agentStopped), SessionID: nil, CommandID: nil}
		if r, ok := running[a.Name]; ok {
			v.State, v.SessionID, v.CommandID, v.AgentID = enum.Of(apigen.ParseNamedAgentState, stateOf(r)), r.SessionID, r.CommandID, r.AgentID
		}
		out = append(out, v)
	}
	return out, nil
}

// deskAnswer is the desk's last answer, wherever it runs.
func (s *Service) deskAnswer(ctx context.Context, projectID string) Reply {
	if s.runs(ctx, projectID) {
		return s.lastAnswer(ctx, projectID, DeskAgent.Name)
	}
	return s.relay(ctx, projectID, http.MethodGet, deskLastAnswer, nil, true)
}

// runnerState is the state of a desk that qits-workspaces runs: RUNNING once
// a wanted agent's session is up, PROVISIONING until then. It has no daemon
// of this service, so none is reported.
func (s *Service) runnerState(ctx context.Context, p store.Project, row store.FrontDesk) State {
	out := State{RuntimeStatus: apigen.AgentRuntimeStatusStopped, Lifecycle: enum.Of(apigen.ParseFrontDeskLifecycle,
		p.FrontDeskLifecycle), DaemonConnected: false, DaemonVersion: nil, PinnedDaemonVersion: nil, DaemonVersionStale: false,
		FailureDetail: nil, TargetID: nil, TargetName: nil, QueuedAt: nil}
	if row.Desired != Running {
		return out
	}
	out.RuntimeStatus = apigen.AgentRuntimeStatusProvisioning
	running, err := s.running(ctx, p.ID)
	if err != nil {
		detail := "qits-workspaces could not be asked: " + err.Error()
		out.FailureDetail = &detail
		return out
	}
	for _, a := range running {
		switch stateOf(a) {
		case agentIdle, agentBusy:
			out.RuntimeStatus, out.FailureDetail = apigen.AgentRuntimeStatusRunning, nil
			return out
		case agentFailed:
			out.FailureDetail = a.StartRefusal
		}
	}
	return out
}
