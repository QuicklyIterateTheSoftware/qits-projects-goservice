package desk

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The project agents in qits-workspaces (qits-4854). This service leases no
// desk: it says which agents a project wants, and qits-workspaces runs them.
// What wants them, their surfaces, rights and sessions stay decided here.

// Runner runs a project's agents; project is its slug. *workspaces.Client is
// one.
type Runner interface {
	WantProjectAgents(ctx context.Context, project string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error)
	ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error)
	ProjectAgentAnswer(ctx context.Context, project, name string) (workspaces.AgentAnswer, error)
	PromptProjectAgent(ctx context.Context, agentID, text string) error
}

// roomAgentPrefix goes before a work item's qualified id in the name of its
// refinement session: refinement-qits-12.
const roomAgentPrefix = "refinement-"

func roomAgent(qualifiedID string) string { return roomAgentPrefix + strings.ToLower(qualifiedID) }

// settle is how long a new process leaves a desk that has not moved yet where
// it is. During a deploy the version before still runs beside this one, and it
// takes back a desk that moved.
const settle = 3 * time.Minute

// applyOnWorkspaces brings the project's agents in line in qits-workspaces;
// false leaves the desk to its own lease. There is never a desk on both sides:
// the new one starts only once the old lease is over.
func (s *Service) applyOnWorkspaces(ctx context.Context, projectID string, row store.FrontDesk) bool {
	if s.Runner == nil || (!row.OnWorkspaces && s.D.Clock().Sub(s.started) < settle) {
		return false
	}
	var err error
	if row.LeaseID != nil {
		s.endLease(ctx, projectID)
		if row, _, err = s.deskOf(ctx, projectID); err != nil || row.LeaseID != nil {
			return true // the end of the lease calls apply again
		}
	}
	want, keys, err := s.wantedAgents(ctx, projectID, row)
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
	running, err := s.Runner.WantProjectAgents(ctx, want.ProjectSlug, want)
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not take the project's agents; the keeper asks again", "project", projectID, "error", err)
		return true
	}
	s.remember(ctx, projectID, running)
	s.onReport(ctx, projectID, reportOf(keys, running))
	return true
}

// reportOf is what qits-workspaces said of the agents, as the desk's daemon
// reports its sessions: by the key each session has there. So the sessions
// and the rooms' states are kept here on either side.
func reportOf(keys map[string]string, running []workspaces.RunningAgent) []daemon.ReportedState {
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
	repository, err := s.wrapperName(ctx, p)
	if err == nil {
		_, err = s.Runner.WantProjectAgents(ctx, p.Slug, workspaces.ProjectAgents{ProjectSlug: p.Slug, RepositoryName: repository})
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

// wrapperName is the name of the project's wrapper repository, <slug>-<slug>,
// which qits-workspaces is asked with; an error when the githost lists none.
func (s *Service) wrapperName(ctx context.Context, p store.Project) (string, error) {
	repos, err := s.D.Githost.ProjectRepositories(ctx, p.Slug)
	if err != nil {
		return "", err
	}
	wrapper, found, err := githost.Wrapper(repos, p.Slug)
	if err == nil && !found {
		err = noWrapper(p.Slug)
	}
	if err != nil {
		return "", err
	}
	return *wrapper.Name, nil // Wrapper found it by its name
}

type noWrapper string

func (n noWrapper) Error() string { return "project " + string(n) + " has no wrapper repository" }

// wantedAgents are the agents the project wants: the sessions the desk's
// daemon is asked to keep, each with what its token is minted with. keys are
// the keys of those sessions here, by the agent's name.
func (s *Service) wantedAgents(ctx context.Context, projectID string, row store.FrontDesk) (out workspaces.ProjectAgents, keys map[string]string, err error) {
	out.Agents, keys = []workspaces.ProjectAgent{}, map[string]string{}
	q := s.q()
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return out, nil, err
	}
	out.ProjectSlug = p.Slug
	if out.RepositoryName, err = s.wrapperName(ctx, p); err != nil {
		return out, nil, err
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
			SessionID: text(row.SessionID), Token: workspaces.ProjectAgentToken{Kind: kind, Context: p.Slug}})
		keys[DeskAgent.Name] = daemon.FrontDeskKey
	}
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil {
		return out, nil, err
	}
	now := s.D.Clock()
	for _, r := range rooms {
		e, err := q.GetEntity(ctx, r.EntityID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, nil, err // left out, its agent would be removed
		}
		item := resolve.ItemIn(p, e)
		if err != nil || item.QualifiedID == "" {
			continue // without its work item a room has no name; it is discarded with the item
		}
		keys[roomAgent(item.QualifiedID)] = r.EntityID
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: roomAgent(item.QualifiedID),
			Surface: roomSurface, Description: e.Title, State: state(s.recent(r.LastDemandAt, now)), SessionID: text(r.SessionID),
			Token: workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: itoa(int(r.ID)), Entity: item.QualifiedID}})
	}
	agents, err := q.ListNamedAgents(ctx, projectID)
	if err != nil {
		return out, nil, err
	}
	for _, a := range agents {
		if a.LastDemandAt == nil {
			continue // every named agent is kept: wanted once asked for
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: a.Name, Surface: a.Surface, State: state(true),
			SessionID: text(a.SessionID), Token: workspaces.ProjectAgentToken{Kind: KindNamedAgent, Context: p.Slug}})
		keys[a.Name] = daemon.AgentKey(a.Name)
	}
	return out, keys, nil
}
