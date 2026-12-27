package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What the doors, the trigger sweep and the named agents ask of the agents,
// which qits-workspaces runs for the home. Whichever project is asked for, they
// are the same ones (qits-5404).

// runs is the home, once qits-workspaces was told of its agents.
func (s *Service) runs(ctx context.Context) (store.Project, bool) {
	if s.Runner == nil {
		return store.Project{}, false
	}
	home, ok, err := s.home(ctx)
	if err != nil || !ok {
		return store.Project{}, false
	}
	row, ok, err := s.deskOf(ctx, home.ID)
	return home, err == nil && ok && row.OnWorkspaces
}

// remember keeps who the agents are.
func (s *Service) remember(ctx context.Context, projectID string, running []workspaces.RunningAgent) {
	s.nameless.saw(running, s.D.Clock())
	err := s.inTx(ctx, func(q *store.Queries) error {
		names, now := make([]string, 0, len(running)), s.D.Clock()
		for _, a := range running {
			names = append(names, a.Name)
			if err := q.SaveRunnerAgent(ctx, store.SaveRunnerAgentParams{ProjectID: projectID, Name: a.Name, AgentID: a.AgentID,
				TokenSubject: a.TokenSubject, LastActiveAt: lastActive(a, now)}); err != nil {
				return err
			}
		}
		return q.DeleteRunnerAgentsBut(ctx, store.DeleteRunnerAgentsButParams{ProjectID: projectID, Names: names})
	})
	if err != nil {
		s.D.Log.Warn("could not keep who the project's agents are; the next pass does", "project", projectID, "error", err)
	}
}

// running are the home's agents by name, as they are now.
func (s *Service) running(ctx context.Context, home store.Project) (map[string]workspaces.RunningAgent, error) {
	list, err := s.Runner.ProjectAgents(ctx, home.Slug)
	if err != nil {
		return nil, err
	}
	s.remember(ctx, home.ID, list)
	out := map[string]workspaces.RunningAgent{}
	for _, a := range list {
		out[a.Name] = a
	}
	return out, nil
}

// RoomAgent is the agent at qits-workspaces that runs the refinement session
// of the item with this qualified id; nil while that service runs none. It is
// the home's, whatever project the item is of.
func (s *Service) RoomAgent(ctx context.Context, _, qualifiedID string) *string {
	home, ok := s.runs(ctx)
	if !ok {
		return nil
	}
	a, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: home.ID, Name: roomAgent(qualifiedID)})
	if err != nil {
		return nil
	}
	return &a.AgentID
}

// RoomAgents is RoomAgent of many items at once, of any project. A qualified id is of one project, so the
// agent's name is too.
func (s *Service) RoomAgents(ctx context.Context, qualifiedIDs []string) map[string]string {
	if s.Runner == nil || len(qualifiedIDs) == 0 {
		return nil
	}
	names := make([]string, 0, len(qualifiedIDs))
	for _, id := range qualifiedIDs {
		names = append(names, roomAgent(id))
	}
	rows, err := s.q().ListRunnerAgentsNamed(ctx, store.ListRunnerAgentsNamedParams{ProjectSlug: caller.PlatformProject, Names: names})
	if err != nil {
		s.D.Log.Warn("could not read the agents of the refinement rooms", "error", err)
		return nil
	}
	byName := map[string]string{}
	for _, a := range rows {
		byName[a.Name] = a.AgentID
	}
	out := map[string]string{}
	for i, id := range qualifiedIDs {
		if agent, ok := byName[names[i]]; ok {
			out[id] = agent
		}
	}
	return out
}

const notThere = "qits-workspaces has not started this agent yet."

// tell hands the agent name text.
func (s *Service) tell(ctx context.Context, name, text string) error {
	home, ok := s.runs(ctx)
	if !ok {
		return errNotThere
	}
	a, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: home.ID, Name: name})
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
func (s *Service) prompt(ctx context.Context, name, said string) Reply {
	err := s.tell(ctx, name, said)
	var refused *workspaces.Refused
	switch {
	case errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusConflict):
		return Reply{Status: refused.Status, Message: refused.Message}
	case err != nil:
		return Reply{Status: http.StatusServiceUnavailable, Message: "The project's agent could not be told: " + err.Error()}
	}
	out := apigen.NamedAgentPromptResponse{CommandID: nil, State: apigen.NamedAgentStateStarting.String(), Delivered: false, Queued: true, Position: nil}
	if home, ok := s.runs(ctx); ok {
		if running, err := s.running(ctx, home); err == nil {
			if a, ok := running[name]; ok {
				out.CommandID, out.State = a.CommandID, stateOf(a).String()
			}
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
func (s *Service) lastAnswer(ctx context.Context, name string) Reply {
	home, ok := s.runs(ctx)
	if !ok {
		return Reply{Status: http.StatusServiceUnavailable, Message: notThere}
	}
	running, err := s.running(ctx, home)
	if err != nil {
		return Reply{Status: http.StatusServiceUnavailable, Message: "The project's agents could not be read: " + err.Error()}
	}
	a, ok := running[name]
	if !ok {
		return Reply{Status: http.StatusServiceUnavailable, Message: notThere}
	}
	answer, err := s.Runner.ProjectAgentAnswer(ctx, home.Slug, name)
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
func stateOf(a workspaces.RunningAgent) apigen.NamedAgentState {
	switch {
	case a.RunState == Stopped:
		return apigen.NamedAgentStateStopped
	case a.StartRefusal != nil:
		return apigen.NamedAgentStateFailed
	case a.RunState != Running || a.CommandID == nil:
		return apigen.NamedAgentStateStarting
	case busy(text(a.Activity)):
		return apigen.NamedAgentStateBusy
	}
	return apigen.NamedAgentStateIdle
}

// Prompter is the desk trigger sweep's way into the desk (Java
// FrontDeskPrompter.prompt and turn). No method fails.
type Prompter struct{ S *Service }

var _ desktriggers.Prompter = Prompter{}

// Prompt hands the desk msg.
func (p Prompter) Prompt(ctx context.Context, _, msg string) desktriggers.Outcome {
	err := p.S.tell(ctx, DeskAgent.Name, msg)
	var refused *workspaces.Refused
	switch {
	case err == nil:
		return desktriggers.Outcome{Kind: desktriggers.PromptTaken}
	case errors.As(err, &refused) && refused.Status == http.StatusBadRequest:
		return desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Status: http.StatusBadRequest, Detail: refused.Message}
	case errors.As(err, &refused):
		return desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: int32(refused.Status), Detail: refused.Message}
	}
	// It may have been taken before the call broke off. It is said again:
	// a doubled message costs a turn, a lost one is worse (qits-4770).
	return desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: err.Error()}
}

// Turn reads whether the desk took what it was told: qits-workspaces confirms
// each message itself, so all is taken once the desk has nothing unheard.
func (p Prompter) Turn(ctx context.Context, _ string) desktriggers.Reading {
	home, there := p.S.runs(ctx)
	if !there {
		return desktriggers.Reading{Unknown: true, Detail: notThere}
	}
	running, err := p.S.running(ctx, home)
	if err != nil {
		return desktriggers.Reading{Unknown: true, Detail: err.Error()}
	}
	a, ok := running[DeskAgent.Name]
	switch {
	case !ok:
		return desktriggers.Reading{Unknown: true, Detail: notThere}
	case a.MessageUnheard:
		var r desktriggers.Reading
		// An idle session that does not take it is an outage the sweep files; one that is not up yet is not idle.
		if stateOf(a) == apigen.NamedAgentStateIdle {
			r.IdleSince = a.WaitingSince
		}
		return r
	}
	now := p.S.D.Clock()
	return desktriggers.Reading{TakenAt: &now}
}

// Rest goes by what qits-workspaces itself delivers its agents' messages
// by: waitingSince, which it sets when a turn ends and clears when one begins.
// The activity says it only of a session that was started anew and has had no
// turn yet; after a turn it also reads WAITING, once the harness reminds of its
// idle prompt, or BUSY, while background work of the desk goes on. A desk in a
// conversation that no pass recorded yet is not idle: what comes first there is
// its opening message, which that pass owes it.
func (p Prompter) Rest(ctx context.Context, _ string) desktriggers.Rest {
	home, there := p.S.runs(ctx)
	if !there {
		return desktriggers.Rest{}
	}
	running, err := p.S.running(ctx, home)
	a, ok := running[DeskAgent.Name]
	if err != nil || !ok || a.MessageUnheard || p.S.unrecorded(ctx, home, a) {
		return desktriggers.Rest{}
	}
	switch stateOf(a) {
	case apigen.NamedAgentStateIdle, apigen.NamedAgentStateBusy: // its session is up
		return desktriggers.Rest{Idle: a.WaitingSince != nil || text(a.Activity) == activityIdle, Since: a.WaitingSince}
	}
	return desktriggers.Rest{}
}

// unrecorded: the desk's agent is in another conversation than the last pass
// recorded. So is one that had a conversation and reports none: its new one is
// just beginning (qits-5513). After namelessFor that no longer counts.
func (s *Service) unrecorded(ctx context.Context, home store.Project, a workspaces.RunningAgent) bool {
	row, ok, err := s.deskOf(ctx, home.ID)
	if err != nil || !ok {
		return true
	}
	if text(a.SessionID) == "" {
		return text(row.SessionID) != "" && s.nameless.between(s.D.Clock())
	}
	return text(a.SessionID) != text(row.SessionID)
}

// runnerViews are the desk and every named agent, in their order.
func (s *Service) runnerViews(ctx context.Context, home store.Project) ([]AgentView, error) {
	running, err := s.running(ctx, home)
	if err != nil {
		return nil, app.Errorf(http.StatusServiceUnavailable, "The project's agents could not be read: %s", err.Error())
	}
	out := make([]AgentView, 0, len(Agents))
	for _, a := range Agents {
		v := AgentView{Name: a.Name, Surface: a.Surface, State: apigen.NamedAgentStateStopped, SessionID: nil, CommandID: nil}
		if r, ok := running[a.Name]; ok {
			v.State, v.SessionID, v.CommandID, v.AgentID = stateOf(r), r.SessionID, r.CommandID, r.AgentID
		}
		out = append(out, v)
	}
	return out, nil
}
