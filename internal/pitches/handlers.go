package pitches

import (
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

const prefix = "/projects/api"

// Handlers are the pitch APIs, keyed "METHOD path" as the route table names
// them.
func Handlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	// answer writes out, or the error.
	answer := func(w http.ResponseWriter, r *http.Request, status int, out any, err error) {
		if err != nil {
			app.WriteError(w, r, d.Log, err)
			return
		}
		app.JSON(w, status, out)
	}
	h := map[string]http.HandlerFunc{
		"GET " + prefix + "/pitches": func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			f := Filter{Agent: trimmed(q.Get("agent")), Repository: trimmed(q.Get("repository")), Route: trimmed(q.Get("route")),
				Screenshot: trimmed(q.Get("screenshot")), Archived: strings.EqualFold(q.Get("archived"), "true")}
			list, err := s.list(r.Context(), caller.From(r.Context()), q.Get("project"), f)
			answer(w, r, http.StatusOK, map[string]any{"pitches": list}, err)
		},
		"GET " + prefix + "/pitches/{id}": func(w http.ResponseWriter, r *http.Request) {
			c := caller.From(r.Context())
			p, err := s.readable(r.Context(), c, r.PathValue("id"))
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			out, err := s.detail(r.Context(), p)
			answer(w, r, http.StatusOK, out, err)
		},
		"GET " + prefix + "/pitches/{id}/versions/{number}": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.version(r.Context(), caller.From(r.Context()), r.PathValue("id"), r.PathValue("number"))
			answer(w, r, http.StatusOK, out, err)
		},
		"POST " + prefix + "/pitches": func(w http.ResponseWriter, r *http.Request) {
			body, err := readBody(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			out, err := s.create(r.Context(), caller.From(r.Context()), body)
			answer(w, r, http.StatusCreated, out, err)
		},
		"POST " + prefix + "/pitches/{id}/versions": func(w http.ResponseWriter, r *http.Request) {
			body, err := readBody(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			out, err := s.addVersion(r.Context(), caller.From(r.Context()), r.PathValue("id"), body)
			answer(w, r, http.StatusCreated, out, err)
		},
		"POST " + prefix + "/pitches/{id}/archive": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.archive(r.Context(), caller.From(r.Context()), r.PathValue("id"))
			answer(w, r, http.StatusOK, out, err)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// trimmed is v trimmed, nil when blank (Java blankToNull).
func trimmed(v string) *string {
	t := strings.TrimSpace(v)
	if t == "" {
		return nil
	}
	return &t
}

// readBody reads the body's members; nil for an absent body, a 400 for one
// that is no object of scalars.
func readBody(r *http.Request) (map[string]*string, error) {
	raw, err := app.ReadBody(r)
	if err != nil {
		return nil, err
	}
	out, err := ojson.Fields(raw)
	if err != nil {
		return nil, badRequest("The body is not a JSON object of strings.")
	}
	return out, nil
}
