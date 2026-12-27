package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What becomes of given-up branches afterwards (qits-5025). A branch that is
// pushed again is open work: its row is marked as returned and shows nowhere.
// The git host's event says so within seconds. A pass finds what the event did
// not, and ends the calls that broke off.

const (
	// ReturnedBranchesConsumer keys the listener's claims and watermark. It is
	// storage: a new value is a new consumer.
	ReturnedBranchesConsumer = "projects-goservice-returned-branches"
	// GivenUpInterval is how often the pass runs. The event comes first, so the
	// pass is there for the calls that broke off, which show nothing until then:
	// one is completed within brokenAfter and this.
	GivenUpInterval = 5 * time.Minute
	// brokenAfter is how old a row that is not confirmed must be before the
	// call that wrote it is taken for broken off.
	brokenAfter = 5 * time.Minute
	// maxLookedAt is how many branches one pass asks the git host about, the
	// ones not asked about for the longest time: 600 an hour.
	maxLookedAt = 50
	// clockSlack is how far the git host's clock may be ahead of this one.
	clockSlack = 5 * time.Second
)

// pushedBranch is the part of an SCMPublishCommit read here.
type pushedBranch struct {
	RepoID     string    `json:"repoId"`
	Branch     string    `json:"branch"`
	SHA        string    `json:"sha"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// returnedBranchesListener hears of every push to a branch of a ticket or an
// epic. It starts at the head of the log: the pass finds what came before.
func (s Service) returnedBranchesListener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: ReturnedBranchesConsumer,
		Names:      []string{"SCMPublishCommit"},
		Selects: func(f eventstream.Frame) bool {
			var ev pushedBranch
			if f.Decode(&ev) != nil || ev.RepoID == "" {
				return false
			}
			kind, _, _ := strings.Cut(ev.Branch, "/")
			return kind == strings.ToLower(kind) && dispatched(strings.ToUpper(kind))
		},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev pushedBranch
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable SCMPublishCommit is skipped", "event", f.ID, "error", err)
				return nil
			}
			return s.branchPushed(ctx, ev)
		},
	}
}

// branchPushed marks the rows of a given-up branch that was pushed. The git
// host is asked only when there is one. The event may be of a push before the
// giving up: so the branch has to be there, or, when it was released and
// deleted since, the push must be the later one. An error leaves the event owed.
func (s Service) branchPushed(ctx context.Context, ev pushedBranch) error {
	rows, err := s.q().ListGivenUpOfBranch(ctx, store.ListGivenUpOfBranchParams{RepositoryID: ev.RepoID, Branch: ev.Branch})
	if err != nil || len(rows) == 0 {
		return err
	}
	at, err := s.placeOf(ctx, ev.RepoID)
	if errors.Is(err, githost.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	head, err := s.D.Githost.BranchHead(ctx, at.slug, at.repository, ev.Branch)
	gone := errors.Is(err, githost.ErrNotFound)
	if err != nil && !gone {
		return err
	}
	for _, b := range rows {
		if gone && !ev.ReceivedAt.After(b.KeptAt.Add(clockSlack)) {
			continue
		}
		e, err := s.q().GetEntity(ctx, b.EntityID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err == nil {
			err = s.returned(ctx, e, at, b, cmp.Or(head, ev.SHA), gone)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// placeOf is where the git host has the repository with this id now;
// githost.ErrNotFound when it is gone.
func (s Service) placeOf(ctx context.Context, repositoryID string) (place, error) {
	r, err := s.D.Githost.Repository(ctx, repositoryID)
	return place{r.ProjectSlug, cmp.Or(deref(r.Name), repositoryID)}, err
}

// returned marks the row b, as the caller read it, and says on the thread that
// the branch came back at head; gone when it is not there any more. It does
// nothing when somebody else marked it, or gave the branch up anew.
func (s Service) returned(ctx context.Context, e store.Entity, at place, b store.GivenUpBranch, head string, gone bool) error {
	repository, noun := at.repository, strings.ToLower(e.Archetype)
	if at.slug != "" && at.slug != s.slugOf(ctx, e.ProjectID) {
		repository = at.slug + "/" + repository
	}
	text := fmt.Sprintf("Branch `%s` of repository `%s` was given up at commit %s and is there again, at commit %s. It is open work of this %s again:"+
		" ask for its release, or give it up again.", b.Branch, repository, b.CommitSha, head, noun)
	if gone {
		text = fmt.Sprintf("Branch `%s` of repository `%s` was given up at commit %s and pushed again at commit %s. It was deleted since, and does not count"+
			" as given up any more.", b.Branch, repository, b.CommitSha, head)
	}
	author := platform
	_, _, err := s.writeComment(ctx, e, &author, nil, text, &author, func(q *store.Queries) error {
		n, err := q.MarkGivenUpReturned(ctx, store.MarkGivenUpReturnedParams{EntityID: b.EntityID, RepositoryID: b.RepositoryID, Branch: b.Branch, KeptAt: *b.KeptAt})
		if err == nil && n == 0 {
			err = errGivenUpElsewhere
		}
		return err
	})
	switch {
	case errors.Is(err, errGivenUpElsewhere):
		return nil
	case err == nil:
		s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	}
	return err
}

// KeepGivenUp runs SweepGivenUp now and every interval until ctx ends.
func (s Service) KeepGivenUp(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		s.SweepGivenUp(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SweepGivenUp is one pass: it completes every call that broke off, whoever
// made it, and marks the branches that are there again. What cannot be read
// waits for a later pass.
func (s Service) SweepGivenUp(ctx context.Context) {
	broken, err := s.q().ListBrokenGiveUps(ctx, store.ListBrokenGiveUpsParams{GivenUpBy: nil, Before: s.D.Clock().Add(-brokenAfter)})
	if err != nil {
		s.D.Log.Warn("could not list the given-up branches that are not confirmed; retried on the next interval", "error", err)
	}
	s.eachGivenUp(ctx, broken, func(e store.Entity, at place, b store.GivenUpBranch) error {
		_, err := s.completeGiveUp(ctx, e, at, b)
		return err
	})
	given, err := s.q().LookAtGivenUpBranches(ctx, store.LookAtGivenUpBranchesParams{Now: s.D.Clock(), Max: maxLookedAt})
	if err != nil {
		s.D.Log.Warn("could not list the given-up branches; retried on the next interval", "error", err)
	}
	s.eachGivenUp(ctx, given, func(e store.Entity, at place, b store.GivenUpBranch) error {
		head, err := s.D.Githost.BranchHead(ctx, at.slug, at.repository, b.Branch)
		if errors.Is(err, githost.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.returned(ctx, e, at, b, head, false)
	})
}

// eachGivenUp gives do every row whose item and repository are still there. It
// asks for a repository once.
func (s Service) eachGivenUp(ctx context.Context, rows []store.GivenUpBranch, do func(e store.Entity, at place, b store.GivenUpBranch) error) {
	type found struct {
		at  place
		err error
	}
	places := map[string]found{}
	for _, b := range rows {
		if ctx.Err() != nil {
			return
		}
		in, asked := places[b.RepositoryID]
		if !asked {
			in.at, in.err = s.placeOf(ctx, b.RepositoryID)
			places[b.RepositoryID] = in
		}
		err := in.err
		if err == nil {
			var e store.Entity
			if e, err = s.q().GetEntity(ctx, b.EntityID); err == nil {
				err = do(e, in.at, b)
			}
		}
		if err != nil && !errors.Is(err, githost.ErrNotFound) && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			s.D.Log.Warn("could not look after a given-up branch; retried on a later pass", "item", b.EntityID, "repository", b.Repository, "branch",
				b.Branch, "error", err)
		}
	}
}

// completeGiveUp ends the giving up that wrote the row b and broke off. It
// deletes no branch. Gone, with its commit kept: the row is confirmed, in the
// name of who asked for it, and completed is true. Gone and not kept: the
// thread says so. Still there at the row's commit: it was not deleted, and the
// row goes. There again, after a deletion that kept the commit: the row is
// confirmed and marked as returned.
func (s Service) completeGiveUp(ctx context.Context, e store.Entity, at place, b store.GivenUpBranch) (completed bool, _ error) {
	head, err := s.D.Githost.BranchHead(ctx, at.slug, at.repository, b.Branch)
	gone := errors.Is(err, githost.ErrNotFound)
	if err != nil && !gone {
		return false, err
	}
	if !gone {
		// A branch given up before and taken back at the same commit has that
		// kept already, which says nothing of this call.
		kept := false
		if head != b.CommitSha || b.ReturnedKeptAt == nil {
			if kept, err = s.D.Githost.Keeps(ctx, at.slug, at.repository, b.Branch, b.CommitSha); err != nil {
				return false, err
			}
		}
		if !kept {
			s.dropClaim(ctx, b)
			return false, nil
		}
	}
	by := deref(b.GivenUpBy)
	row, err := s.confirmKept(context.WithoutCancel(ctx), giver{quiet: by == platform}, caller.Absent(by, deref(b.GivenUpByName)), e, at, b)
	if err != nil || gone {
		return err == nil, err
	}
	return false, s.returned(ctx, e, at, row, head, false)
}
