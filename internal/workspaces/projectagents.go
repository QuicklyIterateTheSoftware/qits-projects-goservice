package workspaces

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

// The project agents (qits-4854): the desk, the named agents and the
// refinement sessions of a project, which qits-workspaces runs in one
// workspace. Unlike the rest of this client these calls do fail their caller:
// the desk keeper asks again, and a prompt says it was not taken.

const (
	projectAgentsTimeout = 30 * time.Second
	promptTimeout        = 30 * time.Second
)

// ProjectAgents is every agent a project wants. One left out is removed.
// RepositoryName is the project's wrapper, by its name in the project.
type ProjectAgents struct {
	ProjectSlug    string         `json:"projectSlug"`
	RepositoryName string         `json:"repositoryName"`
	Agents         []ProjectAgent `json:"agents"`
}

// ProjectAgent is one agent a project wants.
type ProjectAgent struct {
	Name        string            `json:"name"`
	Surface     string            `json:"surface"`
	Description string            `json:"description,omitempty"`
	State       string            `json:"state"`
	Token       ProjectAgentToken `json:"token"`
	// SessionID is what a new agent resumes; a known one keeps its own.
	SessionID string `json:"sessionId,omitempty"`
}

// ProjectAgentToken is what qits-workspaces mints the agent's token with.
// Context is the project's slug, but a refinement session's room; Entity is
// the qualified id of that session's work item. qits-workspaces mints with the
// technical ids it finds for both, so an agent's token does not change with
// the id that is said.
type ProjectAgentToken struct {
	Kind    string `json:"kind"`
	Context string `json:"context"`
	Entity  string `json:"entity,omitempty"`
}

// RunningAgent is a project agent as qits-workspaces has it.
type RunningAgent struct {
	AgentID      string  `json:"agentId"`
	Name         string  `json:"name"`
	RunState     string  `json:"runState"`
	SessionID    *string `json:"sessionId"`
	CommandID    *string `json:"commandId"`
	TokenSubject *string `json:"tokenSubject"`
	// WorkspaceRowID is the workspace it runs in; nil until it has one.
	WorkspaceRowID *int64  `json:"workspaceRowId"`
	Activity       *string `json:"activity"`
	// WaitingSince is since when it has sat idle; nil while it works.
	WaitingSince   *time.Time `json:"waitingSince"`
	MessageUnheard bool       `json:"messageUnheard"`
	StartRefusal   *string    `json:"startRefusal"`
}

// AgentAnswer is what a project agent said since its last prompt.
type AgentAnswer struct {
	SessionID *string `json:"sessionId"`
	Text      *string `json:"text"`
	At        *string `json:"at"`
}

// Refused is a call qits-workspaces answered with something else than its
// success.
type Refused struct {
	Status  int
	Message string
}

func (r *Refused) Error() string {
	return fmt.Sprintf("qits-workspaces answered %d: %s", r.Status, r.Message)
}

// agentsPath names the project by its slug.
func agentsPath(project string) string {
	return "/workspaces/api/projects/" + url.PathEscape(project) + "/agents"
}

// WantProjectAgents makes the project's agents those of want.
func (c *Client) WantProjectAgents(ctx context.Context, project string, want ProjectAgents) ([]RunningAgent, error) {
	if want.Agents == nil {
		want.Agents = []ProjectAgent{}
	}
	body, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	var out []RunningAgent
	err = c.exchange(ctx, projectAgentsTimeout, http.MethodPut, agentsPath(project), body, &out)
	return out, err
}

// ProjectAgents are the project's agents as they are.
func (c *Client) ProjectAgents(ctx context.Context, project string) ([]RunningAgent, error) {
	var out []RunningAgent
	err := c.exchange(ctx, agentTimeout, http.MethodGet, agentsPath(project), nil, &out)
	return out, err
}

// ProjectAgentAnswer is the last answer of the project's agent name.
func (c *Client) ProjectAgentAnswer(ctx context.Context, project, name string) (AgentAnswer, error) {
	var out AgentAnswer
	err := c.exchange(ctx, agentTimeout, http.MethodGet, agentsPath(project)+"/"+url.PathEscape(name)+"/last-answer", nil, &out)
	return out, err
}

// PromptProjectAgent tells an agent text. Taken, it is heard: at once, or
// when the agent's turn ends, or once it is up.
func (c *Client) PromptProjectAgent(ctx context.Context, agentID, text string) error {
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return err
	}
	return c.exchange(ctx, promptTimeout, http.MethodPost, "/workspaces/api/agents/"+url.PathEscape(agentID)+"/prompt", body, nil)
}

// WorkspaceHarnesses is what the harnesses in a workspace can do, as its
// daemon probed them at its start: no capabilities until it has.
func (c *Client) WorkspaceHarnesses(ctx context.Context, workspace int64) (apigen.CapabilityReportRequest, error) {
	var out apigen.CapabilityReportRequest
	err := c.exchange(ctx, agentTimeout, http.MethodGet, "/workspaces/container/"+strconv.FormatInt(workspace, 10)+"/agents/available", nil, &out)
	return out, err
}

func (c *Client) exchange(ctx context.Context, timeout time.Duration, method, path string, body []byte, into any) error {
	status, raw, err := c.do(ctx, timeout, method, path, body)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return &Refused{Status: status, Message: clip(raw)}
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("qits-workspaces: %s %s answered something unreadable: %w", method, path, err)
	}
	return nil
}
