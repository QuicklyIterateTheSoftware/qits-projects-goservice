package agentconfig_test

import (
	"strings"
	"testing"
)

// TestTheDocumentCarriesTheCredentials: the document is the one answer that
// carries a credential's value, the header a container renders.
//
// Java gap, mirrored: AgentConfigurationController.java line 43
// (@RolesAllowed on the class) admits qits:agent, so any agent token reads
// every credential value. Listed for a ticket.
func TestTheDocumentCarriesTheCredentials(t *testing.T) {
	f := setup(t)
	const secret = "Bearer document-only"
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
	if len(list) != 9 {
		t.Fatal(len(list))
	}
	chat := list[1].(map[string]any)
	servers := chat["externalMcpServers"].([]any)
	weather := servers[1].(map[string]any)
	if chat["configuration"].(map[string]any)["surface"] != "epic.chat" || len(servers) != 2 ||
		servers[0].(map[string]any)["headerValue"] != "" || weather["headerValue"] != secret ||
		weather["headerName"] != "Authorization" || strings.Join(asStrings(weather["allowedTools"]), ",") != "forecast,alerts" {
		t.Fatal(chat)
	}
	// A credential that is gone fails the whole document, naming the key and never a value.
	f.sql("update agent_mcp_credential set value = ' '")
	code, out = f.call("GET", "/agent-configuration", f.admin, nil)
	if code != 500 || !strings.HasPrefix(out["message"].(string), "Could not resolve the credential for MCP server `weather` on surface"+
		" `epic.chat`: credential `env.WEATHER` is not set.") || !strings.HasSuffix(out["message"].(string), "--key env.WEATHER`.") {
		t.Fatal(code, out)
	}
	f.sql("delete from agent_mcp_credential")
	if code, _ := f.call("GET", "/agent-configuration", f.admin, nil); code != 500 {
		t.Fatal(code)
	}
	if strings.Contains(f.logs.String(), "document-only") {
		t.Fatal("a log line carries the secret")
	}
	f.env.Deps.DB.Close()
	if _, err := f.s.Document(bg); err == nil {
		t.Fatal("a closed database")
	}
}

// TestWhoReadsTheSecret pins, per caller kind, whether the document carries
// a credential's value. Java admits five roles on the whole class
// (AgentConfigurationController.java line 43; the GET at line 49 adds no
// rule of its own) and builds one document for all of them
// (AgentMcpCatalogService.resolve, AgentMcpCatalogService.java lines
// 109-137: headerValue is the stored value). Every admitted caller reads the
// value, qits:agent included: a Java gap, mirrored and listed for a ticket.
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
		{[]string{"qits:admin"}, 200, true},
		{[]string{"qits:admin-agent"}, 200, true},
		{[]string{"qits:desk-admin"}, 200, true},
		{[]string{"qits:system"}, 200, true},
		{[]string{"qits:agent"}, 200, true},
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
