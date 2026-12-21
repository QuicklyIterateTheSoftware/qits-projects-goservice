package agentconfig_test

import (
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
)

// Java AgentSurfaceDefaultsTest.theTwoRetiredDesksAreGoneEntirelyAndFallThroughToTheNeutralDefault
// and anUnknownSurfaceReadsAsAShippedDefaultRatherThanNothing, at the door:
// the desks project.work replaced are neither listed nor seeded, and a read
// of one answers the neutral default with no servers.
func TestTheRetiredDesksReadAsTheNeutralDefault(t *testing.T) {
	f := setup(t)
	f.s.Boot(bg)
	_, out := f.call("GET", "/agent-surfaces", f.admin, nil)
	var listed []string
	for _, s := range surfaces(t, out) {
		listed = append(listed, s["surface"].(string))
	}
	for _, retired := range []string{"project.epics", "project.tickets", "ninth.surface"} {
		if slices.Contains(listed, retired) {
			t.Fatalf("%s is listed: %v", retired, listed)
		}
		code, s := f.call("GET", "/agent-surfaces/"+retired, f.admin, nil)
		if code != 200 || s["surface"] != retired || s["shipped"] != true || s["harness"] != "CLAUDE" ||
			s["permissionMode"] != "SKIP_PERMISSIONS" || len(s["mcpServers"].([]any)) != 0 {
			t.Fatal(retired, code, s)
		}
	}
	if !slices.Equal(listed[:len(agentdefaults.Surfaces())], agentdefaults.Surfaces()) {
		t.Fatal(listed)
	}
}

// A report of a harness that supports effort keeps its levels, a null among
// them spelled as Java writes it; a harness without effort keeps none
// whatever it sends (Java AgentCapabilityController).
func TestAReportKeepsTheEffortLevelsOfAHarnessThatHasThem(t *testing.T) {
	f := setup(t)
	claude := map[string]any{"harness": "CLAUDE", "models": []any{"opus"}, "effortSupported": true,
		"effortLevels": []any{"low", nil, "max"}, "modelsEnumerated": true}
	if code, out := f.call("PUT", "/agent-capabilities", f.admin, report("3.0", claude)); code != 200 || out["recorded"] != float64(1) {
		t.Fatal(code, out)
	}
	_, out := f.call("GET", "/agent-capabilities", f.admin, nil)
	c := harnessOf(out, 0)
	if c["shipped"] != false || strings.Join(asStrings(c["effortLevels"]), ",") != "low,null,max" || c["effortSupported"] != true {
		t.Fatal(c)
	}
	if code, out := f.call("PUT", "/agent-capabilities", f.admin, "{"); code != 400 || out["message"] == nil {
		t.Fatal("not JSON", code, out)
	}
}

// A prompt rolled forward at boot keeps the tool list each attachment holds:
// only the prompt moves.
func TestARolledForwardPromptKeepsTheTools(t *testing.T) {
	f := setup(t)
	if code, _ := f.call("PUT", "/agent-surfaces/epic.chat", f.admin, work("old")); code != 200 {
		t.Fatal(code)
	}
	f.sql("update agent_surface_mcp_attachment set allowed_tools = $1 where surface_key = 'epic.chat'", "a\nb")
	if wrote, err := f.s.ReplaceSystemPromptIfUnedited(bg, "epic.chat", "old", "new"); !wrote || err != nil {
		t.Fatal(wrote, err)
	}
	c, err := f.s.Surface(bg, "epic.chat")
	if err != nil || c.SystemPrompt != "new" || !slices.Equal(c.McpServers[0].AllowedTools, []string{"a", "b"}) {
		t.Fatal(c, err)
	}
	if wrote, err := f.s.ReplaceSystemPromptIfUnedited(bg, "epic.chat", "old", "newer"); wrote || err != nil {
		t.Fatal("an edited prompt is kept", wrote, err)
	}
}
