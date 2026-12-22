package refinement

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const prefix = "/projects/api"

// Handlers are the refinement APIs, keyed "METHOD path" as the route table
// names them.
func Handlers(d *app.Deps) map[string]http.Handler {
	rooms := Rooms{D: d}
	fail := func(w http.ResponseWriter, r *http.Request, err error) {
		var stale staleWrite
		if errors.As(err, &stale) {
			app.JSON(w, http.StatusConflict, struct {
				Message string     `json:"message"`
				Current designView `json:"current"`
			}{stale.msg, stale.current})
			return
		}
		app.WriteError(w, r, d.Log, err)
	}
	answer := func(w http.ResponseWriter, r *http.Request, status int, out any, err error) {
		if err != nil {
			fail(w, r, err)
			return
		}
		if out == nil {
			w.WriteHeader(status)
			return
		}
		app.JSON(w, status, out)
	}
	// room serves an API on one room: reach (or reachWrite) first, then do.
	room := func(write bool, do func(w http.ResponseWriter, r *http.Request, room store.Refinement)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			reach := rooms.reach
			if write {
				reach = rooms.reachWrite
			}
			found, err := reach(r.Context(), caller.From(r.Context()), r.PathValue("id"))
			if err != nil {
				fail(w, r, err)
				return
			}
			do(w, r, found)
		}
	}
	// project reaches the room, then binds the caller to its project: the
	// designs' writes (Java RefinementDesignController.add and update).
	project := func(do func(w http.ResponseWriter, r *http.Request, room store.Refinement)) http.HandlerFunc {
		return room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			if err := access.RequireProject(caller.From(r.Context()), found.ProjectID); err != nil {
				fail(w, r, err)
				return
			}
			do(w, r, found)
		})
	}
	viewed := func(w http.ResponseWriter, r *http.Request, found store.Refinement, err error) {
		if err != nil {
			fail(w, r, err)
			return
		}
		app.JSON(w, http.StatusOK, map[string]Dto{"refinement": rooms.view(r.Context(), found)})
	}
	// ensured answers a room whose session was asked for. The session runs in
	// the project's front desk, so the technical process is a settled one.
	ensured := func(w http.ResponseWriter, r *http.Request, found store.Refinement, err error) {
		if err != nil {
			fail(w, r, err)
			return
		}
		app.JSON(w, http.StatusOK, struct {
			Refinement         Dto    `json:"refinement"`
			TechnicalProcessID string `json:"technicalProcessId"`
		}{rooms.view(r.Context(), found), ids.New().String()})
	}
	// item is the work item the path names, the caller bound to it and its
	// project (Java WorkRefinementController).
	item := func(r *http.Request) (store.Entity, error) {
		c := caller.From(r.Context())
		e, err := resolve.Entity(r.Context(), rooms.q(), r.PathValue("qualifiedId"))
		if err != nil {
			return e, err
		}
		if err := access.RequireEntity(c, e.ID); err != nil {
			return e, err
		}
		return e, access.RequireProject(c, e.ProjectID)
	}

	h := map[string]http.HandlerFunc{
		"GET " + prefix + "/projects/{projectId}/refinements": func(w http.ResponseWriter, r *http.Request) {
			list, err := rooms.list(r.Context(), caller.From(r.Context()), r.PathValue("projectId"))
			answer(w, r, http.StatusOK, map[string][]Dto{"refinements": list}, err)
		},
		"POST " + prefix + "/work/{qualifiedId}/refinement": func(w http.ResponseWriter, r *http.Request) {
			e, err := item(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			found, err := rooms.open(r.Context(), e)
			if err != nil || !strings.EqualFold(r.URL.Query().Get("ensureSession"), "true") {
				viewed(w, r, found, err)
				return
			}
			found, err = rooms.ensure(r.Context(), found)
			ensured(w, r, found, err)
		},
		"GET " + prefix + "/work/{qualifiedId}/refinement": func(w http.ResponseWriter, r *http.Request) {
			e, err := item(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			found, err := rooms.q().GetRefinementByEntity(r.Context(), e.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				app.JSON(w, http.StatusOK, map[string]any{"refinement": nil})
				return
			}
			viewed(w, r, found, err)
		},

		"GET " + prefix + "/refinements/{id}": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			viewed(w, r, found, nil)
		}),
		"POST " + prefix + "/refinements/{id}/ensure": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			found, err := rooms.ensure(r.Context(), found)
			viewed(w, r, found, err)
		}),
		"POST " + prefix + "/refinements/{id}/stop": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			found, err := rooms.stop(r.Context(), found)
			viewed(w, r, found, err)
		}),
		"POST " + prefix + "/refinements/{id}/ensure-container": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			found, err := rooms.ensure(r.Context(), found)
			ensured(w, r, found, err)
		}),
		"POST " + prefix + "/refinements/{id}/discard": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			answer(w, r, http.StatusOK, map[string]bool{"success": true}, rooms.discard(r.Context(), found))
		}),
		"GET " + prefix + "/refinements/{id}/events": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			d.RoomHints.Stream(w, r, strconv.FormatInt(found.ID, 10))
		}),

		"GET " + prefix + "/refinements/{id}/designs": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			list, err := rooms.designs(r.Context(), found)
			answer(w, r, http.StatusOK, map[string][]Design{"designs": list}, err)
		}),
		"POST " + prefix + "/refinements/{id}/designs": project(func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			var req newDesign
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			out, err := rooms.addDesign(r.Context(), found, req, createdBy(caller.From(r.Context())))
			answer(w, r, http.StatusCreated, out, err)
		}),
		"GET " + prefix + "/refinements/{id}/designs/{designId}": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			row, err := rooms.design(r.Context(), found, r.PathValue("designId"))
			answer(w, r, http.StatusOK, designOf(row, true, false), err)
		}),
		"PUT " + prefix + "/refinements/{id}/designs/{designId}": project(func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			var req designUpdate
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			out, err := rooms.updateDesign(r.Context(), found, r.PathValue("designId"), req)
			answer(w, r, http.StatusOK, out, err)
		}),
		"DELETE " + prefix + "/refinements/{id}/designs/{designId}": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			answer(w, r, http.StatusNoContent, nil, rooms.deleteDesign(r.Context(), found, r.PathValue("designId")))
		}),

		"GET " + prefix + "/refinements/{id}/prompt-draft": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			out, err := rooms.draft(r.Context(), found)
			answer(w, r, http.StatusOK, map[string]Draft{"draft": out}, err)
		}),
		"PUT " + prefix + "/refinements/{id}/prompt-draft": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			var req draftWrite
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			out, err := rooms.saveDraft(r.Context(), found, req)
			answer(w, r, http.StatusOK, map[string]Draft{"draft": out}, err)
		}),
		"DELETE " + prefix + "/refinements/{id}/prompt-draft": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			answer(w, r, http.StatusNoContent, nil, rooms.deleteDraft(r.Context(), found))
		}),

		"GET " + prefix + "/refinements/{id}/prompt-attachments": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			list, err := rooms.attachments(r.Context(), found)
			answer(w, r, http.StatusOK, map[string][]Attachment{"attachments": list}, err)
		}),
		"POST " + prefix + "/refinements/{id}/prompt-attachments": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			var req image
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			out, err := rooms.addAttachment(r.Context(), found, req)
			answer(w, r, http.StatusCreated, out, err)
		}),
		"PUT " + prefix + "/refinements/{id}/prompt-attachments/{attachmentId}": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			var req image
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			out, err := rooms.replaceAttachment(r.Context(), found, r.PathValue("attachmentId"), req)
			answer(w, r, http.StatusOK, out, err)
		}),
		"GET " + prefix + "/refinements/{id}/prompt-attachments/{attachmentId}/content": room(false, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			a, err := rooms.attachment(r.Context(), found, r.PathValue("attachmentId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			w.Header().Set("Content-Type", a.MimeType)
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(a.Bytes)
		}),
		"DELETE " + prefix + "/refinements/{id}/prompt-attachments/{attachmentId}": room(true, func(w http.ResponseWriter, r *http.Request, found store.Refinement) {
			answer(w, r, http.StatusNoContent, nil, rooms.deleteAttachment(r.Context(), found, r.PathValue("attachmentId")))
		}),
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// createdBy is the caller's name, "unknown" without one (Java
// RefinementDesignController.createdBy).
func createdBy(c caller.Caller) string {
	if n := c.Name(); n != "" {
		return n
	}
	return "unknown"
}
