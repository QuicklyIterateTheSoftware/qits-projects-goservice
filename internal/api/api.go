// Package api says who may call which operation of docs/openapi.yml. The
// operations are grouped by the Java controllers they come from; the roles are
// those of its @RolesAllowed (a method's own list replaces the class's).
// qits:system is admitted everywhere by the guard, as on every platform API
// (qits-3092).
//
// Not here: release requests (epic qits-3367, qits-release; but for the
// wrapper-closings read, qits-3873, which reads qits-release) and repositories
// (epic qits-3368, the githost). README.md lists every Java route and where
// it goes.
package api

import (
	"fmt"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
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

// Route is an operation and the roles that admit a caller holding one of them.
type Route struct {
	Operation    apicall.Operation
	Method, Path string
	Roles        []string
}

// Key is the operation's pattern in docs/openapi.yml: "METHOD path".
func (r Route) Key() string { return r.Operation.Pattern }

func op(o apicall.Operation, roles ...string) Route {
	method, path, _ := strings.Cut(o.Pattern, " ")
	return Route{Operation: o, Method: method, Path: path, Roles: roles}
}

// Gate lets the callers of an operation's roles in, then serves what then makes
// of the operation. An operation without roles panics when it is registered.
func Gate(guard app.Guard, then apicall.Gate) apicall.Gate {
	roles := make(map[apicall.Operation][]string, len(Routes))
	for _, r := range Routes {
		roles[r.Operation] = r.Roles
	}
	checked := apicall.Roles(guard.Middleware, roles)
	return func(o apicall.Operation, next http.Handler) http.Handler { return checked(o, then(o, next)) }
}

// loose are the operations whose pattern would clash with another's: JAX-RS lets
// a literal segment win over a parameter, and Go's ServeMux refuses two patterns
// that overlap with neither more specific. These would with
// GET /work/archetypes/{archetype}/schemas/{door}.
var loose = map[string]bool{
	apigen.OpGetWorkDossierAssetContent.Pattern: true,
	apigen.OpGetWorkAttachmentContent.Pattern:   true,
}

// Mux registers operations on mux. Loose operations that share a wildcard shape
// are dispatched by a single handler that checks literal segments and method,
// restoring each matched route's parameter names.
func Mux(mux apicall.Mux) apicall.Mux { return &operations{Mux: mux, groups: map[string]*looseGroup{}} }

type operations struct {
	apicall.Mux
	groups map[string]*looseGroup
}

type looseEntry struct {
	method string
	want   []string
	next   http.Handler
}

type looseGroup struct {
	given   []string
	entries []looseEntry
}

func (g *looseGroup) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var allowed []string
	for _, e := range g.entries {
		if !g.matchesPath(req, e.want) {
			continue
		}
		if req.Method == e.method {
			for i, seg := range e.want {
				if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
					name := strings.Trim(seg, "{}")
					from := strings.Trim(g.given[i], "{}")
					if name != from {
						req.SetPathValue(name, req.PathValue(from))
					}
				}
			}
			e.next.ServeHTTP(w, req)
			return
		}
		allowed = append(allowed, e.method)
	}
	if len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	http.NotFound(w, req)
}

func (g *looseGroup) matchesPath(req *http.Request, want []string) bool {
	if len(want) != len(g.given) {
		return false
	}
	for i, s := range g.given {
		if strings.HasPrefix(want[i], "{") {
			continue
		}
		if s != want[i] && req.PathValue(strings.Trim(s, "{}")) != want[i] {
			return false
		}
	}
	return true
}

func (o *operations) Handle(pattern string, next http.Handler) {
	if loose[pattern] {
		method, path, _ := strings.Cut(pattern, " ")
		key := loosePath(path)
		g, ok := o.groups[key]
		if !ok {
			g = &looseGroup{given: strings.Split(key, "/")}
			o.groups[key] = g
			o.Mux.Handle(key, g)
		}
		g.entries = append(g.entries, looseEntry{method: method, want: strings.Split(path, "/"), next: next})
		return
	}
	o.Mux.Handle(pattern, next)
}

// loosePath is path with every segment from the first parameter onward made a
// parameter named by its position, so colliding loose patterns share one key.
func loosePath(path string) string {
	segs := strings.Split(path, "/")
	param := false
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			param = true
		}
		if param {
			segs[i] = fmt.Sprintf("{segment%d}", i)
		}
	}
	return strings.Join(segs, "/")
}

// Routes are the operations of docs/openapi.yml.
var Routes = []Route{
	// DevelopmentGuideController.
	op(apigen.OpGetDevelopmentGuide, Admin, AdminAgent, DeskAdmin, Desk, Agent),
	op(apigen.OpListDevelopmentGuideVariants, Admin, AdminAgent, DeskAdmin, Desk, Agent),
	// ProjectController: /projects. Its repository routes are not here: they move to
	// the githost (epic qits-3368). createProject, deleteProject and
	// ensureAgentConfigRepository are here although they also create or remove
	// repositories: the Go service will ask the githost for that part.
	op(apigen.OpCreateProject, Admin, AdminAgent, Desk),
	op(apigen.OpGetProject, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpListProjects, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpGetProjectDelivery, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpUpdateProject, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpReconcileProject, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpDeleteProject, Admin, AdminAgent),
	op(apigen.OpEnsureAgentConfigRepository, Admin, AdminAgent, DeskAdmin, Agent),
	// ProjectEventsController.
	op(apigen.OpStreamProjectEvents, Admin, AdminAgent, DeskAdmin, Agent),
	// ProjectWorkWorkspacesController.
	op(apigen.OpListProjectWorkWorkspaces, Admin, AdminAgent, DeskAdmin, Agent),
	// WorkWorkspacesController.
	op(apigen.OpListWorkWorkspaces, Admin, AdminAgent, DeskAdmin, Agent),
	// ProjectWorkController.
	op(apigen.OpListProjectWork, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpListProjectWorkBriefs, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpListOrphanedWork, Admin, AdminAgent, DeskAdmin, System, Agent),
	// WorkArchetypesController.
	op(apigen.OpListWorkArchetypes, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpGetWorkArchetypeSchema, Admin, AdminAgent, DeskAdmin, Agent),
	// WorkAttachmentController (qits-5882).
	op(apigen.OpAddWorkAttachment, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpListWorkAttachments, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpGetWorkAttachment, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	// Its ServeMux pattern is a loose one: see Mux.
	op(apigen.OpGetWorkAttachmentContent, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpDeleteWorkAttachment, Admin, AdminAgent, DeskAdmin, Desk, Agent),
	// WorkAuditController.
	op(apigen.OpGetWorkAudit, Admin, AdminAgent, DeskAdmin, Agent),
	// WorkChildrenController.
	op(apigen.OpListWorkChildren, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpCreateWorkChild, Admin, AdminAgent, DeskAdmin, Agent),
	// WorkCommentController.
	op(apigen.OpListWorkComments, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpAddWorkComment, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpEditWorkComment, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpDeleteWorkComment, Admin, AdminAgent, DeskAdmin, Desk),
	// WorkController.
	op(apigen.OpGetWork, Admin, AdminAgent, DeskAdmin, Agent, System, CIRun),
	op(apigen.OpCreateWork, Admin, AdminAgent, DeskAdmin, Agent, System, Desk),
	op(apigen.OpListWork, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpListWorkLoads, Admin, AdminAgent, DeskAdmin, System, Agent, Desk),
	op(apigen.OpListAllOrphanedWork, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpPutWork, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpPatchWork, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpReprioritizeWork, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpTransitionWork, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpSetWorkStatus, Admin, AdminAgent, DeskAdmin, Agent, System, Desk),
	op(apigen.OpSetWorkBlocked, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpGiveUpWorkBranch, Admin, AdminAgent, Desk, Agent),
	op(apigen.OpSweepStaleBranches, Admin, AdminAgent, System),
	op(apigen.OpGetWorkQueue, Admin, AdminAgent, DeskAdmin, System, Agent, Desk),
	op(apigen.OpSetWorkQueue, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpListWorkers, Admin, AdminAgent, DeskAdmin, System, Agent, Desk),
	op(apigen.OpCreateWorker, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpEndWorker, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpDeleteWork, Admin, AdminAgent, DeskAdmin, Agent, Desk),
	// PitchController.
	op(apigen.OpListPitches, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpGetPitch, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpGetPitchVersion, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpCreatePitch, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpAddPitchVersion, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpArchivePitch, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	// IdeaController.
	op(apigen.OpListIdeas, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpGetIdea, Admin, AdminAgent, DeskAdmin, Agent, System),
	op(apigen.OpCreateIdea, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpPatchIdea, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpReprioritizeIdea, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpArchiveIdea, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpUnarchiveIdea, Admin, AdminAgent, DeskAdmin, Desk),
	// ImageController (qits-5210): the image store, no Java controller. A caller bound to another
	// project reads none of its images (404), and only the uploader, qits:admin and qits:admin-agent delete one (403).
	op(apigen.OpAddImage, Admin, AdminAgent, DeskAdmin, Desk, Agent),
	op(apigen.OpGetImage, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpGetImageContent, Admin, AdminAgent, DeskAdmin, Desk, Agent, System),
	op(apigen.OpDeleteImage, Admin, AdminAgent, DeskAdmin, Desk, Agent),
	// WorkDossierAssetController.
	op(apigen.OpInlineWorkDossierAsset, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpListWorkDossierAssets, Admin, AdminAgent, DeskAdmin, Agent),
	// Its ServeMux pattern is a loose one: see Mux.
	op(apigen.OpGetWorkDossierAssetContent, Admin, AdminAgent, DeskAdmin, Agent),
	// WorkDossierController.
	op(apigen.OpListWorkDossier, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpCreateWorkDossierPage, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpGetWorkDossierPage, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpPutWorkDossierPage, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpMoveWorkDossierPage, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpDeleteWorkDossierPage, Admin, AdminAgent, DeskAdmin, Agent),
	// ProjectRefinementsController.
	op(apigen.OpListProjectRefinements, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpListRefinements, Admin, AdminAgent, DeskAdmin, Agent),
	// RefinementController.
	op(apigen.OpGetRefinement, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpEnsureRefinementSession, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpStopRefinementSession, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpEnsureRefinementContainer, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpDiscardRefinement, Admin, AdminAgent, DeskAdmin, Desk),
	// RefinementDesignController.
	op(apigen.OpListRefinementDesigns, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpAddRefinementDesign, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpGetRefinementDesign, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpUpdateRefinementDesign, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpDeleteRefinementDesign, Admin, AdminAgent, DeskAdmin, Desk),
	// RefinementEventsController.
	op(apigen.OpStreamRefinementEvents, Admin, AdminAgent, DeskAdmin, Agent),
	// RefinementPromptAttachmentController.
	op(apigen.OpListRefinementPromptAttachments, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpAddRefinementPromptAttachment, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpReplaceRefinementPromptAttachment, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpGetRefinementPromptAttachmentContent, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpDeleteRefinementPromptAttachment, Admin, AdminAgent, DeskAdmin, Desk),
	// RefinementPromptDraftController.
	op(apigen.OpGetRefinementPromptDraft, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpSaveRefinementPromptDraft, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpDeleteRefinementPromptDraft, Admin, AdminAgent, DeskAdmin, Desk),
	// WorkRefinementController.
	op(apigen.OpStartWorkRefinement, Admin, AdminAgent, DeskAdmin, Desk),
	op(apigen.OpGetWorkRefinement, Admin, AdminAgent, DeskAdmin, Agent),
	// AgentCapabilityController.
	op(apigen.OpGetAgentCapabilities, Admin, AdminAgent, DeskAdmin, System, Agent),
	// AgentConfigurationController.
	op(apigen.OpGetAgentConfiguration, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpGetAgentConfigurationDocument, System),
	// AgentMcpCatalogController.
	op(apigen.OpListAgentMcpCatalog, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpListAgentMcpCredentials, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpSetAgentMcpCredential, Admin, AdminAgent),
	op(apigen.OpDeleteAgentMcpCredential, Admin, AdminAgent),
	op(apigen.OpGetAgentMcpCatalogEntry, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpSaveAgentMcpCatalogEntry, Admin, AdminAgent),
	op(apigen.OpDeleteAgentMcpCatalogEntry, Admin, AdminAgent),
	// AgentSurfaceConfigurationController.
	op(apigen.OpListAgentSurfaces, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpGetAgentSurface, Admin, AdminAgent, DeskAdmin, Agent),
	op(apigen.OpUpdateAgentSurface, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpListAgentSurfaceRevisions, Admin, AdminAgent, DeskAdmin, Agent),
	// PinsController.
	op(apigen.OpListLaunchPins, Admin, AdminAgent, DeskAdmin, System, Agent),
	// LiveController. An agent has the rooms only (desk.FollowedAgent).
	op(apigen.OpStreamLive, Admin, AdminAgent, DeskAdmin, Agent),
	// ProjectAgentsController.
	op(apigen.OpListAgents, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpPromptAgent, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpStartAgent, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpGetAgentLastAnswer, Admin, AdminAgent, DeskAdmin),
	// ProjectDeskTriggersController.
	op(apigen.OpListDeskTriggerMessages, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpGetDeskOpening, Admin, AdminAgent, DeskAdmin, System, Agent),
	// ProjectFrontDeskController.
	op(apigen.OpPromptFrontDesk, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpGetFrontDeskLastAnswer, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpGetFrontDeskConversation, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpRequestNewFrontDeskConversation, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpCancelNewFrontDeskConversation, Admin, AdminAgent, DeskAdmin),
	op(apigen.OpChooseFrontDeskHarness, Admin, AdminAgent, DeskAdmin),
	// WorkAgentWaitingController.
	op(apigen.OpReportWorkAgentWaiting, System),
	// WrapperClosingsController (qits-3873): where each VERIFIED ticket's wrapper
	// closing stands, read off the close rules and qits-release's ledger.
	op(apigen.OpListWrapperClosings, Admin, AdminAgent, DeskAdmin, System, Agent),
	op(apigen.OpListAllWrapperClosings, Admin, AdminAgent, DeskAdmin, System, Agent),
}
