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
// external/<id>-…, and its item often has no holder, or one that is gone. An
// open branch then holds the item (qits-5515). A live one does not, but it tells
// that others work on the item.

const externalPrefix = "external/"

// Unheld are the items in work that no holder works on, as qualified ids by
// project and number.
type Unheld struct {
	// Nobody works on these.
	Nobody []string
	// Others work on these, on an external branch, which may be live already.
	Others []string
}

// WithoutHolder are the items of all projects without a holder: the ones whose
// holder is gone, and the epics and tickets in work that are not blocked and
// have no assignee. An *assignees.Unavailable when that cannot be known.
func (s Service) WithoutHolder(ctx context.Context) (Unheld, error) {
	projects, err := s.q().ListProjects(ctx) // by slug
	if err != nil {
		return Unheld{}, err
	}
	var out Unheld
	for _, p := range projects {
		found, err := s.holderGone(ctx, p)
		if err != nil {
			return Unheld{}, err
		}
		unheld, err := s.q().ListStartedWithoutHolder(ctx, p.ID)
		if err != nil {
			return Unheld{}, err
		}
		found = append(found, unheld...) // never the same item: one whose holder is gone has an assignee
		slices.SortFunc(found, func(a, b store.Entity) int { return cmp.Compare(a.Number, b.Number) })
		for _, e := range found {
			id := resolve.ItemIn(p, e).QualifiedID
			if id == "" {
				continue
			}
			external, err := s.externalBranches(ctx, id, e.ID)
			switch {
			case err != nil:
				return Unheld{}, err
			case len(external) > 0:
				out.Others = append(out.Others, id)
			default:
				out.Nobody = append(out.Nobody, id)
			}
		}
	}
	return out, nil
}

// withoutOpenExternal are the items of p without an open external branch. It
// asks qits-release once for each, so give it only the ones that would count.
// When qits-release does not say, it is an *assignees.Unavailable.
func (s Service) withoutOpenExternal(ctx context.Context, p store.Project, items []store.Entity) ([]store.Entity, error) {
	out := make([]store.Entity, 0, len(items))
	for _, e := range items {
		open, err := s.openExternalBranches(ctx, resolve.ItemIn(p, e).QualifiedID, e.ID)
		if err != nil {
			return nil, err
		}
		if len(open) == 0 {
			out = append(out, e)
		}
	}
	return out, nil
}

// openExternalBranches are the item's open external branches in the delivery
// ledger: none that is live, withdrawn, or given up.
func (s Service) openExternalBranches(ctx context.Context, qualifiedID, id string) ([]app.ListedBranch, error) {
	external, err := s.externalBranches(ctx, qualifiedID, id)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(external, func(b app.ListedBranch) bool { return b.Row.Step == branchLive }), nil
}

// externalBranches are the item's external branches in the delivery ledger,
// the live ones too, but none that was withdrawn or given up.
func (s Service) externalBranches(ctx context.Context, qualifiedID, id string) ([]app.ListedBranch, error) {
	if qualifiedID == "" {
		return nil, nil
	}
	listed, err := s.D.ReleasesOf().ItemBranches(ctx, externalPrefix+qualifiedID)
	if err != nil {
		return nil, &assignees.Unavailable{System: "qits-release", Err: err}
	}
	kept := slices.DeleteFunc(slices.Clone(listed), func(b app.ListedBranch) bool { return b.Row.Step == branchWithdrawn })
	if len(kept) == 0 {
		return nil, nil
	}
	given, err := s.q().ListGivenUpBranches(ctx, id)
	if err != nil {
		return nil, err
	}
	var open []app.ListedBranch
	for _, b := range kept {
		isGivenUp, err := s.isGivenUp(ctx, given, b)
		if err != nil {
			return nil, err
		}
		if !isGivenUp {
			open = append(open, b)
		}
	}
	return open, nil
}
