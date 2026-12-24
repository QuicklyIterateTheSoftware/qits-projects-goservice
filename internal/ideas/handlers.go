package ideas

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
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

func (s Service) listIdeas(ctx context.Context, call apigen.ListIdeasCall) (none apigen.ListIdeasAnswer, _ error) {
	project := call.Project()
	if strings.TrimSpace(project) == "" {
		return none, badRequest("project is required: its id or its slug")
	}
	status, err := statusOf(enum.Or(app.QueryText(ctx, "status")))
	if err != nil {
		return none, err
	}
	archived, _ := strconv.ParseBool(strings.ToLower(enum.Or(app.QueryText(ctx, "archived")))) // any other word is false
	list, err := s.list(ctx, project, archived, status)
	if err != nil {
		return none, err
	}
	return apigen.ListIdeas200(apigen.IdeaList{Ideas: list}), nil
}

func (s Service) getIdea(ctx context.Context, call apigen.GetIdeaCall) (none apigen.GetIdeaAnswer, _ error) {
	out, err := s.get(ctx, call.ID())
	if err != nil {
		return none, err
	}
	return apigen.GetIdea200(out), nil
}

func (s Service) createIdea(ctx context.Context, call apigen.CreateIdeaCall) (none apigen.CreateIdeaAnswer, _ error) {
	body, err := readObject(call.Body, "an idea create must be a JSON object")
	if err != nil {
		return none, err
	}
	named := body["project"]
	if wording.Blank(named) {
		named = body["projectId"]
	}
	if wording.Blank(named) {
		return none, badRequest("project is required: its id or its slug")
	}
	p, err := resolve.Project(ctx, s.q(), *named)
	if err != nil {
		return none, err
	}
	c := caller.From(ctx)
	if err := access.RequireProject(c, p.ID); err != nil {
		return none, err
	}
	idea, err := s.create(ctx, p.ID, body["title"], body["description"], body["enabledBy"], changedBy(c))
	if err != nil {
		return none, err
	}
	out, err := s.wireOf(ctx, idea)
	if err != nil {
		return none, err
	}
	return apigen.CreateIdea201(out), nil
}

func (s Service) patchIdea(ctx context.Context, call apigen.PatchIdeaCall) (none apigen.PatchIdeaAnswer, _ error) {
	id, err := s.owned(ctx, call.ID())
	if err != nil {
		return none, err
	}
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	e, err := readPatch(raw)
	if err != nil {
		return none, err
	}
	idea, err := s.update(ctx, id, e, changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	out, err := s.wireOf(ctx, idea)
	if err != nil {
		return none, err
	}
	return apigen.PatchIdea200(out), nil
}

func (s Service) reprioritizeIdea(ctx context.Context, call apigen.ReprioritizeIdeaCall) (none apigen.ReprioritizeIdeaAnswer, _ error) {
	id, err := s.owned(ctx, call.ID())
	if err != nil {
		return none, err
	}
	body, err := readObject(call.Body, "a reprioritize must be a JSON object")
	if err != nil {
		return none, err
	}
	above, below := body["above"], body["below"]
	if wording.Blank(above) == wording.Blank(below) {
		return none, badRequest(`a reprioritize names exactly one anchor: {"above": <id>} or {"below": <id>}`)
	}
	anchor := above
	if wording.Blank(above) {
		anchor = below
	}
	items, err := s.reprioritize(ctx, id, wording.Strip(*anchor), anchor == below, changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	return apigen.ReprioritizeIdea200(apigen.IdeaPriorities{Items: items}), nil
}

func (s Service) archiveIdea(ctx context.Context, call apigen.ArchiveIdeaCall) (none apigen.ArchiveIdeaAnswer, _ error) {
	id, err := s.owned(ctx, call.ID())
	if err != nil {
		return none, err
	}
	body, err := readObject(call.Body, "an archive must be a JSON object")
	if err != nil {
		return none, err
	}
	idea, err := s.archive(ctx, id, body["reason"], changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	out, err := s.wireOf(ctx, idea)
	if err != nil {
		return none, err
	}
	return apigen.ArchiveIdea200(out), nil
}

func (s Service) unarchiveIdea(ctx context.Context, call apigen.UnarchiveIdeaCall) (none apigen.UnarchiveIdeaAnswer, _ error) {
	id, err := s.owned(ctx, call.ID())
	if err != nil {
		return none, err
	}
	idea, err := s.unarchive(ctx, id, changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	out, err := s.wireOf(ctx, idea)
	if err != nil {
		return none, err
	}
	return apigen.UnarchiveIdea200(out), nil
}

// owned is the idea of the path, its project the caller's to write.
func (s Service) owned(ctx context.Context, id string) (string, error) {
	i, err := find(ctx, s.q(), id, false)
	if err != nil {
		return "", err
	}
	return i.ID, access.RequireProject(caller.From(ctx), i.ProjectID)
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
	if s != apigen.IdeaStatusPlanned.String() && s != apigen.IdeaStatusQueued.String() && s != apigen.IdeaStatusDone.String() {
		return nil, badRequest("Unknown idea status: " + raw + " (PLANNED, QUEUED or DONE)")
	}
	return &s, nil
}

// readObject reads the body's members (ojson.Fields); an absent body is no
// members, a body that is no object a 400 with refusal.
func readObject(read func(limit int64) (json.RawMessage, error), refusal string) (map[string]*string, error) {
	raw, err := app.RawBody(read)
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
