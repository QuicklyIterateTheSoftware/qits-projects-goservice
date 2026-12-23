package agentdefaults

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"slices"
	"strings"
	"testing"
)

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// TestTheTextsAreTheExtractedOnes pins every text file: its checksum and the
// count. A hand edit fails here; a text added or removed on purpose changes
// checksums_test.go in the same commit.
func TestTheTextsAreTheExtractedOnes(t *testing.T) {
	seen := 0
	err := fs.WalkDir(texts, "texts", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		seen++
		raw, _ := texts.ReadFile(path)
		name := strings.TrimPrefix(path, "texts/")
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
	if seen != len(checksums) || seen != 98 {
		t.Fatalf("%d texts, %d checksums; 98 ship", seen, len(checksums))
	}
}

// TestEveryTextIsUsed: no text file is dead data.
func TestEveryTextIsUsed(t *testing.T) {
	used := map[string]bool{}
	for _, s := range Surfaces() {
		c := Shipped(s)
		used[c.SystemPrompt], used[c.InitialPrompt] = true, true
	}
	for _, r := range append(append(BriefRollouts(), DeliveryDeskRollout()), GuideRollouts()...) {
		for _, p := range r.Previous {
			used[p] = true
		}
	}
	for _, k := range GuideKeys() {
		used[GuideSurface(k).SystemPrompt] = true
	}
	used[composedRunPrompt], used[agentDeskBrief] = true, true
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
		{ProjectDelivery, true, false, deliveryDesk, "Run one pass of the delivery loop.", nil},
		{ProjectUIBuilder, true, false, uiBuilder, "", nil},
		{ProjectAgent, true, false, projectAgentPrompt, projectAgentInitialPrompt, []string{
			"gopls-lsp@claude-plugins-official",
			"jdtls-lsp@claude-plugins-official",
			"typescript-lsp@claude-plugins-official",
		}},
	}
	if len(want) != len(Surfaces()) {
		t.Fatal(Surfaces())
	}
	for i, w := range want {
		c := Shipped(w.key)
		if Surfaces()[i] != w.key || c.Surface != w.key || c.RemoteControl != w.remote || c.SystemPrompt != w.prompt ||
			c.InitialPrompt != w.initial || !c.Shipped || c.Harness != HarnessClaude || c.PermissionMode != SkipPermissions ||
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
	if len(rolls) != 6 || len(rolls[0].Previous) != 11 || len(rolls[1].Previous) != 10 || len(rolls[2].Previous) != 2 ||
		len(rolls[3].Previous) != 16 || rolls[4].Surface != "guide.project-agent" || len(rolls[4].Previous) != 3 ||
		rolls[5].Surface != "guide.adhoc" || len(rolls[5].Previous) != 2 {
		t.Fatal(rolls)
	}
	// The texts qits-4018 replaced are the newest previous ones of the refinement guide and the flow.
	if last := rolls[2].Previous; last[len(last)-1] != guideText("QITS_4018_PREVIOUS_REFINEMENT_GUIDE") {
		t.Fatal("the refinement guide qits-4018 replaced does not roll forward")
	}
	if last := rolls[3].Previous; last[len(last)-1] != guideText("QITS_4018_PREVIOUS_DEVELOPMENT_FLOW") {
		t.Fatal("the flow qits-4018 replaced does not roll forward")
	}
	// Those that qits-5035 replaced, of the project agent's guide and the ad-hoc agent's.
	if last := rolls[4].Previous; last[len(last)-1] != guideText("QITS_5035_PREVIOUS_PROJECT_AGENT_GUIDE") ||
		rolls[5].Previous[0] != guideText("QITS_5035_PREVIOUS_ADHOC_GUIDE") ||
		rolls[5].Previous[1] != guideText("QITS_5035_RELEASED_ADHOC_GUIDE") {
		t.Fatal("a guide qits-5035 replaced does not roll forward")
	}
	for _, r := range rolls {
		if r.Current == "" || slices.Contains(r.Previous, r.Current) {
			t.Errorf("%s: the current text is a previous one", r.Surface)
		}
	}
}

func TestRollouts(t *testing.T) {
	briefs := BriefRollouts()
	if len(briefs) != 7 || briefs[0].Surface != EpicChat || briefs[0].Previous[0] != "" || briefs[6].Surface != ProjectUIBuilder || len(briefs[6].Previous) != 3 {
		t.Fatal(briefs)
	}
	desk := DeliveryDeskRollout()
	if desk.Surface != ProjectDelivery || len(desk.Previous) != 34 || desk.Current != deliveryDesk {
		t.Fatal(len(desk.Previous))
	}
	if desk.Previous[len(desk.Previous)-1] != surfaceText("QITS_5036_PRE_DELIVERY_DESK_PROMPT") {
		t.Fatal("the brief qits-4237 replaced does not roll forward")
	}
	for _, r := range append(briefs, desk) {
		if r.Current != Shipped(r.Surface).SystemPrompt || slices.Contains(r.Previous, r.Current) {
			t.Errorf("%s: the current text is not the shipped one, or a previous one", r.Surface)
		}
	}
}

func TestVocabulary(t *testing.T) {
	if !slices.Equal(BuiltInServers(), []string{"qits"}) || !slices.Equal(ReservedServerKeys(), []string{"repository", "observability", "actions", "qits"}) ||
		!slices.Equal(Harnesses(), []string{"CLAUDE", "KIMI"}) || !slices.Equal(PermissionModes(), []string{"SKIP_PERMISSIONS", "PROMPT"}) {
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
