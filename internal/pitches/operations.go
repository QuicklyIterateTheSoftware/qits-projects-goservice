package pitches

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// ListPitches answers GET /projects/api/pitches.
func (a API) ListPitches(ctx context.Context, call apigen.ListPitchesCall) (apigen.ListPitchesAnswer, error) {
	return app.Refusals[apigen.ListPitchesAnswer]{400: apigen.ListPitches400, 403: apigen.ListPitches403, 404: apigen.ListPitches404, 409: apigen.ListPitches409}.Of(a.listPitches(ctx, call))
}

// GetPitch answers GET /projects/api/pitches/{id}.
func (a API) GetPitch(ctx context.Context, call apigen.GetPitchCall) (apigen.GetPitchAnswer, error) {
	return app.Refusals[apigen.GetPitchAnswer]{403: apigen.GetPitch403, 404: apigen.GetPitch404}.Of(a.getPitch(ctx, call))
}

// GetPitchVersion answers GET /projects/api/pitches/{id}/versions/{number}.
func (a API) GetPitchVersion(ctx context.Context, call apigen.GetPitchVersionCall) (apigen.GetPitchVersionAnswer, error) {
	return app.Refusals[apigen.GetPitchVersionAnswer]{400: apigen.GetPitchVersion400, 403: apigen.GetPitchVersion403, 404: apigen.GetPitchVersion404}.Of(a.getPitchVersion(ctx, call))
}

// CreatePitch answers POST /projects/api/pitches.
func (a API) CreatePitch(ctx context.Context, call apigen.CreatePitchCall) (apigen.CreatePitchAnswer, error) {
	return app.Refusals[apigen.CreatePitchAnswer]{400: apigen.CreatePitch400, 403: apigen.CreatePitch403, 404: apigen.CreatePitch404, 409: apigen.CreatePitch409, 413: apigen.CreatePitch413}.Of(a.createPitch(ctx, call))
}

// AddPitchVersion answers POST /projects/api/pitches/{id}/versions.
func (a API) AddPitchVersion(ctx context.Context, call apigen.AddPitchVersionCall) (apigen.AddPitchVersionAnswer, error) {
	return app.Refusals[apigen.AddPitchVersionAnswer]{400: apigen.AddPitchVersion400, 403: apigen.AddPitchVersion403, 404: apigen.AddPitchVersion404, 409: apigen.AddPitchVersion409, 413: apigen.AddPitchVersion413}.Of(a.addPitchVersion(ctx, call))
}

// ArchivePitch answers POST /projects/api/pitches/{id}/archive.
func (a API) ArchivePitch(ctx context.Context, call apigen.ArchivePitchCall) (apigen.ArchivePitchAnswer, error) {
	return app.Refusals[apigen.ArchivePitchAnswer]{403: apigen.ArchivePitch403, 404: apigen.ArchivePitch404}.Of(a.archivePitch(ctx, call))
}
