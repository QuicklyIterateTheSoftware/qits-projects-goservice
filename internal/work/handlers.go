package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

const prefix = "/projects/api"

func (s Service) createWork(ctx context.Context, call apigen.CreateWorkCall) (none apigen.CreateWorkAnswer, _ error) {
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	obj, err := ojson.Members(raw)
	if err != nil {
		return none, badRequest("a create must be a JSON object")
	}
	it, err := s.create(ctx, caller.From(ctx), obj)
	if err != nil {
		return none, err
	}
	return apigen.CreateWork201(it), nil
}

// given is a switch of the query: not there is off, and a value that is
// neither true nor false is a 400.
func given(on *bool, err error) (bool, error) {
	if err != nil {
		return false, badRequest(err.Error())
	}
	return on != nil && *on, nil
}

func (s Service) getWork(ctx context.Context, call apigen.GetWorkCall) (none apigen.GetWorkAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	it, err := s.get(ctx, e)
	if err != nil {
		return none, err
	}
	return apigen.GetWork200(it), nil
}

func (s Service) patchWork(ctx context.Context, call apigen.PatchWorkCall) (none apigen.PatchWorkAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	overwrite, err := given(call.OverwriteAssignee())
	if err != nil {
		return none, err
	}
	it, err := s.patch(ctx, caller.From(ctx), e.ID, raw, overwrite)
	if err != nil {
		return none, err
	}
	return apigen.PatchWork200(it), nil
}

func (s Service) deleteWork(ctx context.Context, call apigen.DeleteWorkCall) (none apigen.DeleteWorkAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	if err := s.remove(ctx, caller.From(ctx), e); err != nil {
		return none, err
	}
	return apigen.DeleteWork200(apigen.WorkDeleted{Success: true}), nil
}

func (s Service) reprioritizeWork(ctx context.Context, call apigen.ReprioritizeWorkCall) (none apigen.ReprioritizeWorkAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	req, err := app.BodyOr(call.Body, "a reprioritize must be a JSON object: {\"above\": <id>} or {\"below\": <id>}")
	if err != nil {
		return none, err
	}
	items, err := s.reprioritize(ctx, caller.From(ctx), e, &req.Above, &req.Below)
	if err != nil {
		return none, err
	}
	return apigen.ReprioritizeWork200(apigen.WorkPriorities{Items: items}), nil
}

func (s Service) listWorkChildren(ctx context.Context, call apigen.ListWorkChildrenCall) (none apigen.ListWorkChildrenAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	kids, err := s.children(ctx, e)
	if err != nil {
		return none, err
	}
	return apigen.ListWorkChildren200(apigen.WorkChildren{Children: kids}), nil
}

func (s Service) createWorkChild(ctx context.Context, call apigen.CreateWorkChildCall) (none apigen.CreateWorkChildAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	it, err := s.createChild(ctx, caller.From(ctx), e, raw)
	if err != nil {
		return none, err
	}
	return apigen.CreateWorkChild201(it), nil
}

func (s Service) listProjectWork(ctx context.Context, call apigen.ListProjectWorkCall) (none apigen.ListProjectWorkAnswer, _ error) {
	project := call.Project()
	list, err := s.listed(ctx, &project, nil)
	if err != nil {
		return none, err
	}
	return apigen.ListProjectWork200(list), nil
}

func (s Service) listWork(ctx context.Context, call apigen.ListWorkCall) (none apigen.ListWorkAnswer, _ error) {
	list, err := s.listed(ctx, nil, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListWork200(list), nil
}

// listed is the list the request's query asks for, of the project or, when it
// is nil, of those named, or of all when none is.
func (s Service) listed(ctx context.Context, project *string, named []string) (none apigen.WorkList, _ error) {
	lq := listQuery{
		archetype: app.QueryText(ctx, "archetype"), status: app.QueryText(ctx, "status"), parent: app.QueryText(ctx, "parent"),
		outcome: app.QueryText(ctx, "outcome"), supersededBy: app.QueryText(ctx, "supersededBy"), tag: app.QueryText(ctx, "tag"),
		assignee: app.QueryText(ctx, "assignee"), assigneeID: app.QueryText(ctx, wireAssigneeID), unassigned: app.QueryText(ctx, "unassigned"), active: app.QueryText(ctx, "active"),
		order: app.QueryText(ctx, "order"), limit: app.QueryText(ctx, "limit"), errorIssue: app.QueryText(ctx, "errorIssue"),
		projects: named,
	}
	if project == nil && deref(lq.order) != orderTree && blank(lq.archetype) && blank(lq.status) && lq.assigneeID == nil {
		return none, badRequest("the work of all projects needs at least one of archetype, status and assigneeId")
	}
	release, err := listBuilds.acquire(ctx)
	if err != nil {
		return none, err
	}
	defer release()
	rows, cut, err := s.list(ctx, project, lq)
	if err != nil {
		return none, err
	}
	list := apigen.WorkList{Entities: rows}
	if cut {
		list.Truncated = &cut
	}
	return list, nil
}

// maxListBuilds is how many lists of work are built at once. A
// whole project's list reads every item with its description; a burst of
// callers waits its turn rather than holding them all at once (qits-5108).
const maxListBuilds = 2

var listBuilds = make(buildSlots, maxListBuilds)

// buildSlots is a counting semaphore.
type buildSlots chan struct{}

// acquire takes a place, waiting for one until ctx ends: a caller that leaves
// while it waits takes none and gets ctx's error. release gives it back.
func (s buildSlots) acquire(ctx context.Context) (release func(), _ error) {
	select {
	case s <- struct{}{}:
		return func() { <-s }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s Service) listWrapperClosings(ctx context.Context, call apigen.ListWrapperClosingsCall) (none apigen.ListWrapperClosingsAnswer, _ error) {
	out, err := s.wrapperClosings(ctx, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListWrapperClosings200(out), nil
}

func (s Service) listAllWrapperClosings(ctx context.Context, call apigen.ListAllWrapperClosingsCall) (none apigen.ListAllWrapperClosingsAnswer, _ error) {
	out, err := s.closingsAcross(ctx, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListAllWrapperClosings200(out), nil
}

func (s Service) listProjectWorkBriefs(ctx context.Context, call apigen.ListProjectWorkBriefsCall) (none apigen.ListProjectWorkBriefsAnswer, _ error) {
	out, err := s.briefs(ctx, call.Project(), call.ID())
	if err != nil {
		return none, err
	}
	return apigen.ListProjectWorkBriefs200(apigen.WorkBriefs{Briefs: out}), nil
}

func (s Service) listOrphanedWork(ctx context.Context, call apigen.ListOrphanedWorkCall) (none apigen.ListOrphanedWorkAnswer, _ error) {
	out, err := s.orphaned(ctx, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListOrphanedWork200(apigen.OrphanedWorkList{Entities: out}), nil
}

func (s Service) listAllOrphanedWork(ctx context.Context, call apigen.ListAllOrphanedWorkCall) (none apigen.ListAllOrphanedWorkAnswer, _ error) {
	out, err := s.orphanedAcross(ctx, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListAllOrphanedWork200(apigen.OrphanedWorkList{Entities: out}), nil
}

func (s Service) getWorkQueue(ctx context.Context, _ apigen.GetWorkQueueCall) (none apigen.GetWorkQueueAnswer, _ error) {
	out, err := s.queue(ctx)
	if err != nil {
		return none, err
	}
	return apigen.GetWorkQueue200(out), nil
}

func (s Service) setWorkQueue(ctx context.Context, call apigen.SetWorkQueueCall) (none apigen.SetWorkQueueAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	if err := s.setQueue(ctx, caller.From(ctx), req); err != nil {
		return none, err
	}
	out, err := s.queue(ctx)
	return apigen.SetWorkQueue200(out), err
}

func (s Service) listWorkLoads(ctx context.Context, _ apigen.ListWorkLoadsCall) (apigen.ListWorkLoadsAnswer, error) {
	out, err := s.workLoads(ctx)
	return apigen.ListWorkLoads200(out), err
}

func (s Service) listWorkers(ctx context.Context, _ apigen.ListWorkersCall) (apigen.ListWorkersAnswer, error) {
	out, err := s.workers(ctx)
	return apigen.ListWorkers200(out), err
}

func (s Service) createWorker(ctx context.Context, call apigen.CreateWorkerCall) (none apigen.CreateWorkerAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.createWorkerByHand(ctx, caller.From(ctx), req)
	return apigen.CreateWorker200(out), err
}

func (s Service) endWorker(ctx context.Context, call apigen.EndWorkerCall) (none apigen.EndWorkerAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.endWorkerByHand(ctx, caller.From(ctx), call.WorkerID(), req.Reason, req.Force != nil && *req.Force)
	return apigen.EndWorker200(out), err
}

func (s Service) transitionWorker(ctx context.Context, call apigen.TransitionWorkerCall) (none apigen.TransitionWorkerAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.transitionWorkerByHand(ctx, caller.From(ctx), call.WorkerID(), req)
	return apigen.TransitionWorker200(out), err
}

func (s Service) setWorkStatus(ctx context.Context, call apigen.SetWorkStatusCall) (none apigen.SetWorkStatusAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	it, err := s.setStatus(ctx, caller.From(ctx), e, raw)
	if err != nil {
		return none, err
	}
	return apigen.SetWorkStatus200(it), nil
}

func (s Service) putWork(ctx context.Context, call apigen.PutWorkCall) (none apigen.PutWorkAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	overwrite, err := given(call.OverwriteAssignee())
	if err != nil {
		return none, err
	}
	it, err := s.put(ctx, caller.From(ctx), e, raw, overwrite)
	if err != nil {
		return none, err
	}
	return apigen.PutWork200(it), nil
}

func (s Service) transitionWork(ctx context.Context, call apigen.TransitionWorkCall) (none apigen.TransitionWorkAnswer, _ error) {
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	entries, err := readEntries(raw)
	if err != nil {
		return none, err
	}
	overwrite, err := given(call.OverwriteAssignee())
	if err != nil {
		return none, err
	}
	out, err := s.transition(ctx, caller.From(ctx), entries, overwrite)
	if err != nil {
		return none, err
	}
	return apigen.TransitionWork200(enum.JSON(out)), nil
}

func (s Service) listWorkComments(ctx context.Context, call apigen.ListWorkCommentsCall) (none apigen.ListWorkCommentsAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	thread, err := s.comments(ctx, caller.From(ctx), e)
	if err != nil {
		return none, err
	}
	entries := make([]apigen.WorkCommentListEntry, len(thread))
	for i, c := range thread {
		entries[i] = apigen.WorkCommentListEntry{Comment: c}
	}
	return apigen.ListWorkComments200(apigen.WorkCommentList{Entries: entries}), nil
}

func (s Service) addWorkComment(ctx context.Context, call apigen.AddWorkCommentCall) (none apigen.AddWorkCommentAnswer, _ error) {
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	text, err := readCommentCreate(raw)
	if err != nil {
		var v violation
		if errors.As(err, &v) {
			return apigen.AddWorkComment400(v.report()), nil
		}
		return none, err
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	c := caller.From(ctx)
	if err := access.RequireComment(c, e.ProjectID); err != nil {
		return none, err
	}
	if text == nil {
		return none, badRequest("body is required")
	}
	if err := requireTextLength("body", text, lifecycle.CommentBodyLimit); err != nil {
		return none, err
	}
	written, err := s.addComment(ctx, c, e, *text)
	if err != nil {
		return none, err
	}
	return apigen.AddWorkComment200(apigen.WorkCommentAnswer{Comment: written}), nil
}

func (s Service) editWorkComment(ctx context.Context, call apigen.EditWorkCommentCall) (none apigen.EditWorkCommentAnswer, _ error) {
	raw, err := app.RawBody(call.Body)
	if err != nil {
		return none, err
	}
	if len(bytes.TrimSpace(raw)) > 0 && !json.Valid(raw) {
		return none, badRequest("The request body is not valid JSON.")
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	cm, err := s.threadComment(ctx, e, call.CommentID())
	if err != nil {
		return none, err
	}
	edited, err := s.editComment(ctx, caller.From(ctx), e, cm, raw)
	if err != nil {
		return none, err
	}
	return apigen.EditWorkComment200(apigen.WorkCommentAnswer{Comment: edited}), nil
}

func (s Service) deleteWorkComment(ctx context.Context, call apigen.DeleteWorkCommentCall) (none apigen.DeleteWorkCommentAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	cm, err := s.threadComment(ctx, e, call.CommentID())
	if err != nil {
		return none, err
	}
	if err := s.deleteComment(ctx, caller.From(ctx), e, cm); err != nil {
		return none, err
	}
	return apigen.DeleteWorkComment200(apigen.WorkCommentDeleted{Success: true}), nil
}

func (s Service) setWorkBlocked(ctx context.Context, call apigen.SetWorkBlockedCall) (none apigen.SetWorkBlockedAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	b, err := s.setBlocked(ctx, caller.From(ctx), e, req.Blocked, &req.Reason)
	if err != nil {
		return none, err
	}
	return apigen.SetWorkBlocked200(apigen.WorkBlockAnswer{Block: b}), nil
}

func (s Service) getWorkAudit(ctx context.Context, call apigen.GetWorkAuditCall) (none apigen.GetWorkAuditAnswer, _ error) {
	entries, err := s.auditOf(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	return apigen.GetWorkAudit200(apigen.WorkAudit{Entries: entries}), nil
}

func (s Service) listWorkWorkspaces(ctx context.Context, call apigen.ListWorkWorkspacesCall) (none apigen.ListWorkWorkspacesAnswer, _ error) {
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	return apigen.ListWorkWorkspaces200(apigen.WorkWorkspaces{Workspaces: s.workspacesOf(ctx, e)}), nil
}

func (s Service) listProjectWorkWorkspaces(ctx context.Context, call apigen.ListProjectWorkWorkspacesCall) (none apigen.ListProjectWorkWorkspacesAnswer, _ error) {
	out, err := s.projectWorkspaces(ctx, call.Project())
	if err != nil {
		return none, err
	}
	return apigen.ListProjectWorkWorkspaces200(apigen.ProjectWorkWorkspaces{Workspaces: out}), nil
}

func (s Service) listWorkArchetypes(ctx context.Context, call apigen.ListWorkArchetypesCall) (none apigen.ListWorkArchetypesAnswer, _ error) {
	return apigen.ListWorkArchetypes200(lifecycle.Describe()), nil
}

// asSent is the text of an enum's parameter, also of a value the enum does not
// have: the caller reads it in any case and refuses it in its own words.
func asSent[T interface{ String() string }](v T, err error) string {
	var other *apicall.EnumError
	if errors.As(err, &other) {
		return other.Value
	}
	return v.String()
}

func (s Service) getWorkArchetypeSchema(ctx context.Context, call apigen.GetWorkArchetypeSchemaCall) (none apigen.GetWorkArchetypeSchemaAnswer, _ error) {
	raw := asSent(call.Archetype())
	a := strings.ToUpper(strings.TrimSpace(raw))
	if !lifecycle.IsArchetype(a) {
		return none, app.Errorf(http.StatusNotFound, "No such archetype: %s", raw)
	}
	rawDoor := asSent(call.Door())
	door := strings.ToLower(strings.TrimSpace(rawDoor))
	if door != apigen.GetWorkArchetypeSchemaDoorCreate.String() && door != apigen.GetWorkArchetypeSchemaDoorUpdate.String() && door != apigen.GetWorkArchetypeSchemaDoorTransition.String() {
		return none, app.Errorf(http.StatusNotFound, "No schema for door %s: it is create, update or transition", rawDoor)
	}
	return apigen.GetWorkArchetypeSchema200(enum.JSON(Schema(a, door))), nil
}

// violation is a bean-validation refusal, answered as Quarkus' report.
type violation struct{ field, message string }

func (v violation) Error() string { return v.message }

func (v violation) report() apigen.InvalidBody {
	status := int32(http.StatusBadRequest)
	return apigen.InvalidBody{Title: "Constraint Violation", Status: &status,
		Violations: []apigen.Violation{{Field: v.field, Message: v.message}}}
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
