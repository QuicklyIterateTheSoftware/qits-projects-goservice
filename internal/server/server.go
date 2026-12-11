// Package server is the service's HTTP surface: the REST API under
// /projects/api, the desk daemon's sockets and proxy under /projects, and
// health and the OpenAPI document under /projects/q.
package server

import (
	"net/http"

	"qits.wohlben.eu/qits-integrations-golib/apidocs"
	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-projects-goservice/docs"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/pitches"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// New builds the whole handler.
func New(d *app.Deps, probes *health.Registry, tables ...api.Table) http.Handler {
	mux := http.NewServeMux()
	Register(mux, d, probes, tables...)
	var h http.Handler = mux
	if d.ReadThrough != nil {
		h = app.ReadThroughMiddleware(d.ReadThrough, h)
	}
	return httpx.Middleware(h)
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
	api.Register(mux, d.Auth, Handlers(d), tables...)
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
	return out
}
