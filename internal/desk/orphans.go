package desk

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// LeaseGrace is how young, by qits-system's own requestedAt, a desk lease no
// desk holds may be before the keeper ends it. A start records its lease
// right after qits-system answers it: at most the client's 10 s timeout and a
// few waits for the database (15 s each) later, in this process or in the
// other one of a start-first deploy.
const LeaseGrace = 10 * time.Minute

// orphanReason is what qits-system keeps as an ended lease's detail.
const orphanReason = "no front desk of qits-projects holds this lease; its desk was removed or never recorded it"

// isDeskLease tells whether l is surely a desk lease of this service: asked
// for by this application, in the DESK slot, for a project, with that
// project's desk volume. Every part must be there: a lease that leaves one
// out is not ours to end. The named agents and the refinement rooms hold no
// leases, they run in their project's desk.
func isDeskLease(l systemleases.Lease) bool {
	return l.ID != "" && l.OwnerApp == systemleases.OwnerApp && l.SlotType == systemleases.SlotType &&
		l.OwnerRef != "" && l.WorkKey == systemleases.WorkKey(l.OwnerRef)
}

// endable: a live lease somebody has to end. An ENDING one ends by itself,
// and a state this service does not know is left alone.
func endable(state string) bool {
	switch state {
	case systemleases.Queued, systemleases.Granted, systemleases.Running, systemleases.Exited, systemleases.Failed:
		return true
	}
	return false
}

// endOrphans ends the desk leases of this service that no desk holds: a
// removal whose end failed, or a start that died before it recorded its
// lease. Left alone, such a lease refuses the project's next desk for good
// (qits-4627). listed must have been read before this call: the desks are
// read here, after it, so a desk leased in between is seen holding its lease.
//
// A lease is ended only when it is older than LeaseGrace and the pass before
// this one, before, found it without a desk too. It answers the leases it
// found without one, for the next pass; nil when a read failed, which ends
// nothing and starts the count again.
//
// The work volume stays: a lease does not say whether its desk was removed,
// and the project's next desk mounts the volume again.
func (s *Service) endOrphans(ctx context.Context, listed []systemleases.Lease, before map[string]bool) map[string]bool {
	rows, err := s.q().ListFrontDesks(ctx)
	if err != nil {
		s.D.Log.Warn("the desk keeper could not read the desks; no lease without a desk is ended in this pass", "error", err)
		return nil
	}
	if len(rows) == 0 {
		// No desk at all is what a database without its data reads like too:
		// then there is no project either, and every running desk would end.
		if list, err := s.q().ListProjects(ctx); err != nil || len(list) == 0 {
			return nil
		}
	}
	held, asking := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if row.LeaseID != nil {
			held[*row.LeaseID] = true
		} else if row.Desired == Running && row.TokenID != nil {
			// A start stores the desk's token before it asks for the lease,
			// and takes it back when it gets none.
			asking[row.ProjectID] = true
		}
	}
	now := s.D.Clock()
	found := map[string]bool{}
	for _, l := range listed {
		if !isDeskLease(l) || !endable(l.State) || held[l.ID] || asking[l.OwnerRef] || l.RequestedAt.IsZero() {
			continue
		}
		age := now.Sub(l.RequestedAt)
		if age < LeaseGrace {
			continue
		}
		found[l.ID] = true
		if !before[l.ID] {
			continue
		}
		answer, err := s.Leases.End(ctx, l.ID, orphanReason)
		if err != nil {
			s.D.Log.Warn("could not end a desk lease no desk holds; the next pass asks again", "project", l.OwnerRef,
				"lease", l.ID, "age", age.Round(time.Second), "error", err)
			continue
		}
		if answer != nil {
			s.D.Log.Info("ended a desk lease no desk holds", "project", l.OwnerRef, "lease", l.ID,
				"age", age.Round(time.Second), "was", l.State, "state", answer.State)
		}
	}
	return found
}
