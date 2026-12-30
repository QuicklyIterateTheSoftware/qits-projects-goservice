package agentconfig_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

var bg = context.Background()

type fixture struct {
	t     *testing.T
	env   *testkit.Env
	s     agentconfig.Service
	admin string
	logs  *bytes.Buffer
}

func setup(t *testing.T) *fixture {
	t.Helper()
	logs := &bytes.Buffer{}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Log = slog.New(slog.NewTextHandler(logs, nil)) })
	return &fixture{t: t, env: env, s: agentconfig.Service{D: env.Deps}, admin: env.Idp.Person(t, "qits:admin"), logs: logs}
}

// call sends a request and decodes the answer into a map (nil for none).
func (f *fixture) call(method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if len(bytes.TrimSpace(raw)) == 0 {
		return code, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		f.t.Fatalf("%s %s: no JSON object: %s", method, path, raw)
	}
	return code, out
}

func (f *fixture) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(bg, query, args...); err != nil {
		f.t.Fatal(err)
	}
}

// work is a valid write of a surface.
func work(prompt string) map[string]any {
	return map[string]any{"harness": "CLAUDE", "model": "opus", "effort": "high", "remoteControl": true,
		"permissionMode": "PROMPT", "activityTracking": false, "systemPrompt": prompt, "initialPrompt": "Go.",
		"mcpServers": []any{map[string]any{"server": "qits", "narrowProject": true, "readOnly": true}}}
}

func surfaces(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	var list []map[string]any
	for _, s := range out["surfaces"].([]any) {
		list = append(list, s.(map[string]any))
	}
	return list
}

func TestTheListLeadsWithTheShippedSurfaces(t *testing.T) {
	f := setup(t)
	code, out := f.call("GET", "/agent-surfaces", f.admin, nil)
	list := surfaces(t, out)
	if code != 200 || len(list) != 10 || list[0]["surface"] != "project.work" || list[0]["shipped"] != true ||
		list[9]["surface"] != "project.agent" || list[9]["shipped"] != true ||
		out["builtInServers"].([]any)[0] != "qits" {
		t.Fatal(code, out)
	}
	// A stored surface beyond the shipped ones follows them; guide parts are no surfaces.
	if code, _ := f.call("PUT", "/agent-surfaces/zz.new", f.admin, work("z")); code != 200 {
		t.Fatal(code)
	}
	if code, _ := f.call("PUT", "/agent-surfaces/guide.flow", f.admin, work("flow")); code != 200 {
		t.Fatal(code)
	}
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, work("chat")); code != 200 {
		t.Fatal(code)
	}
	_, out = f.call("GET", "/agent-surfaces", f.env.Idp.Mint(t, "qits:agent"), nil)
	list = surfaces(t, out)
	if len(list) != 11 || list[10]["surface"] != "zz.new" || list[10]["shipped"] != false || list[1]["systemPrompt"] != "chat" ||
		list[1]["shipped"] != false || list[0]["shipped"] != true {
		t.Fatal(list)
	}
}

func TestAReadNever404s(t *testing.T) {
	f := setup(t)
	_, out := f.call("GET", "/agent-surfaces/nobody.knows", f.admin, nil)
	if out["surface"] != "nobody.knows" || out["shipped"] != true || len(out["mcpServers"].([]any)) != 0 {
		t.Fatal(out)
	}
	_, out = f.call("GET", "/agent-surfaces/%20project.delivery%20", f.admin, nil)
	if out["surface"] != "project.delivery" || out["initialPrompt"] != "" {
		t.Fatal(out)
	}
	_, out = f.call("GET", "/agent-surfaces/guide.flow", f.admin, nil)
	if !strings.HasPrefix(out["systemPrompt"].(string), "# Development flow") || out["activityTracking"] != false {
		t.Fatal(out)
	}
	if code, out := f.call("GET", "/agent-surfaces/%20", f.admin, nil); code != 400 || out["message"] != "surface is required" {
		t.Fatal(code, out)
	}
	if code, out := f.call("GET", "/agent-surfaces/%20/revisions", f.admin, nil); code != 400 || out["message"] != "surface is required" {
		t.Fatal(code, out)
	}
}

func TestAWriteReplacesTheSurfaceAndLeavesARevision(t *testing.T) {
	f := setup(t)
	code, out := f.call("PUT", "/agent-surfaces/%20epic.chat%20", f.admin, work("first"))
	if code != 200 || out["surface"] != "epic.chat" || out["shipped"] != false || out["permissionMode"] != "PROMPT" ||
		out["model"] != "opus" || out["activityTracking"] != false {
		t.Fatal(code, out)
	}
	servers := out["mcpServers"].([]any)
	if len(servers) != 1 || servers[0].(map[string]any)["narrowProject"] != true || servers[0].(map[string]any)["readOnly"] != true {
		t.Fatal(servers)
	}
	// Absent members are empty, never null.
	code, out = f.call("PUT", "/agent-surfaces/epic.chat", f.admin, map[string]any{"harness": " AGY ", "permissionMode": "SKIP_PERMISSIONS"})
	if code != 200 || out["harness"] != "AGY" || out["model"] != "" || out["systemPrompt"] != "" ||
		len(out["mcpServers"].([]any)) != 0 || out["disabledPlugins"] == nil || len(out["disabledPlugins"].([]any)) != 0 {
		t.Fatal(code, out)
	}
	// AGY is persisted through V0019's check constraint on agent_surface_configuration.
	code, out = f.call("PUT", "/agent-surfaces/project.desk", f.admin, map[string]any{"harness": "AGY", "model": "gemini-4-neon", "effort": "high", "permissionMode": "SKIP_PERMISSIONS"})
	if code != 200 || out["harness"] != "AGY" || out["model"] != "gemini-4-neon" || out["effort"] != "high" {
		t.Fatal(code, out)
	}
	// Disabled plugins are trimmed, deduplicated, sorted, persisted, and included in revision snapshots.
	withPlugins := work("with plugins")
	withPlugins["disabledPlugins"] = []any{" beta ", "alpha", "beta", " alpha "}
	code, out = f.call("PUT", "/agent-surfaces/epic.chat", f.admin, withPlugins)
	if code != 200 {
		t.Fatal(code, out)
	}
	plugins := out["disabledPlugins"].([]any)
	if len(plugins) != 2 || plugins[0] != "alpha" || plugins[1] != "beta" {
		t.Fatal(plugins)
	}
	code, out = f.call("GET", "/agent-surfaces/epic.chat/revisions", f.admin, nil)
	revs := out["revisions"].([]any)
	if code != 200 || len(revs) != 3 {
		t.Fatal(code, out)
	}
	newest := revs[0].(map[string]any)
	if newest["changedBy"] != "dev" || newest["surface"] != "epic.chat" ||
		!strings.Contains(newest["snapshot"].(string), `"disabledPlugins":["alpha","beta"]`) ||
		!strings.Contains(revs[1].(map[string]any)["snapshot"].(string), `"harness":"AGY"`) ||
		!strings.Contains(revs[2].(map[string]any)["snapshot"].(string), `"systemPrompt":"first"`) {
		t.Fatal(revs)
	}
	if _, out := f.call("GET", "/agent-surfaces/nobody/revisions", f.admin, nil); len(out["revisions"].([]any)) != 0 {
		t.Fatal(out)
	}
}

func TestAWriteKeepsTheToolsTheRowHeld(t *testing.T) {
	f := setup(t)
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, work("")); code != 200 {
		t.Fatal(code)
	}
	f.sql("update agent_surface_mcp_attachment set allowed_tools = $1 where surface_key = 'epic.chat'", "a\nb\n\n")
	_, out := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, work("again"))
	tools := out["mcpServers"].([]any)[0].(map[string]any)["allowedTools"].([]any)
	if len(tools) != 2 || tools[0] != "a" || tools[1] != "b" {
		t.Fatal(tools)
	}
}

func TestAWriteRefusesWhatNoLaunchCarries(t *testing.T) {
	f := setup(t)
	with := func(k string, v any) map[string]any {
		b := work("")
		b[k] = v
		return b
	}
	for _, c := range []struct {
		body any
		want string
	}{
		{nil, "Unknown harness: null (known: CLAUDE, AGY)"},
		{"null", "Unknown harness: null (known: CLAUDE, AGY)"},
		{with("harness", "KIMI"), "Unknown harness: KIMI (known: CLAUDE, AGY)"},
		{with("harness", "claude"), "Unknown harness: claude (known: CLAUDE, AGY)"},
		{with("harness", " "), "Unknown harness:   (known: CLAUDE, AGY)"},
		{with("permissionMode", nil), "Unknown permission mode: null (known: SKIP_PERMISSIONS, PROMPT)"},
		{with("mcpServers", []any{map[string]any{"server": "repository"}}), "Unknown MCP server: repository (known: qits)"},
		{with("mcpServers", []any{map[string]any{}}), "Unknown MCP server: null (known: qits)"},
		{with("mcpServers", []any{map[string]any{"server": "qits"}, map[string]any{"server": "qits"}}), "MCP server attached twice: qits"},
		{with("externalMcpServers", []any{"weather"}), "No MCP catalog entry `weather`. The catalog is empty — define the server first."},
		{with("externalMcpServers", []any{nil}), "No MCP catalog entry ``. The catalog is empty — define the server first."},
		{with("disabledPlugins", []any{"valid", ""}), "Disabled plugin must not be blank"},
		{with("disabledPlugins", []any{"   "}), "Disabled plugin must not be blank"},
		{with("disabledPlugins", []any{nil}), "Disabled plugin must not be blank"},
		{`{"harness": 5}`, ""},
		{`{`, ""},
	} {
		code, out := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, c.body)
		if code != 400 || (c.want != "" && out["message"] != c.want) {
			t.Errorf("%v: %d %v", c.body, code, out)
		}
	}
	f.sql("insert into agent_mcp_catalog_entry (catalog_key, display_name, url, header_name, credential_key, allowed_tools, created_at, updated_at) " +
		"values ('maps', 'Maps', 'https://m', '', '', '', now(), now()), ('weather', 'Weather', 'https://w', '', '', 'f', now(), now())")
	for _, c := range []struct {
		body any
		want string
	}{
		{with("externalMcpServers", []any{"rain"}), "No MCP catalog entry `rain` (defined: maps, weather)"},
		{with("externalMcpServers", []any{"maps", " maps "}), "MCP server attached twice: maps"},
	} {
		if code, out := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, c.body); code != 400 || out["message"] != c.want {
			t.Errorf("%v: %d %v", c.body, code, out)
		}
	}
	if code, out := f.call("PUT", "/agent-surfaces/%20", f.admin, work("")); code != 400 || out["message"] != "surface is required" {
		t.Fatal(code, out)
	}
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, testkit.PaddedJSON("{}", app.MaxBody+1)); code != 413 {
		t.Fatal(code)
	}
	// An attached entry comes back whole, after the built-in ones, without its attachedBy.
	code, out := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, with("externalMcpServers", []any{"weather", "maps"}))
	ext := out["externalMcpServers"].([]any)
	if code != 200 || len(ext) != 2 || ext[0].(map[string]any)["key"] != "weather" || ext[0].(map[string]any)["allowedTools"].([]any)[0] != "f" ||
		len(ext[0].(map[string]any)["attachedBy"].([]any)) != 0 {
		t.Fatal(code, out)
	}
}

func TestTheDeskNeverEditsItsOwnBriefOrTheGuide(t *testing.T) {
	f := setup(t)
	desk := f.env.Idp.Mint(t, "qits:desk-admin")
	for _, path := range []string{"project.delivery", "%20PROJECT.Delivery%20"} {
		if code, out := f.call("PUT", "/agent-surfaces/"+path, desk, work("")); code != 403 ||
			out["message"] != "The delivery desk never edits its own brief: project.delivery takes qits:admin or qits:admin-agent." {
			t.Fatal(path, code, out)
		}
	}
	// qits-3436: the refusal is the desk's, not the role string's. A token holding a wider role beside
	// qits:desk-admin is judged by that role and edits both the brief and the guide.
	for _, wider := range []string{"qits:admin", "qits:admin-agent"} {
		wide := f.env.Idp.Mint(t, "qits:desk-admin", wider)
		for _, path := range []string{"project.delivery", "GUIDE.flow"} {
			if code, out := f.call("PUT", "/agent-surfaces/"+path, wide, work("")); code != 200 {
				t.Fatal(wider, path, code, out)
			}
		}
	}
	if code, out := f.call("PUT", "/agent-surfaces/GUIDE.flow", desk, work("")); code != 403 ||
		out["message"] != "The delivery desk never edits the development guide: it is part of its brief." {
		t.Fatal(code, out)
	}
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", desk, work("")); code != 200 {
		t.Fatal("the desk edits the other surfaces", code)
	}
	if code, _ := f.call("PUT", "/agent-surfaces/project.delivery", f.admin, work("")); code != 200 {
		t.Fatal("an admin edits the desk's brief", code)
	}
}

func TestAnEntryThatIsGoneIsSkipped(t *testing.T) {
	f := setup(t)
	f.sql("insert into agent_mcp_catalog_entry (catalog_key, display_name, url, header_name, credential_key, allowed_tools, created_at, updated_at) " +
		"values ('maps', 'Maps', 'https://m', '', '', '', now(), now())")
	b := work("")
	b["externalMcpServers"] = []any{"maps"}
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, b); code != 200 {
		t.Fatal(code)
	}
	f.sql("delete from agent_mcp_catalog_entry")
	_, out := f.call("GET", "/agent-surfaces/epic.chat", f.admin, nil)
	if len(out["externalMcpServers"].([]any)) != 0 || !strings.Contains(f.logs.String(), "no longer exists") {
		t.Fatal(out, f.logs.String())
	}
}

func TestBoot(t *testing.T) {
	f := setup(t)
	f.s.Boot(bg)
	_, out := f.call("GET", "/agent-surfaces", f.admin, nil)
	for _, s := range surfaces(t, out) {
		if s["shipped"] != false {
			t.Fatal(s["surface"], "not seeded")
		}
	}
	var n int
	if err := f.env.Deps.DB.QueryRow(bg, "select count(*) from agent_surface_configuration where surface_key like 'guide.%'").Scan(&n); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	// Unedited prompts roll forward, edited ones stay, and a second boot writes nothing. The
	// desk's brief, the flow and the refinement guide are stored as qits-4018 found them.
	desk := agentdefaults.DeliveryDeskRollout()
	f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = 'project.delivery'", desk.Previous[len(desk.Previous)-1])
	f.sql("update agent_surface_configuration set system_prompt = '' where surface_key = 'epic.chat'")
	f.sql("update agent_surface_configuration set system_prompt = 'mine' where surface_key = 'epic.agent'")
	guides := agentdefaults.GuideRollouts()
	flow, refinement := guides[3].Previous, guides[2].Previous
	f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = 'guide.flow'", flow[len(flow)-1])
	f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = 'guide.refinement'", refinement[len(refinement)-1])
	for _, r := range guides[4:] { // the project agent's and the ad-hoc agent's, as qits-5035 found them
		f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = $2", r.Previous[len(r.Previous)-1], r.Surface)
	}
	// The guide part of the agents for one item stays stored (qits-5425), for an older version.
	f.sql("insert into agent_surface_configuration select (jsonb_populate_record(c, '{\"surface_key\": \"guide.agent\", \"system_prompt\": \"kept\"}')).*" +
		" from agent_surface_configuration c where surface_key = 'epic.chat'")
	briefs := agentdefaults.BriefRollouts()
	for _, r := range briefs[6:] { // the UI builder's and the project agent's, as qits-5400 found them
		f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = $2", r.Previous[len(r.Previous)-1], r.Surface)
	}
	f.s.Boot(bg)
	for key, want := range map[string]string{
		briefs[6].Surface: briefs[6].Current, briefs[7].Surface: briefs[7].Current, "guide.agent": "kept",
		"guide.project-agent": guides[4].Current, "guide.adhoc": guides[5].Current,
		"project.delivery": desk.Current, "epic.chat": agentdefaults.Shipped("epic.chat").SystemPrompt, "epic.agent": "mine",
		"guide.flow": agentdefaults.Shipped("guide.flow").SystemPrompt, "guide.refinement": agentdefaults.Shipped("guide.refinement").SystemPrompt,
	} {
		if c, err := f.s.Surface(bg, key); err != nil || c.SystemPrompt != want {
			t.Errorf("%s: %q", key, c.SystemPrompt)
		}
	}
	revs, _ := f.s.History(bg, "project.delivery")
	if len(revs) != 2 || revs[0].ChangedBy != nil {
		t.Fatal(revs)
	}
	if n := f.s.SeedSurfaces(bg); n != 0 {
		t.Fatal(n)
	}
	if wrote, err := f.s.ReplaceSystemPromptIfUnedited(bg, "absent.surface", "", "x"); wrote || err != nil {
		t.Fatal(wrote, err)
	}
	if !strings.Contains(f.logs.String(), "prompts_rolled_forward=8") {
		t.Fatal(f.logs.String())
	}
	// Each earlier text of the project agent's prompt rolls forward, not only the newest one.
	for i, previous := range briefs[7].Previous {
		f.sql("update agent_surface_configuration set system_prompt = $1 where surface_key = $2", previous, briefs[7].Surface)
		f.s.Boot(bg)
		if c, err := f.s.Surface(bg, briefs[7].Surface); err != nil || c.SystemPrompt != briefs[7].Current {
			t.Errorf("previous text %d stays: %v %q", i, err, c.SystemPrompt)
		}
	}
}

// The desk's first prompt goes at the boot, with all else kept, unless a
// person edited it.
func TestBootEmptiesTheDesksOldFirstPrompt(t *testing.T) {
	f := setup(t)
	f.s.Boot(bg)
	set := func(first string) {
		f.sql("update agent_surface_configuration set initial_prompt = $1, system_prompt = 'mine', model = 'opus' where surface_key = 'project.delivery'", first)
	}
	for first, want := range map[string]string{"Run one pass of the delivery loop.": "", "Run one pass of the delivery loop. Mine.": "Run one pass of the delivery loop. Mine."} {
		set(first)
		f.s.Boot(bg)
		if c, err := f.s.Surface(bg, "project.delivery"); err != nil || c.InitialPrompt != want || c.SystemPrompt != "mine" || c.Model != "opus" {
			t.Fatal(first, c, err)
		}
	}
	// Only the desk's: another surface with that text keeps it.
	f.sql("update agent_surface_configuration set initial_prompt = 'Run one pass of the delivery loop.' where surface_key = 'epic.chat'")
	f.s.Boot(bg)
	if c, err := f.s.Surface(bg, "epic.chat"); err != nil || c.InitialPrompt == "" {
		t.Fatal(c, err)
	}
}

func TestADatabaseThatFailsIsAnError(t *testing.T) {
	f := setup(t)
	f.env.Deps.DB.Close()
	s := f.s
	if _, err := s.Surfaces(bg); err == nil {
		t.Fatal("list")
	}
	if _, err := s.Surface(bg, "x"); err == nil {
		t.Fatal("get")
	}
	if _, err := s.History(bg, "x"); err == nil {
		t.Fatal("history")
	}
	if _, err := s.Save(bg, "x", agentdefaults.Shipped("x"), nil); err == nil {
		t.Fatal("save")
	}
	if _, err := s.SeedIfAbsent(bg, "x"); err == nil {
		t.Fatal("seed")
	}
	if _, err := s.ReplaceSystemPromptIfUnedited(bg, "x", "", ""); err == nil {
		t.Fatal("replace")
	}
	if _, err := s.Validated(bg, "x", agentconfig.SurfaceRequest{Harness: ptr("CLAUDE"), PermissionMode: ptr("PROMPT")}); err == nil {
		t.Fatal("validate")
	}
	s.Boot(bg)
	if !strings.Contains(f.logs.String(), "could not seed") || !strings.Contains(f.logs.String(), "could not roll") {
		t.Fatal(f.logs.String())
	}
	if code, _ := f.call("GET", "/agent-surfaces", f.admin, nil); code != 500 {
		t.Fatal(code)
	}
	for _, key := range []string{" ", ""} {
		if _, err := s.Save(bg, key, agentconfig.Configuration{}, nil); err == nil {
			t.Fatal("a blank key")
		}
		if _, err := s.SeedIfAbsent(bg, key); err == nil {
			t.Fatal("a blank key")
		}
		if _, err := s.ReplaceSystemPromptIfUnedited(bg, key, "", ""); err == nil {
			t.Fatal("a blank key")
		}
	}
}

func ptr[T any](v T) *T { return &v }

// qits-5423: the texts follow the queue's setting at each start and at once after a change, there and back.
// An edited one stays.
func TestBootFollowsTheQueue(t *testing.T) {
	f := setup(t)
	f.s.Boot(bg)
	f.sql("update agent_surface_configuration set system_prompt = 'mine' where surface_key = 'guide.desk'")
	for i, mode := range []string{"ON", "ON", "DRY", "ON", "OFF"} {
		f.sql("insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('" + mode + "', 10, 5, 1, 'x', 'x', now())")
		if i%2 == 0 {
			f.s.FollowQueue(bg)
		} else {
			f.s.Boot(bg)
		}
		for _, r := range agentdefaults.QueueRollouts(mode == "ON") {
			want := r.Current
			if r.Surface == "guide.desk" {
				want = "mine"
			}
			if c, err := f.s.Surface(bg, r.Surface); err != nil || c.SystemPrompt != want {
				t.Errorf("%s: %s: %v %q", mode, r.Surface, err, c.SystemPrompt)
			}
		}
	}
}

// Historical KIMI rows remain in PostgreSQL and must read cleanly without 500s.
func TestLegacyKimiSurfaceRowReadsCleanly(t *testing.T) {
	f := setup(t)
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, work("legacy")); code != 200 {
		t.Fatal(code)
	}
	f.sql("update agent_surface_configuration set harness = 'KIMI' where surface_key = 'epic.chat'")
	code, out := f.call("GET", "/agent-surfaces/epic.chat", f.admin, nil)
	if code != 200 || out["harness"] != "CLAUDE" {
		t.Fatalf("expected 200 with fallback CLAUDE, got %d %v", code, out)
	}
}
