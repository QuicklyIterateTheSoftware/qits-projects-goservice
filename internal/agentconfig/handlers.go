package agentconfig

import (
	"context"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

const prefix = "/projects/api"

func (s Service) listAgentSurfaces(ctx context.Context, call apigen.ListAgentSurfacesCall) (none apigen.ListAgentSurfacesAnswer, _ error) {
	list, err := s.Surfaces(ctx)
	if err != nil {
		return none, err
	}
	return apigen.ListAgentSurfaces200(apigen.SurfaceListResponse{Surfaces: list, BuiltInServers: agentdefaults.BuiltInServers()}), nil
}

func (s Service) getAgentSurface(ctx context.Context, call apigen.GetAgentSurfaceCall) (none apigen.GetAgentSurfaceAnswer, _ error) {
	c, err := s.Surface(ctx, call.Surface())
	if err != nil {
		return none, err
	}
	return apigen.GetAgentSurface200(c), nil
}

func (s Service) updateAgentSurface(ctx context.Context, call apigen.UpdateAgentSurfaceCall) (none apigen.UpdateAgentSurfaceAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	c := caller.From(ctx)
	key := call.Surface()
	if err := deskAdminMayEdit(c, key); err != nil {
		return none, err
	}
	wanted, err := s.Validated(ctx, key, req)
	if err != nil {
		return none, err
	}
	saved, err := s.Save(ctx, key, wanted, changedBy(c))
	if err != nil {
		return none, err
	}
	return apigen.UpdateAgentSurface200(saved), nil
}

func (s Service) listAgentSurfaceRevisions(ctx context.Context, call apigen.ListAgentSurfaceRevisionsCall) (none apigen.ListAgentSurfaceRevisionsAnswer, _ error) {
	list, err := s.History(ctx, call.Surface())
	if err != nil {
		return none, err
	}
	return apigen.ListAgentSurfaceRevisions200(apigen.RevisionListResponse{Revisions: list}), nil
}

func (s Service) listAgentMcpCatalog(ctx context.Context, call apigen.ListAgentMcpCatalogCall) (none apigen.ListAgentMcpCatalogAnswer, _ error) {
	list, err := s.Catalog(ctx)
	if err != nil {
		return none, err
	}
	return apigen.ListAgentMcpCatalog200(apigen.CatalogListResponse{Entries: list, ReservedKeys: agentdefaults.ReservedServerKeys()}), nil
}

func (s Service) getAgentMcpCatalogEntry(ctx context.Context, call apigen.GetAgentMcpCatalogEntryCall) (none apigen.GetAgentMcpCatalogEntryAnswer, _ error) {
	e, err := s.Entry(ctx, call.Key())
	if err != nil {
		return none, err
	}
	return apigen.GetAgentMcpCatalogEntry200(e), nil
}

func (s Service) saveAgentMcpCatalogEntry(ctx context.Context, call apigen.SaveAgentMcpCatalogEntryCall) (none apigen.SaveAgentMcpCatalogEntryAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	e, err := s.SaveEntry(ctx, call.Key(), req, changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	return apigen.SaveAgentMcpCatalogEntry200(e), nil
}

func (s Service) deleteAgentMcpCatalogEntry(ctx context.Context, call apigen.DeleteAgentMcpCatalogEntryCall) (none apigen.DeleteAgentMcpCatalogEntryAnswer, _ error) {
	if err := s.DeleteEntry(ctx, call.Key()); err != nil {
		return none, err
	}
	return apigen.DeleteAgentMcpCatalogEntry204(), nil
}

func (s Service) listAgentMcpCredentials(ctx context.Context, call apigen.ListAgentMcpCredentialsCall) (none apigen.ListAgentMcpCredentialsAnswer, _ error) {
	list, err := s.Credentials(ctx)
	if err != nil {
		return none, err
	}
	return apigen.ListAgentMcpCredentials200(apigen.CredentialListResponse{Credentials: list}), nil
}

func (s Service) setAgentMcpCredential(ctx context.Context, call apigen.SetAgentMcpCredentialCall) (none apigen.SetAgentMcpCredentialAnswer, _ error) {
	// The refusal quotes nothing of the body: a decoder's message may carry a character of the secret.
	body, err := app.BodyOr(call.Body, "The request body is not a JSON object with a string value.")
	if err != nil {
		return none, err
	}
	c, err := s.SetCredential(ctx, call.Key(), &body.Value, changedBy(caller.From(ctx)))
	if err != nil {
		return none, err
	}
	return apigen.SetAgentMcpCredential200(c), nil
}

func (s Service) deleteAgentMcpCredential(ctx context.Context, call apigen.DeleteAgentMcpCredentialCall) (none apigen.DeleteAgentMcpCredentialAnswer, _ error) {
	if err := s.DeleteCredential(ctx, call.Key()); err != nil {
		return none, err
	}
	return apigen.DeleteAgentMcpCredential204(), nil
}

func (s Service) getAgentCapabilities(ctx context.Context, call apigen.GetAgentCapabilitiesCall) (none apigen.GetAgentCapabilitiesAnswer, _ error) {
	list, err := s.Capabilities(ctx)
	if err != nil {
		return none, err
	}
	return apigen.GetAgentCapabilities200(apigen.AgentCapabilityCatalogueDto{Harnesses: list}), nil
}

func (s Service) reportAgentCapabilities(ctx context.Context, call apigen.ReportAgentCapabilitiesCall) (none apigen.ReportAgentCapabilitiesAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	n, err := s.Record(ctx, req)
	if err != nil {
		return none, err
	}
	return apigen.ReportAgentCapabilities200(apigen.CapabilityReportResponse{Recorded: int32(n)}), nil
}

func (s Service) getAgentConfiguration(ctx context.Context, call apigen.GetAgentConfigurationCall) (none apigen.GetAgentConfigurationAnswer, _ error) {
	doc, err := s.Readout(ctx)
	if err != nil {
		return none, err
	}
	return apigen.GetAgentConfiguration200(doc), nil
}

func (s Service) getAgentConfigurationDocument(ctx context.Context, call apigen.GetAgentConfigurationDocumentCall) (none apigen.GetAgentConfigurationDocumentAnswer, _ error) {
	doc, err := s.DocumentForSpec(ctx)
	if err != nil {
		return none, err
	}
	return apigen.GetAgentConfigurationDocument200(doc), nil
}

// deskAdminMayEdit: the delivery desk (qits:desk-admin without a wider
// role, caller.IsDeskAdmin) never edits its own brief, project.delivery, nor
// the development guide, which is part of every brief (Java
// AgentSurfaceConfigurationController.update). A token holding qits:admin,
// qits:admin-agent or qits:system beside it is judged by the wider role
// (qits-3436). The key is compared trimmed and in any case.
func deskAdminMayEdit(c caller.Caller, key string) error {
	if !c.IsDeskAdmin() {
		return nil
	}
	k := strings.ToLower(wording.Trim(key))
	if k == agentdefaults.ProjectDelivery {
		return app.Errorf(http.StatusForbidden, "The delivery desk never edits its own brief: project.delivery is a person's.")
	}
	if agentdefaults.IsGuideKey(k) {
		return app.Errorf(http.StatusForbidden, "The delivery desk never edits the development guide: it is part of its brief.")
	}
	return nil
}
