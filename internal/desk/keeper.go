package desk

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// Keep runs the keeper until ctx ends: every interval it sweeps the desks
// and reconciles their leases with qits-system (Java FrontDeskSweep and
// DeskLeases.reconcile). It runs only while the desks are owned: without
// a lease client it returns at once. The desk has no timer of its own: the
// keeper never prompts it.
func (s *Service) Keep(ctx context.Context, interval time.Duration) {
	if s.Leases == nil {
		return
	}
	s.D.Log.Info("the desk keeper runs: this service owns the desks", "interval", interval)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass is one keeper pass; nothing without a lease client.
func (s *Service) Pass(ctx context.Context) {
	if s.Leases == nil {
		return
	}
	s.sweep(ctx)
	s.reconcileLeases(ctx)
	s.reapTokensIfDue(ctx, s.D.Clock())
}

// sweep makes the desks every project wants and brings each desk in line
// (Java FrontDeskSweep).
func (s *Service) sweep(ctx context.Context) {
	q := s.q()
	now := s.D.Clock()
	list, err := q.ListProjects(ctx)
	if err != nil {
		s.D.Log.Warn("the desk sweep could not list the projects", "error", err)
		return
	}
	for _, p := range list {
		if p.Slug == "" {
			continue
		}
		row, ok, err := s.deskOf(ctx, p.ID)
		if err != nil {
			continue
		}
		var current *store.FrontDesk
		if ok {
			current = &row
		}
		if want, err := s.wants(ctx, p, current, now); err == nil && (want || ok) {
			if err := s.ensureRow(ctx, p.ID); err != nil {
				continue
			}
			s.pushCredentials(ctx, p.ID)
			_ = s.checkEdge(ctx, p.ID)
			_ = q.ClearFrontDeskLeaseFailure(ctx, p.ID)
			s.reconcileAndApply(ctx, p.ID, now)
			s.roll(ctx, p.ID)
		}
	}
}

// reconcileLeases reads every desk lease and applies its state to its desk;
// a lease qits-system no longer knows is ENDED. Then it ends the leases no
// desk holds.
func (s *Service) reconcileLeases(ctx context.Context) {
	orphans := s.orphans
	s.orphans = nil
	rows, err := s.q().ListFrontDesksWithLease(ctx)
	if err != nil {
		return
	}
	listed, err := s.Leases.List(ctx)
	if err != nil {
		s.D.Log.Warn("the desk keeper could not list the leases", "error", err)
		return
	}
	readAt := s.D.Clock()
	byID := map[string]systemleases.Lease{}
	for _, l := range listed {
		if l.SlotType == "" || l.SlotType == systemleases.SlotType {
			byID[l.ID] = l
		}
	}
	desked := map[string]bool{}
	for _, row := range rows {
		desked[text(row.LeaseID)] = true
	}
	s.keepResolvers(desked)
	for _, row := range rows {
		id := text(row.LeaseID)
		lease, ok := byID[id]
		if ok {
			s.noteResolvers(lease, readAt)
		}
		if !ok {
			read, err := s.Leases.Get(ctx, id)
			if err != nil {
				s.D.Log.Warn("could not read a desk's lease; the next pass asks again", "project", row.ProjectID, "lease", id, "error", err)
				continue
			}
			if read == nil {
				read = &systemleases.Lease{ID: id, State: systemleases.Ended}
			}
			lease = *read
		}
		s.observe(ctx, lease)
	}
	s.orphans = s.endOrphans(ctx, listed, orphans)
}
