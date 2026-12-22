package work

import (
	"bytes"
	"encoding/json"
	"net/http"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// DispatchHandlers are the dispatch APIs (Java WorkDispatchController and
// WorkAgentWaitingController), keyed "METHOD path" as the route table
// names them.
func DispatchHandlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	fail := func(w http.ResponseWriter, r *http.Request, err error) { app.WriteError(w, r, d.Log, err) }
	path := prefix + "/work/{qualifiedId}/"
	h := map[string]http.HandlerFunc{
		"POST " + path + "dispatch": func(w http.ResponseWriter, r *http.Request) {
			if err := refuseDeskAdminAlone(caller.From(r.Context())); err != nil {
				fail(w, r, err)
				return
			}
			var req struct {
				Mode *string `json:"mode"`
				Rule *string `json:"rule"`
			}
			if err := readOptional(r, &req, "a dispatch must be a JSON object: {\"mode\": \"FLOW\"} or {\"mode\": \"PHASE\"}"); err != nil {
				fail(w, r, err)
				return
			}
			// The 400 first, before the item is looked up (Java WorkDispatchController.dispatch).
			mode, err := parseMode(req.Mode)
			if err != nil {
				fail(w, r, err)
				return
			}
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			out, err := s.press(r.Context(), caller.From(r.Context()), e, mode, req.Rule)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]Dispatch{"dispatch": out})
		},
		"GET " + path + "dispatch": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			if err := requireDispatchReader(caller.From(r.Context()), e.ProjectID); err != nil {
				fail(w, r, err)
				return
			}
			out, err := s.dispatchState(r.Context(), e)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]DispatchState{"state": out})
		},
		"POST " + path + "agent-waiting": func(w http.ResponseWriter, r *http.Request) {
			var f waitingFrame
			if err := readOptional(r, &f, "an agent-waiting report must be a JSON object"); err != nil {
				fail(w, r, err)
				return
			}
			if f.Waiting == nil {
				fail(w, r, badRequest("waiting is required: true or false."))
				return
			}
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			if err := s.reportWaiting(r.Context(), e.ID, f); err != nil {
				fail(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		},
	}
	out := map[string]http.Handler{}
	for k, f := range h {
		out[k] = f
	}
	return out
}

// platformWide: qits:admin, qits:admin-agent or qits:system, which reach
// every project.
func platformWide(c caller.Caller) bool {
	return c.HasAny(caller.Admin, caller.AdminAgent, caller.System)
}

// refuseDeskAdminAlone is Java WorkDispatchController.refuseDeskAdminAlone
// (qits-3459): qits:desk-admin presses only beside qits:desk, as the
// delivery desk; a caller holding a wider role is judged by that role.
func refuseDeskAdminAlone(c caller.Caller) error {
	if c.Has(caller.DeskAdmin) && !c.Has(caller.Desk) && !platformWide(c) {
		return app.Errorf(http.StatusForbidden, "qits:desk-admin dispatches only beside qits:desk, as its project's delivery desk.")
	}
	return nil
}

// requireDispatchReader is Java WorkDispatchController.state's binding
// (qits-3459): every caller but a platform-wide one reads the dispatch
// state of its own project's items only. The item is resolved first, so an
// unknown one is still a 404.
func requireDispatchReader(c caller.Caller, projectID string) error {
	if !platformWide(c) && !c.CoversProject(projectID) {
		return app.Errorf(http.StatusForbidden, "This token may read the dispatch state of its own project's items only.")
	}
	return nil
}

// readOptional reads the body, capped, into v; an empty body leaves v
// alone, one that is not a JSON object is a 400 saying shape.
func readOptional(r *http.Request, v any, shape string) error {
	raw, err := app.ReadBody(r)
	if err != nil {
		return err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] != '{' || json.Unmarshal(raw, v) != nil {
		return badRequest(shape)
	}
	return nil
}
