package desk

import (
	"context"
	"net/http"
	"sync"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Agent is a named agent the platform knows (Java NamedAgents). Every one
// is kept: once asked for, its session is wanted until stopped.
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

// A named agent's states (Java NamedAgentHost).
const (
	agentStopped  = "STOPPED"
	agentStarting = "STARTING"
	agentIdle     = "IDLE"
	agentBusy     = "BUSY"
	agentFailed   = "FAILED"
)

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

// resolver tells which named agent a token subject is. The subjects on the
// desk's and the named agents' own rows are of tokens this service minted
// before qits-workspaces ran the agents (qits-4854): older comments and audit
// entries carry them.
type resolver struct{ s *Service }

// Resolve is the name subject goes by in the project.
func (r resolver) Resolve(ctx context.Context, projectID, subject string) (string, bool) {
	if subject == "" {
		return "", false
	}
	q := r.s.q()
	// A refinement session is no named agent on either side.
	if a, err := q.FindRunnerAgentBySubject(ctx, store.FindRunnerAgentBySubjectParams{ProjectID: projectID, TokenSubject: subject}); err == nil {
		if named, ok := findAgent(a.Name); ok {
			return named.Name, true
		}
	}
	if name, err := q.FindNamedAgentBySubject(ctx, store.FindNamedAgentBySubjectParams{ProjectID: projectID, TokenSubject: &subject}); err == nil {
		return name, true
	}
	if row, ok, err := r.s.deskOf(ctx, projectID); err == nil && ok {
		for _, s := range []*string{row.SessionTokenSubject, row.DeliveryTokenSubject, row.TokenSubject} {
			if s != nil && *s == subject {
				return DeskAgent.Name, true
			}
		}
	}
	return "", false
}

// ensureAgentRow creates the named agent's row (Java NamedAgentHost.ensureRow).
func (s *Service) ensureAgentRow(ctx context.Context, projectID string, a Agent) error {
	n, err := s.q().InsertNamedAgent(ctx, store.InsertNamedAgentParams{ProjectID: projectID, Name: a.Name, Surface: a.Surface, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created a named agent", "project", projectID, "agent", a.Name)
	}
	return nil
}

// demand stamps that the agent was asked for, then wants the desk up.
func (s *Service) demand(ctx context.Context, projectID string, a Agent) error {
	if err := s.ensureAgentRow(ctx, projectID, a); err != nil {
		return err
	}
	now := s.D.Clock()
	if err := s.q().SetNamedAgentDemand(ctx, store.SetNamedAgentDemandParams{ProjectID: projectID, Name: a.Name, LastDemandAt: &now}); err != nil {
		return err
	}
	return s.Ensure(ctx, projectID)
}

// StartAgent starts a hosted named agent's session (Java NamedAgentHost.start).
func (s *Service) StartAgent(ctx context.Context, projectID string, a Agent) error {
	if err := s.demand(ctx, projectID, a); err != nil {
		return err
	}
	go s.named.observe(context.WithoutCancel(ctx), projectID)
	return nil
}

// PromptAgent prompts a hosted named agent, which wants it up (Java
// NamedAgentHost.prompt).
func (s *Service) PromptAgent(ctx context.Context, projectID string, a Agent, text string) (Reply, error) {
	if err := s.demand(ctx, projectID, a); err != nil {
		return Reply{}, err
	}
	return s.prompt(ctx, projectID, a.Name, text), nil
}

// turns runs one call per key at a time. While one waits, a further one
// returns: the waiting one has not begun, so it sees all the other would.
type turns struct {
	mu   sync.Mutex
	keys map[string]*turn
}

type turn struct {
	run     sync.Mutex
	waiting bool // guarded by turns.mu
}

func (t *turns) do(key string, fn func()) {
	t.mu.Lock()
	k := t.keys[key]
	if k == nil {
		if t.keys == nil {
			t.keys = map[string]*turn{}
		}
		k = &turn{}
		t.keys[key] = k
	}
	if k.waiting {
		t.mu.Unlock()
		return
	}
	k.waiting = true
	t.mu.Unlock()
	k.run.Lock()
	defer k.run.Unlock()
	t.mu.Lock()
	k.waiting = false
	t.mu.Unlock()
	fn()
}

// busy: an activity that counts as working.
func busy(activity string) bool {
	return activity == activityBusy || activity == activityWaiting
}

// ListAgents is every named agent's state (Java NamedAgentHost.list).
func (s *Service) ListAgents(ctx context.Context, projectID string) ([]AgentView, error) {
	desk, _, err := s.deskOf(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if s.runs(ctx, projectID) {
		return s.runnerViews(ctx, projectID)
	}
	rows, err := s.q().ListNamedAgents(ctx, projectID)
	if err != nil {
		return nil, err
	}
	// qits-workspaces was not told of them yet: one asked for is about to start.
	view := func(a Agent, asked bool, session *string) AgentView {
		state := agentStopped
		if asked && desk.Desired == Running {
			state = agentStarting
		}
		return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, state), SessionID: session, CommandID: nil}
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

// removeNamedAgents deletes the project's named agents and revokes the tokens
// their rows still hold (Java NamedAgentHost.removeAll).
func (s *Service) removeNamedAgents(ctx context.Context, projectID string) {
	gone, err := s.q().DeleteNamedAgents(ctx, projectID)
	if err != nil {
		s.D.Log.Warn("could not remove the named agents", "project", projectID, "error", err)
		return
	}
	for _, token := range gone {
		s.revoke(ctx, KindNamedAgent, projectID, text(token))
	}
	if len(gone) > 0 {
		s.named.observe(ctx, projectID)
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
	announced map[string]announced
}

// observe reads the hosted agents' states and announces each that moved. One
// look at a time, from its first read to its last publish, so an older
// reading is never announced after a newer one. It outlives the caller's
// request: other callers may count on it (turns).
func (n *namedStates) observe(ctx context.Context, projectID string) {
	n.observing.do(projectID, func() { n.look(context.WithoutCancel(ctx), projectID) })
}

func (n *namedStates) look(ctx context.Context, projectID string) {
	s := n.s
	rows, err := s.q().ListNamedAgents(ctx, projectID)
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, r := range rows {
		known[r.Name] = true
	}
	views, err := s.ListAgents(ctx, projectID)
	if err != nil {
		return // not known is not stopped: nothing is announced
	}
	now := s.D.Clock()
	for _, v := range views[1:] {
		n.announce(ctx, projectID, v, known[v.Name], now)
	}
}

func (n *namedStates) announce(ctx context.Context, projectID string, v AgentView, known bool, at time.Time) {
	key := projectID + "/" + v.Name
	next := announced{v.State.String(), text(v.CommandID)}
	n.mu.Lock()
	last, had := n.announced[key]
	if (had && last == next) || (!had && !known && v.State == apigen.NamedAgentStateStopped) {
		n.mu.Unlock()
		return
	}
	n.announced[key] = next
	n.mu.Unlock()
	s := n.s
	project := resolve.SlugOf(ctx, s.q(), projectID)
	if project == "" {
		project = projectID
	}
	s.D.Publisher().Publish(ctx, events.NameNamedAgentStateChanged, at, events.NamedAgentStateChanged{
		EventID: ids.New().String(), ProjectID: project, AgentName: v.Name, State: v.State.String(), CommandID: v.CommandID,
		SessionID: v.SessionID, ChangedAt: events.Instant(at)})
}
