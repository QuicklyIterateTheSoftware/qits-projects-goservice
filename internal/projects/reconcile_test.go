package projects_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestParseConfig(t *testing.T) {
	ok := []struct {
		name, in string
		check    func(projects.Config) bool
	}{
		{"empty", "", func(c projects.Config) bool { return c.SupportsEnvironments && c.FrontDeskLifecycle == "ON_DEMAND" }},
		{"null", "~", func(c projects.Config) bool { return c.SupportsEnvironments }},
		{"all", `
supports_environments: false
unknown: 1
front_desk:
  lifecycle: ALWAYS_ON
  delivery:
    enabled: true
    start_refined: true
    approves: [manual-review, automation, manual-review]
release_requests:
  feature_freeze: 3
`, func(c projects.Config) bool {
			return !c.SupportsEnvironments && c.FrontDeskLifecycle == "ALWAYS_ON" && c.DeliveryEnabled && c.DeliveryStartRefined &&
				strings.Join(c.DeliveryApproves, ",") == "automation,manual-review" && c.FeatureFreeze != nil && *c.FeatureFreeze == 3
		}},
		{"nulls", "supports_environments: ~\nfront_desk:\n  lifecycle: ~\n  delivery: ~\nrelease_requests:\n  feature_freeze: ~\n",
			func(c projects.Config) bool { return c.SupportsEnvironments && c.FeatureFreeze == nil }},
		{"empty delivery", "front_desk:\n  delivery:\n    approves: ~\n", func(c projects.Config) bool { return !c.DeliveryEnabled }},
		{"a new conversation a day", "front_desk:\n  new_conversation_every: 24h\n", func(c projects.Config) bool {
			return c.NewConversationSeconds != nil && *c.NewConversationSeconds == 86400
		}},
		{"a new conversation an hour", "front_desk:\n  new_conversation_every: 60m\n", func(c projects.Config) bool {
			return c.NewConversationSeconds != nil && *c.NewConversationSeconds == 3600
		}},
		{"no new conversation", "front_desk:\n  new_conversation_every: 0\n", func(c projects.Config) bool { return c.NewConversationSeconds == nil }},
		{"no new conversation, 0s", "front_desk:\n  new_conversation_every: 0s\n", func(c projects.Config) bool { return c.NewConversationSeconds == nil }},
		{"a new conversation null", "front_desk:\n  new_conversation_every: ~\n", func(c projects.Config) bool { return c.NewConversationSeconds == nil }},
		{"standing agents", `
agents:
  - name: developer
    description: Develops work items end to end.
  - name: reviewer-2
    surface: custom.reviewer
`, func(c projects.Config) bool {
			return len(c.StandingAgents) == 2 &&
				c.StandingAgents[0] == (projects.StandingAgent{Name: "developer", Description: "Develops work items end to end.", Surface: "project.agent"}) &&
				c.StandingAgents[1] == (projects.StandingAgent{Name: "reviewer-2", Description: "", Surface: "custom.reviewer"})
		}},
		{"empty agents", "agents: ~\n", func(c projects.Config) bool { return len(c.StandingAgents) == 0 }},
		{"names", `
names:
  - application: qits-nodes
    path: /nodes/api/names
  - application: qits-deployments
    path: /deployments/api/names
    note: an unknown key
  - application: qits-deployments
    path: /deployments/api/public-names
`, func(c projects.Config) bool {
			return slices.Equal(c.Names, []events.NameSource{{Application: "qits-nodes", Path: "/nodes/api/names"},
				{Application: "qits-deployments", Path: "/deployments/api/names"},
				{Application: "qits-deployments", Path: "/deployments/api/public-names"}})
		}},
		{"no names", "supports_environments: true\n", func(c projects.Config) bool { return len(c.Names) == 0 }},
		{"null names", "names: ~\n", func(c projects.Config) bool { return len(c.Names) == 0 }},
		{"empty names", "names: []\n", func(c projects.Config) bool { return len(c.Names) == 0 }},
		{"no workers", "agents: ~\n", func(c projects.Config) bool { return c.Workers == nil }},
		{"workers", "workers:\n  open: 4\n  start_at: READY_FOR_DEV\n", func(c projects.Config) bool {
			want := config.DefaultWorkers
			want.Open, want.StartAt = 4, "READY_FOR_DEV"
			return c.Workers != nil && *c.Workers == want
		}},
		{"blank surface defaults", "agents:\n  - name: dev\n    surface: '  '\n", func(c projects.Config) bool {
			return len(c.StandingAgents) == 1 && c.StandingAgents[0].Surface == "project.agent"
		}},
	}
	for _, c := range ok {
		got, err := projects.ParseConfig(c.in)
		if err != nil || !c.check(got) {
			t.Errorf("%s: %+v %v", c.name, got, err)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"a: [", "Invalid YAML"},
		{"- a", "Expected a mapping at the root"},
		{"supports_environments: yes please", "Expected a boolean at 'supports_environments'"},
		{"front_desk: 1", "Expected a mapping at 'front_desk'"},
		{"front_desk:\n  lifecycle: SOMETIMES", "Expected ALWAYS_ON or ON_DEMAND"},
		{"front_desk:\n  delivery: 1", "Expected a mapping at 'front_desk.delivery'"},
		{"front_desk:\n  delivery:\n    enabled: 1", "'front_desk.delivery.enabled'"},
		{"front_desk:\n  delivery:\n    start_refined: x", "'front_desk.delivery.start_refined'"},
		{"front_desk:\n  delivery:\n    approves: x", "'front_desk.delivery.approves'"},
		{"front_desk:\n  delivery:\n    approves: [nothing]", "'front_desk.delivery.approves'"},
		{"front_desk:\n  new_conversation_every: 59m", "at least 1h such as 24h (0 turns it off) at 'front_desk.new_conversation_every'"},
		{"front_desk:\n  new_conversation_every: -24h", "'front_desk.new_conversation_every'"},
		{"front_desk:\n  new_conversation_every: 24", "'front_desk.new_conversation_every'"},
		{"front_desk:\n  new_conversation_every: daily", "'front_desk.new_conversation_every'"},
		{"front_desk:\n  new_conversation_every: ''", "'front_desk.new_conversation_every'"},
		{"front_desk:\n  new_conversation_every: [24h]", "'front_desk.new_conversation_every'"},
		{"release_requests: 1", "Expected a mapping at 'release_requests'"},
		{"release_requests:\n  feature_freeze: 21", "Expected an integer from 0 to 20"},
		{"release_requests:\n  feature_freeze: x", "Expected an integer from 0 to 20"},
		{"workers: 3", "Expected a mapping at 'workers'"},
		{"workers:\n  open: 0", "Expected an integer from 1 to 50 at 'workers.open'"},
		{"workers:\n  per_worker: many", "at 'workers.per_worker'"},
		{"workers:\n  start_at: REFINED", "Expected REPORTED or READY_FOR_DEV at 'workers.start_at'"},
		{"workers:\n  prompt: ' '", "at 'workers.prompt'"},
		{"names: qits-deployments", "Expected a list at 'names'"},
		{"names: [qits-deployments]", "Expected a mapping at 'names[0]'"},
		{"names:\n  - path: /a", "at 'names[0].application'"},
		{"names:\n  - {application: 7, path: /a}", "at 'names[0].application'"},
		{"names:\n  - {application: Qits, path: /a}", "at 'names[0].application'"},
		{"names:\n  - {application: qits.example, path: /a}", "at 'names[0].application'"},
		{"names:\n  - {application: a, path: /a}\n  - {application: a}", "at 'names[1].path'"},
		{"names:\n  - {application: a, path: a/b}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: /}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: //evil/names}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: 'https://evil/names'}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: /a/../b}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: '/a?b=c'}", "at 'names[0].path'"},
		{"names:\n  - {application: a, path: /a}\n  - {application: a, path: /a}", "Duplicate name source a /a at 'names[1]'"},
		{"agents: nope", "Expected a list at 'agents'"},
		{"agents: [nope]", "Expected a mapping at 'agents[0]'"},
		{"agents:\n  - description: no name", "at 'agents[0].name'"},
		{"agents:\n  - name: BadName", "at 'agents[0].name'"},
		{"agents:\n  - name: -leading", "at 'agents[0].name'"},
		{"agents:\n  - name: dup\n  - name: dup", "Duplicate standing agent name 'dup'"},
		{"agents:\n  - name: dev\n    description: 42", "Expected a string at 'agents[0].description'"},
		{"agents:\n  - name: dev\n    surface: true", "Expected a string at 'agents[0].surface'"},
	} {
		if _, err := projects.ParseConfig(c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.in, err)
		}
	}
}

func reconcile(t *testing.T, env *testkit.Env, id string) (int, projects.Reconciliation) {
	t.Helper()
	code, raw := env.Call(t, "POST", base+"/"+id+"/reconcile", env.Idp.Person(t, "qits:admin"), nil)
	var out projects.Reconciliation
	_ = json.Unmarshal(raw, &out)
	return code, out
}

func TestReconcileDomain(t *testing.T) {
	env := testkit.Start(t)
	p := create(t, env, "Dns", "dns")
	if code, out := reconcile(t, env, p.ID); code != 200 || out.Domain.String() != "FAILED" || !strings.Contains(*out.DomainDetail, "No ProjectDomainRegistrar") {
		t.Fatalf("no registrar: %d %+v", code, out)
	}
	reg := &registrar{outcome: "REGISTERED", detail: " " + strings.Repeat("x", 250)}
	env.Deps.Registrar = reg
	if _, out := reconcile(t, env, p.ID); out.Domain.String() != "REGISTERED" || len([]rune(*out.DomainDetail)) != 201 {
		t.Fatalf("registered: %+v", out)
	}
	reg.detail = ""
	if _, out := reconcile(t, env, p.ID); out.DomainDetail != nil {
		t.Fatalf("no detail: %+v", out)
	}
	reg.outcome = ""
	if _, out := reconcile(t, env, p.ID); out.Domain.String() != "FAILED" {
		t.Fatalf("no outcome: %+v", out)
	}
	reg.err = errors.New("dns refused")
	if _, out := reconcile(t, env, p.ID); out.Domain.String() != "FAILED" || *out.DomainDetail != "dns refused" {
		t.Fatalf("error: %+v", out)
	}
	// A row with no record (an imported one).
	if err := store.New(env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "bare", Name: "Bare", Slug: "bare"}); err != nil {
		t.Fatal(err)
	}
	if _, out := reconcile(t, env, "bare"); out.Domain.String() != "NOT_CONFIGURED" {
		t.Fatalf("no record: %+v", out)
	}
	if code, _ := reconcile(t, env, "nope"); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
	desk := env.Idp.MintClaims(t, map[string]any{"project": "other"}, "qits:desk")
	if code, _ := env.Call(t, "POST", base+"/"+p.ID+"/reconcile", desk, nil); code != 403 {
		t.Fatalf("desk elsewhere: %d", code)
	}
	// No wrapper on the githost: nothing announced.
	if len(env.Bus.Events) != 1 {
		t.Fatalf("events: %v", env.Bus.Names())
	}
}

func TestReconcileConfig(t *testing.T) {
	gh := &testkit.Githost{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh })
	p := create(t, env, "Cfg", "qits")
	gh.AddWrapper("qits", "supports_environments: false\nfront_desk:\n  lifecycle: ALWAYS_ON\n  delivery:\n    enabled: true\n    approves: [contract]\nagents:\n  - name: developer\n    description: Builds things\n")
	env.Bus.Reset()
	reconcile(t, env, p.ID)
	row, _ := store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if row.SupportsEnvironments || row.FrontDeskLifecycle != "ALWAYS_ON" || !row.DeliveryEnabled || row.DeliveryEnabledAt == nil ||
		strings.Join(row.DeliveryApproves, ",") != "contract" ||
		len(projects.Wire(row).StandingAgents) != 1 ||
		projects.Wire(row).StandingAgents[0] != (projects.StandingAgent{Name: "developer", Description: "Builds things", Surface: "project.agent"}) {
		t.Fatalf("stored: %+v %s", row, row.StandingAgents)
	}
	// GET /projects/{id} and GET /projects expose standingAgents.
	tok := env.Idp.Person(t, "qits:admin")
	if code, raw := env.Call(t, "GET", base+"/"+p.ID, tok, nil); code != 200 ||
		!strings.Contains(string(raw), `"standingAgents":[{"name":"developer","description":"Builds things","surface":"project.agent"}]`) {
		t.Fatalf("get project: %d %s", code, raw)
	}
	if code, raw := env.Call(t, "GET", base, tok, nil); code != 200 ||
		!strings.Contains(string(raw), `"standingAgents":[{"name":"developer","description":"Builds things","surface":"project.agent"}]`) {
		t.Fatalf("list projects: %d %s", code, raw)
	}
	if got := env.Bus.Names(); len(got) != 1 || got[0] != "ProjectChanged" {
		t.Fatalf("events: %v", got)
	}
	raw, _ := json.Marshal(env.Bus.Events[0].Payload)
	if !strings.Contains(string(raw), `"frontDeskLifecycle":"ALWAYS_ON"`) || !strings.Contains(string(raw), `"supportsEnvironments":false`) {
		t.Fatalf("payload: %s", raw)
	}
	// Unchanged: restated, the enabled time kept.
	enabledAt := row.DeliveryEnabledAt
	reconcile(t, env, p.ID)
	row, _ = store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if !row.DeliveryEnabledAt.Equal(*enabledAt) || len(env.Bus.Events) != 2 {
		t.Fatalf("restated: %+v %v", row, env.Bus.Names())
	}
	// A file that does not parse keeps the stored values and restates them.
	gh.Files["qits/qits-qits .config/qits/project.yml"] = "- nope"
	reconcile(t, env, p.ID)
	row, _ = store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if row.FrontDeskLifecycle != "ALWAYS_ON" || len(env.Bus.Events) != 3 {
		t.Fatalf("bad file: %+v %v", row, env.Bus.Names())
	}
	// No file: the defaults.
	delete(gh.Files, "qits/qits-qits .config/qits/project.yml")
	reconcile(t, env, p.ID)
	row, _ = store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if !row.SupportsEnvironments || row.DeliveryEnabled || len(row.DeliveryApproves) != 0 || string(row.StandingAgents) != "[]" {
		t.Fatalf("defaults: %+v %s", row, row.StandingAgents)
	}
	if code, raw := env.Call(t, "GET", base+"/"+p.ID, tok, nil); code != 200 ||
		!strings.Contains(string(raw), `"standingAgents":[]`) {
		t.Fatalf("empty standingAgents must be []: %d %s", code, raw)
	}
	// The githost failing: the answer stands, nothing announced.
	gh.Err = errors.New("githost down")
	env.Bus.Reset()
	if code, _ := reconcile(t, env, p.ID); code != 200 || len(env.Bus.Events) != 0 {
		t.Fatalf("githost down: %d %v", code, env.Bus.Names())
	}
}

func TestProjectEvents(t *testing.T) {
	env := testkit.Start(t)
	p := create(t, env, "Ev", "ev")
	tok := env.Idp.Mint(t, "qits:agent")
	if code, raw := env.Call(t, "GET", base+"/nope/events", tok, nil); code != 404 || message(t, raw) != "Project not found: nope" {
		t.Fatalf("unknown: %d %s", code, raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", env.URL+base+"/"+p.ID+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("type: %s", res.Header.Get("Content-Type"))
	}
	env.Deps.Hints.Hint(p.ID, "tickets")
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "data:tickets\n" {
		t.Fatalf("hint: %q %v", line, err)
	}
}

// The platform has one delivery desk (qits-5058): another project's
// front_desk.delivery is valid, says so in the log, and turns nothing on.
func TestDeliveryOfAnotherProjectIsIgnored(t *testing.T) {
	gh := &testkit.Githost{}
	var log bytes.Buffer
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = gh
		d.Log = slog.New(slog.NewTextHandler(&log, nil))
	})
	p := create(t, env, "Other", "other")
	gh.AddWrapper("other", "supports_environments: false\nfront_desk:\n  delivery:\n    enabled: true\n    start_refined: true\n    approves: [contract]\n")
	reconcile(t, env, p.ID)
	row, _ := store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if row.SupportsEnvironments || row.DeliveryEnabled || row.DeliveryEnabledAt != nil || row.DeliveryStartRefined || len(row.DeliveryApproves) != 0 {
		t.Fatalf("stored: %+v", row)
	}
	if !strings.Contains(log.String(), "front_desk.delivery of project.yml is ignored") {
		t.Fatal(log.String())
	}
}

// The platform has one front desk (qits-5404): another project's
// front_desk.lifecycle is valid, says so in the log, is stored as the default
// and starts nothing.
func TestLifecycleOfAnotherProjectIsIgnored(t *testing.T) {
	gh := &testkit.Githost{}
	var log bytes.Buffer
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = gh
		d.Log = slog.New(slog.NewTextHandler(&log, nil))
	})
	create(t, env, "Qits", "qits")
	p := create(t, env, "Other", "other")
	q := store.New(env.Deps.DB)
	// As it was stored before.
	if _, err := env.Deps.DB.Exec(context.Background(), "update project set front_desk_lifecycle = 'ALWAYS_ON' where id = $1", p.ID); err != nil {
		t.Fatal(err)
	}
	gh.AddWrapper("other", "front_desk:\n  lifecycle: ALWAYS_ON\n")
	reconcile(t, env, p.ID)
	if row, err := q.GetProject(context.Background(), p.ID); err != nil || row.FrontDeskLifecycle != "ON_DEMAND" {
		t.Fatalf("stored: %+v %v", row, err)
	}
	var desks int
	if err := env.Deps.DB.QueryRow(context.Background(), "select count(*) from front_desk").Scan(&desks); err != nil || desks != 0 {
		t.Fatal(desks, err)
	}
	if !strings.Contains(log.String(), "front_desk.lifecycle of project.yml is ignored") || strings.Contains(log.String(), "front_desk.delivery of") {
		t.Fatal(log.String())
	}
}

// The workers are set once, in the project qits; another project's setting is
// ignored, and one that is taken out is the default again (qits-5422).
func TestTheWorkersAreThoseOfThePlatformsProject(t *testing.T) {
	gh := &testkit.Githost{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh })
	qits, other := create(t, env, "Qits", "qits"), create(t, env, "Other", "other")
	stored := func() string {
		row, err := store.New(env.Deps.DB).GetWorkQueue(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return string(row.Settings)
	}
	gh.AddWrapper("other", "workers:\n  open: 40\n")
	reconcile(t, env, other.ID)
	if got := stored(); got != "" {
		t.Fatal(got)
	}
	gh.AddWrapper("qits", "workers:\n  open: 4\n")
	reconcile(t, env, qits.ID)
	if got := stored(); !strings.Contains(got, `"open": 4,`) || !strings.Contains(got, `"perWorker": 10`) {
		t.Fatal(got)
	}
	gh.AddWrapper("qits", "supports_environments: true\n")
	reconcile(t, env, qits.ID)
	if got := stored(); got != "" {
		t.Fatal(got)
	}
}

// front_desk.new_conversation_every counts in the project qits only, holds as
// soon as it is read, and is off again when it is taken out (qits-5513).
func TestTheNewConversationSetting(t *testing.T) {
	gh := &testkit.Githost{}
	var log bytes.Buffer
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = gh
		d.Log = slog.New(slog.NewTextHandler(&log, nil))
	})
	qits, other := create(t, env, "Qits", "qits"), create(t, env, "Other", "other")
	stored := func(id string) int64 {
		p, err := store.New(env.Deps.DB).GetProject(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if p.NewConversationSeconds == nil {
			return 0
		}
		return *p.NewConversationSeconds
	}
	const day = "front_desk:\n  new_conversation_every: 24h\n"
	gh.AddWrapper("other", day)
	reconcile(t, env, other.ID)
	if stored(other.ID) != 0 || !strings.Contains(log.String(), "front_desk.new_conversation_every of project.yml is ignored") {
		t.Fatal(stored(other.ID), log.String())
	}
	for _, c := range []struct {
		file string
		want int64
	}{
		{"", 0}, {day, 86400}, {day + "  lifecycle: SOMETIMES\n", 86400}, {"front_desk:\n  new_conversation_every: 10s\n", 86400},
		{"front_desk:\n  new_conversation_every: 2h\n", 7200}, {"supports_environments: true\n", 0},
	} {
		gh.AddWrapper("qits", c.file)
		reconcile(t, env, qits.ID)
		if got := stored(qits.ID); got != c.want {
			t.Fatalf("%q: %d", c.file, got)
		}
	}
}
