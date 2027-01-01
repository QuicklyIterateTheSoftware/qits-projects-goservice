package agentconfig_test

import (
	"strings"
	"testing"
)

// TestTheDocumentCarriesTheCredentials: the document a container is created
// with is the one shape that carries a credential's value, the header a
// container renders.
func TestTheDocumentCarriesTheCredentials(t *testing.T) {
	f := setup(t)
	const secret = "Bearer document-only"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	f.call("PUT", "/agent-mcp-catalog/maps", f.admin, map[string]any{"displayName": "Maps", "url": "https://maps.test"})
	svc := f.s.WithExternalMcpKeys(func(surface string) []string {
		if surface == "epic.chat" {
			return []string{"maps", "weather"}
		}
		return nil
	})
	doc, err := svc.Document(bg)
	if err != nil || doc.Version != 2 || doc.GeneratedAt == "" || len(doc.Surfaces) != 10 {
		t.Fatal(doc, err)
	}
	chat := doc.Surfaces[1]
	servers := chat.ExternalMcpServers
	if chat.Configuration.Surface != "epic.chat" || !chat.Configuration.Shipped || len(servers) != 2 || servers[0].HeaderValue != "" ||
		servers[1].HeaderValue != secret || servers[1].HeaderName != "Authorization" ||
		strings.Join(servers[1].AllowedTools, ",") != "forecast,alerts" {
		t.Fatal(chat)
	}
	// A server whose credential is not set is left out and logged; the rest stays.
	for _, gone := range []string{"update agent_mcp_credential set value = ' '", "delete from agent_mcp_credential"} {
		f.sql(gone)
		f.logs.Reset()
		doc, err = svc.Document(bg)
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
	}
	f.env.Deps.DB.Close()
	if _, err := svc.Document(bg); err == nil {
		t.Fatal("a closed database")
	}
}

// TestTheDoorAnswersNoCredential: GET /agent-configuration answers each
// server's header name and whether its credential is set, never the value
// and no headerValue field (qits-3435).
func TestTheDoorAnswersNoCredential(t *testing.T) {
	f := setup(t)
	const secret = "Bearer door-never"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	f.call("PUT", "/agent-mcp-catalog/maps", f.admin, map[string]any{"displayName": "Maps", "url": "https://maps.test"})
	code, out := f.call("GET", "/agent-configuration", f.env.Idp.Mint(t, "qits:agent"), nil)
	if code != 200 || out["version"] != float64(2) || out["generatedAt"] == "" {
		t.Fatal(code, out)
	}
	list := out["surfaces"].([]any)
	if len(list) != 10 {
		t.Fatal(len(list))
	}
	for i, raw := range list {
		cfg := raw.(map[string]any)["configuration"].(map[string]any)
		if cfg["shipped"] != true {
			t.Errorf("surface %d shipped != true: %+v", i, cfg)
		}
	}
	// With code-declared external MCP servers, Readout exposes credentialSet without the secret.
	svc := f.s.WithExternalMcpKeys(func(surface string) []string {
		if surface == "epic.chat" {
			return []string{"maps", "weather"}
		}
		return nil
	})
	ro, err := svc.Readout(bg)
	if err != nil || ro.Version != 2 || ro.GeneratedAt == "" || len(ro.Surfaces) != 10 {
		t.Fatal(ro, err)
	}
	servers := ro.Surfaces[1].ExternalMcpServers
	if len(servers) != 2 || servers[0].CredentialSet || !servers[1].CredentialSet ||
		servers[1].HeaderName != "Authorization" || servers[1].URL != "https://mcp.weather.test/mcp" ||
		strings.Join(servers[1].AllowedTools, ",") != "forecast,alerts" {
		t.Fatal(servers)
	}
	f.sql("update agent_mcp_credential set value = ' '")
	ro, err = svc.Readout(bg)
	if err != nil || ro.Surfaces[1].ExternalMcpServers[1].CredentialSet {
		t.Fatal(ro, err)
	}
	f.sql("delete from agent_mcp_credential")
	if _, err := svc.Readout(bg); err != nil {
		t.Fatal(err)
	}
	f.env.Deps.DB.Close()
	if _, err := svc.Readout(bg); err == nil {
		t.Fatal("a closed database")
	}
}

// TestWhoReadsTheSecret pins, per caller kind, that GET /agent-configuration
// carries no credential's value.
func TestWhoReadsTheSecret(t *testing.T) {
	f := setup(t)
	const secret = "Bearer per-caller-fake"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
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
// is strictly for qits:system, returns deterministic output with all 10
// surfaces and project.agent's 3 disabledPlugins, and refuses every other caller.
func TestTheDocumentDoorIsSystemOnly(t *testing.T) {
	f := setup(t)
	const secret = "Bearer doc-door-system-only"
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather())

	for _, c := range []struct {
		roles  []string
		status int
	}{
		{[]string{"qits:system"}, 200},
		{[]string{"qits:admin"}, 403},
		{[]string{"qits:admin-agent"}, 403},
		{[]string{"qits:desk-admin"}, 403},
		{[]string{"qits:agent"}, 403},
		{[]string{"qits:desk"}, 403},
		{nil, 403},
	} {
		code, raw := f.env.Call(t, "GET", api+"/agent-configuration/document", f.env.Idp.Mint(t, c.roles...), nil)
		if code != c.status {
			t.Errorf("%v: %d, want %d", c.roles, code, c.status)
		}
		if c.status != 200 && strings.Contains(string(raw), secret) {
			t.Errorf("%v leaked secret", c.roles)
		}
	}
	if code, raw := f.env.Call(t, "GET", api+"/agent-configuration/document", "", nil); code != 401 || strings.Contains(string(raw), secret) {
		t.Errorf("no token: %d", code)
	}
	code, out := f.call("GET", "/agent-configuration/document", f.env.Idp.Mint(t, "qits:system"), nil)
	if code != 200 || out["version"] != float64(2) || out["generatedAt"] != "" {
		t.Fatal(code, out)
	}
	list := out["surfaces"].([]any)
	if len(list) != 10 {
		t.Fatal(len(list))
	}
	paCfg := list[9].(map[string]any)["configuration"].(map[string]any)
	if paCfg["surface"] != "project.agent" || paCfg["shipped"] != true ||
		strings.Join(asStrings(paCfg["disabledPlugins"]), ",") != "gopls-lsp@claude-plugins-official,jdtls-lsp@claude-plugins-official,typescript-lsp@claude-plugins-official" {
		t.Fatalf("project.agent: %+v", paCfg)
	}
	// GET /agent-configuration still never leaks the secret to qits:system.
	if code, raw := f.env.Call(t, "GET", api+"/agent-configuration", f.env.Idp.Mint(t, "qits:system"), nil); code != 200 || strings.Contains(string(raw), secret) {
		t.Fatalf("readout leaked secret to qits:system: %d", code)
	}
}

// TestTheSpecsDocumentIsStable: DocumentForSpec always leaves generatedAt
// empty so the container spec hash is deterministic regardless of legacy
// revision rows (qits-6154).
func TestTheSpecsDocumentIsStable(t *testing.T) {
	f := setup(t)
	doc, err := f.s.DocumentForSpec(bg)
	if err != nil || doc.GeneratedAt != "" || len(doc.Surfaces) != 10 {
		t.Fatal(doc.GeneratedAt, len(doc.Surfaces), err)
	}
	f.sql("insert into agent_surface_configuration_revision (id, surface_key, changed_by, changed_at, snapshot) values" +
		" ('00000000-0000-4000-8000-000000000001', 'epic.chat', 'x', '2026-01-02T00:00:00Z', '{}')")
	doc2, err := f.s.DocumentForSpec(bg)
	if err != nil || doc2.GeneratedAt != "" {
		t.Fatal(doc2.GeneratedAt, err)
	}
	f.env.Deps.DB.Close()
	if _, err := f.s.DocumentForSpec(bg); err == nil {
		t.Fatal("a closed database")
	}
}
