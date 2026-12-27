package work

import (
	"cmp"
	"context"
	"slices"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Work of the owner's own session is on branches external/<id> or
// external/<id>-…, and its item often has no holder, or one that is gone. The
// open branch then holds the item (qits-5515).

const externalPrefix = "external/"

// WithoutHolder are the qualified ids of the items of all projects that nobody
// works on, by project and number: the orphans, and the epics and tickets in
// work that are not blocked, have no assignee and no open external branch. An
// *assignees.Unavailable when that cannot be known.
func (s Service) WithoutHolder(ctx context.Context) ([]string, error) {
	projects, err := s.q().ListProjects(ctx) // by slug
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range projects {
		found, err := s.orphans(ctx, p)
		if err != nil {
			return nil, err
		}
		unheld, err := s.q().ListStartedWithoutHolder(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if unheld, err = s.withoutExternal(ctx, p, unheld); err != nil {
			return nil, err
		}
		found = append(found, unheld...) // never the same item: an orphan has an assignee
		slices.SortFunc(found, func(a, b store.Entity) int { return cmp.Compare(a.Number, b.Number) })
		for _, e := range found {
			if id := resolve.ItemIn(p, e).QualifiedID; id != "" {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// withoutExternal are the items of p without an open external branch. It asks
// qits-release once for each, so give it only the ones that would count. When
// qits-release does not say, it is an *assignees.Unavailable.
func (s Service) withoutExternal(ctx context.Context, p store.Project, items []store.Entity) ([]store.Entity, error) {
	out := make([]store.Entity, 0, len(items))
	for _, e := range items {
		held, err := s.heldByExternal(ctx, resolve.ItemIn(p, e).QualifiedID, e.ID)
		if err != nil {
			return nil, err
		}
		if !held {
			out = append(out, e)
		}
	}
	return out, nil
}

// heldByExternal: the delivery ledger has an external branch of the item that
// is neither live nor withdrawn, and that was not given up.
func (s Service) heldByExternal(ctx context.Context, qualifiedID, id string) (bool, error) {
	if qualifiedID == "" {
		return false, nil
	}
	listed, err := s.D.ReleasesOf().ItemBranches(ctx, externalPrefix+qualifiedID)
	if err != nil {
		return false, &assignees.Unavailable{System: "qits-release", Err: err}
	}
	open := slices.DeleteFunc(slices.Clone(listed), func(b app.ListedBranch) bool {
		return b.Row.Step == branchLive || b.Row.Step == branchWithdrawn
	})
	if len(open) == 0 {
		return false, nil
	}
	given, err := s.q().ListGivenUpBranches(ctx, id)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(open, func(b app.ListedBranch) bool {
		return !slices.ContainsFunc(given, func(g store.GivenUpBranch) bool {
			return g.RepositoryID == b.RepositoryID && g.Branch == b.Branch
		})
	}), nil
}
