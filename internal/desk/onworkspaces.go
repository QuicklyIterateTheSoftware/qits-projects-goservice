package desk

import (
	"context"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The project agents in qits-workspaces (qits-4854). For a project in
// Config.Desk.OnWorkspaces this service leases no desk: it says which agents
// the project wants, and qits-workspaces runs them. What wants them, their
// surfaces, rights and sessions stay decided here.

// Runner runs a project's agents. *workspaces.Client is one.
type Runner interface {
	WantProjectAgents(ctx context.Context, projectID string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error)
	ProjectAgents(ctx context.Context, projectID string) ([]workspaces.RunningAgent, error)
	ProjectAgentAnswer(ctx context.Context, projectID, name string) (workspaces.AgentAnswer, error)
	PromptProjectAgent(ctx context.Context, agentID, text string) error
}

// roomAgentPrefix goes before a work item's qualified id in the name of its
// refinement session: refinement-qits-12.
const roomAgentPrefix = "refinement-"

func roomAgent(qualifiedID string) string { return roomAgentPrefix + strings.ToLower(qualifiedID) }

// onWorkspaces: the project's agents are to run in qits-workspaces.
func (s *Service) onWorkspaces(ctx context.Context, projectID string) (bool, error) {
	if s.Runner == nil || len(s.D.Config.Desk.OnWorkspaces) == 0 {
		return false, nil
	}
	p, err := s.q().GetProject(ctx, projectID)
	return err == nil && slices.Contains(s.D.Config.Desk.OnWorkspaces, p.Slug), err
}

// applyOnWorkspaces brings the project's agents in line when they run in
// qits-workspaces, or are to; false leaves the desk to its own lease. There
// is never a desk on both sides: the one side starts only once the other has
// let go.
func (s *Service) applyOnWorkspaces(ctx context.Context, projectID string, row store.FrontDesk) bool {
	on, err := s.onWorkspaces(ctx, projectID)
	if err != nil {
		return true // not known which side: leave both as they are
	}
	if !on {
		if !row.OnWorkspaces {
			return false
		}
		return !s.letGo(ctx, projectID)
	}
	if row.LeaseID != nil {
		s.endLease(ctx, projectID)
		if row, _, err = s.deskOf(ctx, projectID); err != nil || row.LeaseID != nil {
			return true // the end of the lease calls apply again
		}
	}
	want, err := s.wantedAgents(ctx, projectID, row)
	if err != nil {
		s.D.Log.Warn("could not tell which agents the project wants", "project", projectID, "error", err)
		return true
	}
	// Written first: from here on qits-workspaces may run them.
	if !row.OnWorkspaces {
		if err := s.q().SetFrontDeskOnWorkspaces(ctx, store.SetFrontDeskOnWorkspacesParams{ProjectID: projectID, OnWorkspaces: true}); err != nil {
			return true
		}
		s.D.Log.Info("the project's agents move to qits-workspaces", "project", projectID, "agents", len(want.Agents))
	}
	running, err := s.Runner.WantProjectAgents(ctx, projectID, want)
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not take the project's agents; the keeper asks again", "project", projectID, "error", err)
		return true
	}
	s.remember(ctx, projectID, running)
	s.onReport(ctx, projectID, reportOf(want, running))
	return true
}

// reportOf is what qits-workspaces said of the agents, as the desk's daemon
// reports its sessions: by the key each session has there. So the sessions
// and the rooms' states are kept here on either side, and a project that is
// switched back resumes where it was.
func reportOf(want workspaces.ProjectAgents, running []workspaces.RunningAgent) []daemon.ReportedState {
	keys := map[string]string{}
	for _, a := range want.Agents {
		switch a.Token.Kind {
		case refinement.TokenKind:
			keys[a.Name] = a.Token.Entity
		case KindNamedAgent:
			keys[a.Name] = daemon.AgentKey(a.Name)
		default:
			keys[a.Name] = daemon.FrontDeskKey
		}
	}
	out := []daemon.ReportedState{}
	for _, a := range running {
		key, ok := keys[a.Name]
		if !ok {
			continue
		}
		state := a.RunState
		if state == Running && a.CommandID == nil {
			state = agentStarting
		} else if state != Running && state != Stopped {
			state = agentStarting // QUEUED: it waits for the workspace
		}
		out = append(out, daemon.ReportedState{Key: key, State: state, CommandID: text(a.CommandID), SessionID: text(a.SessionID),
			Detail: text(a.StartRefusal)})
	}
	return out
}

// letGo has qits-workspaces remove the project's agents; false when it did
// not say so.
func (s *Service) letGo(ctx context.Context, projectID string) bool {
	if s.Runner == nil {
		return false
	}
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return false
	}
	repository, err := s.wrapperID(ctx, p)
	if err == nil {
		_, err = s.Runner.WantProjectAgents(ctx, projectID, workspaces.ProjectAgents{ProjectSlug: p.Slug, RepositoryID: repository})
	}
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not let the project's agents go; the keeper asks again", "project", projectID, "error", err)
		return false
	}
	if err := s.q().SetFrontDeskOnWorkspaces(ctx, store.SetFrontDeskOnWorkspacesParams{ProjectID: projectID}); err != nil {
		return false
	}
	s.remember(ctx, projectID, nil)
	s.D.Log.Info("the project's agents left qits-workspaces", "project", projectID)
	return true
}

// wrapperID is the id of the project's wrapper repository, <slug>-<slug>.
func (s *Service) wrapperID(ctx context.Context, p store.Project) (string, error) {
	repos, err := s.D.Githost.ProjectRepositories(ctx, p.ID)
	if err != nil {
		return "", err
	}
	for _, r := range repos {
		if r.Name != nil && *r.Name == p.Slug+"-"+p.Slug {
			return r.ID, nil
		}
	}
	return "", noWrapper(p.Slug)
}

type noWrapper string

func (n noWrapper) Error() string { return "project " + string(n) + " has no wrapper repository" }

// wantedAgents are the agents the project wants: the sessions the desk's
// daemon is asked to keep, each with what its token is minted with.
func (s *Service) wantedAgents(ctx context.Context, projectID string, row store.FrontDesk) (workspaces.ProjectAgents, error) {
	out := workspaces.ProjectAgents{Agents: []workspaces.ProjectAgent{}}
	q := s.q()
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return out, err
	}
	out.ProjectSlug = p.Slug
	if out.RepositoryID, err = s.wrapperID(ctx, p); err != nil {
		return out, err
	}
	// A desk nobody wants runs nothing, whatever its sessions were.
	state := func(running bool) string {
		if running && row.Desired == Running {
			return Running
		}
		return Stopped
	}
	kept := p.FrontDeskLifecycle == AlwaysOn || p.DeliveryEnabled
	if kept || text(row.SessionID) != "" {
		kind := KindSession
		if p.DeliveryEnabled {
			kind = KindDelivery
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: DeskAgent.Name, Surface: deskSurface, State: state(kept),
			SessionID: text(row.SessionID), Token: workspaces.ProjectAgentToken{Kind: kind, Context: projectID}})
	}
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil {
		return out, err
	}
	now := s.D.Clock()
	for _, r := range rooms {
		facts := s.entity(ctx, q, p, r.EntityID)
		if facts == nil || facts.QualifiedID == nil {
			continue // without its work item a room has no name; it is discarded with the item
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: roomAgent(*facts.QualifiedID),
			Surface: roomSurface, Description: facts.Title, State: state(s.recent(r.LastDemandAt, now)), SessionID: text(r.SessionID),
			Token: workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: itoa(int(r.ID)), Entity: r.EntityID}})
	}
	agents, err := q.ListNamedAgents(ctx, projectID)
	if err != nil {
		return out, err
	}
	for _, a := range agents {
		if a.LastDemandAt == nil {
			continue // every named agent is kept: wanted once asked for
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: a.Name, Surface: a.Surface, State: state(true),
			SessionID: text(a.SessionID), Token: workspaces.ProjectAgentToken{Kind: KindNamedAgent, Context: projectID}})
	}
	return out, nil
}
