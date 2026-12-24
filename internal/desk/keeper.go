package desk

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Keep runs the keeper until ctx ends: every interval it brings the desks in
// line (Java FrontDeskSweep). Without a Runner it returns at once. The desk has
// no timer of its own: the keeper never prompts it.
func (s *Service) Keep(ctx context.Context, interval time.Duration) {
	if s.Runner == nil {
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

// Pass is one keeper pass; nothing without a Runner.
func (s *Service) Pass(ctx context.Context) {
	if s.Runner == nil {
		return
	}
	s.sweep(ctx)
	s.reapTokensIfDue(ctx, s.D.Clock())
	s.readCatalogue(ctx, s.D.Clock())
}

// sweep makes the desks every project wants and brings each desk in line
// (Java FrontDeskSweep).
func (s *Service) sweep(ctx context.Context) {
	now := s.D.Clock()
	list, err := s.q().ListProjects(ctx)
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
		var current *store.GetFrontDeskRow
		if ok {
			current = &row
		}
		if want, err := s.wants(ctx, p, current, now); err == nil && (want || ok) {
			if err := s.ensureRow(ctx, p.ID); err != nil {
				continue
			}
			s.reconcileAndApply(ctx, p.ID, now)
		}
	}
}
