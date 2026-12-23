package projects

import (
	"net/http"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
)

const prefix = "/projects/api"

// Handlers are the project APIs, keyed "METHOD path" as the route table
// names them.
func Handlers(d *app.Deps, hub *hints.Hub) map[string]http.Handler {
	s := Service{D: d}
	h := map[string]http.HandlerFunc{
		"POST " + prefix + "/projects": func(w http.ResponseWriter, r *http.Request) {
			// The platform's one delivery desk creates projects, no other desk
			// does (qits-5058). Deleting one stays an admin's.
			if c := caller.From(r.Context()); c.IsDesk() && !c.IsPlatformDesk() {
				app.WriteError(w, r, d.Log, app.Errorf(http.StatusForbidden, "Only the platform's delivery desk, an admin or an admin agent creates a project."))
				return
			}
			var req CreateRequest
			if err := app.ReadJSON(r, &req); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			out, err := s.Create(r.Context(), req)
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"GET " + prefix + "/projects/{id}": func(w http.ResponseWriter, r *http.Request) {
			p, err := s.Get(r.Context(), r.PathValue("id"))
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"project": Wire(p)})
		},
		"GET " + prefix + "/projects/{projectId}/delivery": func(w http.ResponseWriter, r *http.Request) {
			p, err := s.Get(r.Context(), r.PathValue("projectId"))
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, Wire(p).Delivery)
		},
		"GET " + prefix + "/projects": func(w http.ResponseWriter, r *http.Request) {
			s.list(w, r)
		},
		"PUT " + prefix + "/projects/{id}": func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			var req struct {
				Name        *string `json:"name"`
				Description *string `json:"description"`
			}
			if err := app.ReadJSON(r, &req); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			if req.Name != nil && isBlank(*req.Name) {
				app.Fail(w, http.StatusBadRequest, "name must not be blank")
				return
			}
			if err := s.requireDeskProject(r.Context(), caller.From(r.Context()), id); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			p, err := s.Update(r.Context(), id, req.Name, req.Description)
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"project": Wire(p)})
		},
		"POST " + prefix + "/projects/{projectId}/agent-config-repository": func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("projectId")
			if err := s.requireCallerProject(r.Context(), caller.From(r.Context()), id); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			row, created, err := s.EnsureAgentConfig(r.Context(), id)
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			app.JSON(w, status, row)
		},
		"POST " + prefix + "/projects/{projectId}/reconcile": func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("projectId")
			if err := s.requireDeskProject(r.Context(), caller.From(r.Context()), id); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			out, err := s.Reconcile(r.Context(), id)
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"DELETE " + prefix + "/projects/{id}": func(w http.ResponseWriter, r *http.Request) {
			if err := s.Delete(r.Context(), r.PathValue("id")); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]bool{"success": true})
		},
		"GET " + prefix + "/projects/{projectId}/events": func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("projectId")
			if _, err := s.Get(r.Context(), id); err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			hub.Stream(w, r, id)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, v := range h {
		out[k] = v
	}
	return out
}

func (s Service) list(w http.ResponseWriter, r *http.Request) {
	ps, err := storeList(r, s)
	if err != nil {
		app.WriteError(w, r, s.D.Log, err)
		return
	}
	type entry struct {
		Project Project `json:"project"`
	}
	entries := make([]entry, 0, len(ps))
	for _, p := range ps {
		entries = append(entries, entry{Project: Wire(p)})
	}
	app.JSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func isBlank(s string) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
	}
	return true
}
