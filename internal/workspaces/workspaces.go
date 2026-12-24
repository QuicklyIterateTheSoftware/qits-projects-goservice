// Package workspaces is this service's client of qits-workspaces, which runs
// the agents: which agents stand on a work item, which work item an agent
// works on, a turn for an agent, and a work item's new state for its agent.
// Every call carries the service's own bearer. No call ever fails its
// caller: each failure is one log line and an empty answer, as in the Java
// service (HttpWorkspaceAgentDispatch, HttpWorkspaceAgentLookup,
// HttpWorkspaceAgentTurns, HttpWorkspaceAgentEntities).
package workspaces

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// Agent is one agent qits-workspaces names for a work item.
type Agent struct {
	AgentID        string
	WorkspaceRowID *int64
	// Repository is the wrapper repository it stands in.
	Repository Repository
	// Item names the work item it works on: the qualified id, else the
	// technical one (itemOf). Item.Is and ByItem compare it.
	Item string
	// EntityID is the work item's qualified id as a label; nil for none.
	EntityID      *string
	WrapperBranch *string
	// State is ACTIVE, OBSOLETE or REMOVED: qits-workspaces' word.
	State *string
	// RunState is the far side's run state; Slot whether its workspace
	// holds its lease: HELD, QUEUED or NONE. Each nil when not sent.
	RunState, Slot *string
	// Activity is BUSY, WAITING, IDLE or ENDED, WaitingOn what the agent
	// waits on, Phase how far its start has come, StartRefusal why it could
	// not be started. Each nil when there is none, or it is not known.
	Activity, WaitingOn, Phase, StartRefusal *string
	// Branches are the branches the agent pushed.
	Branches []Branch
}

// Branch is one branch an agent pushed, in a repository.
type Branch struct {
	Repository Repository
	Branch     string
}

// The agent slots (Java WorkspaceAgentDispatch.Agent).
const (
	SlotHeld   = "HELD"
	SlotQueued = "QUEUED"
)

// Active: the agent works on its item (Java Agent.active): its state is
// ACTIVE, or not sent.
func (a Agent) Active() bool { return a.State == nil || *a.State == "" || *a.State == "ACTIVE" }

// unheardMessage is how WaitingOn names a message the agent has not heard
// (qits-workspaces' UnheardLabel): the answer has no field of its own for it.
const unheardMessage = "the platform's message"

// Unfinished says why the agent is not done with its item (qits-4802): it is
// busy, or has a message to hear. "" when it is done, or when that is not
// known. OBSOLETE does not count: qits-workspaces sets it at VERIFIED, on an
// agent that still works too. A stopped agent hears nothing until somebody
// prompts it, and one whose start was refused may never.
func (a Agent) Unfinished() string {
	is := func(v *string, words ...string) bool { return v != nil && slices.Contains(words, *v) }
	switch {
	case is(a.State, "REMOVED") || is(a.RunState, "STOPPED"):
		return ""
	case is(a.Activity, "BUSY"):
		return "it is busy"
	case a.WaitingOn != nil && strings.Contains(*a.WaitingOn, unheardMessage):
		return "it has not heard a message"
	case a.StartRefusal == nil && is(a.Phase, "QUEUED", "PROVISIONING", "STARTING") && is(a.Slot, SlotHeld, SlotQueued):
		return "it is being started"
	}
	return ""
}

// SlotOrFallback is Slot, or for a far side that does not send it QUEUED
// while the run state is QUEUED or no workspace is named, else HELD (Java
// Agent.slotOrFallback).
func (a Agent) SlotOrFallback() string {
	if a.Slot != nil && strings.TrimSpace(*a.Slot) != "" {
		return *a.Slot
	}
	if (a.RunState != nil && *a.RunState == SlotQueued) || a.WorkspaceRowID == nil {
		return SlotQueued
	}
	return SlotHeld
}

// Signal is a work item's new state, for its agent.
type Signal struct {
	// WorkID and QualifiedID are the item's, as Item has them.
	WorkID, QualifiedID, Title, Status string
	Blocked                            bool
	// BlockSource is EXPLICIT, AGENT_WAITING or BOTH; nil when not blocked.
	BlockSource *string
	// BlockedBy is who set the explicit block; sent only with one.
	BlockedBy *string
}

// LookupChunk is the most work items one reference lookup names. qits-workspaces
// refuses more readable ids than this in one request (its refs.maxNames).
const LookupChunk = 50

// The bounds of each call, as Java's.
const (
	referencesTimeout = 3 * time.Second
	agentTimeout      = 5 * time.Second
	deliveryTimeout   = 30 * time.Second
	entityTimeout     = 5 * time.Second
)

// Client calls qits-workspaces.
type Client struct {
	// BaseURL is qits-workspaces' origin, e.g. https://workspaces.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
	Log  *slog.Logger
	// said are the warnings given once.
	said sync.Map
}

// New returns a client for qits-workspaces at base, sending the bearer of
// tokens.
func New(base string, tokens httpx.TokenSource, log *slog.Logger) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: time.Minute}, Log: log}
}

// AgentsFor are the agents of the work items, removed ones too, asked in
// chunks of LookupChunk one after another. A chunk that fails is logged and
// adds nothing.
func (c *Client) AgentsFor(ctx context.Context, items []Item) []Agent {
	var out []Agent
	for _, chunk := range chunksOf(items) {
		agents, err := c.lookup(ctx, chunk)
		if err != nil {
			c.log().Warn("could not read the agents of work items, so none are reported for them", "count", len(chunk), "error", err)
		}
		out = append(out, agents...)
	}
	return out
}

// ReadAgents is AgentsFor, but a lookup that fails is an error and no empty
// answer.
func (c *Client) ReadAgents(ctx context.Context, items []Item) ([]Agent, error) {
	var out []Agent
	for _, chunk := range chunksOf(items) {
		agents, err := c.lookup(ctx, chunk)
		if err != nil {
			return nil, err
		}
		out = append(out, agents...)
	}
	return out, nil
}

// chunksOf are the names of the items, each item once and none blank, by
// LookupChunk. An item named in two chunks would have its agents twice.
func chunksOf(items []Item) [][]string {
	var names []string
	seen := map[string]bool{}
	for _, i := range items {
		if strings.TrimSpace(i.ID) != "" && !seen[i.ID] {
			seen[i.ID] = true
			names = append(names, i.name())
		}
	}
	return slices.Collect(slices.Chunk(names, LookupChunk))
}

func (c *Client) lookup(ctx context.Context, chunk []string) ([]Agent, error) {
	q := make([]string, len(chunk))
	for i, id := range chunk {
		q[i] = "workId=" + url.QueryEscape(id)
	}
	status, body, err := c.do(ctx, referencesTimeout, http.MethodGet, "/workspaces/api/agent-dispatches/references?"+strings.Join(q, "&"), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("qits-workspaces refused an agent lookup with %d: %s", status, clip(body))
	}
	var answer struct {
		Entries []struct {
			Agent map[string]any `json:"agent"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered an agent lookup that is no JSON: %w", err)
	}
	if answer.Entries == nil { // not "no agent": that is an empty list
		return nil, fmt.Errorf("qits-workspaces answered an agent lookup without its entries: %s", clip(body))
	}
	var out []Agent
	for _, e := range answer.Entries {
		a, ok := c.agentOf(e.Agent)
		if !ok {
			c.log().Warn("qits-workspaces answered an agent without an id; it is not counted", "count", len(chunk))
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// agentOf reads one agent row; false without an agentId.
func (c *Client) agentOf(row map[string]any) (Agent, bool) {
	id, _ := row["agentId"].(string)
	if strings.TrimSpace(id) == "" {
		return Agent{}, false
	}
	a := Agent{AgentID: id, Repository: c.repositoryOf(text(row["repositoryName"]), text(row["repositoryId"])),
		Item: c.itemOf(id, text(row["entityId"]), text(row["workId"])), EntityID: text(row["entityId"]),
		WrapperBranch: text(row["wrapperBranch"]), State: text(row["state"]), RunState: text(row["runState"]),
		Slot: text(row["slot"]), Activity: text(row["activity"]), WaitingOn: text(row["waitingOn"]), Phase: text(row["phase"]),
		StartRefusal: text(row["startRefusal"])}
	pushed, _ := row["branches"].([]any)
	for _, item := range pushed {
		b, _ := item.(map[string]any)
		if name, _ := b["branch"].(string); strings.TrimSpace(name) != "" {
			a.Branches = append(a.Branches, Branch{Repository: c.repositoryOf(text(b["repositoryName"]), text(b["repositoryId"])), Branch: name})
		}
	}
	if n, ok := row["workspaceRowId"].(float64); ok {
		v := int64(n)
		a.WorkspaceRowID = &v
	}
	return a, true
}

func text(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// WorkOf is the work item agentID works on, as Agent.Item names it: its
// qualified id, else its technical one; "" when it is not known.
func (c *Client) WorkOf(ctx context.Context, agentID string) string {
	if strings.TrimSpace(agentID) == "" {
		return ""
	}
	couldNot := func(reason string, args ...any) string {
		c.log().Warn("could not find the work item of an agent; its comment names none", append([]any{"agent", agentID, "reason", reason}, args...)...)
		return ""
	}
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents/"+url.PathEscape(agentID), nil)
	switch {
	case err != nil:
		return couldNot("the call failed", "error", err)
	case status == http.StatusNotFound:
		c.log().Debug("qits-workspaces knows no such agent", "agent", agentID)
		return ""
	case status/100 != 2:
		return couldNot("refused", "status", status, "body", clip(body))
	}
	var answer map[string]any
	if err := json.Unmarshal(body, &answer); err != nil {
		return couldNot("an answer that is no JSON", "error", err)
	}
	if answer["kind"] == kindAdhoc {
		return "" // a person leads it, on no item
	}
	work := c.itemOf(agentID, text(answer["entityId"]), text(answer["workId"]))
	if work == "" {
		return couldNot("it names none")
	}
	return work
}

// AdhocAgent is an agent a person leads from a terminal (qits-4755).
type AdhocAgent struct {
	// Name is what a work item's assignee calls it; ProjectSlug its project.
	Name, ProjectSlug string
}

// The words of qits-workspaces an ad-hoc agent is known by.
const (
	kindAdhoc   = "ADHOC"
	stateActive = "ACTIVE"
)

// AdhocAgent is the ad-hoc agent agentID (qits-4863); nil when qits-workspaces
// knows no such agent, or it is of another kind, or not active any more. A
// permission hangs on it, so what cannot be read is an error, unlike WorkOf.
func (c *Client) AdhocAgent(ctx context.Context, agentID string) (*AdhocAgent, error) {
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents/"+url.PathEscape(agentID), nil)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNotFound:
		return nil, nil
	case status != http.StatusOK:
		return nil, fmt.Errorf("qits-workspaces refused an agent lookup with %d: %s", status, clip(body))
	}
	var a struct {
		AgentID     string `json:"agentId"`
		State       string `json:"state"`
		Kind        string `json:"kind"`
		Name        string `json:"name"`
		ProjectSlug string `json:"projectSlug"`
	}
	if err := json.Unmarshal(body, &a); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered an agent lookup that is unreadable: %w", err)
	}
	if !strings.EqualFold(a.AgentID, agentID) {
		return nil, fmt.Errorf("qits-workspaces answered another agent than the one asked for, %s", agentID)
	}
	if a.Kind != kindAdhoc || a.State != stateActive {
		return nil, nil
	}
	if a.Name == "" || a.ProjectSlug == "" {
		return nil, fmt.Errorf("qits-workspaces names no name or no project of the ad-hoc agent %s", agentID)
	}
	return &AdhocAgent{Name: a.Name, ProjectSlug: a.ProjectSlug}, nil
}

// The outcomes of a turn (Java WorkspaceAgentTurns.Outcome).
const (
	Delivered = "DELIVERED"
	Launched  = "LAUNCHED"
	Resumed   = "RESUMED"
	NoAgent   = "NO_AGENT"
	CouldNot  = "COULD_NOT"
)

// Turn is what became of a turn: its outcome and the far side's sentence
// (Java WorkspaceAgentTurns.Turn).
type Turn struct {
	Outcome, Detail string
}

// Spoken: the agent was told, launched or resumed.
func (t Turn) Spoken() bool {
	return t.Outcome == Delivered || t.Outcome == Launched || t.Outcome == Resumed
}

// Deliver hands the agent of item one turn with text; what became of it
// is only logged.
func (c *Client) Deliver(ctx context.Context, item Item, text string) { c.Turn(ctx, item, text) }

// Turn hands the agent of item one turn with text and says what became
// of it. It never fails: a failure is COULD_NOT with the reason (Java
// HttpWorkspaceAgentTurns.deliver).
func (c *Client) Turn(ctx context.Context, item Item, text string) Turn {
	workID := item.name()
	body, _ := json.Marshal(struct {
		WorkID       string `json:"workId"`
		Text         string `json:"text"`
		CompactFirst bool   `json:"compactFirst"`
	}{workID, text, false})
	couldNot := func(reason string) Turn {
		c.log().Warn("could not tell the agent of a work item what happened; the transition stands", "work", workID, "reason", reason)
		return Turn{Outcome: CouldNot, Detail: reason}
	}
	status, raw, err := c.do(ctx, deliveryTimeout, http.MethodPost, "/workspaces/api/agent-dispatches/delivery", body)
	switch {
	case err != nil:
		return couldNot(err.Error())
	case status/100 != 2:
		return couldNot(fmt.Sprintf("qits-workspaces answered %d: %s", status, clip(raw)))
	}
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return couldNot("qits-workspaces answered something unreadable: " + err.Error())
	}
	detail, _ := answer["detail"].(string)
	if id, _ := answer["agentId"].(string); strings.TrimSpace(id) == "" {
		c.log().Debug("the work item has no agent, so the turn was not delivered", "work", workID)
		return Turn{Outcome: NoAgent, Detail: detail}
	}
	outcome := ""
	switch {
	case answer["resumed"] == true:
		outcome = Resumed
	case answer["launched"] == true:
		outcome = Launched
	case answer["delivered"] == true:
		outcome = Delivered
	default:
		return couldNot("qits-workspaces neither delivered, launched nor resumed: " + clip(raw))
	}
	c.log().Info("qits-workspaces took the turn", "work", workID, "agent", answer["agentId"], "outcome", outcome)
	return Turn{Outcome: outcome, Detail: detail}
}

// Subject is the work item an agent is dispatched onto (Java
// WorkspaceAgentDispatch.Subject).
type Subject struct {
	WorkID string
	// QualifiedID is the item as a person names it; "" when not known.
	QualifiedID string
	Title       string
	Status      string
	Blocked     bool
	// Archetype is TICKET or EPIC: it names ticketId or epicId.
	Archetype string
}

// Dispatched is the agent a dispatch made or adopted (Java
// WorkspaceAgentDispatch.Dispatch).
type Dispatched struct {
	AgentID        string
	WorkspaceRowID *int64
	Fresh          bool
	AgentLaunch    *string
}

// DispatchTimeout bounds one dispatch, as Java's.
const DispatchTimeout = 60 * time.Second

// Wrapper is the wrapper repository an agent is dispatched into: its name,
// which only its project makes unique.
type Wrapper struct {
	ProjectSlug, Name string
}

// Dispatch makes or adopts the work item's agent and places it on
// wrapperBranch of the wrapper with instruction (Java
// HttpWorkspaceAgentDispatch.dispatchAgent). Somebody waits on it, so a
// failed exchange is a 502 HTTPError.
func (c *Client) Dispatch(ctx context.Context, wrapper Wrapper, wrapperBranch string, s Subject, instruction string) (Dispatched, error) {
	body := []byte(`{"projectSlug":` + quote(wrapper.ProjectSlug) + `,"repositoryName":` + quote(wrapper.Name) + `,"wrapperBranch":` + quote(wrapperBranch))
	add := func(name, value string) { body = append(body, []byte(`,"`+name+`":`+value)...) }
	work := Item{ID: s.WorkID, QualifiedID: s.QualifiedID}.name()
	if work != "" {
		add("workId", quote(work))
	}
	if s.QualifiedID != "" {
		add("entityId", quote(s.QualifiedID))
	}
	if s.Title != "" {
		add("entityTitle", quote(s.Title))
	}
	if s.Status != "" {
		add("entityStatus", quote(s.Status))
	}
	add("entityBlocked", fmt.Sprint(s.Blocked))
	switch s.Archetype {
	case "TICKET":
		add("ticketId", quote(work))
	case "EPIC":
		add("epicId", quote(work))
	}
	add("instruction", quote(instruction))
	body = append(body, '}')
	failed := func(reason string) error {
		return &DispatchError{Message: "Could not dispatch an agent onto " + wrapperBranch + ": " + reason}
	}
	status, raw, err := c.do(ctx, DispatchTimeout, http.MethodPost, "/workspaces/api/agent-dispatches", body)
	switch {
	case err != nil:
		return Dispatched{}, failed("could not reach qits-workspaces: " + err.Error())
	case status != http.StatusOK:
		return Dispatched{}, failed(fmt.Sprintf("qits-workspaces answered %d: %s", status, string(raw)))
	}
	var answer struct {
		Agent       map[string]any `json:"agent"`
		Fresh       any            `json:"fresh"`
		AgentLaunch any            `json:"agentLaunch"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return Dispatched{}, failed("qits-workspaces answered something unreadable: " + err.Error())
	}
	id, _ := answer.Agent["agentId"].(string)
	if strings.TrimSpace(id) == "" {
		return Dispatched{}, failed("qits-workspaces answered no agent id: " + string(raw))
	}
	out := Dispatched{AgentID: id, Fresh: answer.Fresh == true}
	if n, ok := answer.Agent["workspaceRowId"].(float64); ok {
		v := int64(n)
		out.WorkspaceRowID = &v
	}
	if answer.AgentLaunch != nil {
		launch := fmt.Sprint(answer.AgentLaunch)
		out.AgentLaunch = &launch
	}
	c.log().Info("qits-workspaces dispatched an agent", "agent", id, "branch", wrapperBranch, "fresh", out.Fresh)
	return out, nil
}

// DispatchError is a dispatch that failed at qits-workspaces: Java's 502.
type DispatchError struct{ Message string }

func (e *DispatchError) Error() string { return e.Message }

func quote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// EntityChanged tells the agent of the work item its new state.
func (c *Client) EntityChanged(ctx context.Context, s Signal) {
	work := Item{ID: s.WorkID, QualifiedID: s.QualifiedID}.name()
	m := map[string]any{"workId": work, "title": s.Title, "status": s.Status, "blocked": s.Blocked}
	if s.BlockSource != nil {
		m["blockSource"] = *s.BlockSource
		if s.BlockedBy != nil && (*s.BlockSource == "EXPLICIT" || *s.BlockSource == "BOTH") {
			m["blockedBy"] = *s.BlockedBy
		}
	}
	body, _ := json.Marshal(m)
	couldNot := func(reason string, args ...any) {
		c.log().Warn("could not tell the agent of a work item its new state; the item stands as written",
			append([]any{"work", work, "reason", reason}, args...)...)
	}
	status, raw, err := c.do(ctx, entityTimeout, http.MethodPost, "/workspaces/api/agent-dispatches/entity", body)
	switch {
	case err != nil:
		couldNot("the call failed", "error", err)
	case status/100 != 2:
		couldNot("refused", "status", status, "body", clip(raw))
	default:
		c.log().Debug("told the agent of a work item its new state", "work", work)
	}
}

func (c *Client) do(ctx context.Context, timeout time.Duration, method, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("qits-workspaces: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("qits-workspaces: %s %s: %w", method, path, err)
	}
	return res.StatusCode, raw, nil
}

func clip(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
