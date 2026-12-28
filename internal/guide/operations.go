package guide

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// Service renders the guide.
type Service struct{ D *app.Deps }

// GetDevelopmentGuide answers GET /projects/api/guide.
func (a API) GetDevelopmentGuide(ctx context.Context, call apigen.GetDevelopmentGuideCall) (apigen.GetDevelopmentGuideAnswer, error) {
	return app.Refusals[apigen.GetDevelopmentGuideAnswer]{400: apigen.GetDevelopmentGuide400,
		503: apigen.GetDevelopmentGuide503}.Of(a.getDevelopmentGuide(ctx, call))
}

// ListDevelopmentGuideVariants answers GET /projects/api/guide/variants.
func (a API) ListDevelopmentGuideVariants(ctx context.Context, call apigen.ListDevelopmentGuideVariantsCall) (apigen.ListDevelopmentGuideVariantsAnswer, error) {
	return app.Refusals[apigen.ListDevelopmentGuideVariantsAnswer]{}.Of(a.listDevelopmentGuideVariants(ctx, call))
}
