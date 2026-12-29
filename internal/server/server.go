// Package server is the service's HTTP surface: the REST API under
// /projects/api, and health and the OpenAPI document under /projects/q.
package server

import (
	"errors"
	"net/http"
	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/apidocs"
	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-projects-goservice/docs"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/images"
	"qits.wohlben.eu/qits-projects-goservice/internal/livestream"
	"qits.wohlben.eu/qits-projects-goservice/internal/pitches"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// New builds the whole handler.
func New(d *app.Deps, probes *health.Registry) http.Handler {
	mux := http.NewServeMux()
	Register(mux, d, probes)
	return httpx.Middleware(mux)
}

// wire is how the service reads calls and writes answers.
var wire = apicall.Options{PlainHTML: true}

// Register registers every route of the service on mux: health and the
// OpenAPI document under /projects/q, and the operations of docs/openapi.yml.
func Register(mux app.Mux, d *app.Deps, probes *health.Registry) {
	q := http.NewServeMux()
	probes.Register(q)
	q.Handle("GET /q/openapi", apidocs.Handler(docs.OpenAPI))
	// SmallRye's startup probe. This handler is served only once main has
	// migrated both databases, so being served is being started.
	q.HandleFunc("GET /q/health/started", func(w http.ResponseWriter, _ *http.Request) {
		app.JSON(w, http.StatusOK, health.Response{Status: health.Up, Checks: []health.CheckResult{}})
	})
	mux.Handle("/projects/q/", http.StripPrefix("/projects", q))

	guard := desks{d.Auth, d}
	ops, failed := api.Mux(mux), app.Failed(d.Log)
	gate := api.Gate(guard, func(op apicall.Operation, next http.Handler) http.Handler {
		next = resolve.ProjectPath(d, op, next)
		h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, app.WithRequest(r)) }))
		if writesItsOwnAnswer[op.ID] {
			return h
		}
		return compressJSON(h)
	})
	apigen.RegisterDevelopmentGuideController(ops, guide.API{Service: guide.Service{D: d}}, gate, failed, wire)
	projectsAPI := projects.API{Service: projects.Service{D: d}, Hub: d.Hints}
	apigen.RegisterProjectController(ops, projectsAPI, gate, failed, wire)
	apigen.RegisterProjectEventsController(ops, projectsAPI, gate, failed, wire)
	workAPI := work.API{Service: work.Service{D: d}}
	apigen.RegisterProjectWorkController(ops, workAPI, gate, failed, wire)
	apigen.RegisterProjectWorkWorkspacesController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWrapperClosingsController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkArchetypesController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkAgentWaitingController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkAttachmentController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkAuditController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkChildrenController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkCommentController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkDossierController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkDossierAssetController(ops, workAPI, gate, failed, wire)
	apigen.RegisterWorkWorkspacesController(ops, workAPI, gate, failed, wire)
	apigen.RegisterIdeaController(ops, ideas.API{Service: ideas.Service{D: d}}, gate, failed, wire)
	apigen.RegisterPitchController(ops, pitches.API{Service: pitches.Service{D: d}}, gate, failed, wire)
	apigen.RegisterImageController(ops, images.API{Service: images.Service{D: d}}, gate, failed, wire)
	agentconfigAPI := agentconfig.API{Service: agentconfig.Service{D: d}}
	apigen.RegisterAgentCapabilityController(ops, agentconfigAPI, gate, failed, wire)
	apigen.RegisterAgentConfigurationController(ops, agentconfigAPI, gate, failed, wire)
	apigen.RegisterAgentMcpCatalogController(ops, agentconfigAPI, gate, failed, wire)
	apigen.RegisterAgentSurfaceConfigurationController(ops, agentconfigAPI, gate, failed, wire)
	refinementAPI := refinement.API{Rooms: refinement.Rooms{D: d}}
	apigen.RegisterProjectRefinementsController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterRefinementController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterRefinementDesignController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterRefinementEventsController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterRefinementPromptAttachmentController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterRefinementPromptDraftController(ops, refinementAPI, gate, failed, wire)
	apigen.RegisterWorkRefinementController(ops, refinementAPI, gate, failed, wire)
	deskAPI := desk.API{Service: d.Desk.(*desk.Service)} // main attaches it before it serves
	apigen.RegisterPinsController(ops, deskAPI, gate, failed, wire)
	apigen.RegisterProjectAgentsController(ops, deskAPI, gate, failed, wire)
	apigen.RegisterProjectDeskTriggersController(ops, deskAPI, gate, failed, wire)
	apigen.RegisterProjectFrontDeskController(ops, deskAPI, gate, failed, wire)
	apigen.RegisterLiveController(ops, livestream.API{D: d, Rooms: refinement.Rooms{D: d}, Desk: deskAPI.Service}, gate, failed, wire)
}

// desks is the guard that also tells the platform's desk and UI builder from
// another project's (caller.IsPlatformDesk, caller.IsPlatformNamedAgent): behind
// the role check of a desk's or a named agent's token it reads which project is
// the platform's own. When that cannot be read, one with a project claim has its
// own project's rights only; the desk without the claim still serves every
// project, but has no start_refined.
type desks struct {
	app.Guard
	d *app.Deps
}

func (g desks) Middleware(roles ...string) func(http.Handler) http.Handler {
	checked := g.Guard.Middleware(roles...)
	return func(next http.Handler) http.Handler {
		return checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c := caller.From(r.Context()); c.IsDesk() || c.IsNamedAgent() && c.Claim(caller.ClaimProject) != "" {
				p, err := store.New(g.d.DB).GetProjectBySlug(r.Context(), caller.PlatformProject)
				if err == nil {
					r = r.WithContext(caller.WithPlatformProject(r.Context(), p.ID))
				} else if !errors.Is(err, pgx.ErrNoRows) {
					g.d.Log.Warn("the platform's project could not be read; a desk or named agent with a project claim is held to its own project, a desk without one has no start_refined", "error", err)
				}
			}
			next.ServeHTTP(w, r)
		}))
	}
}
