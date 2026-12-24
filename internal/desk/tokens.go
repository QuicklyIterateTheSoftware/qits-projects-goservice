package desk

import (
	"context"
	"slices"
	"time"
)

// TokenMintGrace is how young a token no desk claims may be before the
// reconcile revokes it: the version before, which still mints them, may be
// storing it right now (Java
// FrontDeskTokenReconcile.MINT_GRACE).
const TokenMintGrace = 5 * time.Minute

// TokenReapInterval is how often the keeper reaps tokens (Java
// qits.projects.agent-credentials.reconcile-interval).
const TokenReapInterval = time.Hour

// ReapTokens revokes this service's desk, delivery, session and named-agent
// tokens that no desk or named agent row holds (Java
// FrontDeskTokenReconcile.reconcile). A listing that failed revokes nothing;
// a token minted within TokenMintGrace is left alone.
//
// This service mints none any more (qits-4856): qits-workspaces mints what its
// agents run on. The rows keep the last ones until their columns go; from then
// on nothing holds them, and this reaps them.
func (s *Service) ReapTokens(ctx context.Context, now time.Time) (int, error) {
	tokens := s.D.IdpTokensOf()
	live, ok := tokens.List(ctx)
	if !ok {
		return 0, nil
	}
	desks, err := s.q().ListFrontDeskTokenIDs(ctx)
	if err != nil {
		return 0, err
	}
	agents, err := s.q().ListNamedAgentTokenIDs(ctx)
	if err != nil {
		return 0, err
	}
	held := map[string]bool{}
	for _, id := range append(desks, agents...) {
		held[id] = true
	}
	reaped := 0
	for _, t := range live {
		if !slices.Contains([]string{KindDesk, KindDelivery, KindSession, KindNamedAgent}, t.ContextKind) || held[t.TokenID] ||
			(!t.CreatedAt.IsZero() && t.CreatedAt.After(now.Add(-TokenMintGrace))) {
			continue
		}
		if tokens.Delete(ctx, t.TokenID) {
			s.D.Log.Info("revoked a token no front desk or named agent claims", "kind", t.ContextKind, "token", t.TokenID,
				"project", t.ContextID)
			reaped++
		}
	}
	return reaped, nil
}

// reapTokensIfDue runs ReapTokens at the keeper's first pass and once every
// TokenReapInterval after.
func (s *Service) reapTokensIfDue(ctx context.Context, now time.Time) {
	if !s.reapedAt.IsZero() && now.Sub(s.reapedAt) < TokenReapInterval {
		return
	}
	s.reapedAt = now
	if _, err := s.ReapTokens(ctx, now); err != nil {
		s.D.Log.Warn("the desk token reconcile failed; retried on the next interval", "error", err)
	}
}
