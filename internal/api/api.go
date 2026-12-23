// Package api is the service's route table: every route of the Java service
// (qits-projects-service) that stays in qits-projects, under the same path,
// guarded by the same roles. Each table below is one Java controller or raw
// route; the roles are its @RolesAllowed (a method's own list replaces the
// class's). qits:system is admitted everywhere by the guard, as on every
// platform API (qits-3092).
//
// Not here: release requests (epic qits-3367, qits-release; but for the
// wrapper-closings read, qits-3873, which reads qits-release) and repositories
// (epic qits-3368, the githost). README.md lists every Java route and where
// it goes.
//
// Until the feature a route names implements it, the route answers 501 after
// the role check, so 401 and 403 are already the real answers.
package api

import (
	"fmt"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// The roles the Java service names.
const (
	Admin      = "qits:admin"
	AdminAgent = "qits:admin-agent"
	DeskAdmin  = "qits:desk-admin"
	Desk       = "qits:desk"
	Agent      = "qits:agent"
	System     = "qits:system"
	CIRun      = "qits:ci-run"
)

// Route is one route of the service.
type Route struct {
	// Method is the HTTP method. Empty for a raw route the service serves
	// itself: the desk daemon's sockets and proxy, which take WebSocket
	// upgrades and any method.
	Method string
	// Path is the ServeMux path, the Java path with its parameters.
	Path string
	// Roles admit a caller holding one of them.
	Roles []string
	// AnyCaller routes admit every caller with a valid bearer, whatever its
	// roles: the desk daemon's dial-back, whose nonce and bound token
	// subject are checked by the route itself.
	AnyCaller bool
	// Task is the feature of epic qits-3369 that implements the route.
	Task string
	// Loose routes are registered with a parameter for every segment after
	// their first parameter, and no method; the route checks the method and
	// those segments itself. JAX-RS lets a literal segment win over a
	// parameter; Go's ServeMux refuses two patterns that overlap with
	// neither more specific. Only a route that would clash is loose.
	Loose bool
}

// Pattern is the route's ServeMux pattern.
func (r Route) Pattern() string {
	if r.Loose {
		return loosePath(r.Path)
	}
	if r.Method == "" {
		return r.Path
	}
	return r.Method + " " + r.Path
}

// Key is the route's key in the map of implemented routes: "METHOD path".
func (r Route) Key() string { return r.Method + " " + r.Path }

// loosePath is path with every literal segment after the first parameter
// made a parameter, named by its position.
func loosePath(path string) string {
	segs := strings.Split(path, "/")
	param := false
	for i, s := range segs {
		switch {
		case strings.HasPrefix(s, "{"):
			param = true
		case param:
			segs[i] = fmt.Sprintf("{segment%d}", i)
		}
	}
	return strings.Join(segs, "/")
}

// strict answers a loose route's request only when its method and literal
// segments are the route's: 404 for another path, 405 for another method.
func strict(r Route, next http.Handler) http.Handler {
	want := strings.Split(r.Path, "/")
	loose := strings.Split(loosePath(r.Path), "/")
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		for i, s := range loose {
			if s != want[i] && req.PathValue(strings.Trim(s, "{}")) != want[i] {
				http.NotFound(w, req)
				return
			}
		}
		if req.Method != r.Method {
			w.Header().Set("Allow", r.Method)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// Table is the routes of one Java controller.
type Table struct {
	Name   string
	Routes []Route
}

// Register registers every route of tables on mux, each behind its role
// check. impl holds the routes implemented so far, keyed "METHOD path" as
// the table names them; any other route answers 501.
func Register(mux app.Mux, guard app.Guard, impl map[string]http.Handler, tables ...Table) {
	for _, t := range tables {
		for _, r := range t.Routes {
			inner := impl[r.Key()]
			if inner == nil {
				inner = notImplemented(r.Task)
			}
			h := guard.Middleware(r.Roles...)(inner)
			if r.Loose {
				h = strict(r, h)
			}
			mux.Handle(r.Pattern(), h)
		}
	}
}

// notImplemented answers 501, naming the feature that brings the route.
func notImplemented(task string) http.Handler {
	body := app.Problem{
		Message: fmt.Sprintf("Not implemented yet: %s brings this route.", task),
		Code:    "NOT_IMPLEMENTED",
	}
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		app.JSON(w, http.StatusNotImplemented, body)
	})
}

// The features of epic qits-3369 that implement the routes.
const (
	taskProjects    = "qits-3390" // projects, the project-configuration reconcile, the guide
	taskWork        = "qits-3391" // work entities of every archetype
	taskIdeas       = "qits-3392" // ideas, pitches and dossiers
	taskRefinement  = "qits-3393" // refinement rooms
	taskAgentConfig = "qits-3394" // agent configuration
	taskDesk        = "qits-3395" // the desk, desk triggers and named agents
	taskDispatch    = "qits-3396" // dispatch and phase advance
	taskClosings    = "qits-3873" // the wrapper-closings read
	taskOrphans     = "qits-5036" // the orphaned work of a project
)

const prefix = "/projects/api"

// Tables are every route of the service, one table per Java controller.
var Tables = []Table{
	developmentGuideController,
	projectController,
	projectEventsController,
	projectWorkWorkspacesController,
	workWorkspacesController,
	projectWorkController,
	workArchetypesController,
	workAuditController,
	workChildrenController,
	workCommentController,
	workController,
	pitchController,
	ideaController,
	workDossierAssetController,
	workDossierController,
	projectRefinementsController,
	refinementController,
	refinementDesignController,
	refinementEventsController,
	refinementPromptAttachmentController,
	refinementPromptDraftController,
	workRefinementController,
	agentCapabilityController,
	agentConfigurationController,
	agentMcpCatalogController,
	agentSurfaceConfigurationController,
	agentContainerController,
	pinsController,
	projectAgentsController,
	projectDeskTriggersController,
	projectFrontDeskController,
	workAgentWaitingController,
	workDispatchController,
	wrapperClosingsController,
	daemonAndProxy,
}

// DevelopmentGuideController (qits-3390).
var developmentGuideController = Table{"DevelopmentGuideController", []Route{
	{Method: "GET", Path: prefix + "/guide", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent}, Task: taskProjects},
	{Method: "GET", Path: prefix + "/guide/variants", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent}, Task: taskProjects},
}}

// ProjectController: /projects. Its repository routes are not here: they move to
// the githost (epic qits-3368). createProject, deleteProject and
// ensureAgentConfigRepository are here although they also create or remove
// repositories: the Go service will ask the githost for that part.
var projectController = Table{"ProjectController", []Route{
	{Method: "POST", Path: prefix + "/projects", Roles: []string{Admin, AdminAgent, Desk}, Task: taskProjects},
	{Method: "GET", Path: prefix + "/projects/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskProjects},
	{Method: "GET", Path: prefix + "/projects", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskProjects},
	{Method: "GET", Path: prefix + "/projects/{projectId}/delivery", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskProjects},
	{Method: "PUT", Path: prefix + "/projects/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskProjects},
	{Method: "POST", Path: prefix + "/projects/{projectId}/reconcile", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskProjects},
	{Method: "DELETE", Path: prefix + "/projects/{id}", Roles: []string{Admin, AdminAgent}, Task: taskProjects},
	{Method: "POST", Path: prefix + "/projects/{projectId}/agent-config-repository", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
}}

// ProjectEventsController (qits-3390).
var projectEventsController = Table{"ProjectEventsController", []Route{
	{Method: "GET", Path: prefix + "/projects/{projectId}/events", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskProjects},
}}

// ProjectWorkWorkspacesController (qits-3391).
var projectWorkWorkspacesController = Table{"ProjectWorkWorkspacesController", []Route{
	{Method: "GET", Path: prefix + "/projects/{project}/work/workspaces", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
}}

// WorkWorkspacesController (qits-3391).
var workWorkspacesController = Table{"WorkWorkspacesController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/workspaces", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
}}

// ProjectWorkController (qits-3391).
var projectWorkController = Table{"ProjectWorkController", []Route{
	{Method: "GET", Path: prefix + "/projects/{project}/work", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskWork},
	{Method: "GET", Path: prefix + "/projects/{project}/work/briefs", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "GET", Path: prefix + "/projects/{project}/work/orphaned", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskOrphans},
}}

// WorkArchetypesController (qits-3391).
var workArchetypesController = Table{"WorkArchetypesController", []Route{
	{Method: "GET", Path: prefix + "/work/archetypes", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "GET", Path: prefix + "/work/archetypes/{archetype}/schemas/{door}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
}}

// WorkAuditController (qits-3391).
var workAuditController = Table{"WorkAuditController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/audit", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
}}

// WorkChildrenController (qits-3391).
var workChildrenController = Table{"WorkChildrenController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/children", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/children", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
}}

// WorkCommentController (qits-3391).
var workCommentController = Table{"WorkCommentController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/comments", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/comments", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskWork},
	{Method: "PATCH", Path: prefix + "/work/{qualifiedId}/comments/{commentId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "DELETE", Path: prefix + "/work/{qualifiedId}/comments/{commentId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskWork},
}}

// WorkController (qits-3391).
var workController = Table{"WorkController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System, CIRun}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System, Desk}, Task: taskWork},
	{Method: "PUT", Path: prefix + "/work/{qualifiedId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "PATCH", Path: prefix + "/work/{qualifiedId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskWork},
	{Method: "PUT", Path: prefix + "/work/{qualifiedId}/priority", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work/transition", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/status", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System, Desk}, Task: taskWork},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/blocked", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskWork},
	{Method: "DELETE", Path: prefix + "/work/{qualifiedId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, Desk}, Task: taskWork},
}}

// PitchController (qits-3392).
var pitchController = Table{"PitchController", []Route{
	{Method: "GET", Path: prefix + "/pitches", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
	{Method: "GET", Path: prefix + "/pitches/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
	{Method: "GET", Path: prefix + "/pitches/{id}/versions/{number}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/pitches", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/pitches/{id}/versions", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/pitches/{id}/archive", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk, Agent, System}, Task: taskIdeas},
}}

// IdeaController (qits-3392).
var ideaController = Table{"IdeaController", []Route{
	{Method: "GET", Path: prefix + "/ideas", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskIdeas},
	{Method: "GET", Path: prefix + "/ideas/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent, System}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/ideas", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskIdeas},
	{Method: "PATCH", Path: prefix + "/ideas/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskIdeas},
	{Method: "PUT", Path: prefix + "/ideas/{id}/priority", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/ideas/{id}/archive", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/ideas/{id}/unarchive", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskIdeas},
}}

// WorkDossierAssetController (qits-3392).
var workDossierAssetController = Table{"WorkDossierAssetController", []Route{
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/dossier-assets", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/dossier-assets", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	// Loose: it would clash with GET /work/archetypes/{archetype}/schemas/{door}.
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/dossier-assets/{assetId}/content", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas, Loose: true},
}}

// WorkDossierController (qits-3392).
var workDossierController = Table{"WorkDossierController", []Route{
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/dossier", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/dossier", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/dossier/{page}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "PUT", Path: prefix + "/work/{qualifiedId}/dossier/{page}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/dossier/{page}/move", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
	{Method: "DELETE", Path: prefix + "/work/{qualifiedId}/dossier/{page}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskIdeas},
}}

// ProjectRefinementsController (qits-3393).
var projectRefinementsController = Table{"ProjectRefinementsController", []Route{
	{Method: "GET", Path: prefix + "/projects/{projectId}/refinements", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
}}

// RefinementController (qits-3393).
var refinementController = Table{"RefinementController", []Route{
	{Method: "GET", Path: prefix + "/refinements/{id}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/ensure", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/stop", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/ensure-container", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/discard", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
}}

// RefinementDesignController (qits-3393).
var refinementDesignController = Table{"RefinementDesignController", []Route{
	{Method: "GET", Path: prefix + "/refinements/{id}/designs", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/designs", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "GET", Path: prefix + "/refinements/{id}/designs/{designId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "PUT", Path: prefix + "/refinements/{id}/designs/{designId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "DELETE", Path: prefix + "/refinements/{id}/designs/{designId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
}}

// RefinementEventsController (qits-3393).
var refinementEventsController = Table{"RefinementEventsController", []Route{
	{Method: "GET", Path: prefix + "/refinements/{id}/events", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
}}

// RefinementPromptAttachmentController (qits-3393).
var refinementPromptAttachmentController = Table{"RefinementPromptAttachmentController", []Route{
	{Method: "GET", Path: prefix + "/refinements/{id}/prompt-attachments", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "POST", Path: prefix + "/refinements/{id}/prompt-attachments", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "PUT", Path: prefix + "/refinements/{id}/prompt-attachments/{attachmentId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "GET", Path: prefix + "/refinements/{id}/prompt-attachments/{attachmentId}/content", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "DELETE", Path: prefix + "/refinements/{id}/prompt-attachments/{attachmentId}", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
}}

// RefinementPromptDraftController (qits-3393).
var refinementPromptDraftController = Table{"RefinementPromptDraftController", []Route{
	{Method: "GET", Path: prefix + "/refinements/{id}/prompt-draft", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
	{Method: "PUT", Path: prefix + "/refinements/{id}/prompt-draft", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "DELETE", Path: prefix + "/refinements/{id}/prompt-draft", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
}}

// WorkRefinementController (qits-3393).
var workRefinementController = Table{"WorkRefinementController", []Route{
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/refinement", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskRefinement},
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/refinement", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskRefinement},
}}

// AgentCapabilityController (qits-3394).
var agentCapabilityController = Table{"AgentCapabilityController", []Route{
	{Method: "GET", Path: prefix + "/agent-capabilities", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskAgentConfig},
	{Method: "PUT", Path: prefix + "/agent-capabilities", Roles: []string{Admin, AdminAgent, DeskAdmin, System}, Task: taskAgentConfig},
}}

// AgentConfigurationController (qits-3394).
var agentConfigurationController = Table{"AgentConfigurationController", []Route{
	{Method: "GET", Path: prefix + "/agent-configuration", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskAgentConfig},
	{Method: "GET", Path: prefix + "/agent-configuration/document", Roles: []string{System}, Task: taskAgentConfig},
}}

// AgentMcpCatalogController (qits-3394).
var agentMcpCatalogController = Table{"AgentMcpCatalogController", []Route{
	{Method: "GET", Path: prefix + "/agent-mcp-catalog", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
	{Method: "GET", Path: prefix + "/agent-mcp-catalog/credentials", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
	{Method: "PUT", Path: prefix + "/agent-mcp-catalog/credentials/{key}", Roles: []string{Admin, AdminAgent}, Task: taskAgentConfig},
	{Method: "DELETE", Path: prefix + "/agent-mcp-catalog/credentials/{key}", Roles: []string{Admin, AdminAgent}, Task: taskAgentConfig},
	{Method: "GET", Path: prefix + "/agent-mcp-catalog/{key}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
	{Method: "PUT", Path: prefix + "/agent-mcp-catalog/{key}", Roles: []string{Admin, AdminAgent}, Task: taskAgentConfig},
	{Method: "DELETE", Path: prefix + "/agent-mcp-catalog/{key}", Roles: []string{Admin, AdminAgent}, Task: taskAgentConfig},
}}

// AgentSurfaceConfigurationController (qits-3394).
var agentSurfaceConfigurationController = Table{"AgentSurfaceConfigurationController", []Route{
	{Method: "GET", Path: prefix + "/agent-surfaces", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
	{Method: "GET", Path: prefix + "/agent-surfaces/{surface}", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
	{Method: "PUT", Path: prefix + "/agent-surfaces/{surface}", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskAgentConfig},
	{Method: "GET", Path: prefix + "/agent-surfaces/{surface}/revisions", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskAgentConfig},
}}

// AgentContainerController (qits-3395).
var agentContainerController = Table{"AgentContainerController", []Route{
	{Method: "POST", Path: prefix + "/projects/{projectId}/agent-container/ensure", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "POST", Path: prefix + "/projects/{projectId}/agent-container/stop", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "GET", Path: prefix + "/projects/{projectId}/agent-container", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskDesk},
	{Method: "DELETE", Path: prefix + "/projects/{projectId}/agent-container", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
}}

// PinsController (qits-3395).
var pinsController = Table{"PinsController", []Route{
	{Method: "GET", Path: prefix + "/pins", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskDesk},
}}

// ProjectAgentsController (qits-3395).
var projectAgentsController = Table{"ProjectAgentsController", []Route{
	{Method: "GET", Path: prefix + "/projects/{projectId}/agents", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "POST", Path: prefix + "/projects/{projectId}/agents/{name}/prompt", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "POST", Path: prefix + "/projects/{projectId}/agents/{name}/start", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "GET", Path: prefix + "/projects/{projectId}/agents/{name}/last-answer", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
}}

// ProjectDeskTriggersController (qits-3395).
var projectDeskTriggersController = Table{"ProjectDeskTriggersController", []Route{
	{Method: "GET", Path: prefix + "/projects/{projectId}/desk-triggers", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskDesk},
}}

// ProjectFrontDeskController (qits-3395).
var projectFrontDeskController = Table{"ProjectFrontDeskController", []Route{
	{Method: "POST", Path: prefix + "/projects/{projectId}/front-desk/prompt", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
	{Method: "GET", Path: prefix + "/projects/{projectId}/front-desk/last-answer", Roles: []string{Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
}}

// WorkAgentWaitingController (qits-3396).
var workAgentWaitingController = Table{"WorkAgentWaitingController", []Route{
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/agent-waiting", Roles: []string{System}, Task: taskDispatch},
}}

// WorkDispatchController (qits-3396).
var workDispatchController = Table{"WorkDispatchController", []Route{
	{Method: "POST", Path: prefix + "/work/{qualifiedId}/dispatch", Roles: []string{Admin, AdminAgent, DeskAdmin, Desk}, Task: taskDispatch},
	{Method: "GET", Path: prefix + "/work/{qualifiedId}/dispatch", Roles: []string{Admin, AdminAgent, DeskAdmin, Agent}, Task: taskDispatch},
}}

// WrapperClosingsController (qits-3873): where each VERIFIED ticket's wrapper
// closing stands, read off the close rules and qits-release's ledger.
var wrapperClosingsController = Table{"WrapperClosingsController", []Route{
	{Method: "GET", Path: prefix + "/projects/{project}/wrapper-closings", Roles: []string{Admin, AdminAgent, DeskAdmin, System, Agent}, Task: taskClosings},
}}

// The desk daemon's sockets and proxy: raw routes in Java, outside
// /projects/api.
//   - AgentControlSocket: the daemon's WebSocket, @RolesAllowed system and
//     agent (an agent only for its own project, checked later).
//   - DaemonStreamRoute: the daemon's dial-back. Any caller with a valid
//     bearer; the nonce and the desk's bound token subject are checked by
//     the route.
//   - ContainerProxyRoute: any project's daemon for system, admin and
//     admin-agent; desk-admin only its own project's. Never an agent.
var daemonAndProxy = Table{"AgentControlSocket, DaemonStreamRoute, ContainerProxyRoute", []Route{
	{Path: "/projects/daemon/{projectId}", Roles: []string{System, Agent}, Task: taskDesk},
	{Path: "/projects/daemon/stream/", AnyCaller: true, Task: taskDesk},
	{Path: "/projects/container/", Roles: []string{System, Admin, AdminAgent, DeskAdmin}, Task: taskDesk},
}}
