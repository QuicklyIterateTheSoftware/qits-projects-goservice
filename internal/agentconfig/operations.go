package agentconfig

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// API is the operations of docs/openapi.yml this package serves, each with the refusals it may
// answer.
type API struct{ Service }

// ListAgentSurfaces answers GET /projects/api/agent-surfaces.
func (a API) ListAgentSurfaces(ctx context.Context, call apigen.ListAgentSurfacesCall) (apigen.ListAgentSurfacesAnswer, error) {
	return app.Refusals[apigen.ListAgentSurfacesAnswer]{}.Of(a.listAgentSurfaces(ctx, call))
}

// GetAgentSurface answers GET /projects/api/agent-surfaces/{surface}.
func (a API) GetAgentSurface(ctx context.Context, call apigen.GetAgentSurfaceCall) (apigen.GetAgentSurfaceAnswer, error) {
	return app.Refusals[apigen.GetAgentSurfaceAnswer]{400: apigen.GetAgentSurface400}.Of(a.getAgentSurface(ctx, call))
}

// UpdateAgentSurface answers PUT /projects/api/agent-surfaces/{surface}.
func (a API) UpdateAgentSurface(ctx context.Context, call apigen.UpdateAgentSurfaceCall) (apigen.UpdateAgentSurfaceAnswer, error) {
	return app.Refusals[apigen.UpdateAgentSurfaceAnswer]{400: apigen.UpdateAgentSurface400, 403: apigen.UpdateAgentSurface403, 413: apigen.UpdateAgentSurface413}.Of(a.updateAgentSurface(ctx, call))
}

// ListAgentSurfaceRevisions answers GET /projects/api/agent-surfaces/{surface}/revisions.
func (a API) ListAgentSurfaceRevisions(ctx context.Context, call apigen.ListAgentSurfaceRevisionsCall) (apigen.ListAgentSurfaceRevisionsAnswer, error) {
	return app.Refusals[apigen.ListAgentSurfaceRevisionsAnswer]{400: apigen.ListAgentSurfaceRevisions400}.Of(a.listAgentSurfaceRevisions(ctx, call))
}

// ListAgentMcpCatalog answers GET /projects/api/agent-mcp-catalog.
func (a API) ListAgentMcpCatalog(ctx context.Context, call apigen.ListAgentMcpCatalogCall) (apigen.ListAgentMcpCatalogAnswer, error) {
	return app.Refusals[apigen.ListAgentMcpCatalogAnswer]{}.Of(a.listAgentMcpCatalog(ctx, call))
}

// GetAgentMcpCatalogEntry answers GET /projects/api/agent-mcp-catalog/{key}.
func (a API) GetAgentMcpCatalogEntry(ctx context.Context, call apigen.GetAgentMcpCatalogEntryCall) (apigen.GetAgentMcpCatalogEntryAnswer, error) {
	return app.Refusals[apigen.GetAgentMcpCatalogEntryAnswer]{400: apigen.GetAgentMcpCatalogEntry400, 404: apigen.GetAgentMcpCatalogEntry404}.Of(a.getAgentMcpCatalogEntry(ctx, call))
}

// SaveAgentMcpCatalogEntry answers PUT /projects/api/agent-mcp-catalog/{key}.
func (a API) SaveAgentMcpCatalogEntry(ctx context.Context, call apigen.SaveAgentMcpCatalogEntryCall) (apigen.SaveAgentMcpCatalogEntryAnswer, error) {
	return app.Refusals[apigen.SaveAgentMcpCatalogEntryAnswer]{400: apigen.SaveAgentMcpCatalogEntry400, 413: apigen.SaveAgentMcpCatalogEntry413}.Of(a.saveAgentMcpCatalogEntry(ctx, call))
}

// DeleteAgentMcpCatalogEntry answers DELETE /projects/api/agent-mcp-catalog/{key}.
func (a API) DeleteAgentMcpCatalogEntry(ctx context.Context, call apigen.DeleteAgentMcpCatalogEntryCall) (apigen.DeleteAgentMcpCatalogEntryAnswer, error) {
	return app.Refusals[apigen.DeleteAgentMcpCatalogEntryAnswer]{400: apigen.DeleteAgentMcpCatalogEntry400, 404: apigen.DeleteAgentMcpCatalogEntry404}.Of(a.deleteAgentMcpCatalogEntry(ctx, call))
}

// ListAgentMcpCredentials answers GET /projects/api/agent-mcp-catalog/credentials.
func (a API) ListAgentMcpCredentials(ctx context.Context, call apigen.ListAgentMcpCredentialsCall) (apigen.ListAgentMcpCredentialsAnswer, error) {
	return app.Refusals[apigen.ListAgentMcpCredentialsAnswer]{}.Of(a.listAgentMcpCredentials(ctx, call))
}

// SetAgentMcpCredential answers PUT /projects/api/agent-mcp-catalog/credentials/{key}.
func (a API) SetAgentMcpCredential(ctx context.Context, call apigen.SetAgentMcpCredentialCall) (apigen.SetAgentMcpCredentialAnswer, error) {
	return app.Refusals[apigen.SetAgentMcpCredentialAnswer]{400: apigen.SetAgentMcpCredential400, 413: apigen.SetAgentMcpCredential413}.Of(a.setAgentMcpCredential(ctx, call))
}

// DeleteAgentMcpCredential answers DELETE /projects/api/agent-mcp-catalog/credentials/{key}.
func (a API) DeleteAgentMcpCredential(ctx context.Context, call apigen.DeleteAgentMcpCredentialCall) (apigen.DeleteAgentMcpCredentialAnswer, error) {
	return app.Refusals[apigen.DeleteAgentMcpCredentialAnswer]{400: apigen.DeleteAgentMcpCredential400, 404: apigen.DeleteAgentMcpCredential404}.Of(a.deleteAgentMcpCredential(ctx, call))
}

// GetAgentCapabilities answers GET /projects/api/agent-capabilities.
func (a API) GetAgentCapabilities(ctx context.Context, call apigen.GetAgentCapabilitiesCall) (apigen.GetAgentCapabilitiesAnswer, error) {
	return app.Refusals[apigen.GetAgentCapabilitiesAnswer]{}.Of(a.getAgentCapabilities(ctx, call))
}

// ReportAgentCapabilities answers PUT /projects/api/agent-capabilities.
func (a API) ReportAgentCapabilities(ctx context.Context, call apigen.ReportAgentCapabilitiesCall) (apigen.ReportAgentCapabilitiesAnswer, error) {
	return app.Refusals[apigen.ReportAgentCapabilitiesAnswer]{400: apigen.ReportAgentCapabilities400, 413: apigen.ReportAgentCapabilities413}.Of(a.reportAgentCapabilities(ctx, call))
}

// GetAgentConfiguration answers GET /projects/api/agent-configuration.
func (a API) GetAgentConfiguration(ctx context.Context, call apigen.GetAgentConfigurationCall) (apigen.GetAgentConfigurationAnswer, error) {
	return app.Refusals[apigen.GetAgentConfigurationAnswer]{}.Of(a.getAgentConfiguration(ctx, call))
}

// GetAgentConfigurationDocument answers GET /projects/api/agent-configuration/document.
func (a API) GetAgentConfigurationDocument(ctx context.Context, call apigen.GetAgentConfigurationDocumentCall) (apigen.GetAgentConfigurationDocumentAnswer, error) {
	return app.Refusals[apigen.GetAgentConfigurationDocumentAnswer]{500: apigen.GetAgentConfigurationDocument500}.Of(a.getAgentConfigurationDocument(ctx, call))
}
