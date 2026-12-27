package refinement

import (
	"context"
	"errors"
	"net/http"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
)

const prefix = "/projects/api"

func (rooms Rooms) listProjectRefinements(ctx context.Context, call apigen.ListProjectRefinementsCall) (none apigen.ListProjectRefinementsAnswer, _ error) {
	list, err := rooms.list(ctx, caller.From(ctx), call.ProjectID())
	if err != nil {
		return none, err
	}
	return apigen.ListProjectRefinements200(apigen.ListResponse{Refinements: list}), nil
}

func (rooms Rooms) listRefinements(ctx context.Context, call apigen.ListRefinementsCall) (none apigen.ListRefinementsAnswer, _ error) {
	var list []Dto
	var err error
	if named := call.Project(); strings.TrimSpace(named) == "" {
		list, err = rooms.listAll(ctx, caller.From(ctx))
	} else if p, found := resolve.Project(ctx, rooms.q(), named); found != nil {
		err = found
	} else {
		list, err = rooms.list(ctx, caller.From(ctx), p.ID)
	}
	if err != nil {
		return none, err
	}
	return apigen.ListRefinements200(apigen.ListResponse{Refinements: list}), nil
}

func (rooms Rooms) startWorkRefinement(ctx context.Context, call apigen.StartWorkRefinementCall) (none apigen.StartWorkRefinementAnswer, _ error) {
	e, err := rooms.item(ctx, call.QualifiedID())
	if err == nil {
		_, err = access.Items{D: rooms.D}.Allow(ctx, caller.From(ctx), e.ProjectID, access.Change(e.ID))
	}
	if err != nil {
		return none, err
	}
	found, err := rooms.open(ctx, e)
	if err != nil {
		return none, err
	}
	if !strings.EqualFold(enum.Or(app.QueryText(ctx, "ensureSession")), "true") {
		return apigen.StartWorkRefinement200(apigen.WorkRefinementAnswer{Refinement: rooms.viewed(ctx, found)}), nil
	}
	if found, err = rooms.ensure(ctx, found); err != nil {
		return none, err
	}
	return apigen.StartWorkRefinement200(apigen.WorkRefinementAnswer{Refinement: rooms.viewed(ctx, found), TechnicalProcessID: settled()}), nil
}

func (rooms Rooms) getWorkRefinement(ctx context.Context, call apigen.GetWorkRefinementCall) (none apigen.GetWorkRefinementAnswer, _ error) {
	e, err := rooms.item(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	found, err := rooms.ofEntity(ctx, e.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return apigen.GetWorkRefinement200(apigen.WorkRefinementAnswer{Refinement: nil}), nil
	}
	if err != nil {
		return none, err
	}
	return apigen.GetWorkRefinement200(apigen.WorkRefinementAnswer{Refinement: rooms.viewed(ctx, found)}), nil
}

func (rooms Rooms) getRefinement(ctx context.Context, call apigen.GetRefinementCall) (none apigen.GetRefinementAnswer, _ error) {
	found, err := rooms.reach(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	return apigen.GetRefinement200(apigen.RefinementResponse{Refinement: rooms.view(ctx, found)}), nil
}

func (rooms Rooms) ensureRefinementSession(ctx context.Context, call apigen.EnsureRefinementSessionCall) (none apigen.EnsureRefinementSessionAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if found, err = rooms.ensure(ctx, found); err != nil {
		return none, err
	}
	return apigen.EnsureRefinementSession200(apigen.RefinementResponse{Refinement: rooms.view(ctx, found)}), nil
}

func (rooms Rooms) stopRefinementSession(ctx context.Context, call apigen.StopRefinementSessionCall) (none apigen.StopRefinementSessionAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if found, err = rooms.stop(ctx, found); err != nil {
		return none, err
	}
	return apigen.StopRefinementSession200(apigen.RefinementResponse{Refinement: rooms.view(ctx, found)}), nil
}

func (rooms Rooms) ensureRefinementContainer(ctx context.Context, call apigen.EnsureRefinementContainerCall) (none apigen.EnsureRefinementContainerAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if found, err = rooms.ensure(ctx, found); err != nil {
		return none, err
	}
	return apigen.EnsureRefinementContainer200(apigen.ProcessResponse{Refinement: rooms.view(ctx, found), TechnicalProcessID: settled()}), nil
}

func (rooms Rooms) discardRefinement(ctx context.Context, call apigen.DiscardRefinementCall) (none apigen.DiscardRefinementAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if err := rooms.discard(ctx, found); err != nil {
		return none, err
	}
	return apigen.DiscardRefinement200(apigen.DiscardResponse{Success: true}), nil
}

// StreamRefinementEvents answers GET /projects/api/refinements/{id}/events.
func (a API) StreamRefinementEvents(w http.ResponseWriter, r *http.Request) {
	found, err := a.reach(r.Context(), caller.From(r.Context()), r.PathValue("id"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	a.D.RoomHints.Stream(w, r, strconv.FormatInt(found.ID, 10))
}

func (rooms Rooms) listRefinementDesigns(ctx context.Context, call apigen.ListRefinementDesignsCall) (none apigen.ListRefinementDesignsAnswer, _ error) {
	found, err := rooms.reach(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	list, err := rooms.designs(ctx, found)
	if err != nil {
		return none, err
	}
	return apigen.ListRefinementDesigns200(apigen.ListResponse1{Designs: list}), nil
}

func (rooms Rooms) addRefinementDesign(ctx context.Context, call apigen.AddRefinementDesignCall) (none apigen.AddRefinementDesignAnswer, _ error) {
	found, right, err := rooms.designRoom(ctx, call.ID())
	if err != nil {
		return none, err
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := rooms.addDesign(ctx, right, found, req, createdBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	return apigen.AddRefinementDesign201(out), nil
}

func (rooms Rooms) getRefinementDesign(ctx context.Context, call apigen.GetRefinementDesignCall) (none apigen.GetRefinementDesignAnswer, _ error) {
	found, err := rooms.reach(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	row, err := rooms.design(ctx, found, call.DesignID())
	if err != nil {
		return none, err
	}
	return apigen.GetRefinementDesign200(designOf(row, true, false)), nil
}

func (rooms Rooms) updateRefinementDesign(ctx context.Context, call apigen.UpdateRefinementDesignCall) (none apigen.UpdateRefinementDesignAnswer, _ error) {
	found, right, err := rooms.designRoom(ctx, call.ID())
	if err != nil {
		return none, err
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := rooms.updateDesign(ctx, right, found, call.DesignID(), req)
	var stale staleWrite
	if errors.As(err, &stale) {
		return apigen.UpdateRefinementDesign409(apigen.StaleDesign{Message: stale.msg, Current: stale.current}), nil
	}
	if err != nil {
		return none, err
	}
	return apigen.UpdateRefinementDesign200(out), nil
}

func (rooms Rooms) deleteRefinementDesign(ctx context.Context, call apigen.DeleteRefinementDesignCall) (none apigen.DeleteRefinementDesignAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if err := rooms.deleteDesign(ctx, found, call.DesignID()); err != nil {
		return none, err
	}
	return apigen.DeleteRefinementDesign204(), nil
}

func (rooms Rooms) getRefinementPromptDraft(ctx context.Context, call apigen.GetRefinementPromptDraftCall) (none apigen.GetRefinementPromptDraftAnswer, _ error) {
	found, err := rooms.reach(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	out, err := rooms.draft(ctx, found)
	if err != nil {
		return none, err
	}
	return apigen.GetRefinementPromptDraft200(apigen.DraftResponse{Draft: out}), nil
}

func (rooms Rooms) saveRefinementPromptDraft(ctx context.Context, call apigen.SaveRefinementPromptDraftCall) (none apigen.SaveRefinementPromptDraftAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := rooms.saveDraft(ctx, found, req)
	if err != nil {
		return none, err
	}
	return apigen.SaveRefinementPromptDraft200(apigen.DraftResponse{Draft: out}), nil
}

func (rooms Rooms) deleteRefinementPromptDraft(ctx context.Context, call apigen.DeleteRefinementPromptDraftCall) (none apigen.DeleteRefinementPromptDraftAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if err := rooms.deleteDraft(ctx, found); err != nil {
		return none, err
	}
	return apigen.DeleteRefinementPromptDraft204(), nil
}

func (rooms Rooms) listRefinementPromptAttachments(ctx context.Context, call apigen.ListRefinementPromptAttachmentsCall) (none apigen.ListRefinementPromptAttachmentsAnswer, _ error) {
	found, err := rooms.reach(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	list, err := rooms.attachments(ctx, found)
	if err != nil {
		return none, err
	}
	return apigen.ListRefinementPromptAttachments200(apigen.ListResponse2{Attachments: list}), nil
}

func (rooms Rooms) addRefinementPromptAttachment(ctx context.Context, call apigen.AddRefinementPromptAttachmentCall) (none apigen.AddRefinementPromptAttachmentAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := rooms.addAttachment(ctx, found, req)
	if err != nil {
		return none, err
	}
	return apigen.AddRefinementPromptAttachment201(out), nil
}

func (rooms Rooms) replaceRefinementPromptAttachment(ctx context.Context, call apigen.ReplaceRefinementPromptAttachmentCall) (none apigen.ReplaceRefinementPromptAttachmentAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := rooms.replaceAttachment(ctx, found, call.AttachmentID(), req)
	if err != nil {
		return none, err
	}
	return apigen.ReplaceRefinementPromptAttachment200(out), nil
}

// GetRefinementPromptAttachmentContent answers GET /projects/api/refinements/{id}/prompt-attachments/{attachmentId}/content.
func (a API) GetRefinementPromptAttachmentContent(w http.ResponseWriter, r *http.Request) {
	found, err := a.reach(r.Context(), caller.From(r.Context()), r.PathValue("id"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	image, err := a.attachment(r.Context(), found, r.PathValue("attachmentId"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", image.MimeType)
	h.Set("Content-Security-Policy", imagetype.SandboxCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image.Bytes)
}

func (rooms Rooms) deleteRefinementPromptAttachment(ctx context.Context, call apigen.DeleteRefinementPromptAttachmentCall) (none apigen.DeleteRefinementPromptAttachmentAnswer, _ error) {
	found, err := rooms.reachWrite(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	if err := rooms.deleteAttachment(ctx, found, call.AttachmentID()); err != nil {
		return none, err
	}
	return apigen.DeleteRefinementPromptAttachment204(), nil
}

// designRoom reaches the room, its item the caller's to change: the designs'
// writes (Java RefinementDesignController.add and update).
func (rooms Rooms) designRoom(ctx context.Context, id string) (Room, access.Right, error) {
	c := caller.From(ctx)
	found, err := rooms.reach(ctx, c, id)
	if err != nil {
		return found, access.Right{}, err
	}
	right, err := access.Items{D: rooms.D}.Allow(ctx, c, found.ProjectID, access.Change(found.EntityID))
	return found, right, err
}

// item is the work item the path names, the caller bound to it and reading in
// its project (Java WorkRefinementController).
func (rooms Rooms) item(ctx context.Context, named string) (store.Entity, error) {
	c := caller.From(ctx)
	e, err := resolve.Entity(ctx, rooms.q(), named)
	if err != nil {
		return e, err
	}
	item, err := rooms.claimed(ctx, c, e.ID)
	if err != nil {
		return e, err
	}
	if err := access.RequireEntity(c, item.ID, item.QualifiedID); err != nil {
		return e, err
	}
	return e, access.RequireRead(c, e.ProjectID)
}

// viewed is view where the document lets a room be null.
func (rooms Rooms) viewed(ctx context.Context, room Room) *Dto {
	dto := rooms.view(ctx, room)
	return &dto
}

// settled is the technical process of a room whose session was asked for: the
// session runs beside the platform's front desk, so it is a settled one.
func settled() string { return ids.New().String() }

// createdBy is the caller's name, "unknown" without one (Java
// RefinementDesignController.createdBy).
func createdBy(c caller.Caller) string {
	if n := c.Name(); n != "" {
		return n
	}
	return "unknown"
}
