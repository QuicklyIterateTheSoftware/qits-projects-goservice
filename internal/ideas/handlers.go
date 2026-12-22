package ideas

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

const prefix = "/projects/api"

// patchable are the members a patch may name.
var patchable = []string{"title", "description", "enabledBy", "priority"}

// notPatched are what the server writes on an idea, with the API that moves
// each (Java IdeaController.NOT_PATCHED).
var notPatched = map[string]string{
	"status":               "derived from the work naming the idea, never written",
	"archived":             "moved by POST /projects/api/ideas/{id}/archive and …/unarchive",
	"archiveReason":        "stated with POST /projects/api/ideas/{id}/archive",
	"archivedAt":           "stamped by POST /projects/api/ideas/{id}/archive",
	"id":                   "server-owned",
	"qualifiedId":          "server-owned: the idea's logical id, <project slug>-i-<n>",
	"enabledByQualifiedId": "read-only: enabledBy takes the enabling idea's id or its logical id",
	"projectId":            "server-owned: an idea never moves between projects",
	"createdAt":            "server-owned",
	"updatedAt":            "server-owned",
}

// edit is what a patch changes: nil leaves a member alone, a clear flag
// empties it (Java IdeaService.IdeaEdit).
type edit struct {
	title, description, enabledBy    *string
	clearDescription, clearEnabledBy bool
	priority                         *int32
	clearPriority                    bool
}

func (e edit) writesPriority() bool { return e.priority != nil || e.clearPriority }

// Handlers are the idea APIs, keyed "METHOD path" as the route table names
// them.
func Handlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	fail := func(w http.ResponseWriter, r *http.Request, err error) { app.WriteError(w, r, d.Log, err) }
	// owned is the idea of the path, its project the caller's to write.
	owned := func(r *http.Request) (string, error) {
		i, err := find(r.Context(), s.q(), r.PathValue("id"), false)
		if err != nil {
			return "", err
		}
		return i.ID, access.RequireProject(caller.From(r.Context()), i.ProjectID)
	}
	h := map[string]http.HandlerFunc{
		"GET " + prefix + "/ideas": func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			project := q.Get("project")
			if strings.TrimSpace(project) == "" {
				fail(w, r, badRequest("project is required: its id or its slug"))
				return
			}
			status, err := statusOf(q.Get("status"))
			if err != nil {
				fail(w, r, err)
				return
			}
			archived, _ := strconv.ParseBool(strings.ToLower(q.Get("archived")))
			list, err := s.list(r.Context(), project, archived, status)
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"ideas": list})
		},
		"GET " + prefix + "/ideas/{id}": func(w http.ResponseWriter, r *http.Request) {
			out, err := s.get(r.Context(), r.PathValue("id"))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, out)
		},
		"POST " + prefix + "/ideas": func(w http.ResponseWriter, r *http.Request) {
			body, err := readObject(r, "an idea create must be a JSON object")
			if err != nil {
				fail(w, r, err)
				return
			}
			named := body["project"]
			if wording.Blank(named) {
				named = body["projectId"]
			}
			if wording.Blank(named) {
				fail(w, r, badRequest("project is required: its id or its slug"))
				return
			}
			p, err := resolve.Project(r.Context(), s.q(), *named)
			if err != nil {
				fail(w, r, err)
				return
			}
			c := caller.From(r.Context())
			if err := access.RequireProject(c, p.ID); err != nil {
				fail(w, r, err)
				return
			}
			idea, err := s.create(r.Context(), p.ID, body["title"], body["description"], body["enabledBy"], changedBy(c))
			if err != nil {
				fail(w, r, err)
				return
			}
			s.answer(w, r, http.StatusCreated, idea)
		},
		"PATCH " + prefix + "/ideas/{id}": func(w http.ResponseWriter, r *http.Request) {
			id, err := owned(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			raw, err := app.ReadBody(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			e, err := readPatch(raw)
			if err != nil {
				fail(w, r, err)
				return
			}
			idea, err := s.update(r.Context(), id, e, changedBy(caller.From(r.Context())))
			if err != nil {
				fail(w, r, err)
				return
			}
			s.answer(w, r, http.StatusOK, idea)
		},
		"PUT " + prefix + "/ideas/{id}/priority": func(w http.ResponseWriter, r *http.Request) {
			id, err := owned(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			body, err := readObject(r, "a reprioritize must be a JSON object")
			if err != nil {
				fail(w, r, err)
				return
			}
			above, below := body["above"], body["below"]
			if wording.Blank(above) == wording.Blank(below) {
				fail(w, r, badRequest(`a reprioritize names exactly one anchor: {"above": <id>} or {"below": <id>}`))
				return
			}
			anchor := above
			if wording.Blank(above) {
				anchor = below
			}
			items, err := s.reprioritize(r.Context(), id, wording.Strip(*anchor), anchor == below, changedBy(caller.From(r.Context())))
			if err != nil {
				fail(w, r, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string]any{"items": items})
		},
		"POST " + prefix + "/ideas/{id}/archive": func(w http.ResponseWriter, r *http.Request) {
			id, err := owned(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			body, err := readObject(r, "an archive must be a JSON object")
			if err != nil {
				fail(w, r, err)
				return
			}
			idea, err := s.archive(r.Context(), id, body["reason"], changedBy(caller.From(r.Context())))
			if err != nil {
				fail(w, r, err)
				return
			}
			s.answer(w, r, http.StatusOK, idea)
		},
		"POST " + prefix + "/ideas/{id}/unarchive": func(w http.ResponseWriter, r *http.Request) {
			id, err := owned(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			idea, err := s.unarchive(r.Context(), id, changedBy(caller.From(r.Context())))
			if err != nil {
				fail(w, r, err)
				return
			}
			s.answer(w, r, http.StatusOK, idea)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// answer writes the idea on the wire with its logical ids.
func (s Service) answer(w http.ResponseWriter, r *http.Request, status int, idea store.Idea) {
	out, err := s.wireOf(r.Context(), idea)
	if err != nil {
		app.WriteError(w, r, s.D.Log, err)
		return
	}
	app.JSON(w, status, out)
}

// changedBy is the caller's principal name; nil for none.
func changedBy(c caller.Caller) *string {
	if n := c.Name(); n != "" {
		return &n
	}
	return nil
}

// statusOf reads the status filter: nil for none, a 400 for a word that
// names no status.
func statusOf(raw string) (*string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s != Planned && s != Queued && s != Done {
		return nil, badRequest("Unknown idea status: " + raw + " (PLANNED, QUEUED or DONE)")
	}
	return &s, nil
}

// readObject reads the body's members (ojson.Fields); an absent body is no
// members, a body that is no object a 400 with refusal.
func readObject(r *http.Request, refusal string) (map[string]*string, error) {
	raw, err := app.ReadBody(r)
	if err != nil {
		return nil, err
	}
	out, err := ojson.Fields(raw)
	if err != nil {
		return nil, badRequest(refusal)
	}
	if out == nil {
		out = map[string]*string{}
	}
	return out, nil
}

// readPatch is the merge patch as an edit, or one 400 carrying every
// complaint (Java IdeaController.readPatch).
func readPatch(raw []byte) (edit, error) {
	obj, err := ojson.Members(raw)
	if err != nil {
		return edit{}, badRequest("a merge patch must be a JSON object")
	}
	if len(obj) == 0 {
		return edit{}, badRequest("a merge patch must name at least one property")
	}
	var refused []string
	var e edit
	for _, m := range obj {
		name, v := m.Name, m.Value
		null := ojson.Kind(v) == "null"
		text, isText := ojson.Text(v)
		switch {
		case notPatched[name] != "":
			refused = append(refused, name+" is not written by a patch: it is "+notPatched[name])
		case name == "priority":
			switch p, ok := integer(v); {
			case null:
				e.priority, e.clearPriority = nil, true
			case ok:
				e.priority, e.clearPriority = &p, false
			default:
				refused = append(refused, "priority must be an integer, or null to clear it")
			}
		case !slices.Contains(patchable, name):
			refused = append(refused, "unknown property: "+name)
		case null && name == "title":
			refused = append(refused, "title cannot be cleared")
		case null && name == "description":
			e.description, e.clearDescription = nil, true
		case null:
			e.enabledBy, e.clearEnabledBy = nil, true
		case !isText:
			refused = append(refused, name+" must be a string")
		case name == "title":
			e.title = &text
		case name == "description":
			e.description, e.clearDescription = &text, false
		default:
			e.enabledBy, e.clearEnabledBy = &text, false
		}
	}
	if len(refused) > 0 {
		return edit{}, badRequest(strings.Join(refused, "; "))
	}
	return e, nil
}

// integer is v as an int32 when it is a JSON integer that fits one (Jackson
// isIntegralNumber and canConvertToInt).
func integer(v json.RawMessage) (int32, bool) {
	if ojson.Kind(v) != "number" {
		return 0, false
	}
	n, err := strconv.ParseInt(string(bytes.TrimSpace(v)), 10, 64)
	if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false
	}
	return int32(n), true
}
