// Package agentdefaults is what agent configuration ships with (Java
// AgentSurfaceDefaults, DevelopmentGuideDefaults): the surfaces and their
// shipped configurations, the MCP server keys, the development guide's
// parts, and the texts each shipped before, which the boot rolls unedited
// rows forward from.
//
// The texts are data: texts/<Java class>/<Java constant>.txt, each the exact
// value of the Java constant, extracted once from the Java source and checked
// against javac's values (qits-3394). checksums_test.go pins every file, so a
// hand edit shows. Only the composition is code.
package agentdefaults

import (
	"embed"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

//go:embed texts
var texts embed.FS

// text is the shipped text texts/<class>/<name>.txt.
func text(class, name string) string {
	b, err := texts.ReadFile("texts/" + class + "/" + name + ".txt")
	if err != nil {
		panic(err) // embedded at build time; the checksum test reads every name
	}
	return string(b)
}

func surfaceText(name string) string { return text("AgentSurfaceDefaults", name) }

func guideText(name string) string { return text("DevelopmentGuideDefaults", name) }

// The surfaces sessions launch with (Java AgentSurfaceDefaults). Each key is
// a wire contract with the daemons.
const (
	ProjectWork      = "project.work"
	EpicChat         = "epic.chat"
	EpicAgent        = "epic.agent"
	WorkspaceChat    = "workspace.chat"
	WorkspaceAgent   = "workspace.agent"
	EpicAutonomous   = "epic.autonomous"
	TicketDispatch   = "ticket.dispatch"
	ProjectDelivery  = "project.delivery"
	ProjectUIBuilder = "project.ui-builder"
	ProjectAgent     = "project.agent"
)

// Surfaces are the shipped surfaces in the editor's order: what the boot
// seeds and what the listing leads with.
func Surfaces() []string {
	return []string{ProjectWork, EpicChat, EpicAgent, WorkspaceChat, WorkspaceAgent, EpicAutonomous, TicketDispatch,
		ProjectDelivery, ProjectUIBuilder, ProjectAgent}
}

// ServerQits is the one built-in MCP server: the qits CLI over MCP.
const ServerQits = "qits"

// BuiltInServers are the built-in servers a surface may attach.
func BuiltInServers() []string { return []string{ServerQits} }

// ReservedServerKeys are the keys no catalog entry may claim: the retired
// per-service servers, then the built-in ones.
func ReservedServerKeys() []string {
	return []string{"repository", "observability", "actions", ServerQits}
}

// Harnesses are the known harnesses.
func Harnesses() []string {
	return []string{apigen.AgentHarnessClaude.String(), apigen.AgentHarnessKimi.String(), apigen.AgentHarnessAgy.String()}
}

// HarnessDisplayName is a harness's human-readable label for UIs and CLIs (qits-5187).
func HarnessDisplayName(harness string) string {
	switch harness {
	case apigen.AgentHarnessClaude.String():
		return "Claude Code"
	case apigen.AgentHarnessKimi.String():
		return "Kimi Code"
	case apigen.AgentHarnessAgy.String():
		return "Antigravity"
	default:
		return harness
	}
}

// PermissionModes are the known permission modes.
func PermissionModes() []string {
	return []string{apigen.AgentPermissionModeSkipPermissions.String(), apigen.AgentPermissionModePrompt.String()}
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	Attachment    = apigen.AgentMcpAttachmentDto
	CatalogEntry  = apigen.AgentMcpCatalogEntryDto
	Configuration = apigen.AgentSurfaceConfigurationDto
)

// The texts the shipped surfaces carry (Java AgentSurfaceDefaults).
var (
	composedRunPrompt = surfaceText("COMPOSED_RUN_PROMPT")
	agentDeskBrief    = surfaceText("AGENT_DESK_BRIEF")
	// ComposedRunBrief is what the two composed runs ship since qits-1679:
	// the orchestration prompt, then the brief on asking the desk.
	composedRunBrief          = composedRunPrompt + "\n\n" + agentDeskBrief
	deliveryDesk              = surfaceText("DELIVERY_DESK_PROMPT")
	uiBuilder                 = surfaceText("UI_BUILDER_PROMPT")
	projectAgentPrompt        = surfaceText("PROJECT_AGENT_PROMPT")
	projectAgentInitialPrompt = surfaceText("PROJECT_AGENT_INITIAL_PROMPT")
)

// qits is the built-in server as every shipped surface attaches it.
func qits(readOnly bool) []Attachment {
	return []Attachment{{Server: ServerQits, ReadOnly: readOnly, AllowedTools: []string{},
		NarrowProject: false, NarrowRepository: false, NarrowWorkspace: false}}
}

// surface is a shipped configuration: Claude, no model, no effort, skip
// permissions, activity tracking on, no external servers, no disabled plugins.
func surface(key string, remoteControl bool, systemPrompt, initialPrompt string, servers []Attachment) Configuration {
	return Configuration{Surface: key, Harness: apigen.AgentHarnessClaude, RemoteControl: remoteControl, PermissionMode: apigen.AgentPermissionModeSkipPermissions,
		ActivityTracking: true, SystemPrompt: systemPrompt, InitialPrompt: initialPrompt, McpServers: servers,
		ExternalMcpServers: []CatalogEntry{}, DisabledPlugins: []string{}, Shipped: true,
		Model: "", Effort: ""}
}

// shipped is a surface's shipped configuration; ok is false for a key that
// ships none.
func shipped(key string) (Configuration, bool) {
	switch key {
	case ProjectWork:
		return surface(key, true, "", "", qits(false)), true
	case EpicChat, WorkspaceChat:
		return surface(key, true, agentDeskBrief, "", qits(false)), true
	case EpicAgent, WorkspaceAgent:
		return surface(key, false, agentDeskBrief, "", qits(false)), true
	case EpicAutonomous:
		return surface(key, true, composedRunBrief, surfaceText("PROJECT_TASK_PROMPT_BOOTSTRAP"), qits(true)), true
	case TicketDispatch:
		return surface(key, true, composedRunBrief, surfaceText("WORKSPACE_TASK_PROMPT_BOOTSTRAP"), qits(true)), true
	case ProjectDelivery:
		return surface(key, true, deliveryDesk, "", qits(false)), true
	case ProjectUIBuilder:
		return surface(key, true, uiBuilder, "", qits(false)), true
	case ProjectAgent:
		c := surface(key, true, projectAgentPrompt, projectAgentInitialPrompt, qits(false))
		c.DisabledPlugins = []string{
			"gopls-lsp@claude-plugins-official",
			"typescript-lsp@claude-plugins-official",
		}
		return c, true
	}
	var none Configuration
	return none, false
}

// Shipped is what a surface reads as when no row holds it (Java
// AgentSurfaceDefaults.shippedDefault): a guide part as its surface, a
// shipped surface its default, anything else the neutral default.
func Shipped(key string) Configuration {
	if IsGuideKey(key) {
		return GuideSurface(key)
	}
	if c, ok := shipped(key); ok {
		return c
	}
	return Neutral(key)
}

// Neutral is a surface nobody ships a default for: the harness's own
// everything, no prompts and no servers.
func Neutral(key string) Configuration {
	return Configuration{Surface: key, Harness: apigen.AgentHarnessClaude, PermissionMode: apigen.AgentPermissionModeSkipPermissions, ActivityTracking: true,
		McpServers: []Attachment{}, ExternalMcpServers: []CatalogEntry{}, DisabledPlugins: []string{}, Shipped: true,
		Model: "", Effort: "", RemoteControl: false, SystemPrompt: "", InitialPrompt: ""}
}

// Rollout is one surface's previous shipped prompts of one kind, the system or
// the first one, oldest first, and its current one: a stored prompt equal to a
// previous one was never edited, and the boot rewrites it to the current one.
type Rollout struct {
	Surface  string
	Previous []string
	Current  string
}

// BriefRollouts are the workspace and composed surfaces' briefs, the UI
// builder's (Java AgentBriefRollout) and the project agent's.
func BriefRollouts() []Rollout {
	var out []Rollout
	for _, s := range []string{EpicChat, EpicAgent, WorkspaceChat, WorkspaceAgent} {
		out = append(out, Rollout{Surface: s, Previous: []string{"", surfaceText("QITS_1724_AGENT_DESK_BRIEF")}, Current: agentDeskBrief})
	}
	before1724 := composedRunPrompt + "\n\n" + surfaceText("QITS_1724_AGENT_DESK_BRIEF")
	for _, s := range []string{EpicAutonomous, TicketDispatch} {
		out = append(out, Rollout{Surface: s, Previous: []string{composedRunPrompt, before1724}, Current: composedRunBrief})
	}
	out = append(out, Rollout{Surface: ProjectUIBuilder, Current: uiBuilder, Previous: surfaceTexts(
		"QITS_2154_UI_BUILDER_PROMPT", "QITS_2156_UI_BUILDER_PROMPT", "QITS_2499_UI_BUILDER_PROMPT", "QITS_5330_UI_BUILDER_PROMPT",
		"QITS_5400_UI_BUILDER_PROMPT")})
	out = append(out, Rollout{Surface: ProjectAgent, Current: projectAgentPrompt, Previous: surfaceTexts(
		"QITS_5415_PREVIOUS_PROJECT_AGENT_PROMPT", "QITS_5400_PROJECT_AGENT_PROMPT")})
	return out
}

// DeliveryDeskRollout is the delivery desk's brief (Java
// DeliveryDeskBriefRollout).
func DeliveryDeskRollout() Rollout {
	return Rollout{Surface: ProjectDelivery, Current: deliveryDesk, Previous: surfaceTexts(
		"PREVIOUS_DELIVERY_DESK_PROMPT", "QITS_1517_DELIVERY_DESK_PROMPT", "QITS_1560_DELIVERY_DESK_PROMPT",
		"QITS_1569_DELIVERY_DESK_PROMPT", "QITS_1571_DELIVERY_DESK_PROMPT", "QITS_1568_DELIVERY_DESK_PROMPT",
		"QITS_1596_DELIVERY_DESK_PROMPT", "QITS_1601_DELIVERY_DESK_PROMPT", "QITS_1597_DELIVERY_DESK_PROMPT",
		"QITS_1604_DELIVERY_DESK_PROMPT", "QITS_1618_DELIVERY_DESK_PROMPT", "QITS_1621_DELIVERY_DESK_PROMPT",
		"QITS_1679_DELIVERY_DESK_PROMPT", "QITS_1724_DELIVERY_DESK_PROMPT", "QITS_1748_DELIVERY_DESK_PROMPT",
		"QITS_1755_DELIVERY_DESK_PROMPT", "QITS_1757_DELIVERY_DESK_PROMPT", "QITS_1759_DELIVERY_DESK_PROMPT",
		"QITS_634_DELIVERY_DESK_PROMPT", "QITS_1819_DELIVERY_DESK_PROMPT", "QITS_1870_DELIVERY_DESK_PROMPT",
		"QITS_1899_PRE_DELIVERY_DESK_PROMPT", "QITS_1899_DELIVERY_DESK_PROMPT", "QITS_2089_PRE_DELIVERY_DESK_PROMPT",
		"QITS_2496_PRE_DELIVERY_DESK_PROMPT", "QITS_2672_PRE_DELIVERY_DESK_PROMPT", "QITS_2573_PRE_DELIVERY_DESK_PROMPT",
		"QITS_2779_PRE_DELIVERY_DESK_PROMPT", "QITS_2785_PRE_DELIVERY_DESK_PROMPT", "QITS_3095_PRE_DELIVERY_DESK_PROMPT",
		"QITS_3967_PRE_DELIVERY_DESK_PROMPT", "QITS_4018_PRE_DELIVERY_DESK_PROMPT",
		"QITS_4237_PRE_DELIVERY_DESK_PROMPT", "QITS_5036_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5058_PRE_DELIVERY_DESK_PROMPT", "QITS_5194_PRE_DELIVERY_DESK_PROMPT",
		"QITS_4936_PRE_DELIVERY_DESK_PROMPT", "QITS_5250_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5340_PRE_DELIVERY_DESK_PROMPT", "QITS_5400_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5417_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5535_PRE_DELIVERY_DESK_PROMPT", "QITS_5515_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5515_2_PRE_DELIVERY_DESK_PROMPT", "QITS_5559_PRE_DELIVERY_DESK_PROMPT",
		"QITS_5513_PRE_DELIVERY_DESK_PROMPT")}
}

// InitialPromptRollouts are the surfaces' previous shipped first prompts. The
// delivery desk ships none since qits-5515: the platform sends it a message
// with everything that is open.
func InitialPromptRollouts() []Rollout {
	return []Rollout{{Surface: ProjectDelivery, Previous: surfaceTexts("QITS_5515_PRE_DELIVERY_DESK_INITIAL_PROMPT"),
		Current: Shipped(ProjectDelivery).InitialPrompt}}
}

// surfaceTexts are the surface texts named.
func surfaceTexts(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = surfaceText(n)
	}
	return out
}

// GuidePrefix starts every guide key (Java DevelopmentGuideDefaults).
const GuidePrefix = "guide."

// FlowKey is the development flow every in-platform guide ends with.
const FlowKey = GuidePrefix + "flow"

// GuideKey is a guide variant's key.
func GuideKey(variant string) string { return GuidePrefix + variant }

// IsGuideKey is true for a guide part's key. Guide parts are surface rows
// that no launch reads.
func IsGuideKey(key string) bool { return strings.HasPrefix(key, GuidePrefix) }

// guideShipped are the guide parts' texts, by key.
var guideShipped = map[string]string{
	GuideKey("workstation"):   guideText("WORKSTATION_GUIDE"),
	GuideKey("agent"):         guideText("AGENT_GUIDE"),
	GuideKey("desk"):          guideText("DESK_GUIDE"),
	GuideKey("refinement"):    guideText("REFINEMENT_GUIDE"),
	GuideKey("project-agent"): guideText("PROJECT_AGENT_GUIDE"),
	GuideKey("adhoc"):         guideText("ADHOC_GUIDE"),
	FlowKey:                   guideText("DEVELOPMENT_FLOW"),
}

// AdhocAdmin is what the ad-hoc guide says besides to an admin agent (qits-5065). It is no surface:
// nobody edits what the role must not be used for.
var AdhocAdmin = guideText("ADHOC_ADMIN_GUIDE")

// GuideKeys are the stored guide parts: one per variant, then the flow.
func GuideKeys() []string {
	return []string{GuideKey("workstation"), GuideKey("agent"), GuideKey("desk"), GuideKey("refinement"),
		GuideKey("project-agent"), GuideKey("adhoc"), FlowKey}
}

// GuideSurface is a guide part as a surface row: its text as the system
// prompt, nothing else set (Java DevelopmentGuideDefaults.asSurface).
func GuideSurface(key string) Configuration {
	return Configuration{Surface: key, Harness: apigen.AgentHarnessClaude, PermissionMode: apigen.AgentPermissionModeSkipPermissions, SystemPrompt: guideShipped[key],
		McpServers: []Attachment{}, ExternalMcpServers: []CatalogEntry{}, DisabledPlugins: []string{}, Shipped: true,
		Model: "", Effort: "", RemoteControl: false, ActivityTracking: false, InitialPrompt: ""}
}

// GuideRollouts are the guide parts' previous texts (Java
// DevelopmentGuideDefaults.PREVIOUS).
func GuideRollouts() []Rollout {
	g := func(key string, names ...string) Rollout {
		prev := make([]string, len(names))
		for i, n := range names {
			prev[i] = guideText(n)
		}
		return Rollout{Surface: key, Previous: prev, Current: guideShipped[key]}
	}
	return []Rollout{
		g(GuideKey("workstation"), "QITS_1679_WORKSTATION_GUIDE", "QITS_1724_PREVIOUS_WORKSTATION_GUIDE",
			"QITS_2082_PREVIOUS_WORKSTATION_GUIDE", "QITS_3131_PREVIOUS_WORKSTATION_GUIDE", "QITS_3118_PREVIOUS_WORKSTATION_GUIDE",
			"QITS_3177_PREVIOUS_WORKSTATION_GUIDE", "QITS_3298_PREVIOUS_WORKSTATION_GUIDE", "QITS_3462_PREVIOUS_WORKSTATION_GUIDE",
			"QITS_3428_PREVIOUS_WORKSTATION_GUIDE", "QITS_3967_PREVIOUS_WORKSTATION_GUIDE", "QITS_4042_PREVIOUS_WORKSTATION_GUIDE",
			"QITS_5418_PREVIOUS_WORKSTATION_GUIDE"),
		g(GuideKey("desk"), "QITS_1679_DESK_GUIDE", "QITS_1689_DESK_GUIDE", "QITS_1725_DESK_GUIDE", "QITS_1751_DESK_GUIDE",
			"QITS_1756_DESK_GUIDE", "QITS_1755_DESK_GUIDE", "QITS_1819_DESK_GUIDE", "QITS_1899_DESK_GUIDE", "QITS_2573_DESK_GUIDE",
			"QITS_3967_DESK_GUIDE"),
		g(GuideKey("refinement"), "QITS_1679_REFINEMENT_GUIDE", "QITS_4018_PREVIOUS_REFINEMENT_GUIDE"),
		g(FlowKey, "QITS_1679_DEVELOPMENT_FLOW", "QITS_1724_PREVIOUS_DEVELOPMENT_FLOW", "QITS_1665_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_1774_PREVIOUS_DEVELOPMENT_FLOW", "QITS_1790_PREVIOUS_DEVELOPMENT_FLOW", "QITS_1816_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_706_PREVIOUS_DEVELOPMENT_FLOW", "QITS_1899_PREVIOUS_DEVELOPMENT_FLOW", "QITS_1960_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_3131_PREVIOUS_DEVELOPMENT_FLOW", "QITS_3118_PREVIOUS_DEVELOPMENT_FLOW", "QITS_3177_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_3298_PREVIOUS_DEVELOPMENT_FLOW", "QITS_3462_PREVIOUS_DEVELOPMENT_FLOW", "QITS_3967_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_4018_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5054_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5120_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_5150_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5126_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5194_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5250_PREVIOUS_DEVELOPMENT_FLOW",
			"QITS_5379_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5415_PREVIOUS_DEVELOPMENT_FLOW", "QITS_5025_PREVIOUS_DEVELOPMENT_FLOW"),
		g(GuideKey("project-agent"), "QITS_3428_PREVIOUS_PROJECT_AGENT_GUIDE", "QITS_3967_PREVIOUS_PROJECT_AGENT_GUIDE",
			"QITS_5035_PREVIOUS_PROJECT_AGENT_GUIDE", "QITS_5054_PREVIOUS_PROJECT_AGENT_GUIDE", "QITS_5415_PREVIOUS_PROJECT_AGENT_GUIDE"),
		g(GuideKey("adhoc"), "QITS_5035_PREVIOUS_ADHOC_GUIDE", "QITS_5035_RELEASED_ADHOC_GUIDE",
			"QITS_5054_PREVIOUS_ADHOC_GUIDE", "QITS_5133_PREVIOUS_ADHOC_GUIDE", "QITS_5415_PREVIOUS_ADHOC_GUIDE"),
	}
}
