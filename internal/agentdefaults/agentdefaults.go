// Package agentdefaults is what agent configuration ships with (Java
// AgentSurfaceDefaults, DevelopmentGuideDefaults): the surfaces and their
// code-defined configurations, the MCP server keys, and the development
// guide's parts.
//
// The texts are data: texts/<Java class>/<Java constant>.txt. checksums_test.go
// pins every file, so a hand edit shows. Only the composition is code.
package agentdefaults

import (
	"bytes"
	"embed"
	"strings"
	"text/template"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

//go:embed texts
var texts embed.FS

// text is the shipped text texts/<class>/<name>.txt.
//
// A text may say one thing while the platform's queue gives out the work and
// another while it does not (qits-5423): {{if .Queue}}...{{else}}...{{end}}.
// text is the one without the queue; queued is the other.
func text(class, name string) string { return form(class, name, false) }

func queued(class, name string) string { return form(class, name, true) }

func form(class, name string, queue bool) string {
	b, err := texts.ReadFile("texts/" + class + "/" + name + ".txt")
	if err != nil {
		panic(err) // embedded at build time; the checksum test reads every name
	}
	if !bytes.Contains(b, []byte("{{")) {
		return string(b)
	}
	var out strings.Builder
	if err := template.Must(template.New(name).Parse(string(b))).Execute(&out, struct{ Queue bool }{queue}); err != nil {
		panic(err)
	}
	return out.String()
}

func surfaceText(name string) string { return text("AgentSurfaceDefaults", name) }

func guideText(name string) string { return text("DevelopmentGuideDefaults", name) }

// The surfaces sessions launch with (Java AgentSurfaceDefaults). Each key is
// a wire contract with the daemons.
const (
	ProjectWork    = "project.work"
	EpicChat       = "epic.chat"
	EpicAgent      = "epic.agent"
	WorkspaceChat  = "workspace.chat"
	WorkspaceAgent = "workspace.agent"
	EpicAutonomous = "epic.autonomous"
	// TicketDispatch: nothing here starts an agent on it any more (qits-5425), but it is what
	// qits-workspace-godaemon runs a session with when its start names no surface.
	TicketDispatch   = "ticket.dispatch"
	ProjectDelivery  = "project.delivery"
	ProjectUIBuilder = "project.ui-builder"
	ProjectAgent     = "project.agent"
)

// Surfaces are the code-defined surfaces in listing order.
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
	return []string{apigen.AgentHarnessClaude.String(), apigen.AgentHarnessAgy.String()}
}

// HarnessDisplayName is a harness's human-readable label for UIs and CLIs (qits-5187).
func HarnessDisplayName(harness string) string {
	switch harness {
	case apigen.AgentHarnessClaude.String():
		return "Claude Code"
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
	deliveryDeskQueued        = queued("AgentSurfaceDefaults", "DELIVERY_DESK_PROMPT")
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

// ExternalMcpKeys are the external MCP catalog keys declared in code for a
// surface, in order. None are currently declared.
func ExternalMcpKeys(key string) []string {
	return nil
}

// shipped is a surface's code-defined configuration; ok is false for a key
// that ships none.
func shipped(key string, queueOn bool) (Configuration, bool) {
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
		prompt := deliveryDesk
		if queueOn {
			prompt = deliveryDeskQueued
		}
		return surface(key, true, prompt, "", qits(false)), true
	case ProjectUIBuilder:
		return surface(key, true, uiBuilder, "", qits(false)), true
	case ProjectAgent:
		c := surface(key, true, projectAgentPrompt, projectAgentInitialPrompt, qits(false))
		c.DisabledPlugins = []string{
			"gopls-lsp@claude-plugins-official",
			"jdtls-lsp@claude-plugins-official",
			"typescript-lsp@claude-plugins-official",
		}
		return c, true
	}
	var none Configuration
	return none, false
}

// Shipped is a surface's code-defined configuration with the queue off: a guide
// part as its surface, a shipped surface its configuration, anything else the
// neutral default.
func Shipped(key string) Configuration { return ShippedForQueue(key, false) }

// ShippedForQueue is a surface's code-defined configuration rendered for the
// queue mode (project.delivery and guide.desk vary with queueOn).
func ShippedForQueue(key string, queueOn bool) Configuration {
	if IsGuideKey(key) {
		return GuideSurfaceForQueue(key, queueOn)
	}
	if c, ok := shipped(key, queueOn); ok {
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

// GuidePrefix starts every guide key (Java DevelopmentGuideDefaults).
const GuidePrefix = "guide."

// FlowKey is the development flow every in-platform guide ends with.
const FlowKey = GuidePrefix + "flow"

// GuideKey is a guide variant's key.
func GuideKey(variant string) string { return GuidePrefix + variant }

// IsGuideKey is true for a guide part's key. Guide parts are surfaces that no
// launch reads.
func IsGuideKey(key string) bool { return strings.HasPrefix(key, GuidePrefix) }

// guideShipped are the guide parts' texts, by key (with the queue off).
var guideShipped = map[string]string{
	GuideKey("workstation"):   guideText("WORKSTATION_GUIDE"),
	GuideKey("desk"):          guideText("DESK_GUIDE"),
	GuideKey("refinement"):    guideText("REFINEMENT_GUIDE"),
	GuideKey("project-agent"): guideText("PROJECT_AGENT_GUIDE"),
	GuideKey("adhoc"):         guideText("ADHOC_GUIDE"),
	FlowKey:                   guideText("DEVELOPMENT_FLOW"),
}

var deskGuideQueued = queued("DevelopmentGuideDefaults", "DESK_GUIDE")

// AdhocAdmin is what the ad-hoc guide says besides to an admin agent (qits-5065). It is no surface:
// nobody edits what the role must not be used for.
var AdhocAdmin = guideText("ADHOC_ADMIN_GUIDE")

// GuideKeys are the guide parts: one per variant, then the flow.
func GuideKeys() []string {
	return []string{GuideKey("workstation"), GuideKey("desk"), GuideKey("refinement"),
		GuideKey("project-agent"), GuideKey("adhoc"), FlowKey}
}

// GuideSurface is a guide part as a surface configuration with the queue off:
// its text as the system prompt, nothing else set.
func GuideSurface(key string) Configuration { return GuideSurfaceForQueue(key, false) }

// GuideSurfaceForQueue is a guide part as a surface configuration rendered for
// the queue mode.
func GuideSurfaceForQueue(key string, queueOn bool) Configuration {
	prompt := guideShipped[key]
	if queueOn && key == GuideKey("desk") {
		prompt = deskGuideQueued
	}
	return Configuration{Surface: key, Harness: apigen.AgentHarnessClaude, PermissionMode: apigen.AgentPermissionModeSkipPermissions, SystemPrompt: prompt,
		McpServers: []Attachment{}, ExternalMcpServers: []CatalogEntry{}, DisabledPlugins: []string{}, Shipped: true,
		Model: "", Effort: "", RemoteControl: false, ActivityTracking: false, InitialPrompt: ""}
}
