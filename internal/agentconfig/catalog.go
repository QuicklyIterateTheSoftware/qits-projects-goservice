package agentconfig

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// CatalogEntry is an external MCP server of the catalog. It carries the key
// of its credential, never the value.
type CatalogEntry = agentdefaults.CatalogEntry

func toEntry(row store.AgentMcpCatalogEntry, attachedBy []string) CatalogEntry {
	return CatalogEntry{Key: row.CatalogKey, DisplayName: row.DisplayName, URL: row.Url, HeaderName: row.HeaderName,
		CredentialKey: row.CredentialKey, AllowedTools: decodeLines(row.AllowedTools), AttachedBy: attachedBy}
}

// attachedTo are the catalog entries a surface attaches, in order, each
// without its attachedBy. An attachment whose entry is gone (a hand edit or
// a restore) is skipped with a warning rather than failing the read.
func (s Service) attachedTo(ctx context.Context, q *store.Queries, surface string) ([]CatalogEntry, error) {
	attachments, err := q.ListSurfaceExternalAttachments(ctx, surface)
	if err != nil {
		return nil, err
	}
	out := []CatalogEntry{}
	for _, a := range attachments {
		row, err := q.GetCatalogEntry(ctx, a.CatalogKey)
		if errors.Is(err, pgx.ErrNoRows) {
			s.log().Warn("a surface attaches an MCP catalog entry that no longer exists; ignoring it",
				"surface", a.SurfaceKey, "entry", a.CatalogKey)
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, toEntry(row, []string{}))
	}
	return out, nil
}

// knownKeys are the catalog's keys, in order.
func (s Service) knownKeys(ctx context.Context, q *store.Queries) ([]string, error) {
	rows, err := q.ListCatalogEntries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.CatalogKey
	}
	return out, nil
}

// surfacesAttaching are the surfaces that attach an entry, each once.
func surfacesAttaching(ctx context.Context, q *store.Queries, key string) ([]string, error) {
	rows, err := q.ListCatalogKeyAttachments(ctx, key)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range rows {
		if !slices.Contains(out, r.SurfaceKey) {
			out = append(out, r.SurfaceKey)
		}
	}
	return out, nil
}

// entry is one catalog entry with the surfaces attaching it; a 404 when
// there is none.
func (s Service) entry(ctx context.Context, q *store.Queries, key string) (CatalogEntry, error) {
	row, err := q.GetCatalogEntry(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return CatalogEntry{}, notFound("No MCP catalog entry: " + key)
	}
	if err != nil {
		return CatalogEntry{}, err
	}
	attached, err := surfacesAttaching(ctx, q, key)
	if err != nil {
		return CatalogEntry{}, err
	}
	return toEntry(row, attached), nil
}
