package assignees_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

var alpha = assignees.Project{ID: "p-alpha", Slug: "alpha"}

func roster() *testkit.Holders {
	h := testkit.NewHolders("dana", "Eve", "both")
	h.AddAgent(workspaces.LiveAgent{Name: "red-fox", ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "both", AgentID: testkit.HolderID("agent both"), ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{EntityID: "alpha-7"})
	h.AddAgent(workspaces.LiveAgent{Name: "far", ProjectSlug: "beta"})
	h.AddAgent(workspaces.LiveAgent{Name: "gone", ProjectSlug: "alpha", State: "REMOVED"})
	h.AddAgent(workspaces.LiveAgent{Name: "done", ProjectSlug: "alpha", State: "OBSOLETE"})
	h.AddAgent(workspaces.LiveAgent{EntityID: "alpha-x-7"})
	h.AddAgent(workspaces.LiveAgent{Name: "far-gone", ProjectSlug: "beta", State: "OBSOLETE"})
	return h
}

// A name means an agent of the item's project first, and of another one only
// when a write states it (qits-5428).
func TestByNameEverywhere(t *testing.T) {
	h := testkit.NewHolders("dana")
	for project, name := range map[string]string{"alpha": "own", "beta": "own", "gamma": "twice", "delta": "Twice"} {
		h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID(name + project), Name: name, ProjectSlug: project})
	}
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("one"), Name: "same", ProjectSlug: "beta"})
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("two"), Name: "same", ProjectSlug: "gamma"})
	h.AddAgent(workspaces.LiveAgent{Name: "far", ProjectSlug: "beta"})
	d := h.Directory()
	if got, err := d.ByName(t.Context(), alpha, "own"); err != nil || got.ID != testkit.HolderID("ownalpha") {
		t.Fatal(got, err)
	}
	if _, agents := h.Reads(); len(agents) != 1 || agents[0] != "alpha" {
		t.Fatalf("an agent of the project asked for all: %v", agents)
	}
	if got, err := d.ByName(t.Context(), alpha, "twice"); err != nil || got.ID != testkit.HolderID("twicegamma") {
		t.Fatal("the exact name", got, err)
	}
	for stated, want := range map[string]string{
		"same":        "assignee same names more than one live agent: same of beta, same of gamma. State assigneeType AGENT and the agent's id as assigneeId",
		"agent:TWICE": "assignee TWICE names more than one live agent: Twice of delta, twice of gamma. State assigneeType AGENT and the agent's id as assigneeId",
	} {
		var refused *assignees.Refused
		if _, err := d.ByName(t.Context(), alpha, stated); !errors.As(err, &refused) || refused.Message != want {
			t.Errorf("%s: %v", stated, err)
		}
	}
	if _, err := d.ByNameWithin(t.Context(), alpha, "far"); err == nil {
		t.Error("an agent of another project")
	}
	// The answer for all projects is kept like the others.
	_, before := h.Reads()
	if _, err := d.ByName(t.Context(), alpha, "agent:same"); err == nil {
		t.Error("two agents")
	}
	if _, after := h.Reads(); len(after) != len(before)+1 {
		t.Errorf("asked %v", after[len(before):])
	}
	if h, err := d.Identify(t.Context(), alpha, "far", workspaces.Item{ID: "w"}, false); h != nil || err != nil {
		t.Error("an old name is an agent's of another project", h, err)
	}
}

func TestOfProject(t *testing.T) {
	h := roster()
	d := h.Directory()
	for name, want := range map[string]bool{"red-fox": true, "done": true, "far": false, "alpha-x-7": false, "unknown": false} {
		if got, err := d.OfProject(t.Context(), testkit.HolderID(name), "alpha"); err != nil || got != want {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	h.Fail(nil, errors.New("down"))
	if own, err := h.Directory().OfProject(t.Context(), testkit.HolderID("red-fox"), "alpha"); own || err == nil {
		t.Error("nobody answers", own, err)
	}
	if own, err := d.OfProject(t.Context(), testkit.HolderID("far"), "alpha"); own || err == nil {
		t.Error("the agent is not answered", own, err)
	}
}

// Another project's agent without a state is not known to be live.
func TestByIDWithoutAState(t *testing.T) {
	d := &assignees.Directory{Agents: oneAgent{&workspaces.LiveAgent{AgentID: "a", Name: "far", ProjectSlug: "beta"}, nil}}
	var down *assignees.Unavailable
	if _, err := d.ByID(t.Context(), alpha, "AGENT", "a"); !errors.As(err, &down) {
		t.Fatal(err)
	}
}

const names = "Users: Eve, both, dana. Live agents of alpha: alpha-7, both, red-fox"

func TestByName(t *testing.T) {
	d := roster().Directory()
	for stated, want := range map[string]assignees.Holder{
		"dana":          {Type: "USER", ID: testkit.HolderID("dana"), Name: "dana"},
		" eve ":         {Type: "USER", ID: testkit.HolderID("Eve"), Name: "Eve"},
		"user:both":     {Type: "USER", ID: testkit.HolderID("both"), Name: "both"},
		"agent: both":   {Type: "AGENT", ID: testkit.HolderID("agent both"), Name: "both"},
		"Agent:RED-FOX": {Type: "AGENT", ID: testkit.HolderID("red-fox"), Name: "red-fox"},
		"alpha-7":       {Type: "AGENT", ID: testkit.HolderID("alpha-7"), Name: "alpha-7"},
		"far":           {Type: "AGENT", ID: testkit.HolderID("far"), Name: "far"},
		"agent:FAR":     {Type: "AGENT", ID: testkit.HolderID("far"), Name: "far"},
	} {
		if got, err := d.ByName(t.Context(), alpha, stated); err != nil || got != want {
			t.Errorf("%q: %+v %v", stated, got, err)
		}
	}
	for stated, want := range map[string]string{
		"nobody":     "assignee nobody is neither a user nor a live agent of alpha. " + names,
		"user:far":   "assignee far is no user. Users: Eve, both, dana",
		"far-gone":   "assignee far-gone is neither a user nor a live agent of alpha. " + names,
		"done":       "assignee done is neither a user nor a live agent of alpha. " + names,
		"user:fox":   "assignee fox is no user. Users: Eve, both, dana",
		"agent:dana": "assignee dana is no live agent of alpha. Live agents of alpha: alpha-7, both, red-fox",
		"both":       "assignee both is both a user and an agent: write user:both or agent:both",
	} {
		_, err := d.ByName(t.Context(), alpha, stated)
		var refused *assignees.Refused
		if !errors.As(err, &refused) || refused.Message != want {
			t.Errorf("%q: %v\nwant %s", stated, err, want)
		}
	}
}

// Names that differ in case only, or that two agents have.
func TestByNameOfMoreThanOne(t *testing.T) {
	h := testkit.NewHolders("Kim", "kim")
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("one"), Name: "alpha-7"})
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("two"), EntityID: "alpha-7"})
	d := h.Directory()
	if got, err := d.ByName(t.Context(), alpha, "kim"); err != nil || got.ID != testkit.HolderID("kim") {
		t.Fatalf("the exact name: %+v %v", got, err)
	}
	for stated, want := range map[string]string{
		"KIM":     "assignee KIM names more than one user: Kim, kim. Write the name exactly",
		"alpha-7": "assignee alpha-7 names more than one live agent of alpha: state assigneeType AGENT and the agent's id as assigneeId",
	} {
		if _, err := d.ByName(t.Context(), alpha, stated); err == nil || err.Error() != want {
			t.Errorf("%s: %v", stated, err)
		}
	}
	if _, err := testkit.NewHolders().Directory().ByName(t.Context(), alpha, "x"); err == nil ||
		err.Error() != "assignee x is neither a user nor a live agent of alpha. Users: none. Live agents of alpha: none" {
		t.Fatal(err)
	}
}

func TestByID(t *testing.T) {
	d := roster().Directory()
	for name, typ := range map[string]string{"dana": "USER", "red-fox": "AGENT", "alpha-7": "AGENT", "done": "AGENT", "far": "AGENT", "alpha-x-7": "AGENT"} {
		id := testkit.HolderID(name)
		if got, err := d.ByID(t.Context(), alpha, typ, strings.ToUpper(id)); err != nil || got != (assignees.Holder{Type: typ, ID: id, Name: name}) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	for name, typ := range map[string]string{"nobody": "USER", "red-fox": "USER", "dana": "AGENT", "gone": "AGENT", "far-gone": "AGENT", "unknown": "AGENT"} {
		want := "assigneeId names no user. Users: Eve, both, dana"
		if typ == "AGENT" {
			want = "assigneeId names no agent of alpha that still exists. Live agents of alpha: alpha-7, both, red-fox"
		}
		if _, err := d.ByID(t.Context(), alpha, typ, testkit.HolderID(name)); err == nil || err.Error() != want {
			t.Errorf("%s %s: %v", typ, name, err)
		}
	}
}

// Only the system that must be asked can fail a lookup.
func TestASystemThatIsDown(t *testing.T) {
	h := roster()
	d := h.Directory()
	const sorry = " does not answer, so the assignee could not be checked. Nothing was written; try again."
	down := errors.New("down")
	expect := func(system string, err error) {
		t.Helper()
		var u *assignees.Unavailable
		if !errors.As(err, &u) || u.Error() != system+sorry || system != u.System {
			t.Errorf("%s: %v", system, err)
		}
	}
	h.Fail(down, nil)
	_, err := d.ByName(t.Context(), alpha, "red-fox")
	expect("qits-idp", err)
	_, err = d.ByID(t.Context(), alpha, "USER", testkit.HolderID("dana"))
	expect("qits-idp", err)
	if _, err := d.ByName(t.Context(), alpha, "agent:red-fox"); err != nil {
		t.Error(err)
	}
	h.Fail(nil, down)
	d = h.Directory()
	_, err = d.ByName(t.Context(), alpha, "dana")
	expect("qits-workspaces", err)
	if !errors.Is(err, down) {
		t.Error("the cause is lost")
	}
	_, err = d.ByID(t.Context(), alpha, "AGENT", testkit.HolderID("red-fox"))
	expect("qits-workspaces", err)
	_, err = d.Identify(t.Context(), alpha, "dana", workspaces.Item{ID: "w"}, false)
	expect("qits-workspaces", err)
	if _, err := d.ByName(t.Context(), alpha, "user:dana"); err != nil {
		t.Error(err)
	}

	var none *assignees.Directory
	_, err = none.ByName(t.Context(), alpha, "user:dana")
	expect("qits-idp", err)
	_, err = none.ByName(t.Context(), alpha, "agent:dana")
	expect("qits-workspaces", err)
	_, err = none.ByID(t.Context(), alpha, "AGENT", testkit.HolderID("red-fox"))
	expect("qits-workspaces", err)
}

// An answer is used again for TTL; a name it does not have asks again.
func TestTheCache(t *testing.T) {
	h := roster()
	d := h.Directory()
	now := time.Unix(1000, 0)
	d.Now = func() time.Time { return now }
	find := func(name string, reads int) {
		t.Helper()
		if _, err := d.ByName(t.Context(), alpha, name); err != nil {
			t.Fatal(err)
		}
		if u, a := h.Reads(); u != reads || len(a) != reads {
			t.Fatalf("%s: read %d and %v, want %d", name, u, a, reads)
		}
	}
	find("dana", 1)
	find("red-fox", 1)
	h.AddUser("new")
	find("new", 2)
	h.AddAgent(workspaces.LiveAgent{Name: "blue-fox"})
	find("blue-fox", 3)
	now = now.Add(assignees.TTL)
	find("dana", 4)
	if _, err := d.ByName(t.Context(), assignees.Project{Slug: "beta"}, "agent:far"); err != nil {
		t.Fatal(err)
	}
	if _, a := h.Reads(); a[len(a)-1] != "beta" {
		t.Fatalf("another project's agents: %v", a)
	}
}

func TestIdentify(t *testing.T) {
	h := roster()
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.HolderID("alpha-9")}) // of an item that is not known
	d := h.Directory()
	for _, c := range []struct {
		name, work, qualified string
		dispatched            bool
		want                  string
	}{
		{"dana", "w-1", "alpha-1", false, "dana"},
		{"red-fox", "w-1", "alpha-1", false, "red-fox"},
		{"both", "w-1", "alpha-1", false, ""},
		{"tok-workspace-agent-1", "w-7", "alpha-7", true, "alpha-7"},
		{"tok-workspace-agent-1", "w-7", "alpha-7", false, ""},
		{"tok-workspace-agent-1", "w-8", "alpha-8", true, ""},
		{"tok-workspace-agent-1", "w-9", "alpha-9", true, ""},
		{"tok-workspace-agent-1", "w-9", "", true, ""},
	} {
		got, err := d.Identify(t.Context(), alpha, c.name, workspaces.Item{ID: c.work, QualifiedID: c.qualified}, c.dispatched)
		if err != nil || (got == nil) != (c.want == "") || got != nil && (got.Name != c.want || got.ID != testkit.HolderID(c.want)) {
			t.Errorf("%+v: %+v %v", c, got, err)
		}
	}
}

type bearer struct{}

func (bearer) Token(context.Context) (string, error) { return "own", nil }

func TestIdpUsers(t *testing.T) {
	status, body := 200, `[{"subject":"s-1","username":"dana"},{"subject":"","username":"x"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/idp/api/user-subjects" || r.Header.Get("Authorization") != "Bearer own" {
			t.Errorf("asked %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := assignees.NewIdpUsers(srv.URL+"/idp/", bearer{})
	got, err := c.Users(t.Context())
	if err != nil || len(got) != 2 || got[0] != (assignees.Person{Subject: "s-1", Username: "dana"}) {
		t.Fatalf("%+v %v", got, err)
	}
	// A user without an id is nobody.
	d := &assignees.Directory{Users: c, Agents: testkit.NewHolders()}
	if _, err := d.ByName(t.Context(), alpha, "user:x"); err == nil || !strings.HasSuffix(err.Error(), "Users: dana") {
		t.Fatal(err)
	}
	body = `{`
	if _, err := c.Users(t.Context()); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatal(err)
	}
	status = 403
	if _, err := c.Users(t.Context()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatal(err)
	}
	srv.Close()
	if _, err := c.Users(t.Context()); err == nil {
		t.Fatal("no answer is an error")
	}
	if _, err := (&assignees.IdpUsers{BaseURL: "http://a b"}).Users(t.Context()); err == nil {
		t.Fatal("no address is an error")
	}
}
