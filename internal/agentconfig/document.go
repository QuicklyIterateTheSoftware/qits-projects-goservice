package agentconfig

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// documentVersion is the document's shape version (Java
// AgentConfigurationDocumentDto.CURRENT_VERSION).
const documentVersion = 2

// ResolvedServer is an attached catalog entry with its credential read:
// headerValue is the secret itself (Java AgentResolvedMcpServerDto).
type ResolvedServer struct {
	Key          string   `json:"key"`
	URL          string   `json:"url"`
	HeaderName   string   `json:"headerName"`
	HeaderValue  string   `json:"headerValue"`
	AllowedTools []string `json:"allowedTools"`
}

// DocumentSurface is one surface of the document.
type DocumentSurface struct {
	Configuration      Configuration    `json:"configuration"`
	ExternalMcpServers []ResolvedServer `json:"externalMcpServers"`
}

// Document is what a container is created with: every surface, resolved,
// credentials included (Java AgentConfigurationDocumentDto).
type Document struct {
	Version     int               `json:"version"`
	GeneratedAt string            `json:"generatedAt"`
	Surfaces    []DocumentSurface `json:"surfaces"`
}

// Document is every surface in listing order, each with its attached
// servers and their credential values. A credential that is not set fails
// the whole document with a 500 naming the key, never a value: a server
// without its credential would 401 on the agent's first call.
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

// DocumentForSpec is Document as a desk's container spec carries it (Java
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

// resolve is a surface's attached entries with their credentials read.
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
				return nil, app.Errorf(http.StatusInternalServerError, "Could not resolve the credential for MCP server `%s` on surface"+
					" `%s`: credential `%s` is not set. The document is not built: a server attached with no credential would"+
					" render as an unauthenticated server and 401 on the agent's first tool call. Set it with `qits agent-mcp"+
					" credentials set --key %s`.", e.Key, surface, e.CredentialKey, e.CredentialKey)
			}
			value = v
		}
		out = append(out, ResolvedServer{Key: e.Key, URL: e.URL, HeaderName: e.HeaderName, HeaderValue: value, AllowedTools: e.AllowedTools})
	}
	return out, nil
}
