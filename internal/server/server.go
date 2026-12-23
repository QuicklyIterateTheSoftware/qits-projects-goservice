// Package server is the service's HTTP surface: the REST API under
// /projects/api, the desk daemon's sockets and proxy under /projects, and
// health and the OpenAPI document under /projects/q.
package server

import (
	"errors"
	"net/http"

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
	"qits.wohlben.eu/qits-projects-goservice/internal/pitches"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// New builds the whole handler.
func New(d *app.Deps, probes *health.Registry, tables ...api.Table) http.Handler {
	mux := http.NewServeMux()
	Register(mux, d, probes, tables...)
	return httpx.Middleware(mux)
}

// Register registers every route of the service on mux: health and the
// OpenAPI document under /projects/q, and the route tables.
func Register(mux app.Mux, d *app.Deps, probes *health.Registry, tables ...api.Table) {
	q := http.NewServeMux()
	probes.Register(q)
	q.Handle("GET /q/openapi", apidocs.Handler(docs.OpenAPI))
	// SmallRye's startup probe. This handler is served only once main has
	// migrated both databases, so being served is being started.
	q.HandleFunc("GET /q/health/started", func(w http.ResponseWriter, _ *http.Request) {
		app.JSON(w, http.StatusOK, health.Response{Status: health.Up, Checks: []health.CheckResult{}})
	})
	mux.Handle("/projects/q/", http.StripPrefix("/projects", q))
	api.Register(mux, desks{d.Auth, d}, Handlers(d), tables...)
}

// desks is the guard that also tells the platform's desk from another
// project's (caller.IsPlatformDesk): behind the role check of a desk's token it
// reads which project is the platform's own. When that cannot be read, the desk
// has its own project's rights only.
type desks struct {
	app.Guard
	d *app.Deps
}

func (g desks) Middleware(roles ...string) func(http.Handler) http.Handler {
	checked := g.Guard.Middleware(roles...)
	return func(next http.Handler) http.Handler {
		return checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if caller.From(r.Context()).IsDesk() {
				p, err := store.New(g.d.DB).GetProjectBySlug(r.Context(), caller.PlatformProject)
				if err == nil {
					r = r.WithContext(caller.WithPlatformProject(r.Context(), p.ID))
				} else if !errors.Is(err, pgx.ErrNoRows) {
					g.d.Log.Warn("the platform's project could not be read; the desk is held to its own project", "error", err)
				}
			}
			next.ServeHTTP(w, r)
		}))
	}
}

// Handlers are the implemented routes, keyed "METHOD path".
func Handlers(d *app.Deps) map[string]http.Handler {
	out := map[string]http.Handler{}
	for _, part := range []map[string]http.Handler{
		guide.Handlers(d),
		projects.Handlers(d, d.Hints),
		work.Handlers(d),
		work.DispatchHandlers(d),
		ideas.Handlers(d),
		pitches.Handlers(d),
		work.DossierHandlers(d),
		agentconfig.Handlers(d),
		refinement.Handlers(d),
		desk.Handlers(d),
	} {
		for k, h := range part {
			out[k] = h
		}
	}
	resolve.ProjectPaths(d, out)
	return out
}
