package work

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

func (s Service) listWorkDossier(ctx context.Context, call apigen.ListWorkDossierCall) (none apigen.ListWorkDossierAnswer, _ error) {
	owner, err := s.owned(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	includeBody := true
	if v, err := call.IncludeBody(); err == nil && v != nil {
		includeBody = *v
	}
	pages, err := s.pages(ctx, owner, includeBody)
	if err != nil {
		return none, err
	}
	return apigen.ListWorkDossier200(apigen.WorkDossier{Pages: pages}), nil
}

func (s Service) createWorkDossierPage(ctx context.Context, call apigen.CreateWorkDossierPageCall) (none apigen.CreateWorkDossierPageAnswer, _ error) {
	body, err := readFields(call.Body)
	if err != nil {
		return none, err
	}
	title := body["title"]
	if title == nil || strings.TrimSpace(*title) == "" {
		return apigen.CreateWorkDossierPage400(violation{field: "create.request.title", message: "must not be blank"}.report()), nil
	}
	c := caller.From(ctx)
	owner, right, err := s.writable(ctx, c, call.QualifiedID())
	if err != nil {
		return none, err
	}
	p, err := s.createPage(ctx, right, owner, *title, body["body"], changedBy(c))
	if err != nil {
		return none, err
	}
	return apigen.CreateWorkDossierPage201(pageOf(p)), nil
}

func (s Service) getWorkDossierPage(ctx context.Context, call apigen.GetWorkDossierPageCall) (none apigen.GetWorkDossierPageAnswer, _ error) {
	owner, err := s.owned(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	p, err := page(ctx, s.q(), owner, call.Page())
	if err != nil {
		return none, err
	}
	return apigen.GetWorkDossierPage200(pageOf(p)), nil
}

func (s Service) putWorkDossierPage(ctx context.Context, call apigen.PutWorkDossierPageCall) (none apigen.PutWorkDossierPageAnswer, _ error) {
	c := caller.From(ctx)
	owner, right, err := s.writable(ctx, c, call.QualifiedID())
	if err != nil {
		return none, err
	}
	body, err := readFields(call.Body)
	if err != nil {
		return none, err
	}
	var version *int64
	if v := body["version"]; v != nil {
		n, err := strconv.ParseInt(*v, 10, 64)
		if err != nil {
			return none, badRequest("version must be a whole number")
		}
		version = &n
	}
	p, err := s.updatePage(ctx, right, owner, call.Page(), body["title"], body["body"], version, changedBy(c))
	var stale staleWrite
	if errors.As(err, &stale) {
		return apigen.PutWorkDossierPage409(apigen.StalePage{Message: stale.msg, Current: &stale.current}), nil
	}
	if err != nil {
		return none, err
	}
	return apigen.PutWorkDossierPage200(pageOf(p)), nil
}

func (s Service) moveWorkDossierPage(ctx context.Context, call apigen.MoveWorkDossierPageCall) (none apigen.MoveWorkDossierPageAnswer, _ error) {
	c := caller.From(ctx)
	owner, right, err := s.writable(ctx, c, call.QualifiedID())
	if err != nil {
		return none, err
	}
	body, err := readFields(call.Body)
	if err != nil {
		return none, err
	}
	var position int64
	if v := body["position"]; v != nil {
		if position, err = strconv.ParseInt(*v, 10, 32); err != nil {
			return none, badRequest("position must be a whole number")
		}
	}
	p, err := s.movePage(ctx, right, owner, call.Page(), position, changedBy(c))
	if err != nil {
		return none, err
	}
	return apigen.MoveWorkDossierPage200(pageOf(p)), nil
}

func (s Service) deleteWorkDossierPage(ctx context.Context, call apigen.DeleteWorkDossierPageCall) (none apigen.DeleteWorkDossierPageAnswer, _ error) {
	c := caller.From(ctx)
	owner, right, err := s.writable(ctx, c, call.QualifiedID())
	if err != nil {
		return none, err
	}
	err = s.deletePage(ctx, right, owner, call.Page(), changedBy(c))
	if err != nil {
		return none, err
	}
	return apigen.DeleteWorkDossierPage200(apigen.WorkDossierPageDeleted{Success: true}), nil
}

func (s Service) inlineWorkDossierAsset(ctx context.Context, call apigen.InlineWorkDossierAssetCall) (none apigen.InlineWorkDossierAssetAnswer, _ error) {
	body, err := readFields(call.Body)
	if err != nil {
		return none, err
	}
	for _, field := range []string{"sourceId", "kind"} {
		if v := body[field]; v == nil || strings.TrimSpace(*v) == "" {
			return apigen.InlineWorkDossierAsset400(violation{field: "inline.request." + field, message: "must not be blank"}.report()), nil
		}
	}
	owner, err := s.owned(ctx, call.QualifiedID())
	var right access.Right
	if err == nil {
		right, err = s.items().Allow(ctx, caller.From(ctx), owner.ProjectID, access.Change(owner.ID))
	}
	if err != nil {
		return none, err
	}
	out, err := s.inline(ctx, right, owner, *body["sourceId"], *body["kind"])
	if err != nil {
		return none, err
	}
	return apigen.InlineWorkDossierAsset200(out), nil
}

func (s Service) listWorkDossierAssets(ctx context.Context, call apigen.ListWorkDossierAssetsCall) (none apigen.ListWorkDossierAssetsAnswer, _ error) {
	owner, err := s.owned(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	list, err := s.assets(ctx, owner)
	if err != nil {
		return none, err
	}
	return apigen.ListWorkDossierAssets200(apigen.WorkDossierAssetList{Assets: list}), nil
}

// GetWorkDossierAssetContent answers GET /projects/api/work/{qualifiedId}/dossier-assets/{assetId}/content.
func (a API) GetWorkDossierAssetContent(w http.ResponseWriter, r *http.Request) {
	owner, err := a.owned(r.Context(), r.PathValue("qualifiedId"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	figure, err := a.asset(r.Context(), owner, r.PathValue("assetId"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	serveAttachment(w, figure)
}

// invalid is a refusal in words where the document has a report too.
func invalid[A any](answer func(apigen.InvalidBody) A) func(apigen.Refusal) A {
	return func(r apigen.Refusal) A { return answer(apigen.InvalidBody{Message: r.Message}) }
}

// conflicts is a refusal in words where the document has the page as it stands.
func conflicts[A any](answer func(apigen.StalePage) A) func(apigen.Refusal) A {
	return func(r apigen.Refusal) A { return answer(apigen.StalePage{Message: r.Message}) }
}

// readFields reads a body Jackson binds to a record (ojson.Fields): an
// absent body has no members.
func readFields(read func(limit int64) (json.RawMessage, error)) (map[string]*string, error) {
	raw, err := app.RawBody(read)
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
