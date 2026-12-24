package agentconfig_test

import (
	"strings"
	"testing"
)

// TestTheDocumentCarriesTheCredentials: the document a container is created
// with is the one shape that carries a credential's value, the header a
// container renders. It is built in process for a desk's spec and never
// answered over HTTP (qits-3435).
func TestTheDocumentCarriesTheCredentials(t *testing.T) {
	f := setup(t)
	const secret = "Bearer document-only"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	f.call("PUT", "/agent-mcp-catalog/maps", f.admin, map[string]any{"displayName": "Maps", "url": "https://maps.test"})
	b := work("")
	b["externalMcpServers"] = []any{"maps", "weather"}
	f.call("PUT", "/agent-surfaces/epic.chat", f.admin, b)
	doc, err := f.s.Document(bg)
	if err != nil || doc.Version != 2 || doc.GeneratedAt == "" || len(doc.Surfaces) != 10 {
		t.Fatal(doc, err)
	}
	chat := doc.Surfaces[1]
	servers := chat.ExternalMcpServers
	if chat.Configuration.Surface != "epic.chat" || len(servers) != 2 || servers[0].HeaderValue != "" ||
		servers[1].HeaderValue != secret || servers[1].HeaderName != "Authorization" ||
		strings.Join(servers[1].AllowedTools, ",") != "forecast,alerts" {
		t.Fatal(chat)
	}
	// A server whose credential is not set is left out and logged; the rest stays.
	for _, gone := range []string{"update agent_mcp_credential set value = ' '", "delete from agent_mcp_credential"} {
		f.sql(gone)
		f.logs.Reset()
		doc, err = f.s.Document(bg)
		if err != nil || doc.Version != 2 || len(doc.Surfaces) != 10 {
			t.Fatal(gone, doc, err)
		}
		servers = doc.Surfaces[1].ExternalMcpServers
		if len(servers) != 1 || servers[0].Key != "maps" {
			t.Fatal(gone, servers)
		}
		logged := f.logs.String()
		if strings.Count(logged, "level=WARN") != 1 || !strings.Contains(logged, "server=weather surface=epic.chat credential=env.WEATHER") ||
			strings.Contains(logged, "document-only") {
			t.Fatal(gone, logged)
		}
		code, out := f.call("GET", "/agent-configuration/document", f.env.Idp.Mint(t, "qits:system"), nil)
		if code != 200 || len(out["surfaces"].([]any)[1].(map[string]any)["externalMcpServers"].([]any)) != 1 {
			t.Fatal(gone, code, out)
		}
	}
	f.env.Deps.DB.Close()
	if _, err := f.s.Document(bg); err == nil {
		t.Fatal("a closed database")
	}
}

// TestTheDoorAnswersNoCredential: GET /agent-configuration answers each
// server's header name and whether its credential is set, never the value
// and no headerValue field (qits-3435; Java
// AgentMcpCatalogControllerTest.theDoorAnswersTheServerWithoutItsCredential).
// A missing credential reads credentialSet false rather than a 500.
func TestTheDoorAnswersNoCredential(t *testing.T) {
	f := setup(t)
	const secret = "Bearer door-never"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	f.call("PUT", "/agent-mcp-catalog/maps", f.admin, map[string]any{"displayName": "Maps", "url": "https://maps.test"})
	b := work("")
	b["externalMcpServers"] = []any{"maps", "weather"}
	f.call("PUT", "/agent-surfaces/epic.chat", f.admin, b)
	code, out := f.call("GET", "/agent-configuration", f.env.Idp.Mint(t, "qits:agent"), nil)
	if code != 200 || out["version"] != float64(2) || out["generatedAt"] == "" {
		t.Fatal(code, out)
	}
	list := out["surfaces"].([]any)
	if len(list) != 10 {
		t.Fatal(len(list))
	}
	chat := list[1].(map[string]any)
	servers := chat["externalMcpServers"].([]any)
	maps, weather := servers[0].(map[string]any), servers[1].(map[string]any)
	_, mapsValue := maps["headerValue"]
	_, weatherValue := weather["headerValue"]
	if chat["configuration"].(map[string]any)["surface"] != "epic.chat" || len(servers) != 2 ||
		mapsValue || weatherValue || maps["credentialSet"] != false || weather["credentialSet"] != true ||
		weather["headerName"] != "Authorization" || weather["url"] != "https://mcp.weather.test/mcp" ||
		strings.Join(asStrings(weather["allowedTools"]), ",") != "forecast,alerts" {
		t.Fatal(chat)
	}
	f.sql("update agent_mcp_credential set value = ' '")
	code, out = f.call("GET", "/agent-configuration", f.admin, nil)
	if code != 200 || out["surfaces"].([]any)[1].(map[string]any)["externalMcpServers"].([]any)[1].(map[string]any)["credentialSet"] != false {
		t.Fatal(code, out)
	}
	f.sql("delete from agent_mcp_credential")
	if code, _ := f.call("GET", "/agent-configuration", f.admin, nil); code != 200 {
		t.Fatal(code)
	}
	f.env.Deps.DB.Close()
	if _, err := f.s.Readout(bg); err == nil {
		t.Fatal("a closed database")
	}
}

// TestWhoReadsTheSecret pins, per caller kind, that GET /agent-configuration
// carries no credential's value. Java admits five roles on the whole class
// (AgentConfigurationController) and, since qits-3435, answers all of them
// the readout, which reads no value: every admitted caller is answered,
// qits:agent included, and none of them reads the secret.
func TestWhoReadsTheSecret(t *testing.T) {
	f := setup(t)
	const secret = "Bearer per-caller-fake"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	b := work("")
	b["externalMcpServers"] = []any{"weather"}
	f.call("PUT", "/agent-surfaces/project.work", f.admin, b)
	for _, c := range []struct {
		roles  []string
		status int
		secret bool
	}{
		{[]string{"qits:admin"}, 200, false},
		{[]string{"qits:admin-agent"}, 200, false},
		{[]string{"qits:desk-admin"}, 200, false},
		{[]string{"qits:system"}, 200, false},
		{[]string{"qits:agent"}, 200, false},
		{[]string{"qits:desk"}, 403, false},
		{nil, 403, false},
	} {
		code, raw := f.env.Call(t, "GET", api+"/agent-configuration", f.env.Idp.Mint(t, c.roles...), nil)
		if code != c.status || strings.Contains(string(raw), secret) != c.secret {
			t.Errorf("%v: %d, secret present %v", c.roles, code, strings.Contains(string(raw), secret))
		}
	}
	if code, raw := f.env.Call(t, "GET", api+"/agent-configuration", "", nil); code != 401 || strings.Contains(string(raw), secret) {
		t.Errorf("no token: %d", code)
	}
}

// TestTheDocumentDoorIsSystemOnly pins that GET /agent-configuration/document
// resolves MCP credentials strictly for qits:system, returns disabledPlugins,
// and refuses every other caller without leaking the secret.
func TestTheDocumentDoorIsSystemOnly(t *testing.T) {
	f := setup(t)
	const secret = "Bearer doc-door-system-only"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	b := work("")
	b["externalMcpServers"] = []any{"weather"}
	b["disabledPlugins"] = []any{"z-plugin", "a-plugin", "z-plugin"}
	f.call("PUT", "/agent-surfaces/project.work", f.admin, b)

	for _, c := range []struct {
		roles  []string
		status int
		secret bool
	}{
		{[]string{"qits:system"}, 200, true},
		{[]string{"qits:admin"}, 403, false},
		{[]string{"qits:admin-agent"}, 403, false},
		{[]string{"qits:desk-admin"}, 403, false},
		{[]string{"qits:agent"}, 403, false},
		{[]string{"qits:desk"}, 403, false},
		{nil, 403, false},
	} {
		code, raw := f.env.Call(t, "GET", api+"/agent-configuration/document", f.env.Idp.Mint(t, c.roles...), nil)
		if code != c.status || strings.Contains(string(raw), secret) != c.secret {
			t.Errorf("%v: %d, secret present %v", c.roles, code, strings.Contains(string(raw), secret))
		}
	}
	if code, raw := f.env.Call(t, "GET", api+"/agent-configuration/document", "", nil); code != 401 || strings.Contains(string(raw), secret) {
		t.Errorf("no token: %d", code)
	}
	code, out := f.call("GET", "/agent-configuration/document", f.env.Idp.Mint(t, "qits:system"), nil)
	if code != 200 || out["version"] != float64(2) || out["generatedAt"] == "" {
		t.Fatal(code, out)
	}
	list := out["surfaces"].([]any)
	if len(list) != 10 {
		t.Fatal(len(list))
	}
	pwCfg := list[0].(map[string]any)["configuration"].(map[string]any)
	if got := strings.Join(asStrings(pwCfg["disabledPlugins"]), ","); got != "a-plugin,z-plugin" {
		t.Fatalf("project.work disabledPlugins: %q", got)
	}
	paCfg := list[9].(map[string]any)["configuration"].(map[string]any)
	if paCfg["surface"] != "project.agent" ||
		strings.Join(asStrings(paCfg["disabledPlugins"]), ",") != "gopls-lsp@claude-plugins-official,jdtls-lsp@claude-plugins-official,typescript-lsp@claude-plugins-official" {
		t.Fatalf("project.agent: %+v", paCfg)
	}
	// GET /agent-configuration still never leaks the secret to qits:system.
	if code, raw := f.env.Call(t, "GET", api+"/agent-configuration", f.env.Idp.Mint(t, "qits:system"), nil); code != 200 || strings.Contains(string(raw), secret) {
		t.Fatalf("readout leaked secret to qits:system: %d", code)
	}
}

// TestTheSpecsDocumentIsStable: the document a desk's spec carries is dated
// by the newest surface revision outside the guide, so it moves only when a
// surface does.
func TestTheSpecsDocumentIsStable(t *testing.T) {
	f := setup(t)
	doc, err := f.s.DocumentForSpec(bg)
	if err != nil || doc.GeneratedAt != "" {
		t.Fatal(doc.GeneratedAt, err)
	}
	f.sql("insert into agent_surface_configuration_revision (id, surface_key, changed_by, changed_at, snapshot) values" +
		" ('00000000-0000-4000-8000-000000000001', 'epic.chat', 'x', '2026-01-02T00:00:00Z', '{}')," +
		" ('00000000-0000-4000-8000-000000000002', 'guide.flow', 'x', '2026-02-02T00:00:00Z', '{}')")
	doc, err = f.s.DocumentForSpec(bg)
	if err != nil || doc.GeneratedAt != "2026-01-02T00:00:00Z" {
		t.Fatal(doc.GeneratedAt, err)
	}
	f.env.Deps.DB.Close()
	if _, err := f.s.DocumentForSpec(bg); err == nil {
		t.Fatal("a closed database")
	}
}
