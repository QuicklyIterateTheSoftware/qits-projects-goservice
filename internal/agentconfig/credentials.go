package agentconfig

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// maxCredential is the longest credential value, in Java characters (Java
// AgentMcpCredentialStore.MAX_VALUE).
const maxCredential = 16 * 1024

// Credential is a credential as every answer shows it: its key, never its
// value (Java AgentMcpCredentialDto).
type Credential struct {
	Key       string  `json:"key"`
	UpdatedAt string  `json:"updatedAt"`
	UpdatedBy *string `json:"updatedBy"`
}

// Credentials are the credentials that are set, in key order.
func (s Service) Credentials(ctx context.Context) ([]Credential, error) {
	rows, err := s.q().ListCredentialInfos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Credential, len(rows))
	for i, r := range rows {
		out[i] = Credential{Key: r.CredentialKey, UpdatedAt: events.Instant(r.UpdatedAt), UpdatedBy: r.UpdatedBy}
	}
	return out, nil
}

// SetCredential sets a credential's value. The answer names the key alone.
func (s Service) SetCredential(ctx context.Context, key string, value *string, by *string) (Credential, error) {
	k, err := requireCredentialKey(&key)
	if err != nil {
		return Credential{}, err
	}
	if wording.Blank(value) {
		return Credential{}, badRequest("A credential value is required. To remove `" + k + "`, delete it instead.")
	}
	if javaLength(*value) > maxCredential {
		return Credential{}, badRequest(fmt.Sprintf("The credential value is longer than %d characters", maxCredential))
	}
	now := s.D.Clock()
	if err := s.q().UpsertCredential(ctx, store.UpsertCredentialParams{CredentialKey: k, Value: *value, UpdatedAt: now,
		UpdatedBy: by}); err != nil {
		return Credential{}, err
	}
	return Credential{Key: k, UpdatedAt: events.Instant(now), UpdatedBy: by}, nil
}

// DeleteCredential removes a credential; a 404 when none is set.
func (s Service) DeleteCredential(ctx context.Context, key string) error {
	k, err := requireCredentialKey(&key)
	if err != nil {
		return err
	}
	n, err := s.q().DeleteCredential(ctx, k)
	if err == nil && n == 0 {
		return notFound("No MCP credential: " + k)
	}
	return err
}

// credentialValue is the value set under key; false when none is set or it
// is blank. Only the document and the catalog's check that a reference
// resolves read it.
func credentialValue(ctx context.Context, q *store.Queries, key string) (string, bool, error) {
	if wording.Strip(key) == "" {
		return "", false, nil
	}
	v, err := q.GetCredentialValue(ctx, wording.Trim(key))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, wording.Strip(v) != "", nil
}

// credentialExists is whether a non-blank value is set under key (Java
// McpCredentials.exists). The readout asks this and nothing more, so the
// value stays inside this function.
func credentialExists(ctx context.Context, q *store.Queries, key string) (bool, error) {
	_, set, err := credentialValue(ctx, q, key)
	return set, err
}
