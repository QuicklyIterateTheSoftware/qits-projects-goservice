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

func surfaces(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	var list []map[string]any
	for _, s := range out["surfaces"].([]any) {
		list = append(list, s.(map[string]any))
	}
	return list
}

func TestTheListReturnsOnlyCodeDefinedShippedSurfaces(t *testing.T) {
	f := setup(t)
	// Legacy rows in agent_surface_configuration (including unknown or KIMI rows) are ignored.
	f.sql(`insert into agent_surface_configuration (surface_key, harness, model, effort, remote_control, permission_mode,
		activity_tracking, system_prompt, initial_prompt, disabled_plugins, created_at, updated_at)
		values ('epic.chat', 'KIMI', 'legacy', 'low', false, 'PROMPT', false, 'stale override', 'stale', '{}', now(), now()),
		       ('zz.legacy', 'CLAUDE', '', '', false, 'SKIP_PERMISSIONS', true, 'legacy', '', '{}', now(), now())`)

	code, out := f.call("GET", "/agent-surfaces", f.env.Idp.Mint(t, "qits:agent"), nil)
	list := surfaces(t, out)
	if code != 200 || len(list) != 10 || out["builtInServers"].([]any)[0] != "qits" {
		t.Fatal(code, out)
	}
	for i, s := range list {
		if s["surface"] != agentdefaults.Surfaces()[i] || s["shipped"] != true {
			t.Errorf("surface %d: %+v", i, s)
		}
	}
	if list[1]["harness"] != "CLAUDE" || list[1]["systemPrompt"] == "stale override" {
		t.Fatalf("epic.chat read legacy DB row: %+v", list[1])
	}
	pa := list[9]
	if pa["surface"] != "project.agent" ||
		strings.Join(asStrings(pa["disabledPlugins"]), ",") != "gopls-lsp@claude-plugins-official,jdtls-lsp@claude-plugins-official,typescript-lsp@claude-plugins-official" {
		t.Fatalf("project.agent: %+v", pa)
	}
}

func TestAReadNever404s(t *testing.T) {
	f := setup(t)
	_, out := f.call("GET", "/agent-surfaces/nobody.knows", f.admin, nil)
	if out["surface"] != "nobody.knows" || out["shipped"] != true || len(out["mcpServers"].([]any)) != 0 {
		t.Fatal(out)
	}
	_, out = f.call("GET", "/agent-surfaces/%20project.delivery%20", f.admin, nil)
	if out["surface"] != "project.delivery" || out["shipped"] != true || out["initialPrompt"] != "" {
		t.Fatal(out)
	}
	_, out = f.call("GET", "/agent-surfaces/guide.flow", f.admin, nil)
	if !strings.HasPrefix(out["systemPrompt"].(string), "# Development flow") || out["activityTracking"] != false || out["shipped"] != true {
		t.Fatal(out)
	}
	if code, out := f.call("GET", "/agent-surfaces/%20", f.admin, nil); code != 400 || out["message"] != "surface is required" {
		t.Fatal(code, out)
	}
}

// qits-6153: legacy project.ui-builder resolves to canonical project.refiner on
// single-surface reads, while the surface list and configuration document list
// only canonical project.refiner.
func TestLegacyUIBuilderSurfaceAliasesToRefiner(t *testing.T) {
	f := setup(t)
	code, alias := f.call("GET", "/agent-surfaces/project.ui-builder", f.admin, nil)
	if code != 200 || alias["surface"] != agentdefaults.ProjectRefiner || alias["shipped"] != true ||
		alias["systemPrompt"] != agentdefaults.Shipped(agentdefaults.ProjectRefiner).SystemPrompt {
		t.Fatalf("GET project.ui-builder: code=%d out=%+v", code, alias)
	}
	c, err := f.s.Surface(bg, " project.ui-builder ")
	if err != nil || c.Surface != agentdefaults.ProjectRefiner || c.SystemPrompt != agentdefaults.Shipped(agentdefaults.ProjectRefiner).SystemPrompt {
		t.Fatalf("Surface(project.ui-builder): err=%v cfg=%+v", err, c)
	}
	code, listed := f.call("GET", "/agent-surfaces", f.admin, nil)
	if code != 200 {
		t.Fatal(code, listed)
	}
	var seenRefiner, seenLegacy bool
	for _, s := range surfaces(t, listed) {
		switch s["surface"] {
		case agentdefaults.ProjectRefiner:
			seenRefiner = true
		case "project.ui-builder":
			seenLegacy = true
		}
	}
	if !seenRefiner || seenLegacy {
		t.Fatalf("list: seenRefiner=%v seenLegacy=%v", seenRefiner, seenLegacy)
	}
	doc, err := f.s.Document(bg)
	if err != nil {
		t.Fatal(err)
	}
	seenRefiner, seenLegacy = false, false
	for _, s := range doc.Surfaces {
		switch s.Configuration.Surface {
		case agentdefaults.ProjectRefiner:
			seenRefiner = true
		case "project.ui-builder":
			seenLegacy = true
		}
	}
	if !seenRefiner || seenLegacy {
		t.Fatalf("document: seenRefiner=%v seenLegacy=%v", seenRefiner, seenLegacy)
	}
}

func TestWriteAndRevisionEndpointsAreRetired(t *testing.T) {
	f := setup(t)
	code, _ := f.env.Call(t, "PUT", api+"/agent-surfaces/project.work", f.admin, map[string]any{
		"harness": "CLAUDE", "permissionMode": "SKIP_PERMISSIONS",
	})
	if code != 404 && code != 405 {
		t.Fatalf("PUT /agent-surfaces/{surface} answered %d, want 404 or 405", code)
	}
	code, _ = f.env.Call(t, "GET", api+"/agent-surfaces/project.work/revisions", f.admin, nil)
	if code != 404 && code != 405 {
		t.Fatalf("GET /agent-surfaces/{surface}/revisions answered %d, want 404 or 405", code)
	}
}

// qits-5423, qits-6154: project.delivery and guide.desk render dynamically from
// work_queue_setting without any boot pass or DB surface rows.
func TestSurfacesRenderQueueModeDynamically(t *testing.T) {
	f := setup(t)
	for _, mode := range []string{"OFF", "ON", "DRY", "ON", "OFF"} {
		f.sql("insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('" + mode + "', 10, 5, 1, 'x', 'x', now())")
		on := mode == "ON"
		for _, key := range []string{agentdefaults.ProjectDelivery, agentdefaults.GuideKey("desk")} {
			code, out := f.call("GET", "/agent-surfaces/"+key, f.admin, nil)
			want := agentdefaults.ShippedForQueue(key, on).SystemPrompt
			if code != 200 || out["shipped"] != true || out["systemPrompt"] != want {
				t.Errorf("%s %s: code=%d shipped=%v match=%v", mode, key, code, out["shipped"], out["systemPrompt"] == want)
			}
		}
		code, listed := f.call("GET", "/agent-surfaces", f.admin, nil)
		if code != 200 || surfaces(t, listed)[7]["systemPrompt"] != agentdefaults.ShippedForQueue(agentdefaults.ProjectDelivery, on).SystemPrompt {
			t.Errorf("%s list project.delivery mismatch", mode)
		}
	}
}

func TestCodeDeclaredExternalMcpAttachmentsResolveAndSkipMissing(t *testing.T) {
	f := setup(t)
	f.sql("insert into agent_mcp_catalog_entry (catalog_key, display_name, url, header_name, credential_key, allowed_tools, created_at, updated_at) " +
		"values ('maps', 'Maps', 'https://m', '', '', 'search', now(), now())")
	svc := f.s.WithExternalMcpKeys(func(surface string) []string {
		if surface == "epic.chat" {
			return []string{"maps", "gone"}
		}
		return nil
	})
	c, err := svc.Surface(bg, "epic.chat")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.ExternalMcpServers) != 1 || c.ExternalMcpServers[0].Key != "maps" ||
		len(c.ExternalMcpServers[0].AttachedBy) != 0 ||
		strings.Join(c.ExternalMcpServers[0].AllowedTools, ",") != "search" {
		t.Fatalf("unexpected external servers: %+v", c.ExternalMcpServers)
	}
	if !strings.Contains(f.logs.String(), "no longer exists") {
		t.Fatalf("expected missing entry warning, got: %s", f.logs.String())
	}
}

func TestADatabaseThatFailsIsAnError(t *testing.T) {
	f := setup(t)
	f.env.Deps.DB.Close()
	if _, err := f.s.Surfaces(bg); err == nil {
		t.Fatal("list")
	}
	if _, err := f.s.Surface(bg, "x"); err == nil {
		t.Fatal("get")
	}
	if code, _ := f.call("GET", "/agent-surfaces", f.admin, nil); code != 500 {
		t.Fatal(code)
	}
}

func ptr[T any](v T) *T { return &v }
