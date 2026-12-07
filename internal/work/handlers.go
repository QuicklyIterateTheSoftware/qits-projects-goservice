package work

import (
	"encoding/json"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

const prefix = "/projects/api"

// Handlers are the work APIs of this step, keyed "METHOD path" as the
// route table names them.
func Handlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	fail := func(w http.ResponseWriter, err error) { app.WriteError(w, d.Log, err) }
	body := app.ReadBody
	h := map[string]http.HandlerFunc{
		"POST " + prefix + "/work": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			obj, err := ojson.Members(raw)
			if err != nil {
				fail(w, badRequest("a create must be a JSON object"))
				return
			}
			it, err := s.create(r.Context(), caller.From(r.Context()), obj)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusCreated, it)
		},
		"GET " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			it, err := s.get(r.Context(), e)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"PATCH " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			it, err := s.patch(r.Context(), caller.From(r.Context()), e.ID, raw)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"DELETE " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			if err := s.remove(r.Context(), caller.From(r.Context()), e); err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]bool{"success": true})
		},
		"PUT " + prefix + "/work/{qualifiedId}/priority": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			var req struct {
				Above *string `json:"above"`
				Below *string `json:"below"`
			}
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					fail(w, badRequest("a reprioritize must be a JSON object: {\"above\": <id>} or {\"below\": <id>}"))
					return
				}
			}
			items, err := s.reprioritize(r.Context(), caller.From(r.Context()), e, req.Above, req.Below)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"items": items})
		},
		"GET " + prefix + "/work/{qualifiedId}/children": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			kids, err := s.children(r.Context(), e)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"children": kids})
		},
		"POST " + prefix + "/work/{qualifiedId}/children": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			it, err := s.createChild(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusCreated, it)
		},
		"GET " + prefix + "/projects/{project}/work": func(w http.ResponseWriter, r *http.Request) {
			lq := listQuery{
				archetype: query(r, "archetype"), status: query(r, "status"), parent: query(r, "parent"),
				outcome: query(r, "outcome"), supersededBy: query(r, "supersededBy"), tag: query(r, "tag"),
				assignee: query(r, "assignee"), unassigned: query(r, "unassigned"), active: query(r, "active"),
				order: query(r, "order"), limit: query(r, "limit"), errorIssue: query(r, "errorIssue"),
			}
			rows, err := s.list(r.Context(), r.PathValue("project"), lq)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"entities": rows})
		},
		"GET " + prefix + "/projects/{project}/work/briefs": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.briefs(r.Context(), r.PathValue("project"), r.URL.Query()["id"])
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"briefs": out})
		},
		"POST " + prefix + "/work/{qualifiedId}/status": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			it, err := s.setStatus(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"PUT " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			it, err := s.put(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"POST " + prefix + "/work/transition": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, err)
				return
			}
			entries, err := readEntries(raw)
			if err != nil {
				fail(w, err)
				return
			}
			out, err := s.transition(r.Context(), caller.From(r.Context()), entries)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"GET " + prefix + "/work/archetypes": func(w http.ResponseWriter, _ *http.Request) {
			app.JSON(w, http.StatusOK, lifecycle.Describe())
		},
		"GET " + prefix + "/work/archetypes/{archetype}/schemas/{door}": func(w http.ResponseWriter, r *http.Request) {
			raw := r.PathValue("archetype")
			a := strings.ToUpper(strings.TrimSpace(raw))
			if !lifecycle.IsArchetype(a) {
				fail(w, app.Errorf(http.StatusNotFound, "No such archetype: %s", raw))
				return
			}
			rawDoor := r.PathValue("door")
			door := strings.ToLower(strings.TrimSpace(rawDoor))
			if door != doorCreate && door != doorUpdate && door != doorTransition {
				fail(w, app.Errorf(http.StatusNotFound, "No schema for door %s: it is create, update or transition", rawDoor))
				return
			}
			app.JSON(w, http.StatusOK, Schema(a, door))
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}
