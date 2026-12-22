package projects

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Boot is the projects' once-per-boot pass, beside serving. It re-reads
// every project's project.yml and restates its ProjectChanged (Java
// ProjectConfigBootPass): a wrapper move while this service was down, or a
// read that failed, is caught up, one project's failure costing no other.
// Then it names each project that holds a reserved slug (Java
// ReservedSlugAudit): a reservation can arrive after the project, and a
// slug never changes, so an operator has to decide. It answers the projects
// whose configuration could not be read, for AskAgain.
func (s Service) Boot(ctx context.Context) (failed []string) {
	all, err := store.New(s.D.DB).ListProjects(ctx)
	if err != nil {
		s.D.Log.Warn("the boot pass could not list the projects; the next boot tries again", "error", err)
		return nil
	}
	for _, p := range all {
		if err := s.reassertConfig(ctx, p); err != nil {
			s.D.Log.Warn("could not re-assert the configuration of a project at boot; it is asked for again",
				"project", p.ID, "error", err)
			failed = append(failed, p.ID)
		}
	}
	for _, p := range all {
		if why := s.Refusal(p.Slug); why != "" {
			s.D.Log.Warn("a project holds a reserved slug; its editor host and routes may collide", "project", p.ID,
				"slug", p.Slug, "why", why)
		}
	}
	return failed
}

// AskAgainAfter is AskAgain's first pause; each next one is twice as long, up
// to askAgainAtMost.
const (
	AskAgainAfter  = 10 * time.Second
	askAgainAtMost = time.Hour
)

// AskAgain re-asserts the configuration of the projects Boot could not read
// until each was, or ctx ends: the githost may start later than this service,
// and nothing else reads a project.yml before the next reconcile (qits-4626).
func (s Service) AskAgain(ctx context.Context, failed []string, pause time.Duration) {
	for ; len(failed) > 0; pause = min(2*pause, askAgainAtMost) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		var still []string
		for _, id := range failed {
			p, err := store.New(s.D.DB).GetProject(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue // deleted meanwhile
			}
			if err == nil {
				err = s.reassertConfig(ctx, p)
			}
			if err != nil {
				s.D.Log.Warn("could not re-assert the configuration of a project; it is asked for again", "project", id, "error", err)
				still = append(still, id)
			}
		}
		failed = still
	}
}
