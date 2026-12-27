package work

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
)

// WithoutHolder are the qualified ids of the items in work, of every project,
// that nobody holds.
func (s Service) WithoutHolder(ctx context.Context) ([]string, error) {
	projects, err := s.q().ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, p := range projects {
		gone, err := s.orphans(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, e := range gone {
			out = append(out, resolve.ItemIn(p, e).QualifiedID)
		}
	}
	return out, nil
}
