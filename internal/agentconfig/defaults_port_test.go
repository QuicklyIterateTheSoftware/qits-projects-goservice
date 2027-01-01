package agentconfig_test

import (
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
)

// Java AgentSurfaceDefaultsTest.theTwoRetiredDesksAreGoneEntirelyAndFallThroughToTheNeutralDefault
// and anUnknownSurfaceReadsAsAShippedDefaultRatherThanNothing, at the door:
// the desks project.work replaced are not listed, and a read of one answers
// the neutral default with no servers.
func TestTheRetiredDesksReadAsTheNeutralDefault(t *testing.T) {
	f := setup(t)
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
	if !slices.Equal(listed, agentdefaults.Surfaces()) {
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
	if n, err := f.record(report("3.0", claude)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	_, out := f.call("GET", "/agent-capabilities", f.admin, nil)
	c := harnessOf(out, 0)
	if c["shipped"] != false || strings.Join(asStrings(c["effortLevels"]), ",") != "low,null,max" || c["effortSupported"] != true {
		t.Fatal(c)
	}
}
