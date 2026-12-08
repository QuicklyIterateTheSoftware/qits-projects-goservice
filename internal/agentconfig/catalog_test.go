package agentconfig_test

import (
	"strings"
	"testing"
)

// weather is a valid entry presenting env.WEATHER as its Authorization header.
func weather() map[string]any {
	return map[string]any{"displayName": " Weather ", "url": " https://mcp.weather.test/mcp ", "headerName": " Authorization ",
		"credentialKey": " env.WEATHER ", "allowedTools": []any{"forecast", "alerts"}}
}

func TestTheCatalog(t *testing.T) {
	f := setup(t)
	if code, out := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, weather()); code != 400 ||
		!strings.HasPrefix(out["message"].(string), "No credential is set under `env.WEATHER`.") {
		t.Fatal(code, out)
	}
	if code, out := f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": "Bearer one"}); code != 200 ||
		out["key"] != "env.WEATHER" || out["updatedBy"] != "dev" || out["updatedAt"] == nil || len(out) != 3 {
		t.Fatal(code, out)
	}
	code, out := f.call("PUT", "/agent-mcp-catalog/%20weather%20", f.admin, weather())
	if code != 200 || out["key"] != "weather" || out["displayName"] != "Weather" || out["url"] != "https://mcp.weather.test/mcp" ||
		out["headerName"] != "Authorization" || out["credentialKey"] != "env.WEATHER" || len(out["allowedTools"].([]any)) != 2 ||
		len(out["attachedBy"].([]any)) != 0 {
		t.Fatal(code, out)
	}
	// An entry without a credential, and one replaced.
	if code, _ := f.call("PUT", "/agent-mcp-catalog/maps", f.admin, map[string]any{"displayName": "Maps", "url": "http://maps.test"}); code != 200 {
		t.Fatal(code)
	}
	b := weather()
	b["displayName"] = "Weather 2"
	if code, out := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, b); code != 200 || out["displayName"] != "Weather 2" {
		t.Fatal(code, out)
	}
	// Attached, the entry names its surfaces, and its delete is refused.
	surface := work("")
	surface["externalMcpServers"] = []any{"weather"}
	for _, s := range []string{"epic.chat", "project.work"} {
		if code, _ := f.call("PUT", "/agent-surfaces/"+s, f.admin, surface); code != 200 {
			t.Fatal(code)
		}
	}
	code, out = f.call("GET", "/agent-mcp-catalog", f.env.Idp.Mint(t, "qits:agent"), nil)
	entries := out["entries"].([]any)
	if code != 200 || len(entries) != 2 || entries[0].(map[string]any)["key"] != "maps" ||
		strings.Join(asStrings(entries[1].(map[string]any)["attachedBy"]), ",") != "epic.chat,project.work" ||
		strings.Join(asStrings(out["reservedKeys"]), ",") != "repository,observability,actions,qits" {
		t.Fatal(code, out)
	}
	if _, out := f.call("GET", "/agent-mcp-catalog/weather", f.admin, nil); len(out["attachedBy"].([]any)) != 2 {
		t.Fatal(out)
	}
	if code, out := f.call("DELETE", "/agent-mcp-catalog/weather", f.admin, nil); code != 400 ||
		!strings.HasPrefix(out["message"].(string), "`weather` is still attached by epic.chat, project.work. Detach it") {
		t.Fatal(code, out)
	}
	surface["externalMcpServers"] = []any{}
	for _, s := range []string{"epic.chat", "project.work"} {
		f.call("PUT", "/agent-surfaces/"+s, f.admin, surface)
	}
	if code, _ := f.call("DELETE", "/agent-mcp-catalog/%20weather", f.admin, nil); code != 204 {
		t.Fatal(code)
	}
	if code, out := f.call("DELETE", "/agent-mcp-catalog/weather", f.admin, nil); code != 404 || out["message"] != "No MCP catalog entry: weather" {
		t.Fatal(code, out)
	}
	// The 404 of a read names the key as it was asked for, as Java's does.
	if code, out := f.call("GET", "/agent-mcp-catalog/%20weather", f.admin, nil); code != 404 || out["message"] != "No MCP catalog entry:  weather" {
		t.Fatal(code, out)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if code, out := f.call(m, "/agent-mcp-catalog/%20", f.admin, nil); code != 400 || out["message"] != "A catalog key is required" {
			t.Fatal(m, code, out)
		}
	}
}

func asStrings(v any) []string {
	var out []string
	for _, e := range v.([]any) {
		out = append(out, e.(string))
	}
	return out
}

func TestTheCatalogRefusesWhatCannotBeRendered(t *testing.T) {
	f := setup(t)
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": "v"})
	with := func(k string, v any) map[string]any {
		b := weather()
		b[k] = v
		return b
	}
	long := strings.Repeat("é", 201)
	for _, c := range []struct {
		key  string
		body any
		want string
	}{
		{"QITS", weather(), "`QITS` is a reserved MCP server key (repository, observability, actions, qits belong to this platform"},
		{"actions", weather(), "`actions` is a reserved MCP server key"},
		{"credentials", weather(), "`credentials` is not a catalog key: /agent-mcp-catalog/credentials is where"},
		{"Weather", weather(), "Not a valid catalog key: Weather. It must be lower case"},
		{"weather-", weather(), "Not a valid catalog key: weather-."},
		{"weather", with("headerName", "Auth orization"), "Not a valid header name: Auth orization. It must be a single HTTP token."},
		{"weather", with("headerName", "Host"), "`Host` is not a header a catalog entry may set — it steers the transport."},
		{"weather", with("headerName", ""), "A header name and a credential key go together: set both, or neither."},
		{"weather", with("credentialKey", nil), "A header name and a credential key go together"},
		{"weather", with("credentialKey", "WEATHER"), "Not a valid credential key: WEATHER. It is spelled `env.<VAR>`"},
		{"weather", with("url", nil), "A URL is required"},
		{"weather", with("url", "https://x/"+strings.Repeat("a", 2000)), "The URL is longer than 2000 characters"},
		{"weather", with("url", "https://x/a b"), "Not a valid URL: https://x/a b ("},
		{"weather", with("url", "http://[::1"), "Not a valid URL: http://[::1 ("},
		{"weather", with("url", "stdio:/bin/server"), "Not an http(s) URL: stdio:/bin/server."},
		{"weather", with("url", "https:///path"), "The URL names no host: https:///path"},
		{"weather", with("displayName", "  "), "A display name is required"},
		{"weather", with("displayName", long), "The display name is longer than 200 characters"},
		{"weather", with("credentialKey", "env.OTHER"), "No credential is set under `env.OTHER`."},
		{"weather", `{"url": 1}`, "The request body is not valid JSON"},
	} {
		code, out := f.call("PUT", "/agent-mcp-catalog/"+c.key, f.admin, c.body)
		if code != 400 || !strings.HasPrefix(out["message"].(string), c.want) {
			t.Errorf("%s %v: %d %v", c.key, c.body, code, out)
		}
	}
	// Java counts UTF-16 code units: 200 of them is still fine.
	if code, out := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, with("displayName", strings.Repeat("é", 200))); code != 200 {
		t.Fatal(code, out)
	}
	// A null tool is stored as Java's String.join writes it.
	if _, out := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, with("allowedTools", []any{"a", nil})); strings.Join(asStrings(out["allowedTools"]), ",") != "a,null" {
		t.Fatal(out)
	}
	// An empty body names nothing: the key is checked first, then the URL.
	if code, out := f.call("PUT", "/agent-mcp-catalog/weather", f.admin, nil); code != 400 || out["message"] != "A URL is required" {
		t.Fatal(code, out)
	}
}

func TestTheCredentials(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		key  string
		body any
		want string
		code int
	}{
		{"WEATHER", map[string]any{"value": "v"}, "Not a valid credential key: WEATHER.", 400},
		{"%20", map[string]any{"value": "v"}, "A credential key is required", 400},
		{"env.WEATHER", nil, "A credential value is required. To remove `env.WEATHER`, delete it instead.", 400},
		{"env.WEATHER", map[string]any{"value": " \t"}, "A credential value is required.", 400},
		{"env.WEATHER", map[string]any{"value": strings.Repeat("x", 16*1024+1)}, "The credential value is longer than 16384 characters", 400},
		{"env.WEATHER", `{"value": secret}`, "The request body is not a JSON object with a string value.", 400},
		{"env.WEATHER", `{"value": ["secret"]}`, "The request body is not a JSON object with a string value.", 400},
	} {
		code, out := f.call("PUT", "/agent-mcp-catalog/credentials/"+c.key, f.admin, c.body)
		if code != c.code || !strings.HasPrefix(out["message"].(string), c.want) {
			t.Errorf("%s %v: %d %v", c.key, c.body, code, out)
		}
	}
	if code, _ := f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": strings.Repeat("x", 16*1024)}); code != 200 {
		t.Fatal(code)
	}
	f.call("PUT", "/agent-mcp-catalog/credentials/env.A_1", f.admin, map[string]any{"value": "a"})
	code, out := f.call("GET", "/agent-mcp-catalog/credentials", f.env.Idp.Mint(t, "qits:agent"), nil)
	list := out["credentials"].([]any)
	if code != 200 || len(list) != 2 || list[0].(map[string]any)["key"] != "env.A_1" || len(list[0].(map[string]any)) != 3 {
		t.Fatal(code, out)
	}
	if code, _ := f.call("DELETE", "/agent-mcp-catalog/credentials/env.A_1", f.admin, nil); code != 204 {
		t.Fatal(code)
	}
	if code, out := f.call("DELETE", "/agent-mcp-catalog/credentials/%20env.A_1", f.admin, nil); code != 404 || out["message"] != "No MCP credential: env.A_1" {
		t.Fatal(code, out)
	}
	if code, _ := f.call("DELETE", "/agent-mcp-catalog/credentials/A_1", f.admin, nil); code != 400 {
		t.Fatal(code)
	}
}

// TestACredentialAnEntryNamesIsNotDeleted: a credential a catalog entry
// still names is a 400 naming every such entry, and stays (qits-3436).
func TestACredentialAnEntryNamesIsNotDeleted(t *testing.T) {
	f := setup(t)
	f.call("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": "v"})
	f.sql("insert into agent_mcp_catalog_entry (catalog_key, display_name, url, header_name, credential_key, allowed_tools, created_at, updated_at) " +
		"values ('weather', 'Weather', 'https://w', 'Authorization', 'env.WEATHER', '', now(), now()), " +
		"('maps', 'Maps', 'https://m', 'Authorization', 'env.WEATHER', '', now(), now())")
	if code, out := f.call("DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, nil); code != 400 ||
		!strings.HasPrefix(out["message"].(string), "`env.WEATHER` is still named by the catalog entries maps, weather.") {
		t.Fatal(code, out)
	}
	if _, out := f.call("GET", "/agent-mcp-catalog/credentials", f.admin, nil); len(out["credentials"].([]any)) != 1 {
		t.Fatal("the refused delete removed the credential", out)
	}
	f.sql("delete from agent_mcp_catalog_entry")
	if code, _ := f.call("DELETE", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, nil); code != 204 {
		t.Fatal(code)
	}
}

// TestNoAnswerLogOrEventCarriesASecret: a credential's value leaves only in
// the agent configuration document (document_test.go), never in an
// editor's answer, a revision snapshot, a log line, an event or an error.
func TestNoAnswerLogOrEventCarriesASecret(t *testing.T) {
	f := setup(t)
	const secret = "Bearer s3cr3t-VALUE-9f2c"
	agent := f.env.Idp.Mint(t, "qits:agent")
	var answers []string
	record := func(method, path, bearer string, body any) {
		_, raw := f.env.Call(t, method, api+path, bearer, body)
		answers = append(answers, string(raw))
	}
	record("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret})
	record("PUT", "/agent-mcp-catalog/weather", f.admin, weather())
	surface := work("")
	surface["externalMcpServers"] = []any{"weather"}
	record("PUT", "/agent-surfaces/epic.chat", f.admin, surface)
	for _, p := range []string{"/agent-mcp-catalog", "/agent-mcp-catalog/weather", "/agent-mcp-catalog/credentials", "/agent-surfaces",
		"/agent-surfaces/epic.chat", "/agent-surfaces/epic.chat/revisions"} {
		record("GET", p, f.admin, nil)
		record("GET", p, agent, nil)
	}
	// Refusals that touch the credential.
	record("PUT", "/agent-mcp-catalog/credentials/env.BAD-KEY", f.admin, map[string]any{"value": secret})
	record("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, `{"value": `+secret+`}`)
	record("PUT", "/agent-mcp-catalog/credentials/env.WEATHER", f.admin, map[string]any{"value": secret + strings.Repeat("x", 16*1024)})
	record("DELETE", "/agent-mcp-catalog/weather", f.admin, nil)
	for i, a := range answers {
		if strings.Contains(a, "s3cr3t") {
			t.Errorf("answer %d carries the secret: %s", i, a)
		}
	}
	var snapshots string
	if err := f.env.Deps.DB.QueryRow(bg, "select string_agg(snapshot, '') from agent_surface_configuration_revision").Scan(&snapshots); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapshots, "env.WEATHER") || strings.Contains(snapshots, "s3cr3t") {
		t.Fatal("the snapshots name the key and never the value", snapshots)
	}
	if strings.Contains(f.logs.String(), "s3cr3t") {
		t.Fatal("a log line carries the secret")
	}
	if n := len(f.env.Bus.Names()); n != 0 {
		t.Fatalf("agent configuration publishes no event; %d were", n)
	}
}

func TestTheCatalogsDatabaseFails(t *testing.T) {
	f := setup(t)
	f.env.Deps.DB.Close()
	s := f.s
	if _, err := s.Catalog(bg); err == nil {
		t.Fatal("catalog")
	}
	if _, err := s.Entry(bg, "weather"); err == nil {
		t.Fatal("entry")
	}
	if err := s.DeleteEntry(bg, "weather"); err == nil {
		t.Fatal("delete")
	}
	if _, err := s.Credentials(bg); err == nil {
		t.Fatal("credentials")
	}
	if _, err := s.SetCredential(bg, "env.A", ptr("v"), nil); err == nil {
		t.Fatal("set")
	}
	if err := s.DeleteCredential(bg, "env.A"); err == nil {
		t.Fatal("delete credential")
	}
}
