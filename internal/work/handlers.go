package work

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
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
	fail := func(w http.ResponseWriter, r *http.Request, err error) { app.WriteError(w, r, d.Log, err) }
	body := app.ReadBody
	h := map[string]http.HandlerFunc{
		"POST " + prefix + "/work": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			obj, err := ojson.Members(raw)
			if err != nil {
				fail(w, r, badRequest("a create must be a JSON object"))
				return
			}
			it, err := s.create(r.Context(), caller.From(r.Context()), obj)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusCreated, it)
		},
		"GET " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			it, err := s.get(r.Context(), e)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"PATCH " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			it, err := s.patch(r.Context(), caller.From(r.Context()), e.ID, raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"DELETE " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			if err := s.remove(r.Context(), caller.From(r.Context()), e); err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]bool{"success": true})
		},
		"PUT " + prefix + "/work/{qualifiedId}/priority": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			var req struct {
				Above *string `json:"above"`
				Below *string `json:"below"`
			}
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					fail(w, r, badRequest("a reprioritize must be a JSON object: {\"above\": <id>} or {\"below\": <id>}"))
					return
				}
			}
			items, err := s.reprioritize(r.Context(), caller.From(r.Context()), e, req.Above, req.Below)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"items": items})
		},
		"GET " + prefix + "/work/{qualifiedId}/children": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			kids, err := s.children(r.Context(), e)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"children": kids})
		},
		"POST " + prefix + "/work/{qualifiedId}/children": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			it, err := s.createChild(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusCreated, it)
		},
		"GET " + prefix + "/projects/{project}/work": func(w http.ResponseWriter, r *http.Request) {
			lq := listQuery{
				archetype: query(r, "archetype"), status: query(r, "status"), parent: query(r, "parent"),
				outcome: query(r, "outcome"), supersededBy: query(r, "supersededBy"), tag: query(r, "tag"),
				assignee: query(r, "assignee"), assigneeID: query(r, wireAssigneeID), unassigned: query(r, "unassigned"), active: query(r, "active"),
				order: query(r, "order"), limit: query(r, "limit"), errorIssue: query(r, "errorIssue"),
			}
			rows, err := s.list(r.Context(), r.PathValue("project"), lq)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"entities": rows})
		},
		"GET " + prefix + "/projects/{project}/wrapper-closings": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.wrapperClosings(r.Context(), r.PathValue("project"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"GET " + prefix + "/projects/{project}/work/briefs": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.briefs(r.Context(), r.PathValue("project"), r.URL.Query()["id"])
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"briefs": out})
		},
		"GET " + prefix + "/projects/{project}/work/orphaned": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.orphaned(r.Context(), r.PathValue("project"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"entities": out})
		},
		"POST " + prefix + "/work/{qualifiedId}/status": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			it, err := s.setStatus(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"PUT " + prefix + "/work/{qualifiedId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			it, err := s.put(r.Context(), caller.From(r.Context()), e, raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, it)
		},
		"POST " + prefix + "/work/transition": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			entries, err := readEntries(raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			out, err := s.transition(r.Context(), caller.From(r.Context()), entries)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"GET " + prefix + "/work/{qualifiedId}/comments": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			thread, err := s.comments(r.Context(), caller.From(r.Context()), e)
			if err != nil {
				fail(w, r, err)
				return
			}
			entries := make([]map[string]Comment, len(thread))
			for i, c := range thread {
				entries[i] = map[string]Comment{"comment": c}
			}
			app.JSON(w, http.StatusOK, map[string]any{"entries": entries})
		},
		"POST " + prefix + "/work/{qualifiedId}/comments": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			text, err := readCommentCreate(raw)
			if err != nil {
				var v violation
				if errors.As(err, &v) {
					app.JSON(w, http.StatusBadRequest, v.report())
					return
				}
				fail(w, r, err)
				return
			}
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			c := caller.From(r.Context())
			if err := access.RequireProject(c, e.ProjectID); err != nil {
				fail(w, r, err)
				return
			}
			if text == nil {
				fail(w, r, badRequest("body is required"))
				return
			}
			written, err := s.addComment(r.Context(), c, e, *text)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]Comment{"comment": written})
		},
		"PATCH " + prefix + "/work/{qualifiedId}/comments/{commentId}": func(w http.ResponseWriter, r *http.Request) {
			raw, err := body(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			if len(bytes.TrimSpace(raw)) > 0 && !json.Valid(raw) {
				fail(w, r, badRequest("The request body is not valid JSON."))
				return
			}
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			cm, err := s.threadComment(r.Context(), e, r.PathValue("commentId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			edited, err := s.editComment(r.Context(), caller.From(r.Context()), e, cm, raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]Comment{"comment": edited})
		},
		"DELETE " + prefix + "/work/{qualifiedId}/comments/{commentId}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			cm, err := s.threadComment(r.Context(), e, r.PathValue("commentId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			if err := s.deleteComment(r.Context(), caller.From(r.Context()), e, cm); err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]bool{"success": true})
		},
		"POST " + prefix + "/work/{qualifiedId}/blocked": func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Blocked *bool   `json:"blocked"`
				Reason  *string `json:"reason"`
			}
			if err := app.ReadJSON(r, &req); err != nil {
				fail(w, r, err)
				return
			}
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			b, err := s.setBlocked(r.Context(), caller.From(r.Context()), e, req.Blocked != nil && *req.Blocked, req.Reason)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]Block{"block": b})
		},
		"GET " + prefix + "/work/{qualifiedId}/audit": func(w http.ResponseWriter, r *http.Request) {
			entries, err := s.auditOf(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"entries": entries})
		},
		"GET " + prefix + "/work/{qualifiedId}/workspaces": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.resolve(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"workspaces": s.workspacesOf(r.Context(), e)})
		},
		"GET " + prefix + "/projects/{project}/work/workspaces": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.projectWorkspaces(r.Context(), r.PathValue("project"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"workspaces": out})
		},
		"GET " + prefix + "/work/archetypes": func(w http.ResponseWriter, _ *http.Request) {
			app.JSON(w, http.StatusOK, lifecycle.Describe())
		},
		"GET " + prefix + "/work/archetypes/{archetype}/schemas/{door}": func(w http.ResponseWriter, r *http.Request) {
			raw := r.PathValue("archetype")
			a := strings.ToUpper(strings.TrimSpace(raw))
			if !lifecycle.IsArchetype(a) {
				fail(w, r, app.Errorf(http.StatusNotFound, "No such archetype: %s", raw))
				return
			}
			rawDoor := r.PathValue("door")
			door := strings.ToLower(strings.TrimSpace(rawDoor))
			if door != doorCreate && door != doorUpdate && door != doorTransition {
				fail(w, r, app.Errorf(http.StatusNotFound, "No schema for door %s: it is create, update or transition", rawDoor))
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

// violation is a bean-validation refusal, answered as Quarkus' report.
type violation struct{ field, message string }

func (v violation) Error() string { return v.message }

func (v violation) report() map[string]any {
	return map[string]any{"title": "Constraint Violation", "status": http.StatusBadRequest,
		"violations": []map[string]string{{"field": v.field, "message": v.message}}}
}

// readCommentCreate reads {"body": "..."}: nil text for no request at all
// (the API's "body is required"), a violation for a null or blank body
// (Java @NotBlank), a 400 for anything that is not such an object. Other
// members are ignored, as Jackson does.
func readCommentCreate(raw []byte) (*string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	obj, err := ojson.Members(trimmed)
	if err != nil {
		return nil, badRequest("The request body is not a JSON object.")
	}
	v, _ := obj.Get("body")
	var text string
	switch ojson.Kind(v) {
	case "", "null":
	case "string":
		text, _ = ojson.Text(v)
	case "number", "bool":
		text = string(bytes.TrimSpace(v))
	default:
		return nil, badRequest("body must be a string")
	}
	if strings.TrimSpace(text) == "" {
		return nil, violation{field: "add.request.body", message: "must not be blank"}
	}
	return &text, nil
}
