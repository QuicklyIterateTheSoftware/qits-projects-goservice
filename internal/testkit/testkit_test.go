package testkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

var ctx = context.Background()

func TestMain(m *testing.M) { testkit.Main(m) }

// The fake idp's bearers pass the real validator, with their roles and
// claims; another idp's do not.
func TestTheFakeIdpSignsRealBearers(t *testing.T) {
	idp := testkit.NewIdp(t)
	v := idp.Validator()
	c, err := v.Validate(ctx, idp.Mint(t, "qits:admin", "qits:agent"))
	if err != nil || !c.HasRole("qits:admin") || !c.HasRole("qits:agent") || c.Subject != "test-subject" {
		t.Fatal(c, err)
	}
	c, err = v.Validate(ctx, idp.Person(t, "qits:desk"))
	if err != nil || c.CredentialType != "cli" || !c.HasRole("qits:desk") {
		t.Fatal(c, err)
	}
	c, err = v.Validate(ctx, idp.MintClaims(t, map[string]any{"sub": "agent-7"}))
	if err != nil || c.Subject != "agent-7" || len(c.Groups) != 0 {
		t.Fatal(c, err)
	}
	if _, err := v.Validate(ctx, testkit.NewIdp(t).Mint(t, "qits:admin")); err == nil {
		t.Fatal("another idp's bearer passed")
	}
}

// Each Database is a schema of its own with the migrations applied.
func TestDatabasesAreApart(t *testing.T) {
	a, b := testkit.Database(t), testkit.Database(t)
	if _, err := a.Exec(ctx, "insert into project (id, name, slug) values ('p', 'P', 'p')"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(ctx, "select count(*) from project").Scan(&n); err != nil || n != 0 {
		t.Fatalf("the other schema sees %d rows: %v", n, err)
	}
}

// The bus records events in order and forgets them on Reset.
func TestTheBusRecords(t *testing.T) {
	bus := &testkit.Bus{}
	for _, name := range []string{"A", "B"} {
		if id, err := bus.Publish(ctx, eventstream.Event{ID: name + "-id", Name: name}); err != nil || id != name+"-id" {
			t.Fatal(id, err)
		}
	}
	if !slices.Equal(bus.Names(), []string{"A", "B"}) || len(bus.Snapshot()) != 2 {
		t.Fatal(bus.Names())
	}
	bus.Reset()
	if len(bus.Names()) != 0 {
		t.Fatal(bus.Names())
	}
}

// Call sends no body, a raw string or JSON, with the bearer when given;
// StartWith lets a test replace the fakes.
func TestCallAndStartWith(t *testing.T) {
	gh := &testkit.Githost{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh })
	if env.Deps.Githost != gh {
		t.Fatal("configure was not applied")
	}
	if code, _ := env.Call(t, "GET", "/projects/api/projects", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no bearer: %d", code)
	}
	admin := env.Idp.Person(t, "qits:admin")
	if code, raw := env.Call(t, "POST", "/projects/api/projects", admin, "{not json"); code != http.StatusBadRequest {
		t.Fatalf("a raw body: %d %s", code, raw)
	}
	code, raw := env.Call(t, "POST", "/projects/api/projects", admin, map[string]any{
		"name": "Kit", "dns": map[string]string{"domain": "example.test.eu", "type": "A", "value": "203.0.113.9"},
	})
	if code != http.StatusOK {
		t.Fatalf("a JSON body: %d %s", code, raw)
	}
	var out struct{ Project struct{ Slug string } }
	if err := json.Unmarshal(raw, &out); err != nil || out.Project.Slug != "kit" {
		t.Fatal(string(raw), err)
	}
	if len(env.Bus.Names()) == 0 {
		t.Fatal("the create published nothing")
	}
}

// Start runs the service with the default fakes and the Java event names.
func TestStart(t *testing.T) {
	env := testkit.Start(t)
	if code, _ := env.Call(t, "GET", "/projects/q/health/ready", "", nil); code != http.StatusOK {
		t.Fatalf("ready: %d", code)
	}
	if _, ok := env.Deps.Githost.(*testkit.Githost); !ok {
		t.Fatalf("the githost is %T", env.Deps.Githost)
	}
}

// The fake githost answers by id, by project and by path, and Err
// replaces every answer.
func TestTheFakeGithost(t *testing.T) {
	g := &testkit.Githost{}
	wrapper := g.AddWrapper("qits", "delivery: {}\n")
	bare := g.AddWrapper("other", "")
	r, err := g.Repository(ctx, wrapper)
	if err != nil || r.ProjectSlug != "qits" || *r.Name != "qits-qits" {
		t.Fatal(r, err)
	}
	if _, err := g.Repository(ctx, "nope"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatal(err)
	}
	if rows, err := g.ProjectRepositories(ctx, "other"); err != nil || len(rows) != 1 || rows[0].ID != bare {
		t.Fatal(rows, err)
	}
	if got, err := g.File(ctx, "qits", "qits-qits", "main", ".config/qits/project.yml"); err != nil || got != "delivery: {}\n" {
		t.Fatal(got, err)
	}
	if _, err := g.File(ctx, "other", "other-other", "main", ".config/qits/project.yml"); !errors.Is(err, githost.ErrNotFound) {
		t.Fatalf("a wrapper without project.yml: %v", err)
	}
	g.Err = errors.New("down")
	if _, err := g.Repository(ctx, wrapper); err != g.Err {
		t.Fatal(err)
	}
	if _, err := g.ProjectRepositories(ctx, "qits"); err != g.Err {
		t.Fatal(err)
	}
	if _, err := g.File(ctx, "qits", "qits-qits", "main", ".config/qits/project.yml"); err != g.Err {
		t.Fatal(err)
	}
}

// The fake qits-workspaces answers the agents of the asked items (an agent
// without an item always), records what it is asked and sent, and waits
// for turns handed off the request.
func TestTheFakeWorkspaces(t *testing.T) {
	w1, w2 := "w1", "w2"
	ws := &testkit.Workspaces{
		Agents: []workspaces.Agent{{AgentID: "a1", Item: w1}, {AgentID: "a2", Item: w2}, {AgentID: "free"}},
		Works:  map[string]string{"a1": "w1"},
	}
	asked := []workspaces.Item{{ID: "w1", QualifiedID: "x-1"}, {ID: "w3"}}
	var ids []string
	for _, a := range ws.AgentsFor(ctx, asked) {
		ids = append(ids, a.AgentID)
	}
	if !slices.Equal(ids, []string{"a1", "free"}) {
		t.Fatal(ids)
	}
	if len(ws.Asked) != 1 || !slices.Equal(ws.Asked[0], asked) {
		t.Fatal(ws.Asked)
	}
	if ws.WorkOf(ctx, "a1") != "w1" || ws.WorkOf(ctx, "free") != "" {
		t.Fatal("WorkOf")
	}
	go ws.Deliver(ctx, asked[0], "hello")
	if turns := ws.WaitTurns(1); len(turns) != 1 || turns[0] != (testkit.Turn{WorkID: "w1", QualifiedID: "x-1", Text: "hello"}) {
		t.Fatal(turns)
	}
	ws.EntityChanged(ctx, workspaces.Signal{WorkID: "w1", Status: "DONE"})
	if s := ws.Signals(); len(s) != 1 || s[0].Status != "DONE" {
		t.Fatal(s)
	}
	// Dispatch answers Made, AgentID when it names none, or fails.
	if d, err := ws.Dispatch(ctx, workspaces.Wrapper{ProjectSlug: "x", Name: "x-x"}, "ticket/x-1", workspaces.Subject{WorkID: "w1"}, "go"); err != nil || d.AgentID != testkit.AgentID ||
		len(ws.Dispatches) != 1 || ws.Dispatches[0].Wrapper.Name != "x-x" || ws.Dispatches[0].Branch != "ticket/x-1" || ws.Dispatches[0].Subject.WorkID != "w1" {
		t.Fatalf("%+v %v", d, err)
	}
	ws.Made = workspaces.Dispatched{AgentID: "a9"}
	if d, _ := ws.Dispatch(ctx, workspaces.Wrapper{ProjectSlug: "x", Name: "x-x"}, "b", workspaces.Subject{}, "go"); d.AgentID != "a9" {
		t.Fatal(d)
	}
	ws.DispatchErr = errors.New("down")
	if _, err := ws.Dispatch(ctx, workspaces.Wrapper{ProjectSlug: "x", Name: "x-x"}, "b", workspaces.Subject{}, "go"); err == nil {
		t.Fatal("no error")
	}
	// Turn answers DELIVERED unless Outcome says otherwise.
	if got := ws.Turn(ctx, workspaces.Item{ID: "w1"}, "t"); got.Outcome != workspaces.Delivered {
		t.Fatal(got)
	}
	ws.Outcome, ws.Detail = workspaces.NoAgent, "none"
	if got := ws.Turn(ctx, workspaces.Item{ID: "w1"}, "t"); got != (workspaces.Turn{Outcome: workspaces.NoAgent, Detail: "none"}) {
		t.Fatal(got)
	}
	// WaitTurns gives up after its deadline with what it has.
	if got := ws.WaitTurns(99); len(got) != 3 {
		t.Fatal(len(got))
	}
}

// PaddedJSON pads to exactly the size, and leaves an object at or over it.
func TestPaddedJSON(t *testing.T) {
	if got := testkit.PaddedJSON(`{"a":1}`, 20); len(got) != 20 || !json.Valid([]byte(got)) {
		t.Fatalf("%q", got)
	}
	if got := testkit.PaddedJSON(`{"a":1}`, 3); got != `{"a":1}` {
		t.Fatalf("%q", got)
	}
}

// A closed fake idp answers nothing and keeps its port: were the port free,
// another test's server could take it and answer in the idp's place, which
// the gate reads as a refusal (qits-5101).
func TestAClosedIdpAnswersNothingAndKeepsItsPort(t *testing.T) {
	idp := testkit.NewIdp(t)
	discovery := idp.URL + "/.well-known/openid-configuration"
	res, err := http.Get(discovery)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	idp.Close()
	if res, err := http.Get(discovery); err == nil {
		res.Body.Close()
		t.Fatalf("a closed idp answered %d", res.StatusCode)
	}
	u, err := url.Parse(idp.URL)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := net.Listen("tcp", u.Host); err == nil {
		l.Close()
		t.Fatal("another server can take a closed idp's port")
	}
}
