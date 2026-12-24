package desk

import (
	"context"
	"slices"
	"time"
)

// TokenMintGrace is how young a token may be before the reconcile revokes it
// (Java FrontDeskTokenReconcile.MINT_GRACE).
const TokenMintGrace = 5 * time.Minute

// TokenReapInterval is how often the keeper reaps tokens (Java
// qits.projects.agent-credentials.reconcile-interval).
const TokenReapInterval = time.Hour

// ReapTokens revokes the desk, delivery, session and named-agent tokens this
// service still has at qits-idp (Java FrontDeskTokenReconcile.reconcile): it
// mints none any more, qits-workspaces mints what its agents run on
// (qits-4856), so what is left is a token no agent uses. A listing that failed
// revokes nothing; a token minted within TokenMintGrace is left alone.
func (s *Service) ReapTokens(ctx context.Context, now time.Time) int {
	tokens := s.D.IdpTokensOf()
	live, ok := tokens.List(ctx)
	if !ok {
		return 0
	}
	reaped := 0
	for _, t := range live {
		if !slices.Contains([]string{KindDesk, KindDelivery, KindSession, KindNamedAgent}, t.ContextKind) ||
			(!t.CreatedAt.IsZero() && t.CreatedAt.After(now.Add(-TokenMintGrace))) {
			continue
		}
		if tokens.Delete(ctx, t.TokenID) {
			s.D.Log.Info("revoked a token from when this service ran the desks", "kind", t.ContextKind, "token", t.TokenID,
				"project", t.ContextID)
			reaped++
		}
	}
	return reaped
}

// reapTokensIfDue runs ReapTokens at the keeper's first pass and once every
// TokenReapInterval after.
func (s *Service) reapTokensIfDue(ctx context.Context, now time.Time) {
	if !s.reapedAt.IsZero() && now.Sub(s.reapedAt) < TokenReapInterval {
		return
	}
	s.reapedAt = now
	s.ReapTokens(ctx, now)
}
