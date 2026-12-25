package agentconfig_test

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
)

// attached is a fixture whose epic.chat attaches the weather entry, which
// names the credential env.WEATHER.
func attached(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	if code, _ := f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": "Bearer s3cr3t"}); code != 200 {
		t.Fatal(code)
	}
	if code, _ := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather()); code != 200 {
		t.Fatal(code)
	}
	b := work("")
	b["externalMcpServers"] = []any{"weather"}
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, b); code != 200 {
		t.Fatal(code)
	}
	return f
}

// away takes a table out from under the service for the rest of the test.
func (f *fixture) away(table string) { f.sql("alter table " + table + " rename to " + table + "_away") }

// A read or a write that loses a table halfway answers 500 with nothing of
// a credential in it, and a failed write leaves the stored state as it was.
func TestAQueryThatFailsMidwayIsAnError(t *testing.T) {
	system := func(f *fixture) string { return f.env.Idp.Mint(t, "qits:system") }
	for _, c := range []struct {
		table  string
		method string
		path   string
		body   func() any
		bearer func(*fixture) string
	}{
		// The surfaces' built-in attachments.
		{"agent_surface_mcp_attachment", "GET", "/agent-surfaces", nil, nil},
		{"agent_surface_mcp_attachment", "GET", "/agent-surfaces/epic.chat", nil, nil},
		{"agent_surface_mcp_attachment", "PUT", "/agent-surfaces/epic.agent", func() any { return work("") }, nil},
		// The external attachments.
		{"agent_surface_external_mcp_attachment", "GET", "/agent-surfaces", nil, nil},
		{"agent_surface_external_mcp_attachment", "GET", "/agent-surfaces/epic.chat", nil, nil},
		{"agent_surface_external_mcp_attachment", "GET", "/agent-configuration", nil, nil},
		{"agent_surface_external_mcp_attachment", "GET", "/agent-configuration/document", nil, system},
		{"agent_surface_external_mcp_attachment", "PUT", "/agent-surfaces/epic.agent", func() any { return work("") }, nil},
		{"agent_surface_external_mcp_attachment", "PUT", "/agent-surfaces/epic.agent", func() any {
			b := work("")
			b["externalMcpServers"] = []any{"weather"}
			return b
		}, nil},
		{"agent_surface_external_mcp_attachment", "GET", "/agent-mcp-catalog/weather", nil, nil},
		{"agent_surface_external_mcp_attachment", "DELETE", "/agent-mcp-catalog/weather", nil, nil},
		// The catalog.
		{"agent_mcp_catalog_entry", "GET", "/agent-mcp-catalog", nil, nil},
		{"agent_mcp_catalog_entry", "GET", "/agent-mcp-catalog/weather", nil, nil},
		{"agent_mcp_catalog_entry", "GET", "/agent-surfaces/epic.chat", nil, nil},
		{"agent_mcp_catalog_entry", "PUT", "/agent-surfaces/epic.agent", func() any { return work("") }, nil},
		{"agent_mcp_catalog_entry", "PUT", "/agent-mcp-catalog/maps", func() any { return map[string]any{"displayName": "Maps", "url": "http://maps.test"} }, nil},
		{"agent_mcp_catalog_entry", "DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", nil, nil},
		// The credentials.
		{"agent_mcp_credential", "GET", "/agent-configuration", nil, nil},
		{"agent_mcp_credential", "GET", "/agent-configuration/document", nil, system},
		{"agent_mcp_credential", "PUT", "/agent-mcp-catalog/weather", func() any { return weather() }, nil},
		{"agent_mcp_credential", "DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", nil, nil},
		// The rows themselves.
		{"agent_surface_configuration", "PUT", "/agent-surfaces/epic.agent", func() any { return work("") }, nil},
		{"agent_surface_configuration_revision", "PUT", "/agent-surfaces/epic.agent", func() any { return work("") }, nil},
		{"agent_surface_configuration_revision", "GET", "/agent-configuration/document", nil, system},
	} {
		t.Run(c.table+" "+c.method+" "+c.path, func(t *testing.T) {
			f := attached(t)
			if c.table == "agent_surface_external_mcp_attachment" && c.path == "/agent-configuration" {
				// The readout reads the attachments of the unstored surfaces itself.
				f.sql("delete from agent_surface_configuration")
			}
			f.away(c.table)
			bearer := f.admin
			if c.bearer != nil {
				bearer = c.bearer(f)
			}
			var body any
			if c.body != nil {
				body = c.body()
			}
			code, raw := f.env.Call(t, c.method, api+c.path, bearer, body)
			if code != 500 || strings.Contains(string(raw), "s3cr3t") {
				t.Fatalf("%d %s", code, raw)
			}
		})
	}
}

// The in-process writes of the boot and of the desk keeper fail the same way.
func TestAnInProcessWriteThatFailsMidwayIsAnError(t *testing.T) {
	f := attached(t)
	f.away("agent_harness_capability")
	if _, err := f.record(report("1", map[string]any{"harness": "KIMI"})); err == nil {
		t.Fatal("a report without its table")
	}
	f.sql("update agent_surface_configuration set system_prompt = 'old' where surface_key = 'epic.chat'")
	f.away("agent_surface_mcp_attachment")
	if wrote, err := f.s.ReplaceSystemPromptIfUnedited(bg, "epic.chat", "old", "new"); wrote || err == nil {
		t.Fatal(wrote, err)
	}
	f.sql("alter table agent_surface_mcp_attachment_away rename to agent_surface_mcp_attachment")
	f.away("agent_mcp_catalog_entry")
	saved := agentdefaults.Shipped("epic.agent")
	saved.ExternalMcpServers = []agentdefaults.CatalogEntry{{Key: "weather"}}
	if _, err := f.s.Save(bg, "epic.agent", saved, nil); err == nil {
		t.Fatal("a save whose read-back fails")
	}
	if _, err := f.s.Surface(bg, "epic.agent"); err != nil {
		t.Fatal(err)
	}
}
