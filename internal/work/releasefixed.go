package work

import (
	"context"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What the platform releases of an item is fixed when the item is moved to
// VERIFIED (qits-5420): work that is pushed later was not verified.

// releaseDue: the platform has to ask for e's release from now on, when e has
// just become VERIFIED, and no more when it has left it.
func releaseDue(e *store.Entity, now time.Time) {
	e.ReleaseDueAt = nil
	if e.Status == lifecycle.Verified && dispatched(e.Archetype) {
		e.ReleaseDueAt = &now
	}
}

// fixedBranches are the branches an item was moved to VERIFIED with.
type fixedBranches struct {
	s     Service
	e     store.Entity
	again bool
	// ledger: the delivery ledger was read, so rows has all it knows.
	ledger bool
	rows   []app.ListedBranch
	stored map[app.ItemBranch]store.ItemReleaseBranch
	// before are those of an earlier move.
	before map[app.ItemBranch]bool
}

func (s Service) fixedOf(ctx context.Context, e store.Entity, again bool, rows []app.ListedBranch, ledger bool) (fixedBranches, error) {
	f := fixedBranches{s: s, e: e, again: again, ledger: ledger, rows: rows, stored: map[app.ItemBranch]store.ItemReleaseBranch{}, before: map[app.ItemBranch]bool{}}
	all, err := s.q().ListItemReleaseBranches(ctx, e.ID)
	for _, r := range all {
		b := app.ItemBranch{RepositoryID: r.RepositoryID, Branch: r.Branch}
		if r.DueAt.Equal(*e.ReleaseDueAt) {
			f.stored[b] = r
		} else {
			f.before[b] = true
		}
	}
	return f, err
}

// split leaves in i.Branches what the item was moved to VERIFIED with and no
// request carried since, and puts the others into Late. All that the move itself
// finds was there. What only the pass finds, since the move could not read it or
// the service ended, was there when the ledger's row of the branch is not
// younger than the move; else nobody knows, and it counts as late. Without the
// ledger it is left out: the item stays, and the next pass knows more.
func (f fixedBranches) split(ctx context.Context, i *app.VerifiedItem) error {
	found := i.Branches
	i.Fixed, i.Branches, i.Late, i.FirstTime = true, nil, nil, nil
	i.Commits, i.Reopen = map[app.ItemBranch]string{}, map[app.ItemBranch]string{}
	for _, b := range found {
		r, known := f.stored[b]
		if !known {
			was, commit := !f.again, ""
			for _, l := range f.rows {
				if l.RepositoryID != b.RepositoryID || l.Branch != b.Branch {
					continue
				}
				was = was || !l.ChangedAt.IsZero() && !l.ChangedAt.After(*f.e.ReleaseDueAt)
				if !f.again && l.Commit != "" {
					commit = l.Commit
				}
			}
			switch {
			case was:
			case f.ledger:
				i.Late = append(i.Late, b)
				continue
			default:
				continue
			}
			r = store.ItemReleaseBranch{EntityID: f.e.ID, DueAt: *f.e.ReleaseDueAt, RepositoryID: b.RepositoryID, Branch: b.Branch, CommitSha: blankToNil(&commit)}
			if err := f.s.q().AddItemReleaseBranch(ctx, store.AddItemReleaseBranchParams{EntityID: r.EntityID, DueAt: r.DueAt,
				RepositoryID: r.RepositoryID, Branch: r.Branch, CommitSha: r.CommitSha}); err != nil {
				return err
			}
		}
		if r.CommitSha != nil {
			i.Commits[b] = *r.CommitSha
		}
		// Without the commit, the ledger's time tells of a push since.
		pushed := r.CommitSha == nil && f.again && slices.ContainsFunc(f.rows, func(l app.ListedBranch) bool {
			return l.RepositoryID == b.RepositoryID && l.Branch == b.Branch && l.ChangedAt.After(r.DueAt)
		})
		if r.TakenAt != nil || pushed {
			i.Late = append(i.Late, b)
			continue
		}
		i.Branches = append(i.Branches, b)
		if r.Reopens != nil {
			i.Reopen[b] = *r.Reopens
		}
		if !f.before[b] {
			i.FirstTime = append(i.FirstTime, b)
		}
	}
	return nil
}

func appendNew(to []app.ItemBranch, b app.ItemBranch) []app.ItemBranch {
	if slices.Contains(to, b) {
		return to
	}
	return append(to, b)
}

// releaseHeldBy is what holds the release of the VERIFIED item e, in words; ""
// for nothing. A need that a branch is LIVE which this very release asks for
// would wait for itself, so it holds nothing.
func (s Service) releaseHeldBy(ctx context.Context, e store.Entity, item *verifiedItems) (string, error) {
	asks := map[app.ItemBranch]bool{}
	item.each(func(i *app.VerifiedItem) {
		for _, b := range i.Branches {
			asks[b] = true
		}
		if !i.Fixed {
			asks[app.ItemBranch{RepositoryID: i.WrapperRepositoryID, Branch: i.WrapperBranch}] = true
		}
	})
	delete(asks, app.ItemBranch{}) // the branch of every need of another kind
	r, err := loadOne(ctx, s.q(), e.ID)
	if err != nil || r == nil {
		return "", err
	}
	var why []string
	if hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) {
		why = append(why, "it is reserved for a person")
	}
	if r.Blocked {
		why = append(why, "it is blocked")
	}
	all, err := needsOf(ctx, s.q(), []string{e.ID})
	if err != nil {
		return "", err
	}
	if open := slices.DeleteFunc(all[e.ID], func(n need) bool { return n.Met || asks[n.branch] }); len(open) > 0 {
		why = append(why, "it needs "+describeNeeds(open))
	}
	return strings.Join(why, ", and "), nil
}
