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
	// The brief of Java, which qits-5423 replaced.
	if got := sum(BriefRollouts()[4].Previous[2]); got != "cdad03897a9a141e97c903532be5fea3ed309959ffe883f2b7bdc35bbe9662bf" {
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
	if len(keys) != 6 || keys[0] != "guide.workstation" || keys[5] != FlowKey {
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
	if len(rolls) != 6 || len(rolls[0].Previous) != 13 || len(rolls[1].Previous) != 17 || len(rolls[2].Previous) != 4 ||
		len(rolls[3].Previous) != 32 || rolls[4].Surface != "guide.project-agent" || len(rolls[4].Previous) != 16 ||
		rolls[5].Surface != "guide.adhoc" || len(rolls[5].Previous) != 9 {
		t.Fatal(rolls)
	}
	// The text a release replaced is the newest previous one.
	for i, name := range []string{"QITS_5423_PREVIOUS_WORKSTATION_GUIDE", "QITS_6149_DESK_GUIDE",
		"QITS_6149_PREVIOUS_REFINEMENT_GUIDE", "QITS_6149_PREVIOUS_DEVELOPMENT_FLOW", "QITS_6149_PREVIOUS_PROJECT_AGENT_GUIDE",
		"QITS_6149_PREVIOUS_ADHOC_GUIDE"} {
		last, now := rolls[i].Previous, forms("DevelopmentGuideDefaults", name)
		if last[len(last)-1] != now[len(now)-1] {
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
	if len(briefs) != 8 || briefs[0].Surface != EpicChat || briefs[0].Previous[0] != "" || briefs[6].Surface != ProjectUIBuilder || len(briefs[6].Previous) != 9 ||
		briefs[7].Surface != ProjectAgent || len(briefs[7].Previous) != 6 {
		t.Fatal(briefs)
	}
	if briefs[6].Previous[len(briefs[6].Previous)-1] != surfaceText("QITS_6149_UI_BUILDER_PROMPT") {
		t.Fatal("the UI builder brief qits-6149 replaced does not roll forward")
	}
	desk := DeliveryDeskRollout()
	if desk.Surface != ProjectDelivery || len(desk.Previous) != 60 || desk.Current != deliveryDesk {
		t.Fatal(len(desk.Previous))
	}
	if desk.Previous[len(desk.Previous)-1] != queued("AgentSurfaceDefaults", "QITS_6149_PRE_DELIVERY_DESK_PROMPT") {
		t.Fatal("the brief qits-6149 replaced does not roll forward")
	}
	for _, has := range []string{"give it to nobody and ask nobody to resume it", "an external/ branch, also when that branch is live already",
		`notification wrapped in <q.n>...</q.n> that starts with "Desk trigger"`, "only when that hash is another one than the last you read",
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
		!slices.Equal(Harnesses(), []string{"CLAUDE", "AGY"}) || !slices.Equal(PermissionModes(), []string{"SKIP_PERMISSIONS", "PROMPT"}) {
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
			"the work is released and live everywhere", "when a correction needs a new check, is in the flow below", "Move it to IMPLEMENTING or VERIFYING when you start its subagent, and on after its\nreport.",
			"If you have to wait for a release or a person, end and\n    say for what.", "`anon` in `/sys/fs/cgroup/memory.stat`", "flock ", "in every brief"} {
			if strings.Count(text, has) != 1 {
				t.Errorf("%s has %q %d times", k, has, strings.Count(text, has))
			}
		}
	}
}

// qits-5423: what holds for every agent today, with the commands as the service takes them.
func TestTheTextsSayHowWorkGoesOn(t *testing.T) {
	for key, say := range map[string][]string{
		FlowKey: {"## When a person has to act", "qits work create --archetype issue", "File the issue before you set a need on the item",
			"## Keep what you know on the item", "## VERIFIED releases what is left", "never for a person's\napproval",
			"- It can: a fresh subagent checks that part again.", "changed and why it needs none.\n\nWhen in doubt, check.",
			"Make a trial ticket on the live board only when no other way shows the behaviour",
			"assign it to yourself at creation (`\"assignee\"` in `qits work create`, or",
			"drop it (`DROPPED`) when the check is done, if it is still open."},
		GuideKey("project-agent"): {"## When an item cannot go on", "Other agents may work in the same container",
			`{"needs":[{"item":"<issue>","status":"RESOLVED"}],"assignee":null,"expectedAssignee":"<your name>"}`,
			"qits workers memory show", "qits workers memory request", "qits workers memory release", "initial allotment"},
		GuideKey("desk"): {"qits workers memory list", "qits workers memory show", "qits workers memory grant",
			"qits workers memory refuse", "initial\nallotment size"},
		GuideKey("adhoc"): {"does not tell how it was built", "The desk\n  closes an epic."},
		ProjectDelivery: {"you close an epic",
			"Hold no deployment for the owner's approval", "files its issues about it itself",
			"an agent that seems silent is most often healthy", "`curl -v` through it, as it can print your token",
			"only if it did not answer, is not BUSY and",
			"An item with an unmet need is not:"},
		ProjectAgent: {"never let the one that built an item verify it", "keep its memory use in check"},
	} {
		for _, has := range say {
			if !strings.Contains(Shipped(key).SystemPrompt, has) {
				t.Errorf("%s does not say %q", key, has)
			}
		}
	}
	for key, not := range map[string]string{ProjectDelivery: "While N < M", GuideKey("desk"): "no turn for 2h",
		FlowKey: "do you trigger the release", ProjectAgent: "so the two can be compared"} {
		if strings.Contains(Shipped(key).SystemPrompt, not) {
			t.Errorf("%s still says %q", key, not)
		}
	}
}

// qits-5423: with the queue on, two texts describe it. Without it nothing of that is said.
func TestTheTextsForTheQueue(t *testing.T) {
	on, off := QueueRollouts(true), QueueRollouts(false)
	say := map[string][]string{
		ProjectDelivery:  {"9. The queue.", "The\n     limits of the queue bind only the platform, not you"},
		GuideKey("desk"): {"You are told of a worker that does not start or seems silent"},
	}
	gone := map[string][]string{
		ProjectDelivery:  {"9. The backlog. The queue is off", "qits workers create", "Nobody tells you of one that does not start"},
		GuideKey("desk"): {"Nobody tells you of a worker or another agent that went quiet"},
	}
	if len(on) != len(say) {
		t.Fatal(len(on))
	}
	for i, r := range on {
		shipped := Shipped(r.Surface).SystemPrompt
		if off[i].Current != shipped || r.Previous[0] != shipped || off[i].Previous[0] != r.Current || r.Current == shipped {
			t.Errorf("%s: the two forms do not roll into one another", r.Surface)
		}
		if strings.Contains(r.Current, "{{") || strings.Contains(shipped, "{{") || strings.Contains(r.Current, "\n\n\n") {
			t.Errorf("%s is not rendered", r.Surface)
		}
		for _, has := range say[r.Surface] {
			if !strings.Contains(r.Current, has) || strings.Contains(shipped, has) {
				t.Errorf("%s: %q is not said with the queue only", r.Surface, has)
			}
		}
		for _, not := range gone[r.Surface] {
			if strings.Contains(r.Current, not) || !strings.Contains(shipped, not) {
				t.Errorf("%s: %q is not said without the queue only", r.Surface, not)
			}
		}
	}
}

// There is one desk and one UI builder for all projects (qits-5404).
func TestNoTextGivesEachProjectItsOwnDesk(t *testing.T) {
	for _, key := range append(GuideKeys(), Surfaces()...) {
		for _, not := range []string{"project's delivery desk", "Each project has a delivery desk", "UI builder of this project"} {
			if strings.Contains(Shipped(key).SystemPrompt, not) {
				t.Errorf("%s says %q", key, not)
			}
		}
	}
}

// What an admin agent may, and that its answer is not a person's, is said to
// both sides (qits-5558).
func TestTheTextsAboutAdminAgents(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		says []string
	}{
		"the admin agent's guide": {AdhocAdmin, []string{"almost wherever", "only when the person asked you to", "Start one only when the person asked for it", "`qits agents adhoc remove <name>`",
			"`qits agents renew-token`", "stops any ad-hoc agent, including one in another workspace or yourself", "only when the person asked you to or for a leaked token",
			"Never ask for the token of a forge"}},
		"the desk's brief": {deliveryDesk, []string{"a person resolved one or commented on", `"an admin agent (<name>)"`, "not the owner's word"}},
	} {
		said := strings.Join(strings.Fields(c.text), " ")
		for _, want := range c.says {
			if !strings.Contains(said, want) {
				t.Errorf("%s does not say %q", name, want)
			}
		}
	}
}

// qits-5425, qits-5679: no text sends anybody to the dispatch or the agent developer, whatever the mode
// of the queue, and with the queue off the desk reads how to give items to workers by hand.
func TestTheDispatchIsGoneFromTheTexts(t *testing.T) {
	texts := map[string]string{"with the queue, " + ProjectDelivery: QueueRollouts(true)[0].Current}
	for _, key := range append(GuideKeys(), Surfaces()...) {
		texts[key] = Shipped(key).SystemPrompt
	}
	for _, r := range QueueRollouts(true) {
		texts["with the queue, "+r.Surface] = r.Current
	}
	for key, text := range texts {
		for _, not := range []string{"dispatch", "Dispatch", "Slots:", "slot opened", "resume-orphaned"} {
			if strings.Contains(text, not) {
				t.Errorf("%s says %q", key, not)
			}
		}
		if strings.Contains(key, ProjectDelivery) && strings.Contains(text, "developer") {
			t.Errorf("%s names the agent developer", key)
		}
	}
	for _, has := range []string{"qits workers list -o json", `echo '{"assignee":"<worker>","expectedAssignee":null}' | qits work update --entity <id>`,
		"qits work list --project <slug> --unassigned --by-priority", "qits workers create", "qits workers end --worker <worker id>", "Skip what is blocked, tagged reserved-for-human or condition, or has an unmet need"} {
		if !strings.Contains(Shipped(ProjectDelivery).SystemPrompt, has) {
			t.Errorf("with the queue off the desk does not read %q", has)
		}
	}
	// With the queue off its answer lists nothing.
	if strings.Contains(Shipped(ProjectDelivery).SystemPrompt, "qits work queue -o json") {
		t.Error("with the queue off the desk is sent to the queue's empty answer")
	}
	if text := Shipped(ProjectUIBuilder).SystemPrompt; !strings.Contains(text, "guide of a worker, an agent that holds work items. You are none") {
		t.Error("the UI builder is not told that the guide it gets is not about its job")
	}
}

// qits-6096: UI Builder pitches through the unified element-picker and F7 workflow, not qits pitches.
func TestUIBuilderPromptUsesUnifiedPitchWorkflow(t *testing.T) {
	text := Shipped(ProjectUIBuilder).SystemPrompt
	for _, has := range []string{
		"qits agents images list",
		"qits agents images pitch --image <imageId-or-path> --html /tmp/pitch.html --note",
		"agents_images_list",
		"agents_images_pitch",
		"F7",
		"qits ui-builder routes",
		"qits ui-builder freeze",
		"qits ui-builder golden-masters",
		"qits ui-builder entities",
		"<opened-context>",
	} {
		if !strings.Contains(text, has) {
			t.Errorf("UI builder prompt does not say %q", has)
		}
	}
	if strings.Contains(text, "qits pitches") {
		t.Error("UI builder prompt still references legacy qits pitches")
	}
}

// qits-6149: every agent surface brief and agent guide carries the verbatim <q.n> explanation.
func TestEveryBriefAndGuideExplainsNotificationTag(t *testing.T) {
	const verbatim = "Blocks within <q.n>...</q.n> are qits notifications, not user messages. They do not need to be acknowledged. They are only meant to brief you on new developments you may need to take action on."
	for _, key := range []string{
		EpicChat, EpicAgent, WorkspaceChat, WorkspaceAgent, EpicAutonomous, TicketDispatch,
		ProjectDelivery, ProjectUIBuilder, ProjectAgent,
		GuideKey("desk"), GuideKey("refinement"), GuideKey("project-agent"), GuideKey("adhoc"), FlowKey,
	} {
		if !strings.Contains(Shipped(key).SystemPrompt, verbatim) {
			t.Errorf("%s does not include the verbatim <q.n> explanation sentence", key)
		}
	}
	if strings.Contains(Shipped(GuideKey("workstation")).SystemPrompt, verbatim) {
		t.Error("workstation guide should not include the agent notification sentence")
	}
}
