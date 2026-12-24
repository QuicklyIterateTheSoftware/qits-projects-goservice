package agentconfig

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// documentVersion is the document's shape version (Java
// AgentConfigurationDocumentDto.CURRENT_VERSION).
const documentVersion = 2

// The shapes of the API, as docs/openapi.yml has them.
type (
	ResolvedServer  = apigen.AgentResolvedMcpServerDto
	ReadoutServer   = apigen.AgentMcpServerReadoutDto
	ReadoutSurface  = apigen.AgentSurfaceReadoutDto
	Readout         = apigen.AgentConfigurationReadoutDto
	DocumentSurface = apigen.AgentSurfaceDocumentDto
	Document        = apigen.AgentConfigurationDocumentDto
)

// Document is every surface in listing order, each with its attached
// servers and their credential values. A server whose credential is not set is
// left out (resolve).
func (s Service) Document(ctx context.Context) (Document, error) {
	list, err := s.Surfaces(ctx)
	if err != nil {
		return Document{}, err
	}
	q := s.q()
	out := Document{Version: documentVersion, GeneratedAt: events.Instant(s.D.Clock()), Surfaces: make([]DocumentSurface, 0, len(list))}
	for _, c := range list {
		servers, err := s.resolve(ctx, q, c.Surface)
		if err != nil {
			return Document{}, err
		}
		out.Surfaces = append(out.Surfaces, DocumentSurface{Configuration: c, ExternalMcpServers: servers})
	}
	return out, nil
}

// Readout is every surface in listing order, each attached server saying
// whether its credential is set (Java readout, qits-3435). No value is read
// and a missing credential reads credentialSet false, which is how an operator
// finds out why the document leaves a server out.
func (s Service) Readout(ctx context.Context) (Readout, error) {
	list, err := s.Surfaces(ctx)
	if err != nil {
		return Readout{}, err
	}
	q := s.q()
	out := Readout{Version: documentVersion, GeneratedAt: events.Instant(s.D.Clock()), Surfaces: make([]ReadoutSurface, 0, len(list))}
	for _, c := range list {
		entries, err := s.attachedTo(ctx, q, c.Surface)
		if err != nil {
			return Readout{}, err
		}
		servers := make([]ReadoutServer, 0, len(entries))
		for _, e := range entries {
			set := false
			if e.CredentialKey != "" {
				if set, err = credentialExists(ctx, q, e.CredentialKey); err != nil {
					return Readout{}, err
				}
			}
			servers = append(servers, ReadoutServer{Key: e.Key, URL: e.URL, HeaderName: e.HeaderName, CredentialSet: set, AllowedTools: e.AllowedTools})
		}
		out.Surfaces = append(out.Surfaces, ReadoutSurface{Configuration: c, ExternalMcpServers: servers})
	}
	return out, nil
}

// DocumentForSpec is Document as qits-workspaces asks for it (Java
// documentForContainerSpec): generatedAt is the newest surface revision
// outside the guide's keys, "" with none, so the spec's hash moves only
// when a surface does.
func (s Service) DocumentForSpec(ctx context.Context) (Document, error) {
	doc, err := s.Document(ctx)
	if err != nil {
		return Document{}, err
	}
	doc.GeneratedAt = ""
	at, err := s.q().LatestSurfaceChange(ctx)
	switch {
	case err == nil:
		doc.GeneratedAt = events.Instant(at)
	case !errors.Is(err, pgx.ErrNoRows):
		return Document{}, err
	}
	return doc, nil
}

// resolve is a surface's attached entries with their credentials read. An
// entry whose credential is not set is left out and logged: it would 401 on the
// agent's first call, and the rest of the document still serves (qits-5154).
func (s Service) resolve(ctx context.Context, q *store.Queries, surface string) ([]ResolvedServer, error) {
	entries, err := s.attachedTo(ctx, q, surface)
	if err != nil {
		return nil, err
	}
	out := make([]ResolvedServer, 0, len(entries))
	for _, e := range entries {
		value := ""
		if e.CredentialKey != "" {
			v, set, err := credentialValue(ctx, q, e.CredentialKey)
			if err != nil {
				return nil, err
			}
			if !set {
				s.log().Warn("an MCP server is left out of the agent configuration: its credential is not set",
					"server", e.Key, "surface", surface, "credential", e.CredentialKey)
				continue
			}
			value = v
		}
		out = append(out, ResolvedServer{Key: e.Key, URL: e.URL, HeaderName: e.HeaderName, HeaderValue: value, AllowedTools: e.AllowedTools})
	}
	return out, nil
}
