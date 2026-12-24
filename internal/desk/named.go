package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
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

// The daemon's routes the prompter and the named agents call.
const (
	deskPrompt     = "front-desk/prompt"
	deskLastAnswer = "front-desk/last-answer"
	namedList      = "named-agents"
)

func promptRoute(name string) string     { return namedList + "/" + name + "/prompt" }
func lastAnswerRoute(name string) string { return namedList + "/" + name + "/last-answer" }

// startingBody is the answer of a prompt held until the agent's session is
// up.
const startingBody = `{"commandId":null,"state":"STARTING","delivered":false,"queued":true,"position":null}`

const tooOldForAgents = "The project's front desk runs a daemon too old to host named agents; it is rolled onto the" +
	" current one once it is quiet."

// The shapes of the API, as docs/openapi.yml has them.
type (
	AgentView = apigen.NamedAgent
)

// Reply is a relay's answer: a daemon's body passed on verbatim, or a
// message of this service's.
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

// classify reads a daemon's answer to route (Java FrontDeskPrompter.classify).
func classify(route string, notFoundIsContract bool, a daemon.Answer) Reply {
	var body map[string]any
	parsed := json.Unmarshal(a.Body, &body) == nil
	if a.Status == http.StatusNotFound && !(notFoundIsContract && parsed && body["reason"] != nil) {
		return Reply{Status: http.StatusConflict, Message: "The project's front desk runs a daemon too old to serve " + route +
			"; it is rolled onto the current one once it is quiet."}
	}
	switch a.Status {
	case 200, 400, 404, 409, 429:
		if len(strings.TrimSpace(string(a.Body))) > 0 {
			return Reply{Status: a.Status, Verbatim: a.Body}
		}
	}
	tail := ""
	if len(strings.TrimSpace(string(a.Body))) == 0 {
		tail = " with no body"
	}
	return Reply{Status: http.StatusServiceUnavailable, Message: "The project's front desk answered " +
		itoa(a.Status) + tail + "; it is not ready to take this yet."}
}

// unreachable is a call that got no answer (Java FrontDeskPrompter.unreachable).
func (s *Service) unreachable(ctx context.Context, projectID string, err error) Reply {
	var u *daemon.Unreachable
	if errors.As(err, &u) && u.NoTunnel {
		return Reply{Status: http.StatusServiceUnavailable, Message: "No front desk daemon is connected for project " + resolve.SlugOrID(ctx, s.q(), projectID) + "."}
	}
	var big *daemon.TooLarge
	if errors.As(err, &big) {
		return Reply{Status: http.StatusServiceUnavailable, Message: "The project's front desk gave an answer over the limit of " +
			strconv.Itoa(big.Limit) + " bytes."}
	}
	return Reply{Status: http.StatusServiceUnavailable, Message: "The project's front desk could not be reached."}
}

// relay calls the daemon and classifies its answer.
func (s *Service) relay(ctx context.Context, projectID, method, route string, body []byte, notFoundIsContract bool) Reply {
	var a daemon.Answer
	var err error
	if method == http.MethodPost {
		a, err = s.Host.Post(ctx, projectID, route, body)
	} else {
		a, err = s.Host.Get(ctx, projectID, route)
	}
	if err != nil {
		return s.unreachable(ctx, projectID, err)
	}
	return classify(route, notFoundIsContract, a)
}

func textBody(text string) []byte {
	raw, _ := json.Marshal(map[string]string{"text": text})
	return raw
}

// resolver tells which named agent a token subject is: a named agent's own
// token, or the desk's session token, which the desk named agent runs on.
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
	if a, err := q.FindNamedAgentBySubject(ctx, store.FindNamedAgentBySubjectParams{ProjectID: projectID, TokenSubject: &subject}); err == nil {
		return a.Name, true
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

// ensureAgentRow creates the named agent's row and mints its token (Java
// NamedAgentHost.ensureRow).
func (s *Service) ensureAgentRow(ctx context.Context, projectID string, a Agent) error {
	q := s.q()
	n, err := q.InsertNamedAgent(ctx, store.InsertNamedAgentParams{ProjectID: projectID, Name: a.Name, Surface: a.Surface, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created a named agent", "project", projectID, "agent", a.Name)
	}
	row, err := q.GetNamedAgent(ctx, store.GetNamedAgentParams{ProjectID: projectID, Name: a.Name})
	if err != nil || row.TokenID != nil {
		return err
	}
	id, tok, sub, err := s.commission(ctx, KindNamedAgent, projectID)
	if err != nil {
		s.D.Log.Warn("could not mint a named agent's token", "project", projectID, "agent", a.Name, "error", err)
		return nil
	}
	stored, err := q.StoreNamedAgentToken(ctx, store.StoreNamedAgentTokenParams{ProjectID: projectID, Name: a.Name,
		TokenID: &id, TokenValue: &tok, TokenSubject: &sub})
	if err != nil || stored == 0 {
		s.revoke(ctx, KindNamedAgent, projectID, id)
		return err
	}
	s.pushCredentials(ctx, projectID)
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
	if _, err := s.Ensure(ctx, projectID); err != nil {
		return err
	}
	s.pushSessions(ctx, projectID)
	return nil
}

// StartAgent starts a hosted named agent's session (Java NamedAgentHost.start).
func (s *Service) StartAgent(ctx context.Context, projectID string, a Agent) error {
	if err := s.demand(ctx, projectID, a); err != nil {
		return err
	}
	go s.named.observe(context.WithoutCancel(ctx), projectID)
	return nil
}

// PromptAgent prompts a hosted named agent, holding the prompt until its
// session is up when the daemon cannot take it yet (Java
// NamedAgentHost.prompt).
func (s *Service) PromptAgent(ctx context.Context, projectID string, a Agent, text string) (Reply, error) {
	if err := s.ensureAgentRow(ctx, projectID, a); err != nil {
		return Reply{}, err
	}
	q := s.q()
	row, err := q.GetNamedAgent(ctx, store.GetNamedAgentParams{ProjectID: projectID, Name: a.Name})
	if err != nil {
		return Reply{}, err
	}
	if row.PendingPrompt != nil {
		if row.LastDemandAt != nil {
			return Reply{Status: http.StatusConflict, Message: alreadyWaiting(a.Name)}, nil
		}
		_ = q.ClearNamedAgentPrompt(ctx, store.ClearNamedAgentPromptParams{ProjectID: projectID, Name: a.Name, PendingPrompt: row.PendingPrompt})
	}
	if err := s.demand(ctx, projectID, a); err != nil {
		return Reply{}, err
	}
	if s.runs(ctx, projectID) {
		return told(s.tell(ctx, projectID, a.Name, text)), nil
	}
	info, live := s.Host.Registry.Lookup(projectID)
	if !live || info.CapabilityVersion == 0 {
		return s.pend(ctx, projectID, a, text)
	}
	if info.CapabilityVersion < daemon.NamedAgentsCapability {
		return Reply{Status: http.StatusConflict, Message: tooOldForAgents}, nil
	}
	answer, err := s.Host.Post(ctx, projectID, promptRoute(a.Name), textBody(text))
	if err != nil {
		var u *daemon.Unreachable
		if errors.As(err, &u) && u.NoTunnel {
			return s.pend(ctx, projectID, a, text)
		}
		return s.unreachable(ctx, projectID, err), nil
	}
	reply := classify(promptRoute(a.Name), true, answer)
	if reply.Status == http.StatusNotFound && reply.Verbatim != nil {
		return s.pend(ctx, projectID, a, text)
	}
	return reply, nil
}

func alreadyWaiting(name string) string {
	return "A prompt is already waiting for " + name + " to start; it is delivered once its session is up. Try again then."
}

// pend holds a prompt until the agent's session is up.
func (s *Service) pend(ctx context.Context, projectID string, a Agent, text string) (Reply, error) {
	n, err := s.q().HoldNamedAgentPrompt(ctx, store.HoldNamedAgentPromptParams{ProjectID: projectID, Name: a.Name, PendingPrompt: &text})
	if err != nil {
		return Reply{}, err
	}
	if n == 0 {
		return Reply{Status: http.StatusConflict, Message: alreadyWaiting(a.Name)}, nil
	}
	s.D.Log.Info("holding a prompt for a named agent until its session is up", "project", projectID, "agent", a.Name)
	s.named.observe(ctx, projectID)
	go s.deliverPending(context.WithoutCancel(ctx), projectID)
	return Reply{Status: http.StatusAccepted, Verbatim: []byte(startingBody)}, nil
}

// deliverPending delivers the prompts held for the project's named agents
// (Java NamedAgentHost.deliverPending). No timer drives it: a daemon's
// hello and its session reports do.
func (s *Service) deliverPending(ctx context.Context, projectID string) {
	s.delivering.do(projectID, func() {
		if !s.Host.Registry.Accepts(projectID, daemon.NamedAgentsCapability) {
			return
		}
		agents, err := s.q().ListNamedAgents(ctx, projectID)
		if err != nil {
			return
		}
		for _, a := range agents {
			if a.PendingPrompt != nil {
				s.deliverHeld(ctx, projectID, a.Name)
			}
		}
	})
}

// deliverHeld types the agent's held prompt, if it still holds one once this
// delivery has the lock. The prompt is cleared only when the daemon answered
// for it: broken off before that, by a timeout or the end of this process, it
// stays held and the next hello or report types it, perhaps a second time. A
// doubled prompt costs a turn, a lost one is worse (qits-4770).
func (s *Service) deliverHeld(ctx context.Context, projectID, name string) {
	var answered *store.ClearNamedAgentPromptParams
	status := 0
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := q.LockNamedAgentPrompt(ctx, store.LockNamedAgentPromptParams{ProjectID: projectID, Name: name}); err != nil {
			return err
		}
		a, err := q.GetNamedAgent(ctx, store.GetNamedAgentParams{ProjectID: projectID, Name: name})
		if err != nil || a.PendingPrompt == nil {
			return err // nil: another delivery typed it
		}
		answer, err := s.Host.Post(ctx, projectID, promptRoute(name), textBody(*a.PendingPrompt))
		status = answer.Status
		var cut *daemon.Unread
		if errors.As(err, &cut) {
			status = cut.Status // all that is read below; held on, the prompt would be said twice
		} else if err != nil {
			return nil
		}
		if status != http.StatusOK && status != http.StatusBadRequest {
			return nil
		}
		answered = &store.ClearNamedAgentPromptParams{ProjectID: projectID, Name: name, PendingPrompt: a.PendingPrompt}
		return q.ClearNamedAgentPrompt(ctx, *answered)
	})
	if err != nil && answered != nil {
		// The transaction's connection went while the daemon answered.
		err = s.q().ClearNamedAgentPrompt(ctx, *answered)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.D.Log.Warn("could not deliver or clear a held prompt", "project", projectID, "agent", name, "error", err)
	}
	if answered == nil {
		return
	}
	if status == http.StatusBadRequest {
		s.D.Log.Warn("the desk daemon refused a held prompt as malformed", "project", projectID, "agent", name)
		return
	}
	s.D.Log.Info("delivered a held prompt to its named agent", "project", projectID, "agent", name)
	go s.named.observe(context.WithoutCancel(ctx), projectID)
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

// AgentLastAnswer is a hosted named agent's last answer (Java
// NamedAgentHost.lastAnswer).
func (s *Service) AgentLastAnswer(ctx context.Context, projectID string, a Agent) Reply {
	if s.runs(ctx, projectID) {
		return s.lastAnswer(ctx, projectID, a.Name)
	}
	if _, live := s.Host.Registry.Lookup(projectID); !live {
		return Reply{Status: http.StatusServiceUnavailable, Message: "No front desk daemon is connected for project " + resolve.SlugOrID(ctx, s.q(), projectID) + "."}
	}
	if !s.Host.Registry.Accepts(projectID, daemon.NamedAgentsCapability) {
		return Reply{Status: http.StatusConflict, Message: tooOldForAgents}
	}
	return s.relay(ctx, projectID, http.MethodGet, lastAnswerRoute(a.Name), nil, true)
}

// hosted is what the daemon lists of its named agents.
type hosted struct{ state, commandID, sessionID string }

func (s *Service) hosted(ctx context.Context, projectID string) map[string]hosted {
	out := map[string]hosted{}
	if !s.Host.Registry.Accepts(projectID, daemon.NamedAgentsCapability) {
		return out
	}
	a, err := s.Host.Get(ctx, projectID, namedList)
	if err != nil || a.Status != http.StatusOK {
		return out
	}
	var body struct {
		Agents []struct{ Name, State, CommandID, SessionID string } `json:"agents"`
	}
	if json.Unmarshal(a.Body, &body) != nil {
		return out
	}
	for _, e := range body.Agents {
		if e.Name != "" {
			out[e.Name] = hosted{e.State, e.CommandID, e.SessionID}
		}
	}
	return out
}

// busy: an activity that counts as working.
func busy(activity string) bool {
	return activity == daemon.ActivityBusy || activity == daemon.ActivityWaiting
}

// fromDaemon is a named agent's state from the daemon's (Java
// NamedAgentHost.fromDaemon).
func fromDaemon(reported, activity string) string {
	switch reported {
	case daemon.Running:
		if busy(activity) {
			return agentBusy
		}
		return agentIdle
	case agentStarting:
		return agentStarting
	case agentFailed:
		return agentFailed
	}
	return agentStopped
}

// ListAgents is every named agent's state (Java NamedAgentHost.list).
func (s *Service) ListAgents(ctx context.Context, projectID string) ([]AgentView, error) {
	desk, deskOK, err := s.deskOf(ctx, projectID)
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
	byName := map[string]store.NamedAgent{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	_, live := s.Host.Registry.Lookup(projectID)
	var listed map[string]hosted
	if live {
		listed = s.hosted(ctx, projectID)
	}
	deskWanted := deskOK && desk.Desired == Running
	out := make([]AgentView, 0, len(Agents))
	for _, a := range Agents {
		if a == DeskAgent {
			out = append(out, s.deskState(ctx, projectID, desk, deskOK, live))
			continue
		}
		var row *store.NamedAgent
		if r, ok := byName[a.Name]; ok {
			row = &r
		}
		out = append(out, s.agentState(projectID, a, row, listed, deskWanted))
	}
	return out, nil
}

func (s *Service) agentState(projectID string, a Agent, row *store.NamedAgent, listed map[string]hosted, deskWanted bool) AgentView {
	var session *string
	if row != nil {
		session = row.SessionID
	}
	if e, ok := listed[a.Name]; ok {
		if e.sessionID != "" {
			session = &e.sessionID
		}
		activity := s.Host.Registry.SessionActivity(projectID, e.sessionID, e.commandID)
		return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, fromDaemon(e.state, activity)), SessionID: session, CommandID: optional(e.commandID)}
	}
	state := agentStopped
	if row != nil && (row.PendingPrompt != nil || row.LastDemandAt != nil) && deskWanted {
		state = agentStarting
	}
	return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, state), SessionID: session, CommandID: nil}
}

// deskState is the desk named agent's state, read off its last answer
// (Java NamedAgentHost.deskState).
func (s *Service) deskState(ctx context.Context, projectID string, desk store.FrontDesk, ok, live bool) AgentView {
	a := DeskAgent
	session := desk.SessionID
	if !live {
		state := agentStopped
		if ok && desk.Desired == Running {
			state = agentStarting
		}
		return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, state), SessionID: session, CommandID: nil}
	}
	answer, err := s.Host.Get(ctx, projectID, deskLastAnswer)
	var body map[string]any
	parsed := err == nil && json.Unmarshal(answer.Body, &body) == nil && body != nil
	str := func(k string) string { v, _ := body[k].(string); return v }
	switch {
	case parsed && answer.Status == http.StatusOK:
		activity := s.Host.Registry.SessionActivity(projectID, str("sessionId"), str("commandId"))
		if activity == "" {
			activity = str("state")
		}
		state := agentIdle
		if busy(activity) {
			state = agentBusy
		}
		if id := str("sessionId"); id != "" {
			session = &id
		}
		return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, state), SessionID: session, CommandID: optional(str("commandId"))}
	case parsed && answer.Status == http.StatusNotFound && body["reason"] != nil:
		return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, agentStopped), SessionID: session, CommandID: nil}
	}
	return AgentView{Name: a.Name, Surface: a.Surface, State: enum.Of(apigen.ParseNamedAgentState, agentStarting), SessionID: session, CommandID: nil}
}

// removeNamedAgents deletes the project's named agents and revokes their
// tokens (Java NamedAgentHost.removeAll).
func (s *Service) removeNamedAgents(ctx context.Context, projectID string) {
	gone, err := s.q().DeleteNamedAgents(ctx, projectID)
	if err != nil {
		s.D.Log.Warn("could not remove the named agents", "project", projectID, "error", err)
		return
	}
	for _, a := range gone {
		s.revoke(ctx, KindNamedAgent, projectID, text(a.TokenID))
	}
	if len(gone) > 0 {
		s.named.observe(ctx, projectID)
	}
}

// announced is what was last announced of a named agent.
type announced struct{ state, commandID string }

// namedStates announces a named agent's state when it moves, and maps the
// daemon's commands and sessions back to their agent (Java
// NamedAgentStates).
type namedStates struct {
	s         *Service
	observing turns
	mu        sync.Mutex
	announced map[string]announced
	commands  map[string]string
}

func (n *namedStates) note(projectID, name, commandID, sessionID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.commands == nil {
		n.commands = map[string]string{}
	}
	if commandID != "" {
		n.commands[projectID+"/"+commandID] = name
	}
	if sessionID != "" {
		n.commands[projectID+"/"+sessionID] = name
	}
}

// commandAgent is the named agent a command belongs to; "" for none.
func (n *namedStates) commandAgent(projectID, commandID string) string {
	if commandID == "" {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.commands[projectID+"/"+commandID]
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
	byName := map[string]store.NamedAgent{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	if s.runs(ctx, projectID) {
		views, err := s.runnerViews(ctx, projectID)
		if err != nil {
			return // not known is not stopped: nothing is announced
		}
		now := s.D.Clock()
		for _, v := range views[1:] {
			_, known := byName[v.Name]
			n.note(projectID, v.Name, text(v.CommandID), text(v.SessionID))
			n.announce(ctx, projectID, v, known, now)
		}
		return
	}
	desk, ok, _ := s.deskOf(ctx, projectID)
	var listed map[string]hosted
	if _, live := s.Host.Registry.Lookup(projectID); live && len(rows) > 0 {
		listed = s.hosted(ctx, projectID)
	}
	now := s.D.Clock()
	for _, a := range Agents[1:] {
		var row *store.NamedAgent
		if r, ok := byName[a.Name]; ok {
			row = &r
		}
		v := s.agentState(projectID, a, row, listed, ok && desk.Desired == Running)
		n.note(projectID, a.Name, text(v.CommandID), text(v.SessionID))
		n.announce(ctx, projectID, v, row != nil, now)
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
