package agentconfig

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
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
