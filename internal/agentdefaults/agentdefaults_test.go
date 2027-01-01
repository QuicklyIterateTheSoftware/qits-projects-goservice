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
		{ProjectRefiner, true, false, refiner, "", nil},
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
			c.InitialPrompt != w.initial || !c.Shipped || c.Harness.String() != apigen.AgentHarnessClaude.String() || c.PermissionMode.String() != apigen.AgentPermissionModeSkipPermissions.String() ||
			!c.ActivityTracking || c.Model != "" || c.Effort != "" || len(c.ExternalMcpServers) != 0 || c.ExternalMcpServers == nil ||
			c.DisabledPlugins == nil || !slices.Equal(c.DisabledPlugins, w.disabled) {
			t.Errorf("%s: %+v", w.key, c)
		}
		if len(c.McpServers) != 1 || c.McpServers[0].Server != ServerQits || c.McpServers[0].ReadOnly != w.ro || c.McpServers[0].AllowedTools == nil {
			t.Errorf("%s: servers %+v", w.key, c.McpServers)
		}
	}
	if deliveryDesk == "" || refiner == "" || projectAgentPrompt == "" || projectAgentInitialPrompt == "" || !strings.HasPrefix(composedRunBrief, composedRunPrompt+"\n\n") {
		t.Fatal("a shipped text is empty")
	}
	for _, has := range []string{"give it to nobody and ask nobody to resume it", "an external/ branch, also when that branch is live already",
		`notification wrapped in <q.n>...</q.n> that starts with "Desk trigger"`, "only when that hash is another one than the last you read",
		"qits projects desk conversation show"} {
		if strings.Count(deliveryDesk, has) != 1 {
			t.Errorf("the desk's brief has %q %d times", has, strings.Count(deliveryDesk, has))
		}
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

// qits-5423, qits-6154: with the queue on, two texts describe it dynamically via ShippedForQueue.
// Without it nothing of that is said.
func TestTheTextsForTheQueue(t *testing.T) {
	say := map[string][]string{
		ProjectDelivery:  {"9. The queue.", "The\n     limits of the queue bind only the platform, not you"},
		GuideKey("desk"): {"You are told of a worker that does not start or seems silent"},
	}
	gone := map[string][]string{
		ProjectDelivery:  {"9. The backlog. The queue is off", "qits workers create", "Nobody tells you of one that does not start"},
		GuideKey("desk"): {"Nobody tells you of a worker or another agent that went quiet"},
	}
	for key := range say {
		off := ShippedForQueue(key, false)
		on := ShippedForQueue(key, true)
		if !off.Shipped || !on.Shipped || off.SystemPrompt != Shipped(key).SystemPrompt || on.SystemPrompt == off.SystemPrompt {
			t.Errorf("%s: queue variants do not differ cleanly", key)
		}
		if strings.Contains(on.SystemPrompt, "{{") || strings.Contains(off.SystemPrompt, "{{") || strings.Contains(on.SystemPrompt, "\n\n\n") {
			t.Errorf("%s is not rendered", key)
		}
		for _, has := range say[key] {
			if !strings.Contains(on.SystemPrompt, has) || strings.Contains(off.SystemPrompt, has) {
				t.Errorf("%s: %q is not said with the queue only", key, has)
			}
		}
		for _, not := range gone[key] {
			if strings.Contains(on.SystemPrompt, not) || !strings.Contains(off.SystemPrompt, not) {
				t.Errorf("%s: %q is not said without the queue only", key, not)
			}
		}
	}
	// Other surfaces do not change with the queue flag.
	for _, key := range append(GuideKeys(), Surfaces()...) {
		if key == ProjectDelivery || key == GuideKey("desk") {
			continue
		}
		if ShippedForQueue(key, true).SystemPrompt != ShippedForQueue(key, false).SystemPrompt {
			t.Errorf("%s unexpectedly differs by queue mode", key)
		}
	}
}

// There is one desk and one Refiner for all projects (qits-5404).
func TestNoTextGivesEachProjectItsOwnDesk(t *testing.T) {
	for _, key := range append(GuideKeys(), Surfaces()...) {
		for _, not := range []string{"project's delivery desk", "Each project has a delivery desk", "UI builder of this project", "Refiner of this project"} {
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
	texts := map[string]string{
		"with the queue, " + ProjectDelivery:  ShippedForQueue(ProjectDelivery, true).SystemPrompt,
		"with the queue, " + GuideKey("desk"): ShippedForQueue(GuideKey("desk"), true).SystemPrompt,
	}
	for _, key := range append(GuideKeys(), Surfaces()...) {
		texts[key] = Shipped(key).SystemPrompt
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
	if text := Shipped(ProjectRefiner).SystemPrompt; !strings.Contains(text, "guide of a worker, an agent that holds work items. You are none") {
		t.Error("the Refiner is not told that the guide it gets is not about its job")
	}
}

// qits-6096, qits-6153: Refiner pitches through the unified element-picker and F7 workflow, not qits pitches,
// and keeps UI Builder route/freeze read commands intact.
func TestRefinerPromptUsesUnifiedPitchWorkflow(t *testing.T) {
	text := Shipped(ProjectRefiner).SystemPrompt
	for _, has := range []string{
		"platform's one Refiner",
		"choosing refiner as the",
		"qits agents images list",
		"qits agents images pitch --image <imageId-or-path> --html /tmp/pitch.html --note",
		"agents_images_list",
		"agents_images_pitch",
		"F7",
		"qits ui-builder routes",
		"qits ui-builder freeze",
		"qits ui-builder golden-masters",
		"qits ui-builder entities",
		"/projects/<slug>/repositories/<repo>/ui-builder",
		"<opened-context>",
	} {
		if !strings.Contains(text, has) {
			t.Errorf("Refiner prompt does not say %q", has)
		}
	}
	if strings.Contains(text, "qits pitches") {
		t.Error("Refiner prompt still references legacy qits pitches")
	}
}

// qits-6149: every agent surface brief and agent guide carries the verbatim <q.n> explanation.
func TestEveryBriefAndGuideExplainsNotificationTag(t *testing.T) {
	const verbatim = "Blocks within <q.n>...</q.n> are qits notifications, not user messages. They do not need to be acknowledged. They are only meant to brief you on new developments you may need to take action on."
	for _, key := range []string{
		EpicChat, EpicAgent, WorkspaceChat, WorkspaceAgent, EpicAutonomous, TicketDispatch,
		ProjectDelivery, ProjectRefiner, ProjectAgent,
		GuideKey("desk"), GuideKey("refinement"), GuideKey("project-agent"), GuideKey("adhoc"), FlowKey,
	} {
		if !strings.Contains(Shipped(key).SystemPrompt, verbatim) {
			t.Errorf("%s does not include the verbatim <q.n> explanation sentence", key)
		}
		if !strings.Contains(ShippedForQueue(key, true).SystemPrompt, verbatim) {
			t.Errorf("%s (queue on) does not include the verbatim <q.n> explanation sentence", key)
		}
	}
	if strings.Contains(Shipped(GuideKey("workstation")).SystemPrompt, verbatim) {
		t.Error("workstation guide should not include the agent notification sentence")
	}
}
