package desk

import (
	"context"
	"net/http"
	"sync"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-integrations-golib/live"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Agent is a named agent the platform knows (Java NamedAgents). The UI
// builder is stopped after an hour without use and starts again when it is
// asked for (qits-5412); the desk is kept.
type Agent struct{ Name, Surface string }

// The named agents.
var (
	DeskAgent = Agent{"desk", "project.work"}
	UIBuilder = Agent{"ui-builder", "project.ui-builder"}
	Agents    = []Agent{DeskAgent, UIBuilder}
)

// findAgent is the named agent name names.
func findAgent(name string) (Agent, bool) {
	for _, a := range Agents {
		if a.Name == name {
			return a, true
		}
	}
	return Agent{}, false
}

// The activities of a session, as its agent reports them.
const (
	activityIdle    = "IDLE"
	activityBusy    = "BUSY"
	activityWaiting = "WAITING"
)

// The shapes of the API, as docs/openapi.yml has them.
type (
	AgentView = apigen.NamedAgent
)

// Reply is what a door answers: a body, or a refusal's message.
type Reply struct {
	Status   int
	Verbatim []byte
	Message  string
}

func (r Reply) write(w http.ResponseWriter) {
	if r.Verbatim != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(r.Status)
		_, _ = w.Write(r.Verbatim)
		return
	}
	writeMessage(w, r.Status, r.Message)
}

// resolver tells which named agent a token subject is, by the agents
// qits-workspaces runs.
type resolver struct{ s *Service }

// Resolve is the name subject goes by in the project; in any, when projectID
// is "".
func (r resolver) Resolve(ctx context.Context, projectID, subject string) (string, bool) {
	if subject == "" {
		return "", false
	}
	// A refinement session is no named agent.
	find := func() (store.RunnerAgent, error) {
		if projectID == "" {
			return r.s.q().FindRunnerAgentOfAnyProject(ctx, subject)
		}
		return r.s.q().FindRunnerAgentBySubject(ctx, store.FindRunnerAgentBySubjectParams{ProjectID: projectID, TokenSubject: subject})
	}
	if a, err := find(); err == nil {
		if named, ok := findAgent(a.Name); ok {
			return named.Name, true
		}
	}
	return "", false
}

// ensureAgentRow creates the named agent's row (Java NamedAgentHost.ensureRow).
func (s *Service) ensureAgentRow(ctx context.Context, home string, a Agent) error {
	n, err := s.q().InsertNamedAgent(ctx, store.InsertNamedAgentParams{ProjectID: home, Name: a.Name, Surface: a.Surface, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created a named agent", "project", home, "agent", a.Name)
	}
	return nil
}

// demand stamps that the agent was asked for, then wants the desk up.
func (s *Service) demand(ctx context.Context, a Agent) error {
	home, ok, err := s.home(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return noHome()
	}
	if err := s.ensureAgentRow(ctx, home.ID, a); err != nil {
		return err
	}
	now := s.D.Clock()
	if err := s.q().SetNamedAgentDemand(ctx, store.SetNamedAgentDemandParams{ProjectID: home.ID, Name: a.Name, LastDemandAt: &now}); err != nil {
		return err
	}
	return s.Ensure(ctx)
}

// StartAgent starts a hosted named agent's session (Java NamedAgentHost.start).
func (s *Service) StartAgent(ctx context.Context, a Agent) error {
	if err := s.demand(ctx, a); err != nil {
		return err
	}
	go s.named.observe(context.WithoutCancel(ctx))
	return nil
}

// PromptAgent prompts a hosted named agent, which wants it up (Java
// NamedAgentHost.prompt).
func (s *Service) PromptAgent(ctx context.Context, a Agent, text string) (Reply, error) {
	if err := s.demand(ctx, a); err != nil {
		return Reply{}, err
	}
	return s.prompt(ctx, a.Name, text), nil
}

// turns runs one call at a time. While one waits, a further one returns: the
// waiting one has not begun, so it sees all the other would.
type turns struct {
	run     sync.Mutex
	mu      sync.Mutex
	waiting bool // guarded by mu
}

func (t *turns) do(fn func()) {
	t.mu.Lock()
	if t.waiting {
		t.mu.Unlock()
		return
	}
	t.waiting = true
	t.mu.Unlock()
	t.run.Lock()
	defer t.run.Unlock()
	t.mu.Lock()
	t.waiting = false
	t.mu.Unlock()
	fn()
}

// busy: an activity that counts as working.
func busy(activity string) bool {
	return activity == activityBusy || activity == activityWaiting
}

// ListAgents is every named agent's state (Java NamedAgentHost.list).
func (s *Service) ListAgents(ctx context.Context) ([]AgentView, error) {
	home, ok, err := s.home(ctx)
	if err != nil {
		return nil, err
	}
	var desk store.FrontDesk
	var rows []store.ListNamedAgentsRow
	if ok { // without a home they are all stopped
		if desk, _, err = s.deskOf(ctx, home.ID); err != nil {
			return nil, err
		}
		if desk.OnWorkspaces && s.Runner != nil {
			return s.runnerViews(ctx, home)
		}
		if rows, err = s.q().ListNamedAgents(ctx, home.ID); err != nil {
			return nil, err
		}
	}
	// qits-workspaces was not told of them yet: one asked for is about to start.
	view := func(a Agent, asked bool, session *string) AgentView {
		state := apigen.NamedAgentStateStopped
		if asked && desk.Desired == Running {
			state = apigen.NamedAgentStateStarting
		}
		return AgentView{Name: a.Name, Surface: a.Surface, State: state, SessionID: session, CommandID: nil}
	}
	out := []AgentView{view(DeskAgent, true, desk.SessionID)}
	for _, a := range Agents[1:] {
		var row store.ListNamedAgentsRow
		for _, r := range rows {
			if r.Name == a.Name {
				row = r
			}
		}
		out = append(out, view(a, row.LastDemandAt != nil, row.SessionID))
	}
	return out, nil
}

// removeNamedAgents deletes the home's named agents (Java
// NamedAgentHost.removeAll).
func (s *Service) removeNamedAgents(ctx context.Context, projectID string) {
	gone, err := s.q().DeleteNamedAgents(ctx, projectID)
	if err != nil {
		s.D.Log.Warn("could not remove the named agents", "project", projectID, "error", err)
		return
	}
	if gone > 0 {
		s.named.observe(ctx)
	}
}

// announced is what was last announced of a named agent.
type announced struct{ state, commandID string }

// namedStates announces a named agent's state when it moves (Java
// NamedAgentStates).
type namedStates struct {
	s         *Service
	observing turns
	mu        sync.Mutex
	announced map[string]announced // by the agent's name; mu guards it
}

// observe reads the hosted agents' states and announces each that moved. One
// look at a time, from its first read to its last publish, so an older
// reading is never announced after a newer one. It outlives the caller's
// request: other callers may count on it (turns).
func (n *namedStates) observe(ctx context.Context) {
	n.observing.do(func() { n.look(context.WithoutCancel(ctx)) })
}

func (n *namedStates) look(ctx context.Context) {
	s := n.s
	home, ok, err := s.home(ctx)
	if err != nil || !ok {
		return
	}
	rows, err := s.q().ListNamedAgents(ctx, home.ID)
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, r := range rows {
		known[r.Name] = true
	}
	began := s.D.Clock()
	views, err := s.ListAgents(ctx)
	if err != nil {
		return // not known is not stopped: nothing is announced
	}
	s.D.TellLive(liveAgents(views, began)...)
	now := s.D.Clock()
	for _, v := range views[1:] {
		n.announce(ctx, home.Slug, v, known[v.Name], now)
	}
}

func (n *namedStates) announce(ctx context.Context, project string, v AgentView, known bool, at time.Time) {
	next := announced{v.State.String(), text(v.CommandID)}
	n.mu.Lock()
	last, had := n.announced[v.Name]
	if (had && last == next) || (!had && !known && v.State == apigen.NamedAgentStateStopped) {
		n.mu.Unlock()
		return
	}
	n.announced[v.Name] = next
	n.mu.Unlock()
	s := n.s
	s.D.Publisher().Publish(ctx, events.NameNamedAgentStateChanged, at, events.NamedAgentStateChanged{
		EventID: ids.New().String(), ProjectID: project, AgentName: v.Name, State: v.State.String(), CommandID: v.CommandID,
		SessionID: v.SessionID, ChangedAt: events.Instant(at)})
}

// LiveKind is the kind of a named agent's row on GET /projects/api/live.
const LiveKind = "agent"

// liveAgent is that row, with the names NamedAgentStateChanged has.
type liveAgent struct {
	AgentName string  `json:"agentName"`
	State     string  `json:"state"`
	CommandID *string `json:"commandId"`
	SessionID *string `json:"sessionId"`
}

// liveAgents are the rows of views, whose reading began at the given time: of
// two readings that cross, the one that began later counts.
func liveAgents(views []AgentView, began time.Time) []live.Frame {
	out := make([]live.Frame, len(views))
	for i, v := range views {
		out[i] = live.Frame{Kind: LiveKind, ID: v.Name, Rev: began.UnixMicro(),
			Row: liveAgent{AgentName: v.Name, State: v.State.String(), CommandID: v.CommandID, SessionID: v.SessionID}}
	}
	return out
}

// LiveAgents are the rows of the named agents now.
func (s *Service) LiveAgents(ctx context.Context) ([]live.Frame, error) {
	began := s.D.Clock()
	views, err := s.ListAgents(ctx)
	return liveAgents(views, began), err
}

// FollowedAgent is the named agent name names, when c may read it: who may ask
// listAgents of a project may. All projects have the same agents, so the project
// is the caller's own, or the platform's for one whose token names none.
func (s *Service) FollowedAgent(ctx context.Context, c caller.Caller, name string) (Agent, error) {
	if !c.HasAny(caller.Admin, caller.AdminAgent, caller.DeskAdmin) {
		return Agent{}, app.Errorf(http.StatusForbidden, "The named agents are read with qits:admin, qits:admin-agent or qits:desk-admin.")
	}
	project := c.Claim(caller.ClaimProject)
	if project == "" || project == "*" {
		home, _, err := s.home(ctx)
		if err != nil {
			return Agent{}, err
		}
		project = home.ID
	}
	if err := access.RequireCallerRead(c, project); err != nil {
		return Agent{}, err
	}
	a, ok := findAgent(name)
	if !ok {
		return Agent{}, app.Errorf(http.StatusNotFound, "No named agent %s (known: %s).", name, agentNames())
	}
	return a, nil
}
