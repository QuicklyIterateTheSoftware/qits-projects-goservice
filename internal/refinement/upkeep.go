package refinement

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// MintGrace is how young a token no room claims may be before the
// reconcile revokes it: a room may be storing it right now (Java
// RefinementTokenReconcile.MINT_GRACE).
const MintGrace = 5 * time.Minute

// UpkeepInterval is how often Upkeep runs after the boot (Java
// qits.projects.refinement-credentials.reconcile-interval and
// qits.projects.refinement-orphans.sweep-interval).
const UpkeepInterval = time.Hour

// Upkeep reconciles the rooms' tokens and sweeps the orphaned rooms at boot
// and every UpkeepInterval, until ctx ends. A failed pass is a warning; the
// next one retries.
func (r Rooms) Upkeep(ctx context.Context) {
	tick := time.NewTicker(UpkeepInterval)
	defer tick.Stop()
	for {
		if _, _, err := r.Reconcile(ctx, r.D.Clock()); err != nil {
			r.D.Log.Warn("the refinement token reconcile failed; retried on the next interval", "error", err)
		}
		if _, err := r.Sweep(ctx); err != nil {
			r.D.Log.Warn("the orphaned refinement sweep failed; retried on the next interval", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Reconcile revokes the refinement tokens no room claims, then mints the
// tokens rooms lack (Java RefinementTokenReconcile.reconcile). A listing
// that failed revokes nothing.
func (r Rooms) Reconcile(ctx context.Context, now time.Time) (revoked, minted int, err error) {
	tokens := r.D.IdpTokensOf()
	if live, ok := tokens.List(ctx); ok {
		claimed, err := r.q().ListRefinementTokenIDs(ctx)
		if err != nil {
			return 0, 0, err
		}
		held := map[string]bool{}
		for _, id := range claimed {
			held[id] = true
		}
		for _, t := range live {
			if t.ContextKind != TokenKind || held[t.TokenID] || (!t.CreatedAt.IsZero() && t.CreatedAt.After(now.Add(-MintGrace))) {
				continue
			}
			if tokens.Delete(ctx, t.TokenID) {
				r.D.Log.Info("revoked a refinement token no room claims", "token", t.TokenID, "refinement", t.ContextID)
				revoked++
			}
		}
	}
	bare, err := r.q().ListRefinementsWithoutToken(ctx)
	if err != nil {
		return revoked, 0, err
	}
	for _, room := range bare {
		if r.mint(ctx, room).TokenID != nil {
			minted++
		}
	}
	return revoked, minted, nil
}

// Sweep discards the rooms whose work item is gone (Java
// OrphanedRefinementSweep): a missing item is trusted only in a project
// that holds some, so an empty or unreadable table discards nothing.
func (r Rooms) Sweep(ctx context.Context) (int, error) {
	q := r.q()
	rooms, err := q.ListRefinements(ctx)
	if err != nil {
		return 0, err
	}
	trusted := map[string]bool{}
	discarded := 0
	for _, room := range rooms {
		if _, err := q.GetEntity(ctx, room.EntityID); !errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		has, seen := trusted[room.ProjectID]
		if !seen {
			has, _ = q.ProjectHasEntities(ctx, room.ProjectID)
			trusted[room.ProjectID] = has
		}
		if !has {
			r.D.Log.Warn("a refinement room names a missing work item, but its project holds none at all; left alone",
				"refinement", room.ID, "entity", room.EntityID, "project", room.ProjectID)
			continue
		}
		if err := r.discard(ctx, room); err != nil {
			return discarded, err
		}
		r.D.Log.Info("discarded a refinement room: its work item no longer exists", "refinement", room.ID, "entity", room.EntityID)
		discarded++
	}
	return discarded, nil
}
