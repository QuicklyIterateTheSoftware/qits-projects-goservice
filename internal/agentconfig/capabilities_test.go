package agentconfig_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func report(image string, harnesses ...map[string]any) map[string]any {
	list := []any{}
	for _, h := range harnesses {
		list = append(list, h)
	}
	return map[string]any{"reportedBy": " daemon-1 ", "imageVersion": image, "agents": []any{"CLAUDE"}, "capabilities": list}
}

// record records a report as qits-workspaces answers it; it says how many rows
// it wrote.
func (f *fixture) record(report any) (int, error) {
	f.t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		f.t.Fatal(err)
	}
	var r workspaces.CapabilityReport
	if err := json.Unmarshal(raw, &r); err != nil {
		f.t.Fatal(err)
	}
	return f.s.Record(bg, r)
}

func harnessOf(out map[string]any, i int) map[string]any {
	return out["harnesses"].([]any)[i].(map[string]any)
}

func TestNothingReportedAnswersTheShippedCatalogue(t *testing.T) {
	f := setup(t)
	code, out := f.call("GET", "/agent-capabilities", f.env.Idp.Mint(t, "qits:agent"), nil)
	claude, kimi := harnessOf(out, 0), harnessOf(out, 1)
	if code != 200 || claude["harness"] != "CLAUDE" || claude["shipped"] != true || claude["authenticated"] != false ||
		strings.Join(asStrings(claude["models"]), ",") != "opus,sonnet,haiku,fable" || claude["reportedAt"] != nil ||
		strings.Join(asStrings(claude["effortLevels"]), ",") != "low,medium,high,xhigh,max" || claude["effortSupported"] != true {
		t.Fatal(code, out)
	}
	if kimi["harness"] != "KIMI" || len(kimi["models"].([]any)) != 0 || kimi["effortSupported"] != false || kimi["shipped"] != true {
		t.Fatal(kimi)
	}
	if agy := harnessOf(out, 2); agy["harness"] != "AGY" || agy["shipped"] != true || agy["effortSupported"] != true ||
		strings.Join(asStrings(agy["effortLevels"]), ",") != "none,low,medium,high,xhigh,max" ||
		!strings.HasPrefix(strings.Join(asStrings(agy["models"]), ","), "gemini-4-neon,") {
		t.Fatal(agy)
	}
}

func TestTheNewestReportWins(t *testing.T) {
	f := setup(t)
	clock := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return clock }
	kimi := map[string]any{"harness": " KIMI ", "models": []any{"k1", nil}, "effortSupported": false, "effortLevels": []any{"x"},
		"authenticated": true}
	if n, err := f.record(report(" 1.0 ", kimi)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	clock = clock.Add(time.Hour)
	b := report("2.0", kimi, kimi)
	b["reportedBy"] = " "
	if n, err := f.record(b); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	_, out := f.call("GET", "/agent-capabilities", f.admin, nil)
	k := harnessOf(out, 1)
	others := k["otherImageVersions"].([]any)
	if k["imageVersion"] != "2.0" || k["reportedBy"] != "unnamed" || k["shipped"] != false || k["reportedAt"] != "2026-12-07T11:00:00Z" ||
		strings.Join(asStrings(k["models"]), ",") != "k1,null" || len(k["effortLevels"].([]any)) != 0 || k["authDetail"] != "" ||
		len(others) != 1 || others[0].(map[string]any)["imageVersion"] != "1.0" || others[0].(map[string]any)["reportedAt"] != "2026-12-07T10:00:00Z" {
		t.Fatal(k)
	}
	if harnessOf(out, 0)["shipped"] != true {
		t.Fatal("CLAUDE never reported")
	}
	// The same build reports again: its row is replaced, not added.
	clock = clock.Add(time.Hour)
	if _, err := f.record(report("1.0", kimi)); err != nil {
		t.Fatal(err)
	}
	_, out = f.call("GET", "/agent-capabilities", f.admin, nil)
	if k := harnessOf(out, 1); k["imageVersion"] != "1.0" || k["reportedBy"] != "daemon-1" || len(k["otherImageVersions"].([]any)) != 1 {
		t.Fatal(k)
	}
}

func TestAReportNamesKnownHarnesses(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		body any
		want string
	}{
		{nil, "A capability report must name at least one harness"},
		{report("1"), "A capability report must name at least one harness"},
		{report("1", map[string]any{"harness": "CLAUDE"}, map[string]any{}), "A capability report entry must name its harness (known: CLAUDE, KIMI, AGY)"},
		{report("1", map[string]any{"harness": "CLAUDE"}, map[string]any{"harness": " "}), "A capability report entry must name its harness (known: CLAUDE, KIMI, AGY)"},
	} {
		var he *app.HTTPError
		if _, err := f.record(c.body); !errors.As(err, &he) || he.Status != 400 || he.Message != c.want {
			t.Errorf("%v: %v", c.body, err)
		}
	}
	// A refused report writes nothing, not even its valid harnesses.
	if _, out := f.call("GET", "/agent-capabilities", f.admin, nil); harnessOf(out, 0)["shipped"] != true {
		t.Fatal(out)
	}
}

// A harness a newer image probes and this build does not know is skipped, not
// refused: the harnesses it knows are still recorded (qits-5160).
func TestAnUnknownHarnessIsSkipped(t *testing.T) {
	f := setup(t)
	n, err := f.record(report("1",
		map[string]any{"harness": "FUTURE"}, map[string]any{"harness": "claude"}, map[string]any{"harness": "AGY", "harnessVersion": "1.6.4"}))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	_, out := f.call("GET", "/agent-capabilities", f.admin, nil)
	if a := harnessOf(out, 2); a["harness"] != "AGY" || a["shipped"] != false || a["harnessVersion"] != "1.6.4" {
		t.Fatal(out)
	}
}

func TestTheCapabilitiesDatabaseFails(t *testing.T) {
	f := setup(t)
	f.env.Deps.DB.Close()
	if _, err := f.s.Capabilities(bg); err == nil {
		t.Fatal("read")
	}
	if _, err := f.record(report("1", map[string]any{"harness": "KIMI"})); err == nil {
		t.Fatal("write")
	}
}
