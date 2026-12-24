package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What the doors, the trigger sweep and the named agents ask of a project's
// agents, which qits-workspaces runs.

// runs: qits-workspaces was told of the project's agents.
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
	if !s.runs(ctx, projectID) {
		return errNotThere
	}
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

// prompt tells the agent text and is what a door answers of it.
// qits-workspaces keeps the text until the agent's session took it, so it is
// queued, also for an idle agent. The command it goes to is null while the
// agent has none, or when it cannot be read: the text is with it all the same.
func (s *Service) prompt(ctx context.Context, projectID, name, said string) Reply {
	err := s.tell(ctx, projectID, name, said)
	var refused *workspaces.Refused
	switch {
	case errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusConflict):
		return Reply{Status: refused.Status, Message: refused.Message}
	case err != nil:
		return Reply{Status: http.StatusServiceUnavailable, Message: "The project's agent could not be told: " + err.Error()}
	}
	out := apigen.NamedAgentPromptResponse{CommandID: nil, State: agentStarting, Delivered: false, Queued: true, Position: nil}
	if running, err := s.running(ctx, projectID); err == nil {
		if a, ok := running[name]; ok {
			out.CommandID, out.State = a.CommandID, stateOf(a)
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return Reply{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	return Reply{Status: http.StatusOK, Verbatim: raw}
}

// lastAnswer is the agent's last answer (Java FrontDeskPrompter.lastAnswer
// and NamedAgentHost.lastAnswer).
func (s *Service) lastAnswer(ctx context.Context, projectID, name string) Reply {
	if !s.runs(ctx, projectID) {
		return Reply{Status: http.StatusServiceUnavailable, Message: notThere}
	}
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

// Prompter is the desk trigger sweep's way into a project's desk (Java
// FrontDeskPrompter.prompt and turn). No method fails.
type Prompter struct{ S *Service }

var _ desktriggers.Prompter = Prompter{}

// Prompt hands the desk msg.
func (p Prompter) Prompt(ctx context.Context, projectID, msg string) desktriggers.Outcome {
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

// Turn reads whether the desk took the message. qits-workspaces confirms it
// itself, so no transcript is searched for the marker: a window is taken once
// the desk has nothing unheard any more.
func (p Prompter) Turn(ctx context.Context, projectID, _ string, _ *string) desktriggers.Reading {
	if !p.S.runs(ctx, projectID) {
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: notThere}
	}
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

// Submit presses no Enter: qits-workspaces types the desk's messages itself.
func (p Prompter) Submit(context.Context, string) string {
	return "qits-workspaces runs the desk and types its messages itself."
}

// Rest goes by what qits-workspaces itself delivers its agents' messages
// by: waitingSince, which it sets when a turn ends and clears when one begins.
// The activity says it only of a session that was started anew and has had no
// turn yet; after a turn it also reads WAITING, once the harness reminds of its
// idle prompt, or BUSY, while background work of the desk goes on.
func (p Prompter) Rest(ctx context.Context, projectID string) desktriggers.Rest {
	if !p.S.runs(ctx, projectID) {
		return desktriggers.Rest{}
	}
	running, err := p.S.running(ctx, projectID)
	a, ok := running[DeskAgent.Name]
	if err != nil || !ok || a.MessageUnheard {
		return desktriggers.Rest{}
	}
	switch stateOf(a) {
	case agentIdle, agentBusy: // its session is up
		return desktriggers.Rest{Idle: a.WaitingSince != nil || text(a.Activity) == activityIdle, Since: a.WaitingSince}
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

// runnerState is the state of a desk that qits-workspaces runs, and its detail:
// RUNNING once a wanted agent's session is up, PROVISIONING until then.
func (s *Service) runnerState(ctx context.Context, p store.Project, row store.GetFrontDeskRow) (string, *string) {
	if row.Desired != Running {
		return Stopped, nil
	}
	running, err := s.running(ctx, p.ID)
	if err != nil {
		detail := "qits-workspaces could not be asked: " + err.Error()
		return deskProvisioning, &detail
	}
	var detail *string
	for _, a := range running {
		switch stateOf(a) {
		case agentIdle, agentBusy:
			return Running, nil
		case agentFailed:
			detail = a.StartRefusal
		}
	}
	return deskProvisioning, detail
}
