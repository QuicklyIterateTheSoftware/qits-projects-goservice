package agentdefaults

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// TestTheTextsAreTheExtractedOnes pins every text file: its checksum, and that
// each checksum has its file. A hand edit fails here; a text added or removed on purpose changes
// checksums_test.go in the same commit.
func TestTheTextsAreTheExtractedOnes(t *testing.T) {
	seen := map[string]bool{}
	err := fs.WalkDir(texts, "texts", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := texts.ReadFile(path)
		name := strings.TrimPrefix(path, "texts/")
		seen[name] = true
		want, ok := checksums[name]
		if !ok {
			t.Errorf("%s: no checksum: a file nobody extracted", name)
		} else if got := sum(string(raw)); got != want {
			t.Errorf("%s: checksum %s, the extracted text's is %s", name, got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range checksums {
		if !seen[name] {
			t.Errorf("%s: a checksum without its text", name)
		}
	}
}

// TestEveryTextIsUsed: no text file is dead data.
func TestEveryTextIsUsed(t *testing.T) {
	used := map[string]bool{}
	for _, s := range Surfaces() {
		c := Shipped(s)
		used[c.SystemPrompt], used[c.InitialPrompt] = true, true
	}
	for _, r := range slices.Concat(BriefRollouts(), []Rollout{DeliveryDeskRollout()}, InitialPromptRollouts(), GuideRollouts()) {
		for _, p := range r.Previous {
			used[p] = true
		}
	}
	for _, k := range GuideKeys() {
		used[GuideSurface(k).SystemPrompt] = true
	}
	used[composedRunPrompt], used[agentDeskBrief], used[AdhocAdmin] = true, true, true
	for name := range checksums {
		class, file, _ := strings.Cut(name, "/")
		if !used[text(class, strings.TrimSuffix(file, ".txt"))] {
			t.Errorf("%s is read nowhere", name)
		}
	}
}

// TestTheComposedTextsAreJavas: the two texts Java composes from others, as
// javac computed them.
func TestTheComposedTextsAreJavas(t *testing.T) {
	if got := sum(composedRunBrief); got != "cdad03897a9a141e97c903532be5fea3ed309959ffe883f2b7bdc35bbe9662bf" {
		t.Errorf("COMPOSED_RUN_BRIEF: %s", got)
	}
	before := BriefRollouts()[4].Previous[1]
	if got := sum(before); got != "8a976860a252c687a53e75dfca6c49b3028e6575904b458d2490f1387ced54a1" {
		t.Errorf("QITS_1724_COMPOSED_RUN_BRIEF: %s", got)
	}
}

func TestShipped(t *testing.T) {
	want := []struct {
		key             string
		remote, ro      bool
		prompt, initial string
		disabled        []string
	}{
		{ProjectWork, true, false, "", "", nil},
		{EpicChat, true, false, agentDeskBrief, "", nil},
		{EpicAgent, false, false, agentDeskBrief, "", nil},
		{WorkspaceChat, true, false, agentDeskBrief, "", nil},
		{WorkspaceAgent, false, false, agentDeskBrief, "", nil},
		{EpicAutonomous, true, true, composedRunBrief, "Read the work item for this project with the qits MCP server's work_details tool, then implement what it describes.", nil},
		{TicketDispatch, true, true, composedRunBrief, "Read the work item this workspace is for with the qits MCP server's work_details tool, then implement what it describes.", nil},
		{ProjectDelivery, true, false, deliveryDesk, "", nil},
		{ProjectUIBuilder, true, false, uiBuilder, "", nil},
		{ProjectAgent, true, false, projectAgentPrompt, projectAgentInitialPrompt, []string{
			"gopls-lsp@claude-plugins-official",
			"typescript-lsp@claude-plugins-official",
		}},
	}
	if len(want) != len(Surfaces()) {
		t.Fatal(Surfaces())
	}
	for i, w := range want {
		c := Shipped(w.key)
		if Surfaces()[i] != w.key || c.Surface != w.key || c.RemoteControl != w.remote || c.SystemPrompt != w.prompt ||
			c.InitialPrompt != w.initial || !c.Shipped || c.Harness.String() != apigen.AgentHarnessClaude.String() || c.PermissionMode.String() != apigen.AgentPermissionModeSkipPermissions.String() ||
			!c.ActivityTracking || c.Model != "" || c.Effort != "" || len(c.ExternalMcpServers) != 0 || c.ExternalMcpServers == nil ||
			c.DisabledPlugins == nil || !slices.Equal(c.DisabledPlugins, w.disabled) {
			t.Errorf("%s: %+v", w.key, c)
		}
		if len(c.McpServers) != 1 || c.McpServers[0].Server != ServerQits || c.McpServers[0].ReadOnly != w.ro || c.McpServers[0].AllowedTools == nil {
			t.Errorf("%s: servers %+v", w.key, c.McpServers)
		}
	}
	if deliveryDesk == "" || uiBuilder == "" || projectAgentPrompt == "" || projectAgentInitialPrompt == "" || !strings.HasPrefix(composedRunBrief, composedRunPrompt+"\n\n") {
		t.Fatal("a shipped text is empty")
	}
	// Each call is a fresh value: a caller may change what it gets.
	a := Shipped(ProjectWork)
	a.McpServers[0].ReadOnly = true
	if Shipped(ProjectWork).McpServers[0].ReadOnly {
		t.Fatal("the shipped default is shared")
	}
	pa := Shipped(ProjectAgent)
	pa.DisabledPlugins[0] = "changed"
	if Shipped(ProjectAgent).DisabledPlugins[0] == "changed" {
		t.Fatal("the shipped disabledPlugins slice is shared")
	}
}

func TestNeutral(t *testing.T) {
	for _, key := range []string{"project.epics", "nobody.knows"} {
		c := Shipped(key)
		if c.Surface != key || !c.Shipped || c.RemoteControl || !c.ActivityTracking || c.SystemPrompt != "" ||
			len(c.McpServers) != 0 || c.McpServers == nil || c.ExternalMcpServers == nil ||
			len(c.DisabledPlugins) != 0 || c.DisabledPlugins == nil {
			t.Errorf("%s: %+v", key, c)
		}
	}
}

func TestGuide(t *testing.T) {
	if !IsGuideKey("guide.flow") || IsGuideKey("project.work") || IsGuideKey("guidex") {
		t.Fatal("guide keys")
	}
	keys := GuideKeys()
	if len(keys) != 7 || keys[0] != "guide.workstation" || keys[6] != FlowKey {
		t.Fatal(keys)
	}
	for _, k := range keys {
		c := Shipped(k)
		if c.SystemPrompt == "" || c.ActivityTracking || c.RemoteControl || !c.Shipped || c.Surface != k || len(c.McpServers) != 0 ||
			c.DisabledPlugins == nil || len(c.DisabledPlugins) != 0 {
			t.Errorf("%s: %+v", k, c)
		}
	}
	if c := Shipped("guide.unknown"); c.SystemPrompt != "" || !c.Shipped {
		t.Fatalf("an unknown guide key: %+v", c)
	}
	rolls := GuideRollouts()
	if len(rolls) != 6 || len(rolls[0].Previous) != 12 || len(rolls[1].Previous) != 10 || len(rolls[2].Previous) != 2 ||
		len(rolls[3].Previous) != 25 || rolls[4].Surface != "guide.project-agent" || len(rolls[4].Previous) != 5 ||
		rolls[5].Surface != "guide.adhoc" || len(rolls[5].Previous) != 5 {
		t.Fatal(rolls)
	}
	// The text a release replaced is the newest previous one.
	for i, name := range map[int]string{2: "QITS_4018_PREVIOUS_REFINEMENT_GUIDE", 3: "QITS_5025_PREVIOUS_DEVELOPMENT_FLOW",
		4: "QITS_5415_PREVIOUS_PROJECT_AGENT_GUIDE", 5: "QITS_5415_PREVIOUS_ADHOC_GUIDE"} {
		if last := rolls[i].Previous; last[len(last)-1] != guideText(name) {
			t.Errorf("%s does not roll forward", name)
		}
	}
	for _, r := range rolls {
		if r.Current == "" || slices.Contains(r.Previous, r.Current) {
			t.Errorf("%s: the current text is a previous one", r.Surface)
		}
	}
}

func TestRollouts(t *testing.T) {
	briefs := BriefRollouts()
	if len(briefs) != 8 || briefs[0].Surface != EpicChat || briefs[0].Previous[0] != "" || briefs[6].Surface != ProjectUIBuilder || len(briefs[6].Previous) != 5 ||
		briefs[7].Surface != ProjectAgent || len(briefs[7].Previous) != 2 {
		t.Fatal(briefs)
	}
	desk := DeliveryDeskRollout()
	if desk.Surface != ProjectDelivery || len(desk.Previous) != 46 || desk.Current != deliveryDesk {
		t.Fatal(len(desk.Previous))
	}
	if desk.Previous[len(desk.Previous)-1] != surfaceText("QITS_5513_PRE_DELIVERY_DESK_PROMPT") {
		t.Fatal("the brief qits-5513 replaced does not roll forward")
	}
	for _, has := range []string{"never dispatch it and ask nobody to resume it", "Skip one with an external/ branch too, also when that branch is live",
		`message that starts "Desk trigger"`, "only when that hash is another one than the last you read",
		"qits projects desk conversation show"} {
		if strings.Count(desk.Current, has) != 1 {
			t.Errorf("the desk's brief has %q %d times", has, strings.Count(desk.Current, has))
		}
	}
	for _, r := range append(briefs, desk) {
		if r.Current != Shipped(r.Surface).SystemPrompt || slices.Contains(r.Previous, r.Current) {
			t.Errorf("%s: the current text is not the shipped one, or a previous one", r.Surface)
		}
	}
	first := InitialPromptRollouts()
	if len(first) != 1 || first[0].Surface != ProjectDelivery || first[0].Current != "" ||
		!slices.Equal(first[0].Previous, []string{"Run one pass of the delivery loop."}) {
		t.Fatal(first)
	}
}

func TestVocabulary(t *testing.T) {
	if !slices.Equal(BuiltInServers(), []string{"qits"}) || !slices.Equal(ReservedServerKeys(), []string{"repository", "observability", "actions", "qits"}) ||
		!slices.Equal(Harnesses(), []string{"CLAUDE", "KIMI", "AGY"}) || !slices.Equal(PermissionModes(), []string{"SKIP_PERMISSIONS", "PROMPT"}) {
		t.Fatal("the vocabulary moved")
	}
}

func TestAMissingTextPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	surfaceText("NO_SUCH_TEXT")
}

// qits-5415: both main agents that hold items give a subagent the goal of its phase, and mind the memory.
func TestTheGuidesSaySubagentsHaveAGoal(t *testing.T) {
	for _, k := range []string{"project-agent", "adhoc"} {
		text := Shipped(GuideKey(k)).SystemPrompt
		for _, has := range []string{"fresh subagent of its own", "So no context carries all phases, and nobody\nchecks their own work",
			"the work is released and live everywhere", "A verifier reports a defect and does not fix it.", "Move it to IMPLEMENTING or VERIFYING when you start its subagent, and on after its\nreport.",
			"If you have to wait for a release or a person, end and\n    say for what.", "`anon` in `/sys/fs/cgroup/memory.stat`", "flock ", "in every brief"} {
			if strings.Count(text, has) != 1 {
				t.Errorf("%s has %q %d times", k, has, strings.Count(text, has))
			}
		}
	}
}
