package desk

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The project agents in qits-workspaces (qits-4854). This service runs no
// desk: it says which agents a project wants, and qits-workspaces runs them.
// What wants them, their surfaces, rights and sessions stay decided here.

// Runner runs a project's agents; project is its slug. *workspaces.Client is
// one.
type Runner interface {
	WantProjectAgents(ctx context.Context, project string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error)
	ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error)
	ProjectAgentAnswer(ctx context.Context, project, name string) (workspaces.AgentAnswer, error)
	PromptProjectAgent(ctx context.Context, agentID, text string) error
	WorkspaceHarnesses(ctx context.Context, workspace int64) (workspaces.CapabilityReport, error)
}

// roomAgentPrefix goes before a work item's qualified id in the name of its
// refinement session: refinement-qits-12.
const roomAgentPrefix = "refinement-"

func roomAgent(qualifiedID string) string { return roomAgentPrefix + strings.ToLower(qualifiedID) }

// apply brings the project's agents in line in qits-workspaces.
func (s *Service) apply(ctx context.Context, projectID string, done doneRooms, live readAgents) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok || s.Runner == nil {
		return
	}
	want, keys, err := s.wantedAgents(ctx, projectID, row, done, live)
	if err != nil {
		s.D.Log.Warn("could not tell which agents the project wants", "project", projectID, "error", err)
		return
	}
	// Written first: from here on qits-workspaces may run them.
	if !row.OnWorkspaces {
		if err := s.q().SetFrontDeskOnWorkspaces(ctx, store.SetFrontDeskOnWorkspacesParams{ProjectID: projectID, OnWorkspaces: true}); err != nil {
			return
		}
		s.D.Log.Info("qits-workspaces runs the project's agents from now on", "project", projectID, "agents", len(want.Agents))
	}
	running, err := s.Runner.WantProjectAgents(ctx, want.ProjectSlug, want)
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not take the project's agents; the keeper asks again", "project", projectID, "error", err)
		return
	}
	// Forgotten only now: a statement that did not arrive is made again.
	for id, asked := range done {
		if asked == nil {
			continue
		}
		if err := s.q().ClearRefinementDemand(ctx, store.ClearRefinementDemandParams{ID: id, Asked: *asked}); err != nil {
			s.D.Log.Warn("could not forget that a refinement room was asked for; the next pass does", "refinement", id, "error", err)
		}
	}
	s.remember(ctx, projectID, running)
	s.onReport(ctx, projectID, reportOf(keys, running))
}

// reportOf is what qits-workspaces said of the agents, by the key each session
// has here.
func reportOf(keys map[string]string, running []workspaces.RunningAgent) []reported {
	out := []reported{}
	for _, a := range running {
		key, ok := keys[a.Name]
		if !ok {
			continue
		}
		state := a.RunState
		if state == Running && a.CommandID == nil {
			state = apigen.NamedAgentStateStarting.String()
		} else if state != Running && state != Stopped {
			state = apigen.NamedAgentStateStarting.String() // QUEUED: it waits for the workspace
		}
		out = append(out, reported{key: key, state: state, commandID: text(a.CommandID), sessionID: text(a.SessionID),
			detail: text(a.StartRefusal)})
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

// projectAgent is an agent as it is now, and when it was last known to be
// active, which it does not say itself after its container was replaced.
type projectAgent struct {
	workspaces.RunningAgent
	lastActive *time.Time
}

// liveAgents are the project's agents by name, as they are now.
func (s *Service) liveAgents(ctx context.Context, projectID string) (map[string]projectAgent, error) {
	running, err := s.running(ctx, projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListRunnerAgents(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]projectAgent, len(running))
	for name, a := range running {
		out[name] = projectAgent{RunningAgent: a}
	}
	for _, r := range rows {
		if a, ok := out[r.Name]; ok {
			a.lastActive = r.LastActiveAt
			out[r.Name] = a
		}
	}
	return out, nil
}

// works: the agent's session is up and in a turn, or has background work. The
// activity WAITING says nothing: an idle agent reports it too, after a minute
// (so not busy()), but then it says since when. Only IDLE needs no time: a
// session that was resumed in a new container has none until its next turn.
func works(a workspaces.RunningAgent) bool {
	return a.RunState == Running && a.CommandID != nil &&
		(text(a.Activity) == activityBusy || a.WaitingSince == nil && text(a.Activity) != activityIdle)
}

// lastActive is when the agent was last active as far as its report says; nil
// when it does not say.
func lastActive(a workspaces.RunningAgent, now time.Time) *time.Time {
	if works(a) {
		return &now
	}
	return a.WaitingSince
}

// inUse: the agent has a message it has not heard, works, or was active less
// than idle ago. One that is stopped is not, whenever that was.
func inUse(a projectAgent, idle time.Duration, now time.Time) bool {
	if a.MessageUnheard {
		return true
	}
	if a.RunState == Stopped {
		return false
	}
	since := a.WaitingSince
	if since == nil {
		since = a.lastActive
	}
	return works(a.RunningAgent) || since != nil && now.Sub(*since) < idle
}

// wantedAgents are the agents the project wants, each with what its token is
// minted with. keys are the keys of their sessions here, by the agent's name.
func (s *Service) wantedAgents(ctx context.Context, projectID string, row store.FrontDesk, done doneRooms, live readAgents) (out workspaces.ProjectAgents, keys map[string]string, err error) {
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
	kept := p.FrontDeskLifecycle == apigen.FrontDeskLifecycleAlwaysOn.String() || p.DeliveryEnabled
	if kept || text(row.SessionID) != "" {
		kind := KindSession
		if p.DeliveryEnabled {
			kind = KindDelivery
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: DeskAgent.Name, Surface: deskSurface, State: state(kept),
			SessionID: text(row.SessionID), Token: workspaces.ProjectAgentToken{Kind: kind, Context: p.Slug}})
		keys[DeskAgent.Name] = frontDeskKey
	}
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil {
		return out, nil, err
	}
	now := s.D.Clock()
	for _, r := range rooms {
		// Asked for since it was settled, it is stated after all.
		if asked, ok := done[r.ID]; ok && (r.LastDemandAt == nil || asked != nil && r.LastDemandAt.Equal(*asked)) {
			continue
		}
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
			Surface: roomSurface, Description: e.Title, State: state(s.roomWants(r, nil, now)),
			SessionID: text(r.SessionID),
			Token:     workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: itoa(int(r.ID)), Entity: item.QualifiedID}})
	}
	agents, err := q.ListNamedAgents(ctx, projectID)
	if err != nil {
		return out, nil, err
	}
	idle := s.D.Config.Desk.UIBuilderIdle()
	for _, a := range agents {
		if a.LastDemandAt == nil {
			continue // a named agent is stated once it was asked for
		}
		used := idle == 0 || now.Sub(*a.LastDemandAt) < idle
		if !used {
			// Not read, the agent may work: then nothing is stated.
			running, err := live()
			if err != nil {
				return out, nil, err
			}
			used = inUse(running[a.Name], idle, now)
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: a.Name, Surface: a.Surface, State: state(used),
			SessionID: text(a.SessionID), Token: workspaces.ProjectAgentToken{Kind: KindNamedAgent, Context: p.Slug}})
		keys[a.Name] = agentKeyPrefix + a.Name
	}
	return out, keys, nil
}
