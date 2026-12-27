package assignees

import (
	"context"
	"errors"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Held is a work item and who holds it, as the item names the holder.
type Held struct {
	// WorkID is the item's id, QualifiedID its name, "" for none.
	WorkID, QualifiedID string
	// Type and ID are "" for a name from before the ids.
	Type, ID, Name string
	// Dispatched: a dispatch wrote the assignee, so a name without an id is
	// the token of the agent sent onto the item.
	Dispatched bool
}

var (
	errNoUsers = errors.New("the list of users is empty")
	errNoState = errors.New("the agent has no state")
)

// Gone are the ids of the items whose holder is gone (qits-5036): the user is
// deleted, the agent is unknown or not ACTIVE any more, or a name without an
// id is nobody's. An agent that is stopped is ACTIVE still. When a system to
// ask does not answer, or answers what cannot be right, it is Unavailable and
// says nothing of any item. It never uses an old answer.
func (d *Directory) Gone(ctx context.Context, p Project, items []Held) (map[string]bool, error) {
	out := map[string]bool{}
	var users []Person
	var live []workspaces.LiveAgent
	needUsers, needAgents := false, false
	for _, h := range items {
		needUsers = needUsers || h.Type != apigen.AssigneeTypeAgent.String()
		needAgents = needAgents || h.Type != apigen.AssigneeTypeUser.String()
	}
	var err error
	if needUsers {
		if users, err = d.persons(ctx, true); err != nil {
			return nil, err
		}
		if len(users) == 0 {
			return nil, &Unavailable{"qits-idp", errNoUsers}
		}
	}
	if needAgents {
		if live, err = d.live(ctx, p.Slug, true); err != nil {
			return nil, err
		}
	}
	there := map[string]bool{}
	for _, u := range users {
		there[key(apigen.AssigneeTypeUser.String(), u.Subject)] = true
	}
	for _, a := range live {
		there[key(apigen.AssigneeTypeAgent.String(), a.AgentID)] = true
	}
	people, machines := peopleOf(users), machinesOf(live)
	for _, h := range items {
		if h.Type == "" || h.ID == "" {
			var sent []workspaces.LiveAgent
			if h.Dispatched {
				sent = live
			}
			if identify(people, machines, sent, h.Name, workspaces.Item{ID: h.WorkID, QualifiedID: h.QualifiedID}) == nil {
				out[h.WorkID] = true
			}
			continue
		}
		k := key(h.Type, h.ID)
		known, asked := there[k]
		if !asked && h.Type == apigen.AssigneeTypeAgent.String() {
			// The list leaves an agent of another project out, so the agent itself decides.
			if known, err = d.active(ctx, h.ID); err != nil {
				return nil, err
			}
			there[k] = known
		}
		if !known {
			out[h.WorkID] = true
		}
	}
	return out, nil
}

func key(typ, id string) string { return typ + " " + strings.ToLower(id) }

const kindStanding = "STANDING"

// Agent is the ACTIVE agent with that id as a holder; nil for none. With
// standing, one of another kind than STANDING is none either. When
// qits-workspaces does not answer, or not clearly, it is Unavailable.
func (d *Directory) Agent(ctx context.Context, id string, standing bool) (*Holder, error) {
	if d == nil || d.Agents == nil {
		return nil, &Unavailable{"qits-workspaces", errNotConfigured}
	}
	a, err := d.Agents.AgentByID(ctx, id)
	switch {
	case err != nil:
	case a == nil:
		return nil, nil
	case !strings.EqualFold(a.AgentID, id):
		err = errors.New("the answer is about another agent")
	case a.State == "":
		err = errNoState
	case standing && a.Kind == "":
		err = errors.New("the agent has no kind")
	}
	if err != nil {
		return nil, &Unavailable{"qits-workspaces", err}
	}
	if !a.Active() || standing && a.Kind != kindStanding || a.DisplayName() == "" {
		return nil, nil
	}
	return &Holder{apigen.AssigneeTypeAgent.String(), a.AgentID, a.DisplayName()}, nil
}

// active: qits-workspaces knows the agent and it is ACTIVE.
func (d *Directory) active(ctx context.Context, id string) (bool, error) {
	a, err := d.Agents.AgentByID(ctx, id)
	if err == nil && a != nil && a.State == "" {
		err = errNoState
	}
	if err != nil {
		return false, &Unavailable{"qits-workspaces", err}
	}
	return a != nil && a.Active(), nil
}

// OfProject: the agent with that id is one of the project with this slug, live
// or not. false for an agent nobody knows.
func (d *Directory) OfProject(ctx context.Context, id, slug string) (bool, error) {
	rows, err := d.live(ctx, slug, false)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(rows, func(a workspaces.LiveAgent) bool { return strings.EqualFold(a.AgentID, id) }) {
		return true, nil
	}
	a, err := d.Agents.AgentByID(ctx, id)
	if err != nil {
		return false, &Unavailable{"qits-workspaces", err}
	}
	return a != nil && a.Of(slug), nil
}
