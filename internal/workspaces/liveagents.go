package workspaces

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// LiveAgent is an agent as one a work item can be assigned to (qits-5034), and
// as the desk is told of it (qits-5515).
type LiveAgent struct {
	AgentID string `json:"agentId"`
	State   string `json:"state"`
	// Kind is WORK, STANDING, ADHOC, PROJECT or WORKER; "" for one that was
	// dispatched onto a work item.
	Kind string `json:"kind"`
	// EntityID is the qualified id of the item the agent was dispatched onto;
	// "" for an agent that works on no one item, or when it is not known.
	EntityID string `json:"entityId"`
	// Name and ProjectSlug are set for a standing, an ad-hoc and a project
	// agent; a dispatched one has none.
	Name        string `json:"name"`
	ProjectSlug string `json:"projectSlug"`
	// RunState is QUEUED, RUNNING or STOPPED. Activity is BUSY while the agent
	// has a turn, else WAITING, IDLE or ENDED; "" when it is not known.
	RunState string `json:"runState"`
	Activity string `json:"activity"`
	// WaitingSince is since when it has no turn; nil while it has one, or when
	// it is not known. WaitingOn is what it waits on, "" for nothing.
	WaitingSince *time.Time `json:"waitingSince"`
	WaitingOn    string     `json:"waitingOn"`
	// Branches are the branches it stands on or pushed.
	Branches []AgentBranch `json:"branches"`
	// Waits are what it declared to wait for.
	Waits []AgentWait `json:"waits"`
}

// AgentWait is a declared wait of an agent: OPEN until it is met, times out, or
// is given up.
type AgentWait struct {
	State string `json:"state"`
	// Label says what it waits for, CreatedAt since when.
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"createdAt"`
}

// OpenWait is the oldest open wait of the agent; nil for none.
func (a LiveAgent) OpenWait() *AgentWait {
	var out *AgentWait
	for i, w := range a.Waits {
		if w.State == "OPEN" && (out == nil || w.CreatedAt.Before(out.CreatedAt)) {
			out = &a.Waits[i]
		}
	}
	return out
}

// AgentBranch is a branch of an agent; PushedAt is nil for none, or when it is
// not known.
type AgentBranch struct {
	PushedAt *time.Time `json:"pushedAt"`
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

// Active: the agent is live. One whose container is stopped is so too.
func (a LiveAgent) Active() bool { return a.State == stateActive }

// Project is the slug of the agent's project; "" when it is not known. A
// dispatched agent's project is that of its item, which the qualified id names.
func (a LiveAgent) Project() string {
	if a.ProjectSlug != "" {
		return a.ProjectSlug
	}
	return a.EntityID[:max(strings.LastIndex(a.EntityID, "-"), 0)]
}

// Of: the agent belongs to the project with this slug.
func (a LiveAgent) Of(slug string) bool { return slug != "" && a.Project() == slug }

// LiveAgents are the ACTIVE agents of the project with this slug, of every
// kind, or of all projects for "". A name is judged by the answer, so what cannot be read is an error.
func (c *Client) LiveAgents(ctx context.Context, projectSlug string) ([]LiveAgent, error) {
	return activeAgents[LiveAgent](ctx, c, projectSlug)
}

// AgentBranches are the names of the branches that the ACTIVE agents of every
// project and kind stand on, or pushed after since, whatever the repository. An
// agent with a name lives for months and keeps the record of every branch it
// ever pushed. A push without a time counts.
func (c *Client) AgentBranches(ctx context.Context, since time.Time) (map[string]bool, error) {
	agents, err := activeAgents[struct {
		WrapperBranch string `json:"wrapperBranch"`
		Branches      []struct {
			Branch   string     `json:"branch"`
			PushedAt *time.Time `json:"pushedAt"`
		} `json:"branches"`
	}](ctx, c, "")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, a := range agents {
		out[a.WrapperBranch] = true
		for _, b := range a.Branches {
			if b.PushedAt == nil || b.PushedAt.After(since) {
				out[b.Branch] = true
			}
		}
	}
	delete(out, "")
	return out, nil
}

// activeAgents reads the ACTIVE agents, each as an A.
func activeAgents[A any](ctx context.Context, c *Client, projectSlug string) ([]A, error) {
	q := url.Values{"state": {stateActive}}
	if projectSlug != "" {
		q.Set("projectId", projectSlug)
	}
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("qits-workspaces refused the list of agents with %d: %s", status, clip(body))
	}
	var answer struct {
		Agents []A `json:"agents"`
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
	var row LiveAgent
	if err := json.Unmarshal(body, &row); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered an agent lookup that is unreadable: %w", err)
	}
	if !strings.EqualFold(row.AgentID, agentID) {
		return nil, fmt.Errorf("qits-workspaces answered another agent than the one asked for")
	}
	return &row, nil
}
