package desk

import (
	"context"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The agents in qits-workspaces (qits-4854). This service runs no desk: it
// says which agents the home has, and qits-workspaces runs them. What wants
// them, their surfaces, rights and sessions stay decided here.

// Runner runs the agents of a project, which it is given by its slug: the
// home's. *workspaces.Client is one.
type Runner interface {
	WantProjectAgents(ctx context.Context, project string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error)
	ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error)
	ProjectAgentAnswer(ctx context.Context, project, name string) (workspaces.AgentAnswer, error)
	PromptProjectAgent(ctx context.Context, agentID, text string) error
	WorkspaceHarnesses(ctx context.Context, workspace int64) (workspaces.CapabilityReport, error)
}

// roomAgentPrefix goes before a work item's qualified id in the name of its
// refinement session: refinement-qits-12. It is a name of the home's agent,
// though the item is of any project.
const roomAgentPrefix = "refinement-"

func roomAgent(qualifiedID string) string { return roomAgentPrefix + strings.ToLower(qualifiedID) }

// apply brings the agents in line in qits-workspaces, with one statement for
// all projects.
func (s *Service) apply(ctx context.Context, home store.Project, done doneRooms, live readAgents) {
	row, ok, err := s.deskOf(ctx, home.ID)
	if err != nil || !ok || s.Runner == nil {
		return
	}
	want, keys, err := s.wantedAgents(ctx, home, row, done, live)
	if err != nil {
		s.D.Log.Warn("could not tell which agents are wanted", "project", home.ID, "error", err)
		return
	}
	// Written first: from here on qits-workspaces may run them.
	if !row.OnWorkspaces {
		if err := s.q().SetFrontDeskOnWorkspaces(ctx, store.SetFrontDeskOnWorkspacesParams{ProjectID: home.ID, OnWorkspaces: true}); err != nil {
			return
		}
		s.D.Log.Info("qits-workspaces runs the agents from now on", "project", home.ID, "agents", len(want.Agents))
	}
	running, err := s.Runner.WantProjectAgents(ctx, want.ProjectSlug, want)
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not take the agents; the keeper asks again", "project", home.ID, "error", err)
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
	s.remember(ctx, home.ID, running)
	report := reportOf(keys, running)
	for _, a := range want.Agents {
		if key := keys[a.Name]; a.State == Running && find(report, key).key == "" {
			s.D.Log.Warn("qits-workspaces took the statement, but not this agent; the keeper asks again", "agent", a.Name)
			report = append(report, reported{key: key, state: apigen.NamedAgentStateFailed.String(), detail: notTaken})
		}
	}
	s.onReport(ctx, home.ID, report)
	s.settleForced(ctx, home.ID, want, running)
}

// notTaken is what a room says whose agent was stated but is not in the answer:
// qits-workspaces skips an entry it cannot take (qits-5404). The room is asked
// for still, so the keeper states it again.
const notTaken = "qits-workspaces did not take this room's agent; it is asked again within a minute"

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

// letGo has qits-workspaces remove all agents of one project; false when it
// did not say so.
func (s *Service) letGo(ctx context.Context, projectID, slug string) bool {
	if s.Runner == nil {
		return false
	}
	repository, err := s.wrapperName(ctx, slug)
	if err == nil {
		_, err = s.Runner.WantProjectAgents(ctx, slug, workspaces.ProjectAgents{ProjectSlug: slug, RepositoryName: repository})
	}
	if err != nil {
		s.D.Log.Warn("qits-workspaces did not let the project's agents go; the keeper asks again", "project", projectID, "error", err)
		return false
	}
	s.D.Log.Info("the project's agents left qits-workspaces", "project", projectID)
	return true
}

// wrapperName is the name of the project's wrapper repository, <slug>-<slug>,
// which qits-workspaces is asked with; an error when the githost lists none.
func (s *Service) wrapperName(ctx context.Context, slug string) (string, error) {
	repos, err := s.D.Githost.ProjectRepositories(ctx, slug)
	if err != nil {
		return "", err
	}
	wrapper, found, err := githost.Wrapper(repos, slug)
	if err == nil && !found {
		err = noWrapper(slug)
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

// liveAgents are the home's agents by name, as they are now.
func (s *Service) liveAgents(ctx context.Context, home store.Project) (map[string]projectAgent, error) {
	running, err := s.running(ctx, home)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListRunnerAgents(ctx, home.ID)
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

// predates: qits-workspaces was set back to a version from before qits-5859,
// which refuses a request that names no conversation.
func predates(live readAgents) bool {
	agents, err := live()
	desk, there := agents[DeskAgent.Name]
	return err == nil && there && desk.Harness == nil
}

// wantedAgents are the agents of the one statement: the desk, the rooms of all
// projects and the Refiner, each with what its token is minted with. keys
// are the keys of their sessions here, by the agent's name.
func (s *Service) wantedAgents(ctx context.Context, p store.Project, row store.FrontDesk, done doneRooms, live readAgents) (out workspaces.ProjectAgents, keys map[string]string, err error) {
	out.Agents, keys = []workspaces.ProjectAgent{}, map[string]string{}
	q := s.q()
	out.ProjectSlug = p.Slug
	if out.RepositoryName, err = s.wrapperName(ctx, p.Slug); err != nil {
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
		end, refusal := toEnd(row), ""
		if end != nil {
			if refusal, err = s.refusalOf(ctx, text(row.NextHarness)); err != nil {
				return out, nil, err
			}
		}
		if refusal != "" || end != nil && end.SessionID == "" && predates(live) {
			end = nil // the request stays here, and is stated once it can be carried out
		}
		configs, err := s.harnessConfigs(ctx, p.ID)
		if err != nil {
			return out, nil, err
		}
		var cfg store.ListFrontDeskHarnessConfigsRow
		if len(configs) > 0 {
			effective := text(row.NextHarness)
			if effective == "" {
				if running, err := live(); err == nil {
					if a, ok := running[DeskAgent.Name]; ok && text(a.Harness) != "" {
						effective = text(a.Harness)
					}
				}
			}
			if effective == "" {
				effective = apigen.FrontDeskHarnessClaude.String()
			}
			cfg = configs[effective]
		}
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: DeskAgent.Name, Surface: deskSurface, State: state(kept),
			SessionID: text(row.SessionID), Harness: text(row.NextHarness), Model: text(cfg.Model), Effort: text(cfg.Effort),
			EndSession: end, Token: workspaces.ProjectAgentToken{Kind: kind, Context: p.Slug}})
		keys[DeskAgent.Name] = frontDeskKey
	}
	rooms, err := s.rooms(ctx)
	if err != nil {
		return out, nil, err
	}
	now := s.D.Clock()
	for _, r := range rooms {
		// Asked for since it was settled, it is stated after all.
		if asked, ok := done[r.ID]; ok && (r.LastDemandAt == nil || asked != nil && r.LastDemandAt.Equal(*asked)) {
			continue
		}
		keys[roomAgent(r.item)] = r.EntityID
		out.Agents = append(out.Agents, workspaces.ProjectAgent{Name: roomAgent(r.item),
			Surface: roomSurface, Description: r.title, State: state(s.roomWants(r.Refinement, nil, now)),
			SessionID: text(r.SessionID),
			Token:     workspaces.ProjectAgentToken{Kind: refinement.TokenKind, Context: itoa(int(r.ID)), Entity: r.item}})
	}
	agents, err := q.ListNamedAgents(ctx, p.ID)
	if err != nil {
		return out, nil, err
	}
	idle := s.D.Config.Desk.RefinerIdle()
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
			SessionID: text(a.SessionID), Harness: text(a.Harness), Token: workspaces.ProjectAgentToken{Kind: KindNamedAgent, Context: p.Slug}})
		keys[a.Name] = agentKeyPrefix + a.Name
	}
	return out, keys, nil
}
