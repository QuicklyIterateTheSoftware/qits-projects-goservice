package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Giving up a branch of a work item (qits-5025): its work is never released.
// The git host deletes the branch and keeps its last commit under
// githost.KeptRef; the row says who gave it up and why. The row counts only
// while the branch is gone: pushed again, it is open work like any other.

// GivenUpBranch is the shape of the API, as docs/openapi.yml has it.
type GivenUpBranch = apigen.GivenUpBranch

// The codes of the refusals of giving up a branch.
const (
	BranchInRelease = "BRANCH_IN_RELEASE"
	BranchMoved     = "BRANCH_MOVED"
	BranchNotKept   = "COMMIT_NOT_KEPT"
)

// giveUpTries is how often a call looks again when another one gives up the
// same branch at the same time.
const giveUpTries = 5

var errGivenUpElsewhere = errors.New("another call wrote the row of the given-up branch")

func (s Service) giveUpWorkBranch(ctx context.Context, call apigen.GiveUpWorkBranchCall) (none apigen.GiveUpWorkBranchAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	row, err := s.giveUp(ctx, caller.From(ctx), e, req)
	if err != nil {
		return none, err
	}
	return apigen.GiveUpWorkBranch200(apigen.GiveUpBranchAnswer{GivenUp: givenUpWire(row, row.Repository)}), nil
}

func givenUpWire(r store.GivenUpBranch, repository string) GivenUpBranch {
	return GivenUpBranch{Repository: repository, Branch: r.Branch, Commit: r.CommitSha, KeptRef: githost.KeptRef(r.Branch, r.CommitSha),
		Reason: r.Reason, By: r.GivenUpByName, At: events.Raw(r.GivenUpAt)}
}

// giver is who gives up a branch: a person with qits:admin, the desk that
// serves the item's project, the agent that holds the item itself, or the
// platform's clean-up (stalebranches.go).
type giver struct {
	right     access.Right
	mustHold  bool
	id, agent string
	// finished: the item, and all below it, must be DONE or DROPPED.
	finished bool
	// quiet: the comment goes on the thread, but no event and no turn tells of it.
	quiet bool
}

func (s Service) giverOf(ctx context.Context, c caller.Caller, e store.Entity) (giver, error) {
	var g giver
	switch {
	case c.Has(caller.Admin):
		return g, nil
	case c.IsDeskMover():
		if !s.moverOf(ctx, c, e.ProjectID, false).deskServes(e.ProjectID) {
			return g, errNoGiver
		}
		return g, nil
	case !c.HasAny(caller.Agent, caller.AdminAgent):
		return g, errNoGiver
	}
	g.mustHold = true
	if c.NamesNoProject() {
		g.id = c.HolderID()
	} else {
		if g.id = agentOf(c); c.IsProjectAgent() {
			g.agent = s.projectAgentName(ctx, c, e.ProjectID)
		}
		if err := access.RequireProject(c, e.ProjectID); err != nil {
			return g, err
		}
	}
	if err := g.holds(e); err != nil {
		return g, err
	}
	var err error
	g.right, err = s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	return g, err
}

var errNoGiver = app.Errorf(http.StatusForbidden,
	"Only the agent that holds this item, the delivery desk of its project or a person with the admin role gives up a branch of it. Nothing was changed.")

func (g giver) holds(e store.Entity) error {
	if g.mustHold && !heldBy(e).isAgent(g.id, g.agent) {
		return errNoGiver
	}
	return nil
}

// still judges g again in the transaction of the first write, on the locked row.
func (g giver) still(ctx context.Context, q *store.Queries, itemID string) error {
	if err := g.right.Still(ctx, q); err != nil {
		return err
	}
	e, err := q.GetEntityForUpdate(ctx, itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound(itemID)
	}
	if err != nil {
		return err
	}
	if g.finished {
		open, err := unfinished(ctx, q, e)
		if err != nil {
			return err
		}
		if open {
			return errItemOpen
		}
	}
	return g.holds(e)
}

// place is where the git host has a branch: a repository of a project, each by
// its present name.
type place struct{ slug, repository string }

// seenBranch is what a caller saw of the branch before: it must still stand at
// head, or still be gone when head is "".
type seenBranch struct{ head string }

func (b seenBranch) still(head string, gone bool) bool {
	return gone == (b.head == "") && head == b.head
}

// giveUp gives up the branch of e that c asks for.
func (s Service) giveUp(ctx context.Context, c caller.Caller, e store.Entity, req apigen.GiveUpBranchRequest) (store.GivenUpBranch, error) {
	var none store.GivenUpBranch
	g, err := s.giverOf(ctx, c, e)
	if err != nil {
		return none, err
	}
	want, slug, err := s.branchToGiveUp(ctx, e, req)
	if err != nil {
		return none, err
	}
	author := commentAuthor(c)
	want.GivenUpBy = author
	if author != nil {
		want.GivenUpByName = s.authorName(ctx, e.ProjectID, *author)
	}
	return s.giveUpBranch(ctx, g, c, e, place{slug, want.Repository}, want, nil)
}

// giveUpBranch gives up the branch want of e, which the git host has at at. The
// row is written first, not confirmed yet: it counts once the git host said
// that it keeps the commit. So a call that broke off anywhere is completed by
// the same call again. seen, when not nil, is what the caller judged: a branch
// that is not so any more is refused as moved.
func (s Service) giveUpBranch(ctx context.Context, g giver, c caller.Caller, e store.Entity, at place, want store.GivenUpBranch, seen *seenBranch) (store.GivenUpBranch, error) {
	var none store.GivenUpBranch
	key := store.GetGivenUpBranchParams{EntityID: e.ID, RepositoryID: want.RepositoryID, Branch: want.Branch}
	for range giveUpTries {
		row, err := s.givenUpRow(ctx, key)
		if err != nil {
			return none, err
		}
		head, err := s.D.Githost.BranchHead(ctx, at.slug, at.repository, want.Branch)
		gone := errors.Is(err, githost.ErrNotFound)
		if err != nil && !gone {
			return none, s.notAnswered(ctx, err, "The git host does not say where branch `%s` of repository `%s` stands. Nothing was changed; try again.",
				want.Branch, want.Repository)
		}
		// Another call may have written between the two reads; then they do not belong together.
		again, err := s.givenUpRow(ctx, key)
		if err != nil {
			return none, err
		}
		if !sameGivenUp(row, again) {
			continue
		}
		if seen != nil && !seen.still(head, gone) {
			return none, movedFrom(want, cmp.Or(seen.head, "its deletion"))
		}
		switch {
		case gone && row == nil:
			return none, app.Errorf(http.StatusNotFound, "Repository `%s` has no branch `%s`.", want.Repository, want.Branch)
		case gone && row.KeptAt != nil:
			row.Repository = want.Repository
			return *row, nil
		case gone: // a call before deleted it and did not come to its end
			want.CommitSha = row.CommitSha
		default:
			want.CommitSha = head
			if err := s.requireOffReleases(ctx, want); err != nil {
				return none, err
			}
		}
		if !githost.CanKeep(want.Branch, want.CommitSha) {
			return none, errUnkeepable(want.Branch)
		}
		want.GivenUpAt = s.D.Clock()
		var confirmed *time.Time
		if row != nil {
			confirmed = row.KeptAt
		}
		claimed, err := s.claimGivenUp(ctx, g, want, confirmed)
		if err != nil {
			return none, err
		}
		if claimed {
			// From here on the caller may go: what the git host did has to be written down.
			return s.deleteAndKeep(context.WithoutCancel(ctx), g, c, e, at, want)
		}
	}
	return none, conflict("The same branch is given up by others at the same time. Look at the item and try again.")
}

func movedFrom(b store.GivenUpBranch, commit string) error {
	return &app.HTTPError{Status: http.StatusConflict, Code: BranchMoved, Message: fmt.Sprintf(
		"`%s` of repository `%s` moved on from %s in the meantime. Nothing was changed; look at it and ask again.", b.Branch, b.Repository, commit)}
}

func errUnkeepable(branch string) error {
	return app.Errorf(http.StatusBadRequest, "The git host could not be asked whether it keeps the last commit of `%s`: the name is too long, or has"+
		" other characters than A-Z a-z 0-9 . _ / -. Nothing was changed. Push the work under another name, or ask a person to delete the branch.", branch)
}

// branchToGiveUp is the branch req names, in its repository, and the slug of
// the project. It changes nothing.
func (s Service) branchToGiveUp(ctx context.Context, e store.Entity, req apigen.GiveUpBranchRequest) (store.GivenUpBranch, string, error) {
	out := store.GivenUpBranch{EntityID: e.ID, Branch: strings.TrimSpace(req.Branch), Reason: strings.TrimSpace(req.Reason),
		Repository: strings.TrimSpace(req.Repository)}
	if out.Reason == "" {
		return out, "", badRequest("Say why the branch is given up: reason is required.")
	}
	if out.Repository == "" {
		return out, "", badRequest("Name the repository of the branch: repository is required.")
	}
	name := s.qualifiedIDOf(ctx, e)
	if !dispatched(e.Archetype) || name == "" {
		return out, "", conflict("Only a ticket or an epic has branches: a " + strings.ToLower(e.Archetype) + " has none to give up.")
	}
	own := branchOf(e, name)
	if out.Branch == "" {
		out.Branch = own
	}
	if suffix, ours := strings.CutPrefix(out.Branch, own); !ours || suffix != "" && (len(suffix) < 2 || suffix[0] != '-') {
		return out, "", app.Errorf(http.StatusBadRequest, "`%s` is no branch of %s: that is `%s`, or `%s-` with a suffix.", out.Branch, name, own, own)
	}
	if !githost.CanKeep(out.Branch, strings.Repeat("0", 40)) {
		return out, "", errUnkeepable(out.Branch)
	}
	repos := s.repositoriesOf(e.ProjectID)
	if err := repos.read(ctx); err != nil {
		return out, "", s.notAnswered(ctx, err, "The project's repositories could not be read from the git host. Nothing was changed; try again.")
	}
	i := slices.IndexFunc(repos.rows, func(r githost.Repository) bool { return deref(r.Name) == out.Repository })
	if i < 0 {
		return out, "", app.Errorf(http.StatusNotFound, "Project %s has no repository named `%s`.", repos.slug, out.Repository)
	}
	out.RepositoryID = repos.rows[i].ID
	return out, repos.slug, nil
}

// notAnswered is the 503 of an answer another service owes.
func (s Service) notAnswered(ctx context.Context, err error, format string, args ...any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	text := fmt.Sprintf(format, args...)
	s.D.Log.Warn("a branch could not be given up", "error", err, "answered", text)
	return app.Errorf(http.StatusServiceUnavailable, "%s", text)
}

// requireOffReleases refuses a branch that a release request carries which may
// still move. A state this service does not know counts as such.
func (s Service) requireOffReleases(ctx context.Context, b store.GivenUpBranch) error {
	request, err := s.D.ReleasesOf().OpenCarrying(ctx, b.RepositoryID, b.Branch)
	if err != nil {
		return s.notAnswered(ctx, err, "qits-release does not say whether a release request carries `%s` of repository `%s`. Nothing was changed; try again.",
			b.Branch, b.Repository)
	}
	if request == "" {
		return nil
	}
	return &app.HTTPError{Status: http.StatusConflict, Code: BranchInRelease, Message: fmt.Sprintf(
		"Release request `%s` carries `%s` of repository `%s`. Move the branch off it or withdraw the request first; nothing was changed.",
		request, b.Branch, b.Repository)}
}

// givenUpRow is the row of a branch, confirmed or not; nil for none.
func (s Service) givenUpRow(ctx context.Context, key store.GetGivenUpBranchParams) (*store.GivenUpBranch, error) {
	row, err := s.q().GetGivenUpBranch(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func sameGivenUp(a, b *store.GivenUpBranch) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.CommitSha == b.CommitSha && (a.KeptAt == nil) == (b.KeptAt == nil) && (a.KeptAt == nil || a.KeptAt.Equal(*b.KeptAt))
}

// claimGivenUp writes the row of a branch about to be deleted; false when
// another call confirmed one since it was read as seen.
func (s Service) claimGivenUp(ctx context.Context, g giver, b store.GivenUpBranch, seen *time.Time) (claimed bool, _ error) {
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := g.still(ctx, q, b.EntityID); err != nil {
			return err
		}
		n, err := q.ClaimGivenUpBranch(ctx, store.ClaimGivenUpBranchParams{EntityID: b.EntityID, RepositoryID: b.RepositoryID,
			Repository: b.Repository, Branch: b.Branch, CommitSha: b.CommitSha, Reason: b.Reason, GivenUpBy: b.GivenUpBy,
			GivenUpByName: b.GivenUpByName, GivenUpAt: b.GivenUpAt, Seen: seen})
		claimed = n > 0
		return err
	})
	return claimed, err
}

// deleteAndKeep has the git host delete the claimed branch and keep its
// commit, checks that it does, and confirms the row with a comment on the thread.
func (s Service) deleteAndKeep(ctx context.Context, g giver, c caller.Caller, e store.Entity, at place, b store.GivenUpBranch) (store.GivenUpBranch, error) {
	var none store.GivenUpBranch
	err := s.D.Githost.GiveUpBranch(ctx, at.slug, at.repository, b.Branch, b.CommitSha)
	var refused *githost.StatusError
	switch {
	case errors.Is(err, githost.ErrNotFound):
		return none, s.notKept(ctx, e, b)
	case errors.As(err, &refused):
		s.dropClaim(ctx, b)
		switch {
		case refused.Code == githost.RefMoved:
			return none, movedFrom(b, b.CommitSha)
		case refused.Status == http.StatusConflict:
			return none, app.Errorf(http.StatusConflict, "The git host refuses to delete `%s` of repository `%s`: %s. Nothing was changed.",
				b.Branch, b.Repository, strings.TrimSuffix(cmp.Or(refused.Code, refused.Error()), "."))
		}
		return none, s.notAnswered(ctx, err, "The git host refused to delete `%s` of repository `%s`. Nothing was changed.", b.Branch, b.Repository)
	case err != nil:
		return none, unsettled{s.notAnswered(ctx, err, "The git host did not say whether it deleted `%s` of repository `%s` at commit %s. Send the same request again: it"+
			" completes the first one.", b.Branch, b.Repository, b.CommitSha)}
	}
	return s.confirmKept(ctx, g, c, e, at, b)
}

// confirmKept asks whether the git host keeps the commit of the deleted branch,
// since one from before qits-5025 does not, and confirms the row of it.
func (s Service) confirmKept(ctx context.Context, g giver, c caller.Caller, e store.Entity, at place, b store.GivenUpBranch) (store.GivenUpBranch, error) {
	var none store.GivenUpBranch
	switch kept, err := s.D.Githost.Keeps(ctx, at.slug, at.repository, b.Branch, b.CommitSha); {
	case err != nil:
		return none, unsettled{s.notAnswered(ctx, err, "`%s` of repository `%s` is deleted, but the git host did not say whether it keeps its last commit %s. Send the same"+
			" request again: it asks again.", b.Branch, b.Repository, b.CommitSha)}
	case !kept:
		return none, s.notKept(ctx, e, b)
	}
	now := s.D.Clock()
	b.KeptAt = &now
	var err error
	confirm := func(q *store.Queries) error {
		n, err := q.ConfirmGivenUpBranch(ctx, store.ConfirmGivenUpBranchParams{Repository: b.Repository, Reason: b.Reason, GivenUpBy: b.GivenUpBy,
			GivenUpByName: b.GivenUpByName, GivenUpAt: b.GivenUpAt, KeptAt: now, EntityID: b.EntityID, RepositoryID: b.RepositoryID,
			Branch: b.Branch, CommitSha: b.CommitSha})
		if err == nil && n == 0 {
			err = errGivenUpElsewhere
		}
		return err
	}
	if g.quiet {
		if _, _, err = s.writeComment(ctx, e, b.GivenUpBy, nil, givenUpComment(b), b.GivenUpBy, confirm); err == nil {
			s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
		}
	} else {
		_, err = s.addComment(ctx, c, e, givenUpComment(b), confirm)
	}
	switch {
	case err == nil:
		return b, nil
	case !errors.Is(err, errGivenUpElsewhere):
		return b, unsettled{err}
	}
	row, err := s.givenUpRow(ctx, store.GetGivenUpBranchParams{EntityID: b.EntityID, RepositoryID: b.RepositoryID, Branch: b.Branch})
	if err != nil {
		return none, err
	}
	if row == nil || row.KeptAt == nil || row.CommitSha != b.CommitSha {
		return none, &app.HTTPError{Status: http.StatusConflict, Code: BranchMoved, Message: fmt.Sprintf(
			"`%s` of repository `%s` was deleted at %s, which the git host keeps as `%s`, but it was pushed or given up by others at the same time."+
				" Look at it and ask again.", b.Branch, b.Repository, b.CommitSha, githost.KeptRef(b.Branch, b.CommitSha))}
	}
	return *row, nil // the same request at the same time: that one said it on the thread
}

// unsettled is an error after which it is not known what became of the branch,
// or not written down: its row is not confirmed yet.
type unsettled struct{ error }

func (u unsettled) Unwrap() error { return u.error }

func (s Service) dropClaim(ctx context.Context, b store.GivenUpBranch) {
	if err := s.q().DropGivenUpClaim(ctx, store.DropGivenUpClaimParams{EntityID: b.EntityID, RepositoryID: b.RepositoryID, Branch: b.Branch,
		CommitSha: b.CommitSha}); err != nil {
		s.D.Log.Warn("could not remove the unconfirmed row of a branch that is not given up; it counts for nothing", "item", b.EntityID,
			"branch", b.Branch, "error", err)
	}
}

// notKept is the refusal of a branch that is gone while the git host does not
// keep its commit. The thread gets the commit too: the answer may be lost.
func (s Service) notKept(ctx context.Context, e store.Entity, b store.GivenUpBranch) error {
	s.dropClaim(ctx, b)
	text := fmt.Sprintf("`%s` of repository `%s` is deleted, but the git host does not keep its last commit %s: it removes it about two weeks from now."+
		" The branch does not count as given up. If the work is still wanted, push it back from a clone that has it: `git push origin %s:refs/heads/%s`.",
		b.Branch, b.Repository, b.CommitSha, b.CommitSha, b.Branch)
	s.D.Log.Error("the git host deleted a branch and does not keep its last commit", "item", e.ID, "repository", b.Repository, "branch", b.Branch,
		"commit", b.CommitSha)
	author := platform
	s.say(ctx, e, text, &author)
	return &app.HTTPError{Status: http.StatusBadGateway, Code: BranchNotKept, Message: text}
}

func givenUpComment(b store.GivenUpBranch) string {
	return fmt.Sprintf("Gave up branch `%s` of repository `%s`: its work is not released. The branch is deleted; the git host keeps its last commit %s.\n\n"+
		"Reason: %s\n\n"+
		"To take it back, in a clone of `%s`:\n\n```\ngit fetch origin %s\ngit push origin FETCH_HEAD:refs/heads/%s\n```",
		b.Branch, b.Repository, b.CommitSha, b.Reason, b.Repository, githost.KeptRef(b.Branch, b.CommitSha), b.Branch)
}

// givenUpOf are the given-up branches of e as the item shows them, each with
// its repository's present name.
func (s Service) givenUpOf(ctx context.Context, e store.Entity) ([]GivenUpBranch, error) {
	rows, err := s.q().ListGivenUpBranches(ctx, e.ID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.RepositoryID
	}
	names := s.D.RepositoryNames(ctx, s.slugOf(ctx, e.ProjectID), ids...)
	out := make([]GivenUpBranch, len(rows))
	for i, r := range rows {
		out[i] = givenUpWire(r, cmp.Or(names[r.RepositoryID], r.Repository))
	}
	return out, nil
}

// forgetReturned removes the row of every given-up branch of a VERIFIED item
// that was pushed again, and says so on the thread: it is open work again. A
// branch the git host does not tell about waits for the next interval.
func (s Service) forgetReturned(ctx context.Context) {
	rows, err := s.q().ListGivenUpOfVerified(ctx)
	if err != nil {
		s.D.Log.Warn("could not list the given-up branches of the VERIFIED items; retried on the next interval", "error", err)
		return
	}
	projects := map[string]*projectRepositories{}
	for _, b := range rows {
		e, err := s.q().GetEntity(ctx, b.EntityID)
		if err != nil {
			continue
		}
		repos, ok := projects[e.ProjectID]
		if !ok {
			repos = s.repositoriesOf(e.ProjectID)
			projects[e.ProjectID] = repos
			if err := repos.read(ctx); err != nil {
				s.D.Log.Warn("could not read whether given-up branches were pushed again; retried on the next interval", "project", e.ProjectID, "error", err)
			}
		}
		i := slices.IndexFunc(repos.rows, func(r githost.Repository) bool { return r.ID == b.RepositoryID })
		if i < 0 { // not read, or the repository is gone
			continue
		}
		name := cmp.Or(deref(repos.rows[i].Name), b.RepositoryID)
		head, err := s.D.Githost.BranchHead(ctx, repos.slug, name, b.Branch)
		switch {
		case errors.Is(err, githost.ErrNotFound):
			continue
		case err != nil:
			s.D.Log.Warn("could not read whether a given-up branch was pushed again; retried on the next interval", "item", e.ID, "branch", b.Branch,
				"repository", name, "error", err)
			continue
		}
		s.forget(ctx, e, b, name, head)
	}
}

func (s Service) forget(ctx context.Context, e store.Entity, b store.GivenUpBranch, repository, head string) {
	author := platform
	text := fmt.Sprintf("Branch `%s` of repository `%s` was given up at commit %s and is there again, at commit %s. It is open work of this %s again:"+
		" ask for its release, or give it up again.", b.Branch, repository, b.CommitSha, head, strings.ToLower(e.Archetype))
	_, _, err := s.writeComment(ctx, e, &author, nil, text, &author, func(q *store.Queries) error {
		n, err := q.DeleteGivenUpBranch(ctx, store.DeleteGivenUpBranchParams{EntityID: b.EntityID, RepositoryID: b.RepositoryID, Branch: b.Branch, KeptAt: *b.KeptAt})
		if err == nil && n == 0 {
			err = errGivenUpElsewhere
		}
		return err
	})
	switch {
	case errors.Is(err, errGivenUpElsewhere): // given up again in the meantime
	case err != nil:
		s.D.Log.Warn("could not take back a given-up branch that is there again; retried on the next interval", "item", e.ID, "branch", b.Branch, "error", err)
	default:
		s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	}
}
