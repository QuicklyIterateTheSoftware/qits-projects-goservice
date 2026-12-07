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
