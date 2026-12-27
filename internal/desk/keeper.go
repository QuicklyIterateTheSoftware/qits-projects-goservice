package desk

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Keep runs the keeper until ctx ends: every interval it brings the agents in
// line (Java FrontDeskSweep). Without a Runner it returns at once. The desk has
// no timer of its own: the keeper never prompts it. That it has the desk's
// conversation replaced when that is old and at rest is no notification
// (askWhenDue).
func (s *Service) Keep(ctx context.Context, interval time.Duration) {
	if s.Runner == nil {
		return
	}
	s.D.Log.Info("the desk keeper runs: this service owns the desk", "interval", interval)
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
	s.readCatalogue(ctx, s.D.Clock())
}

// sweep lets go of what other projects have left, makes the desk when something
// wants it, asks for a new conversation of it when that is due and brings the
// agents in line (Java FrontDeskSweep).
func (s *Service) sweep(ctx context.Context) {
	home, ok, err := s.home(ctx)
	if err != nil {
		s.D.Log.Warn("the desk sweep could not read the platform's project", "error", err)
		return
	}
	if !ok {
		return
	}
	s.letOthersGo(ctx, home, "")
	row, ok, err := s.deskOf(ctx, home.ID)
	if err != nil {
		return
	}
	var current *store.FrontDesk
	if ok {
		current = &row
	}
	if want, err := s.wants(ctx, home, current, nil, s.D.Clock()); err != nil || !want && !ok {
		return
	}
	if err := s.ensureRow(ctx, home.ID); err != nil {
		return
	}
	s.askWhenDue(ctx, home)
	s.reconcileAndApply(ctx)
}

// letOthersGo ends the desks, UI builders and rooms that other projects had of
// their own until qits-5404; those of the project only, when it names one. The
// rows go once qits-workspaces, if it ran any, said that the agents are gone:
// else the next sweep tells it again.
func (s *Service) letOthersGo(ctx context.Context, home store.Project, only string) {
	left, err := s.q().ListLeftDesks(ctx, home.ID)
	if err != nil {
		s.D.Log.Warn("could not list what is left of other projects' desks", "error", err)
		return
	}
	for _, p := range left {
		if only != "" && p.ID != only || p.OnWorkspaces && !s.letGo(ctx, p.ID, p.Slug) {
			continue
		}
		sessions := []string{}
		if p.SessionID != nil {
			sessions = append(sessions, DeskAgent.Name+"="+*p.SessionID)
		}
		err := s.inTx(ctx, func(q *store.Queries) error {
			agents, err := q.ListNamedAgents(ctx, p.ID)
			if err != nil {
				return err
			}
			for _, a := range agents {
				if a.SessionID != nil {
					sessions = append(sessions, a.Name+"="+*a.SessionID)
				}
			}
			if _, err := q.DeleteNamedAgents(ctx, p.ID); err != nil {
				return err
			}
			if err := q.DeleteRunnerAgentsBut(ctx, store.DeleteRunnerAgentsButParams{ProjectID: p.ID, Names: []string{}}); err != nil {
				return err
			}
			if _, err := q.DeleteFrontDesk(ctx, p.ID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			return nil
		})
		if err != nil {
			s.D.Log.Warn("could not remove what is left of a project's own desk; the keeper tries again", "project", p.ID, "error", err)
			continue
		}
		s.D.Log.Info("removed what was left of a project's own desk: the platform's serves it", "project", p.ID, "slug", p.Slug, "sessions", sessions)
	}
}
