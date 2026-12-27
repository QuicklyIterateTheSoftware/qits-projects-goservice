package refinement

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
)

// UpkeepInterval is how often Upkeep runs after the boot (Java
// qits.projects.refinement-orphans.sweep-interval).
const UpkeepInterval = time.Hour

// Upkeep sweeps the orphaned rooms at boot and every UpkeepInterval, until ctx
// ends. A failed pass is a warning; the next one retries.
func (r Rooms) Upkeep(ctx context.Context) {
	tick := time.NewTicker(UpkeepInterval)
	defer tick.Stop()
	for {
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

// Sweep discards the rooms whose work item is DONE or DROPPED, which its move
// could not discard (qits-5413), or gone (Java OrphanedRefinementSweep): a missing item is trusted only in a project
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
		e, err := q.GetEntity(ctx, room.EntityID)
		if err == nil && (e.Status == lifecycle.Done || e.Status == lifecycle.Dropped) {
			if err := r.discard(ctx, Room(room)); err != nil {
				return discarded, err
			}
			r.D.Log.Info("discarded a refinement room: its work item is closed", "refinement", room.ID, "entity", room.EntityID, "status", e.Status)
			discarded++
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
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
		if err := r.discard(ctx, Room(room)); err != nil {
			return discarded, err
		}
		r.D.Log.Info("discarded a refinement room: its work item no longer exists", "refinement", room.ID, "entity", room.EntityID)
		discarded++
	}
	return discarded, nil
}
