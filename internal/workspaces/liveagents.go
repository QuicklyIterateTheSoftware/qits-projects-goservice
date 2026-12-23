package workspaces

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// LiveAgent is an agent as one a work item can be assigned to (qits-5034).
type LiveAgent struct {
	AgentID string `json:"agentId"`
	State   string `json:"state"`
	// WorkID and EntityID are the id and the qualified id of the item the
	// agent was dispatched onto; "" for an agent that works on no one item.
	WorkID   string `json:"workId"`
	EntityID string `json:"entityId"`
	// Name, ProjectID and ProjectSlug are set for a standing, an ad-hoc and a
	// project agent; a dispatched one has none.
	Name        string `json:"name"`
	ProjectID   string `json:"projectId"`
	ProjectSlug string `json:"projectSlug"`
}

// DisplayName is what a person calls the agent: its name, else the qualified
// id of its item.
func (a LiveAgent) DisplayName() string {
	if n := strings.TrimSpace(a.Name); n != "" {
		return n
	}
	return strings.TrimSpace(a.EntityID)
}

// Removed: the agent is gone for good.
func (a LiveAgent) Removed() bool { return a.State == "REMOVED" }

// Of: the agent belongs to the project. A dispatched agent's project is that
// of its item, which the qualified id names.
func (a LiveAgent) Of(projectID, slug string) bool {
	if a.ProjectID != "" || a.ProjectSlug != "" {
		return a.ProjectID == projectID || a.ProjectSlug != "" && a.ProjectSlug == slug
	}
	i := strings.LastIndex(a.EntityID, "-")
	return i > 0 && a.EntityID[:i] == slug
}

// LiveAgents are the ACTIVE agents of the project with this slug, of every
// kind. A name is judged by the answer, so what cannot be read is an error.
func (c *Client) LiveAgents(ctx context.Context, projectSlug string) ([]LiveAgent, error) {
	q := url.Values{"projectId": {projectSlug}, "state": {stateActive}}
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("qits-workspaces refused the list of agents with %d: %s", status, clip(body))
	}
	var answer struct {
		Agents []LiveAgent `json:"agents"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered a list of agents that is unreadable: %w", err)
	}
	if answer.Agents == nil {
		return nil, fmt.Errorf("qits-workspaces answered no list of agents: %s", clip(body))
	}
	return answer.Agents, nil
}

// noSuchAgent starts the message of qits-workspaces' 404 for an agent it does
// not know. Any other 404 says nothing about the agent.
const noSuchAgent = "Agent not found"

// AgentByID is the agent agentID in any state; nil when qits-workspaces knows
// none.
func (c *Client) AgentByID(ctx context.Context, agentID string) (*LiveAgent, error) {
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents/"+url.PathEscape(agentID), nil)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNotFound && strings.Contains(string(body), noSuchAgent):
		return nil, nil
	case status != http.StatusOK:
		return nil, fmt.Errorf("qits-workspaces refused an agent lookup with %d: %s", status, clip(body))
	}
	var a LiveAgent
	if err := json.Unmarshal(body, &a); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered an agent lookup that is unreadable: %w", err)
	}
	if !strings.EqualFold(a.AgentID, agentID) {
		return nil, fmt.Errorf("qits-workspaces answered another agent than the one asked for")
	}
	return &a, nil
}
