package testkit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"

	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Holders is a fake of the two services that know who a work item can be
// assigned to: qits-idp's users and qits-workspaces' agents.
type Holders struct {
	mu     sync.Mutex
	people []assignees.Person
	agents []workspaces.LiveAgent
	// usersErr and agentsErr fail the service.
	usersErr, agentsErr error
	userReads           int
	agentReads          []string
}

// NewHolders knows the users by name, each with HolderID as its subject.
func NewHolders(users ...string) *Holders {
	h := &Holders{}
	for _, u := range users {
		h.AddUser(u)
	}
	return h
}

// HolderID is the id of the user or the agent with that name: always the
// same UUID.
func HolderID(name string) string {
	b := sha256.Sum256([]byte(name))
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Directory looks up in h.
func (h *Holders) Directory() *assignees.Directory {
	return &assignees.Directory{Users: h, Agents: h}
}

// AddUser adds a user.
func (h *Holders) AddUser(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.people = append(h.people, assignees.Person{Subject: HolderID(name), Username: name})
}

// AddAgent adds an agent; without a state it is ACTIVE, and without a project
// every project lists it.
func (h *Holders) AddAgent(a workspaces.LiveAgent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a.AgentID == "" {
		a.AgentID = HolderID(a.DisplayName())
	}
	if a.State == "" {
		a.State = "ACTIVE"
	}
	h.agents = append(h.agents, a)
}

// AddAgents adds agents by name.
func (h *Holders) AddAgents(names ...string) *Holders {
	for _, n := range names {
		h.AddAgent(workspaces.LiveAgent{Name: n})
	}
	return h
}

// RemoveUser deletes the user.
func (h *Holders) RemoveUser(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.people = slices.DeleteFunc(h.people, func(p assignees.Person) bool { return p.Username == name })
}

// SetAgentState moves the agent with that name; "" forgets it.
func (h *Holders) SetAgentState(name, state string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.agents = slices.DeleteFunc(h.agents, func(a workspaces.LiveAgent) bool { return state == "" && a.DisplayName() == name })
	for i := range h.agents {
		if h.agents[i].DisplayName() == name {
			h.agents[i].State = state
		}
	}
}

// Fail makes the two services fail with these errors; nil answers again.
func (h *Holders) Fail(users, agents error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.usersErr, h.agentsErr = users, agents
}

// Reads are how often the users were read, and the projects whose agents were.
func (h *Holders) Reads() (users int, agents []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.userReads, append([]string{}, h.agentReads...)
}

// Users answers the users.
func (h *Holders) Users(context.Context) ([]assignees.Person, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.userReads++
	return append([]assignees.Person{}, h.people...), h.usersErr
}

// LiveAgents answers the ACTIVE agents of the project, or all for "".
func (h *Holders) LiveAgents(_ context.Context, slug string) ([]workspaces.LiveAgent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.agentReads = append(h.agentReads, slug)
	var out []workspaces.LiveAgent
	for _, a := range h.agents {
		if a.State == "ACTIVE" && (slug == "" || a.ProjectSlug == "" && a.EntityID == "" || a.Of(slug)) {
			out = append(out, a)
		}
	}
	return out, h.agentsErr
}

// AgentByID answers the agent in any state.
func (h *Holders) AgentByID(_ context.Context, id string) (*workspaces.LiveAgent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range h.agents {
		if strings.EqualFold(a.AgentID, id) {
			return &a, h.agentsErr
		}
	}
	return nil, h.agentsErr
}
