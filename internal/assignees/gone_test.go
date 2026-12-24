package assignees_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Who is gone: a deleted user, an agent that is unknown or not ACTIVE, and a
// name without an id that is nobody's.
func TestGone(t *testing.T) {
	h := testkit.NewHolders("dana", "both")
	h.AddAgent(workspaces.LiveAgent{Name: "fox", ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "both", AgentID: testkit.HolderID("agent both"), ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "far", ProjectSlug: "beta"})
	h.AddAgent(workspaces.LiveAgent{Name: "off", ProjectSlug: "alpha", State: "REMOVED"})
	h.AddAgent(workspaces.LiveAgent{Name: "done", ProjectSlug: "alpha", State: "OBSOLETE"})
	h.AddAgent(workspaces.LiveAgent{EntityID: "alpha-7", Item: "alpha-7"})
	id := testkit.HolderID
	items := map[string]struct {
		held assignees.Held
		gone bool
	}{
		"user":                    {assignees.Held{Type: "USER", ID: id("dana"), Name: "dana"}, false},
		"deleted user":            {assignees.Held{Type: "USER", ID: id("x"), Name: "dana"}, true},
		"agent":                   {assignees.Held{Type: "AGENT", ID: id("fox"), Name: "fox"}, false},
		"agent of another":        {assignees.Held{Type: "AGENT", ID: id("far"), Name: "far"}, false},
		"removed agent":           {assignees.Held{Type: "AGENT", ID: id("off"), Name: "off"}, true},
		"finished agent":          {assignees.Held{Type: "AGENT", ID: id("done"), Name: "done"}, true},
		"unknown agent":           {assignees.Held{Type: "AGENT", ID: id("y"), Name: "fox"}, true},
		"old name":                {assignees.Held{Name: "helper"}, true},
		"old name of a user":      {assignees.Held{Name: "dana"}, false},
		"old name of two":         {assignees.Held{Name: "both"}, true},
		"w7":                      {assignees.Held{QualifiedID: "alpha-7", Name: "tok-workspace-agent-1", Dispatched: true}, false},
		"token of an agent gone":  {assignees.Held{Name: "tok-workspace-agent-2", Dispatched: true}, true},
		"claimed name like token": {assignees.Held{Name: "tok-workspace-agent-1"}, true},
	}
	var asked []assignees.Held
	for name, c := range items {
		c.held.WorkID = name
		asked = append(asked, c.held)
	}
	d := h.Directory()
	p := assignees.Project{ID: "p", Slug: "alpha"}
	got, err := d.Gone(context.Background(), p, asked)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range items {
		if got[name] != c.gone {
			t.Errorf("%s: gone %v", name, got[name])
		}
	}
}

// When a system that must be asked says nothing of use, nobody is gone; one
// that need not be asked is not.
func TestGoneIsNotKnown(t *testing.T) {
	ctx, p := context.Background(), assignees.Project{ID: "p", Slug: "alpha"}
	user := assignees.Held{WorkID: "u", Type: "USER", ID: testkit.HolderID("dana"), Name: "dana"}
	agent := assignees.Held{WorkID: "a", Type: "AGENT", ID: testkit.HolderID("fox"), Name: "fox"}
	old := assignees.Held{WorkID: "o", Name: "helper"}
	boom := errors.New("down")
	for _, c := range []struct {
		name          string
		people        []string
		users, agents error
		ask           []assignees.Held
		why           string // "" for known
	}{
		{"idp down", []string{"dana"}, boom, nil, []assignees.Held{agent, user}, "qits-idp does not answer"},
		{"idp down, agents only", []string{"dana"}, boom, nil, []assignees.Held{agent}, ""},
		{"no users", nil, nil, nil, []assignees.Held{user}, "qits-idp lists no users at all, which cannot be right"},
		{"workspaces down", []string{"dana"}, nil, boom, []assignees.Held{user, agent}, "qits-workspaces does not answer"},
		{"workspaces down, users only", []string{"dana"}, nil, boom, []assignees.Held{user}, ""},
		{"an old name needs both", []string{"dana"}, nil, boom, []assignees.Held{old}, "qits-workspaces does not answer"},
		{"nothing to ask", nil, boom, boom, nil, ""},
	} {
		h := testkit.NewHolders(c.people...).AddAgents("fox")
		h.Fail(c.users, c.agents)
		got, err := h.Directory().Gone(ctx, p, c.ask)
		var down *assignees.Unavailable
		switch {
		case c.why == "" && (err != nil || len(got) != 0):
			t.Errorf("%s: %v %v", c.name, got, err)
		case c.why != "" && (!errors.As(err, &down) || down.Why() != c.why || got != nil):
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
	// The list answers, the agent itself does not, or has no state.
	for _, one := range []oneAgent{{err: boom}, {agent: &workspaces.LiveAgent{AgentID: "x"}}} {
		d := &assignees.Directory{Users: testkit.NewHolders("dana"), Agents: one}
		var down *assignees.Unavailable
		if _, err := d.Gone(ctx, p, []assignees.Held{agent}); !errors.As(err, &down) || down.System != "qits-workspaces" {
			t.Error(err)
		}
	}
	var none *assignees.Directory
	if _, err := none.Gone(ctx, p, []assignees.Held{user}); err == nil {
		t.Error("a missing directory knows who is gone")
	}
}

// oneAgent lists no agent and answers one by id.
type oneAgent struct {
	agent *workspaces.LiveAgent
	err   error
}

func (oneAgent) LiveAgents(context.Context, string) ([]workspaces.LiveAgent, error) {
	return []workspaces.LiveAgent{}, nil
}
func (o oneAgent) AgentByID(context.Context, string) (*workspaces.LiveAgent, error) {
	return o.agent, o.err
}

// Every question is asked anew: an old answer could call a new user gone.
func TestGoneAsksAnew(t *testing.T) {
	h := testkit.NewHolders("dana")
	d, ctx, p := h.Directory(), context.Background(), assignees.Project{ID: "p", Slug: "alpha"}
	if _, err := d.ByName(ctx, p, "user:dana"); err != nil {
		t.Fatal(err)
	}
	h.AddUser("erin")
	got, err := d.Gone(ctx, p, []assignees.Held{{WorkID: "w", Type: "USER", ID: testkit.HolderID("erin")}})
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	users, agents := h.Reads()
	if users != 2 || slices.Contains(agents, "alpha") {
		t.Fatal(users, agents)
	}
}
