package images

import (
	"context"
	"net/http"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// AddImage answers POST /projects/api/projects/{projectId}/images.
func (a API) AddImage(ctx context.Context, call apigen.AddImageCall) (apigen.AddImageAnswer, error) {
	return app.Refusals[apigen.AddImageAnswer]{400: apigen.AddImage400, 403: apigen.AddImage403, 404: apigen.AddImage404,
		409: apigen.AddImage409, 413: apigen.AddImage413}.Of(a.addImage(ctx, call))
}

// GetImage answers GET /projects/api/images/{id}.
func (a API) GetImage(ctx context.Context, call apigen.GetImageCall) (apigen.GetImageAnswer, error) {
	return app.Refusals[apigen.GetImageAnswer]{404: apigen.GetImage404}.Of(a.getImage(ctx, call))
}

// DeleteImage answers DELETE /projects/api/images/{id}.
func (a API) DeleteImage(ctx context.Context, call apigen.DeleteImageCall) (apigen.DeleteImageAnswer, error) {
	return app.Refusals[apigen.DeleteImageAnswer]{403: apigen.DeleteImage403, 404: apigen.DeleteImage404}.Of(a.deleteImage(ctx, call))
}

// GetImageContent answers GET /projects/api/images/{id}/content.
func (a API) GetImageContent(w http.ResponseWriter, r *http.Request) {
	img, err := a.content(r.Context(), r.PathValue("id"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	serve(w, img)
}

func (s Service) addImage(ctx context.Context, call apigen.AddImageCall) (none apigen.AddImageAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.add(ctx, call.ProjectID(), req)
	if err != nil {
		return none, err
	}
	return apigen.AddImage201(out), nil
}

func (s Service) getImage(ctx context.Context, call apigen.GetImageCall) (none apigen.GetImageAnswer, _ error) {
	out, err := s.get(ctx, call.ID())
	if err != nil {
		return none, err
	}
	return apigen.GetImage200(out), nil
}

func (s Service) deleteImage(ctx context.Context, call apigen.DeleteImageCall) (none apigen.DeleteImageAnswer, _ error) {
	if err := s.delete(ctx, call.ID()); err != nil {
		return none, err
	}
	return apigen.DeleteImage204(), nil
}
