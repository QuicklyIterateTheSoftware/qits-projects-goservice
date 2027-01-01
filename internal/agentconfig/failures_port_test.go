package agentconfig_test

import (
	"strings"
	"testing"
)

// seededCatalog is a fixture with a catalog entry naming env.WEATHER.
func seededCatalog(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	if code, _ := f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": "Bearer s3cr3t"}); code != 200 {
		t.Fatal(code)
	}
	if code, _ := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather()); code != 200 {
		t.Fatal(code)
	}
	return f
}

// away takes a table out from under the service for the rest of the test.
func (f *fixture) away(table string) { f.sql("alter table " + table + " rename to " + table + "_away") }

// A read or a write that loses a table halfway answers 500 with nothing of
// a credential in it.
func TestAQueryThatFailsMidwayIsAnError(t *testing.T) {
	system := func(f *fixture) string { return f.env.Idp.Mint(t, "qits:system") }
	for _, c := range []struct {
		table  string
		method string
		path   string
		body   func() any
		bearer func(*fixture) string
	}{
		// The work queue setting (drives dynamic queue-aware surface rendering).
		{"work_queue_setting", "GET", "/agent-surfaces", nil, nil},
		{"work_queue_setting", "GET", "/agent-surfaces/project.delivery", nil, nil},
		{"work_queue_setting", "GET", "/agent-configuration", nil, nil},
		{"work_queue_setting", "GET", "/agent-configuration/document", nil, system},
		// The catalog.
		{"agent_mcp_catalog_entry", "GET", "/agent-mcp-catalog", nil, nil},
		{"agent_mcp_catalog_entry", "GET", "/agent-mcp-catalog/weather", nil, nil},
		{"agent_mcp_catalog_entry", "PUT", "/agent-mcp-catalog/maps", func() any { return map[string]any{"displayName": "Maps", "url": "http://maps.test"} }, nil},
		{"agent_mcp_catalog_entry", "DELETE", "/agent-mcp-catalog/weather", nil, nil},
		{"agent_mcp_catalog_entry", "DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", nil, nil},
		// The credentials.
		{"agent_mcp_credential", "PUT", "/agent-mcp-catalog/weather", func() any { return weather() }, nil},
		{"agent_mcp_credential", "DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", nil, nil},
	} {
		t.Run(c.table+" "+c.method+" "+c.path, func(t *testing.T) {
			f := seededCatalog(t)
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

// The in-process writes and reads of the desk keeper and external MCP resolution fail cleanly.
func TestAnInProcessCallThatFailsMidwayIsAnError(t *testing.T) {
	f := seededCatalog(t)
	f.away("agent_harness_capability")
	if _, err := f.record(report("1", map[string]any{"harness": "AGY"})); err == nil {
		t.Fatal("a report without its table")
	}
	svc := f.s.WithExternalMcpKeys(func(surface string) []string {
		if surface == "epic.chat" {
			return []string{"weather"}
		}
		return nil
	})
	f.away("agent_mcp_credential")
	if _, err := svc.Document(bg); err == nil {
		t.Fatal("document without credential table")
	}
	if _, err := svc.Readout(bg); err == nil {
		t.Fatal("readout without credential table")
	}
	f.away("agent_mcp_catalog_entry")
	if _, err := svc.Surface(bg, "epic.chat"); err == nil {
		t.Fatal("surface without catalog table")
	}
}
