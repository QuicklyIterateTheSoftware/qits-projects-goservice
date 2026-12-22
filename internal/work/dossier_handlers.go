package work

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// DossierHandlers are the dossier and figure APIs, keyed "METHOD path" as
// the route table names them.
func DossierHandlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	// answer writes out, or the error: a stale write with the page as it
	// stands, a violation as Quarkus reports it.
	answer := func(w http.ResponseWriter, r *http.Request, status int, out any, err error) {
		var stale staleWrite
		var v violation
		switch {
		case errors.As(err, &stale):
			app.JSON(w, http.StatusConflict, ojson.New().Set("message", stale.msg).Set("current", stale.current))
		case errors.As(err, &v):
			app.JSON(w, http.StatusBadRequest, v.report())
		case err != nil:
			app.WriteError(w, r, d.Log, err)
		default:
			app.JSON(w, status, out)
		}
	}
	base := prefix + "/work/{qualifiedId}/dossier"
	h := map[string]http.HandlerFunc{
		"GET " + base: func(w http.ResponseWriter, r *http.Request) {
			owner, err := s.owned(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			pages, err := s.pages(r.Context(), owner)
			answer(w, r, http.StatusOK, map[string]any{"pages": pages}, err)
		},
		"POST " + base: func(w http.ResponseWriter, r *http.Request) {
			body, err := readFields(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			title := body["title"]
			if title == nil || strings.TrimSpace(*title) == "" {
				answer(w, r, 0, nil, violation{field: "create.request.title", message: "must not be blank"})
				return
			}
			c := caller.From(r.Context())
			owner, err := s.bound(r.Context(), c, r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			p, err := s.createPage(r.Context(), owner, *title, body["body"], changedBy(c))
			answer(w, r, http.StatusCreated, pageOf(p), err)
		},
		"GET " + base + "/{page}": func(w http.ResponseWriter, r *http.Request) {
			owner, err := s.owned(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			p, err := page(r.Context(), s.q(), owner, r.PathValue("page"))
			answer(w, r, http.StatusOK, pageOf(p), err)
		},
		"PUT " + base + "/{page}": func(w http.ResponseWriter, r *http.Request) {
			c := caller.From(r.Context())
			owner, err := s.bound(r.Context(), c, r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			body, err := readFields(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			var version *int64
			if v := body["version"]; v != nil {
				n, err := strconv.ParseInt(*v, 10, 64)
				if err != nil {
					answer(w, r, 0, nil, badRequest("version must be a whole number"))
					return
				}
				version = &n
			}
			p, err := s.updatePage(r.Context(), owner, r.PathValue("page"), body["title"], body["body"], version, changedBy(c))
			answer(w, r, http.StatusOK, pageOf(p), err)
		},
		"POST " + base + "/{page}/move": func(w http.ResponseWriter, r *http.Request) {
			c := caller.From(r.Context())
			owner, err := s.bound(r.Context(), c, r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			body, err := readFields(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			var position int64
			if v := body["position"]; v != nil {
				if position, err = strconv.ParseInt(*v, 10, 32); err != nil {
					answer(w, r, 0, nil, badRequest("position must be a whole number"))
					return
				}
			}
			p, err := s.movePage(r.Context(), owner, r.PathValue("page"), position, changedBy(c))
			answer(w, r, http.StatusOK, pageOf(p), err)
		},
		"DELETE " + base + "/{page}": func(w http.ResponseWriter, r *http.Request) {
			c := caller.From(r.Context())
			owner, err := s.bound(r.Context(), c, r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			err = s.deletePage(r.Context(), owner, r.PathValue("page"), changedBy(c))
			answer(w, r, http.StatusOK, map[string]bool{"success": true}, err)
		},
		"POST " + prefix + "/work/{qualifiedId}/dossier-assets": func(w http.ResponseWriter, r *http.Request) {
			body, err := readFields(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			for _, field := range []string{"sourceId", "kind"} {
				if v := body[field]; v == nil || strings.TrimSpace(*v) == "" {
					answer(w, r, 0, nil, violation{field: "inline.request." + field, message: "must not be blank"})
					return
				}
			}
			epic, err := s.figureEpic(r.Context(), r.PathValue("qualifiedId"))
			if err == nil {
				err = access.RequireProject(caller.From(r.Context()), epic.ProjectID)
			}
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			out, err := s.inline(r.Context(), epic, *body["sourceId"], *body["kind"])
			answer(w, r, http.StatusOK, out, err)
		},
		"GET " + prefix + "/work/{qualifiedId}/dossier-assets": func(w http.ResponseWriter, r *http.Request) {
			epic, err := s.figureEpic(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			list, err := s.assets(r.Context(), epic)
			answer(w, r, http.StatusOK, map[string]any{"assets": list}, err)
		},
		"GET " + prefix + "/work/{qualifiedId}/dossier-assets/{assetId}/content": func(w http.ResponseWriter, r *http.Request) {
			epic, err := s.figureEpic(r.Context(), r.PathValue("qualifiedId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			a, err := s.asset(r.Context(), epic, r.PathValue("assetId"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			serveAsset(w, a)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// readFields reads a body Jackson binds to a record (ojson.Fields): an
// absent body has no members.
func readFields(r *http.Request) (map[string]*string, error) {
	raw, err := app.ReadBody(r)
	if err != nil {
		return nil, err
	}
	out, err := ojson.Fields(raw)
	if err != nil {
		return nil, badRequest("The request body is not a JSON object.")
	}
	if out == nil {
		out = map[string]*string{}
	}
	return out, nil
}
