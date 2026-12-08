package projects

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Boot is the projects' once-per-boot pass, beside serving. It re-reads
// every project's project.yml and restates its ProjectChanged (Java
// ProjectConfigBootPass): a wrapper move while this service was down, or a
// read that failed, is caught up, one project's failure costing no other.
// Then it names each project that holds a reserved slug (Java
// ReservedSlugAudit): a reservation can arrive after the project, and a
// slug never changes, so an operator has to decide.
func (s Service) Boot(ctx context.Context) {
	all, err := store.New(s.D.DB).ListProjects(ctx)
	if err != nil {
		s.D.Log.Warn("the boot pass could not list the projects; the next boot tries again", "error", err)
		return
	}
	for _, p := range all {
		if err := s.reassertConfig(ctx, p); err != nil {
			s.D.Log.Warn("could not re-assert the configuration of a project at boot; the next boot or reconcile does",
				"project", p.ID, "error", err)
		}
	}
	for _, p := range all {
		if why := s.Refusal(p.Slug); why != "" {
			s.D.Log.Warn("a project holds a reserved slug; its editor host and routes may collide", "project", p.ID,
				"slug", p.Slug, "why", why)
		}
	}
}
