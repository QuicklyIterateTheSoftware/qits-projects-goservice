package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The stale branches of finished items (qits-5441): the platform's clean-up
// asks to give up every branch that belongs by its name to a DONE or DROPPED
// ticket or epic, has commits main lacks, and got none for StaleAfter. What is
// not known for sure keeps the branch.

const (
	// StaleAfter is how old the newest commit of a branch must be.
	StaleAfter = 14 * 24 * time.Hour
	// brokenAfter is how old a row that is not confirmed must be before a sweep
	// takes the removal that wrote it for broken off.
	brokenAfter = 5 * time.Minute
	// How many branches one sweep removes, and how many errors it names.
	defaultSweepLimit, maxSweepLimit = 50, 200
	maxSweepErrors                   = 20
)

// sweepTime is how long one sweep looks at branches; the clean-up run waits
// two minutes for an answer.
var sweepTime = 90 * time.Second

// SweepRunning is the code of the refusal of a second sweep at once.
const SweepRunning = "SWEEP_RUNNING"

var errItemOpen = conflict("The work item, or one below it, is not DONE or DROPPED any more. Nothing was changed.")

// The shapes of the API, as docs/openapi.yml has them.
type (
	staleReport = apigen.StaleBranchSweepReport
	keptReason  = apigen.KeptBranchReason
)

func (s Service) sweepStaleBranches(ctx context.Context, call apigen.SweepStaleBranchesCall) (none apigen.SweepStaleBranchesAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	if req.DryRun == nil {
		return none, badRequest("Say whether this is a dry run: dryRun is required.")
	}
	limit := defaultSweepLimit
	if req.Limit != nil {
		limit = int(*req.Limit)
	}
	if limit < 1 || limit > maxSweepLimit {
		return none, badRequest(fmt.Sprintf("limit must be from 1 to %d.", maxSweepLimit))
	}
	var report staleReport
	if *req.DryRun {
		report, err = s.sweepStale(ctx, true, limit)
	} else {
		err = s.inTx(ctx, func(q *store.Queries) error {
			// This transaction holds the lock alone; every write has its own.
			mine, err := q.TryStaleBranchSweep(ctx)
			if err != nil {
				return err
			}
			if !mine {
				return &app.HTTPError{Status: http.StatusConflict, Code: SweepRunning, Message: "Another call removes stale branches now. Nothing was changed."}
			}
			report, err = s.sweepStale(ctx, false, limit)
			return err
		})
	}
	if err != nil {
		return none, err
	}
	return apigen.SweepStaleBranches200(report), nil
}

// staleSweep is one sweep.
type staleSweep struct {
	Service
	dryRun bool
	limit  int
	report staleReport
	kept   map[keptReason]int
	// projects are all projects by slug, repos their repositories by id.
	projects map[string]store.Project
	repos    map[string]staleRepository
	// agents are the branches the ACTIVE agents work on.
	agents map[string]bool
}

type staleRepository struct {
	githost.Repository
	at place
}

// staleBranch is a branch that may go, and what was read of it.
type staleBranch struct {
	item   store.Entity
	name   string // the item's qualified id
	row    store.GivenUpBranch
	commit time.Time // of the newest commit that main lacks
	ahead  int
}

// errStopped ends a sweep that has still an answer.
var errStopped = errors.New("the sweep ends here")

func (s Service) sweepStale(caller context.Context, dryRun bool, limit int) (staleReport, error) {
	ctx, stop := context.WithTimeout(caller, sweepTime)
	defer stop()
	w := &staleSweep{Service: s, dryRun: dryRun, limit: limit, kept: map[keptReason]int{}, projects: map[string]store.Project{},
		repos: map[string]staleRepository{}, report: staleReport{DryRun: dryRun, RepositoriesExamined: 0, BranchesExamined: 0,
			Removed: []apigen.StaleBranch{}, Kept: []apigen.KeptBranchCount{}, Errors: []apigen.StaleBranchError{}, More: false}}
	err := w.run(ctx)
	switch {
	case caller.Err() != nil:
		return staleReport{}, caller.Err()
	case errors.Is(err, errStopped) || err != nil && ctx.Err() != nil:
		w.report.More = true
	case err != nil:
		return staleReport{}, err
	}
	for _, reason := range keptReasons {
		if n := w.kept[reason]; n > 0 {
			w.report.Kept = append(w.report.Kept, apigen.KeptBranchCount{Reason: reason, Count: int32(n)})
		}
	}
	s.D.Log.Info("looked for stale branches of finished items", "dryRun", dryRun, "examined", w.report.BranchesExamined,
		"removed", len(w.report.Removed), "errors", len(w.report.Errors), "more", w.report.More)
	return w.report, nil
}

// keptReasons are the reasons in the order they are looked at.
var keptReasons = []keptReason{apigen.KeptBranchReasonNoItem, apigen.KeptBranchReasonAmbiguousName, apigen.KeptBranchReasonMerged,
	apigen.KeptBranchReasonItemOpen, apigen.KeptBranchReasonYoung, apigen.KeptBranchReasonOlderThanItem, apigen.KeptBranchReasonTakenBack,
	apigen.KeptBranchReasonAgent, apigen.KeptBranchReasonInRelease, apigen.KeptBranchReasonMoved, apigen.KeptBranchReasonCannotKeep,
	apigen.KeptBranchReasonRefused, apigen.KeptBranchReasonUnreadable}

// run looks at every branch of every project, in a fixed order. An error once
// ctx is over is its end.
func (w *staleSweep) run(ctx context.Context) error {
	projects, err := w.q().ListProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		w.projects[p.Slug] = p
	}
	if w.agents, err = w.D.Agents().AgentBranches(ctx); err != nil {
		return w.notAnswered(ctx, err, "qits-workspaces does not say on which branches agents work. Nothing was changed; try again.")
	}
	var repos []staleRepository
	for _, p := range projects {
		rows, err := w.D.Githost.ProjectRepositories(ctx, p.Slug)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			w.failed(place{slug: p.Slug}, "", err)
			continue
		}
		slices.SortFunc(rows, func(a, b githost.Repository) int { return cmp.Compare(deref(a.Name), deref(b.Name)) })
		for _, r := range rows {
			// By its name where it has one, as the git host is asked everywhere.
			repo := staleRepository{r, place{p.Slug, cmp.Or(deref(r.Name), r.ID)}}
			repos = append(repos, repo)
			w.repos[r.ID] = repo
		}
	}
	if !w.dryRun {
		if err := w.completeBroken(ctx); err != nil {
			return err
		}
	}
	for _, r := range repos {
		branches, err := w.D.Githost.ListBranches(ctx, r.at.slug, r.at.repository)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			w.failed(r.at, "", err)
			continue
		}
		w.report.RepositoriesExamined++
		for _, b := range branches {
			if b.Name == r.Main() {
				continue
			}
			if !w.dryRun && len(w.report.Removed) >= w.limit {
				return errStopped
			}
			if err := w.look(ctx, r, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// failed notes what could not be read or was refused.
func (w *staleSweep) failed(at place, branch string, err error) {
	w.D.Log.Warn("a stale branch could not be told or removed; it stays", "project", at.slug, "repository", at.repository, "branch", branch, "error", err)
	if len(w.report.Errors) < maxSweepErrors {
		w.report.Errors = append(w.report.Errors, apigen.StaleBranchError{Project: at.slug, Repository: orNil(at.repository), Branch: orNil(branch), Error: err.Error()})
	}
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// look removes b when it is stale, else counts why it stays. An error ends the sweep.
func (w *staleSweep) look(ctx context.Context, r staleRepository, b githost.Branch) error {
	stale, why, err := w.judge(ctx, r, b)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	w.report.BranchesExamined++
	if err != nil {
		w.kept[apigen.KeptBranchReasonUnreadable]++
		w.failed(r.at, b.Name, err)
		return nil
	}
	if why != (keptReason{}) {
		w.kept[why]++
		return nil
	}
	if !w.dryRun {
		stale.row.Reason = w.reason(stale)
		why, err = w.remove(ctx, stale.item, r.at, stale.row, &seenBranch{b.Sha})
		if why != (keptReason{}) {
			w.kept[why]++
		}
		if err != nil || why != (keptReason{}) {
			return err
		}
	}
	w.removed(r.at, stale.name, stale.row, events.Raw(stale.commit))
	return nil
}

func (w *staleSweep) removed(at place, item string, b store.GivenUpBranch, last apigen.Instant) {
	w.report.Removed = append(w.report.Removed, apigen.StaleBranch{Project: at.slug, Repository: at.repository, Branch: b.Branch, Item: item,
		Commit: b.CommitSha, LastCommitAt: last, KeptRef: githost.KeptRef(b.Branch, b.CommitSha)})
	if !w.dryRun {
		w.D.Log.Info("removed a stale branch of a finished item", "item", item, "project", at.slug, "repository", at.repository, "branch", b.Branch,
			"commit", b.CommitSha)
	}
}

// reason is what the item's thread and its given-up branches say.
func (w *staleSweep) reason(b staleBranch) string {
	commits := "1 commit"
	if b.ahead != 1 {
		commits = strconv.Itoa(b.ahead) + " commits"
	}
	return fmt.Sprintf("The platform's clean-up: this %s is %s, the branch has %s that main lacks, and the newest is of %s, more than %d days ago.",
		strings.ToLower(b.item.Archetype), b.item.Status, commits, b.commit.UTC().Format(time.DateOnly), int(StaleAfter/(24*time.Hour)))
}

// judge tells whether b is stale: by its name and the database first, then by
// what other services say. An error keeps the branch.
func (w *staleSweep) judge(ctx context.Context, r staleRepository, b githost.Branch) (staleBranch, keptReason, error) {
	var none keptReason
	e, name, why, err := w.itemOfBranch(ctx, b.Name)
	out := staleBranch{item: e, name: name}
	if err != nil || why != none {
		return out, why, err
	}
	switch {
	case b.Ahead == nil || b.Sha == "":
		return out, none, errors.New("the git host does not say where the branch stands against main")
	case *b.Ahead == 0:
		return out, apigen.KeptBranchReasonMerged, nil
	}
	out.ahead = *b.Ahead
	if open, err := unfinished(ctx, w.q(), e); err != nil || open {
		return out, apigen.KeptBranchReasonItemOpen, err
	}
	if !githost.CanKeep(b.Name, b.Sha) {
		return out, apigen.KeptBranchReasonCannotKeep, nil
	}
	commits, err := w.D.Githost.UnmergedCommits(ctx, r.at.slug, r.at.repository, b.Sha)
	switch {
	case err != nil:
		return out, none, err
	case len(commits) == 0:
		return out, apigen.KeptBranchReasonMerged, nil
	case commits[0].Hash != b.Sha:
		return out, none, fmt.Errorf("the git host was asked for the commits of %s and answered those of %s", b.Sha, commits[0].Hash)
	}
	// The newest of all of them, since the last one can be dated back. One that
	// is dated ahead is young, for as long as it is.
	for _, c := range commits {
		if c.Date.IsZero() {
			return out, none, errors.New("the git host does not say when a commit of the branch was made")
		}
		if c.Date.After(out.commit) {
			out.commit = c.Date
		}
	}
	if w.D.Clock().Sub(out.commit) <= StaleAfter {
		return out, apigen.KeptBranchReasonYoung, nil
	}
	// A project's slug can be used again, and its numbers begin anew then.
	if out.commit.Before(e.CreatedAt) {
		return out, apigen.KeptBranchReasonOlderThanItem, nil
	}
	author := platform
	out.row = store.GivenUpBranch{EntityID: e.ID, RepositoryID: r.ID, Repository: r.at.repository, Branch: b.Name, CommitSha: b.Sha,
		GivenUpBy: &author, GivenUpByName: w.authorName(ctx, e.ProjectID, author)}
	if own := w.projects[r.at.slug]; own.ID != e.ProjectID {
		out.row.Repository = r.at.slug + "/" + r.at.repository
	}
	// No date says when a commit was pushed. But a branch that is there again
	// after it was given up was pushed after that, however old its commits are.
	given, err := w.givenUpRow(ctx, store.GetGivenUpBranchParams{EntityID: e.ID, RepositoryID: r.ID, Branch: b.Name})
	if err != nil {
		return out, none, err
	}
	if given != nil && given.KeptAt != nil && !out.commit.After(*given.KeptAt) {
		return out, apigen.KeptBranchReasonTakenBack, nil
	}
	if works, err := w.agentWorks(ctx, e, b.Name); err != nil || works {
		return out, apigen.KeptBranchReasonAgent, err
	}
	request, err := w.D.ReleasesOf().OpenCarrying(ctx, r.ID, b.Name)
	if err != nil || request != "" {
		return out, apigen.KeptBranchReasonInRelease, err
	}
	return out, none, nil
}

// agentWorks: an agent, of whatever item, works on the branch, or one of e's
// has not finished. An agent is OBSOLETE from VERIFIED on, also in its turn.
func (w *staleSweep) agentWorks(ctx context.Context, e store.Entity, branch string) (bool, error) {
	if w.agents[branch] {
		return true, nil
	}
	agents, err := w.D.Agents().ReadAgents(ctx, []workspaces.Item{w.itemOf(ctx, e)})
	if err == nil {
		agents, err = w.agentsOn(ctx, e, agents)
	}
	return slices.ContainsFunc(agents, func(a workspaces.Agent) bool { return a.Active() || a.Unfinished() != "" }), err
}

// itemNumber finds each place where a branch's name can say <slug>-<number>.
var itemNumber = regexp.MustCompile(`-[1-9][0-9]{0,17}`)

// itemOfBranch is the ticket or epic whose branch name is, by its name, and its
// qualified id. A slug may end with a number itself: when a name fits two
// projects, it is not known whose it is, also when one has no such item.
func (w *staleSweep) itemOfBranch(ctx context.Context, name string) (e store.Entity, qualifiedID string, why keptReason, err error) {
	kind, rest, _ := strings.Cut(name, "/")
	archetype := strings.ToUpper(kind)
	if kind != strings.ToLower(kind) || !dispatched(archetype) {
		return e, "", apigen.KeptBranchReasonNoItem, nil
	}
	var in store.Project
	var number int64
	for _, at := range itemNumber.FindAllStringIndex(rest, -1) {
		slug, n, ok := resolve.ParseQualified(rest[:at[1]])
		p, known := w.projects[slug]
		if !ok || !known || !app.BranchOfItem(kind+"/"+rest[:at[1]], name) {
			continue
		}
		if qualifiedID != "" {
			return e, "", apigen.KeptBranchReasonAmbiguousName, nil
		}
		in, number, qualifiedID = p, n, rest[:at[1]]
	}
	if qualifiedID == "" {
		return e, "", apigen.KeptBranchReasonNoItem, nil
	}
	e, err = w.q().GetEntityByNumber(ctx, store.GetEntityByNumberParams{ProjectID: in.ID, Number: number})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && e.Archetype != archetype {
		return e, "", apigen.KeptBranchReasonNoItem, nil
	}
	return e, qualifiedID, why, err
}

// unfinished: e, or an item below it, is not DONE or DROPPED.
func unfinished(ctx context.Context, q *store.Queries, e store.Entity) (bool, error) {
	over := func(status string) bool { return status == lifecycle.Done || status == lifecycle.Dropped }
	if !over(e.Status) {
		return true, nil
	}
	below, err := descendants(ctx, q, e.ID)
	return slices.ContainsFunc(below, func(r *row) bool { return !over(r.Status) }), err
}

// remove gives up a branch in the platform's name. When it stays, why says so.
// An error ends the sweep: the git host deleted a branch and keeps nothing, or
// did not say what it did, and would do the same to the next one.
func (w *staleSweep) remove(ctx context.Context, e store.Entity, at place, b store.GivenUpBranch, seen *seenBranch) (why keptReason, _ error) {
	// A removal that is only completed is not judged again: the branch is gone.
	g := giver{quiet: true, finished: seen.head != ""}
	_, err := w.giveUpBranch(ctx, g, caller.Caller{}, e, at, b, seen)
	if err == nil {
		return why, nil
	}
	var refused *app.HTTPError
	var open unsettled
	said := errors.As(err, &refused)
	switch {
	case said && refused.Code == BranchNotKept:
		var before []string
		for _, r := range w.report.Removed {
			before = append(before, r.Project+"/"+r.Repository+" "+r.Branch)
		}
		text := refused.Message + " The clean-up ended here, so that no other branch is lost."
		if len(before) > 0 {
			text += fmt.Sprintf(" It removed %d before, whose commits are kept: %s.", len(before), strings.Join(before, ", "))
		}
		return why, &app.HTTPError{Status: refused.Status, Code: refused.Code, Message: text}
	case errors.As(err, &open):
		w.failed(at, b.Branch, err)
		return apigen.KeptBranchReasonUnreadable, errStopped
	case ctx.Err() != nil:
		return apigen.KeptBranchReasonUnreadable, ctx.Err()
	case said && refused.Code == BranchInRelease:
		return apigen.KeptBranchReasonInRelease, nil
	case said && refused.Code == BranchMoved:
		return apigen.KeptBranchReasonMoved, nil
	case errors.Is(err, errItemOpen):
		return apigen.KeptBranchReasonItemOpen, nil
	case said && refused.Missing == app.NoSuchEntity:
		return apigen.KeptBranchReasonNoItem, nil
	}
	w.failed(at, b.Branch, err)
	if said && refused.Status == http.StatusConflict {
		return apigen.KeptBranchReasonRefused, nil
	}
	return apigen.KeptBranchReasonUnreadable, nil
}

// completeBroken ends the removals that an earlier sweep began and did not
// confirm. A branch that is still there is judged like any other afterwards:
// at the row's commit it was never deleted, and the row goes; at another one it
// was pushed again after the deletion, whose commit is confirmed if it is kept.
func (w *staleSweep) completeBroken(ctx context.Context) error {
	rows, err := w.q().ListBrokenGiveUps(ctx, store.ListBrokenGiveUpsParams{GivenUpBy: platform, Before: w.D.Clock().Add(-brokenAfter)})
	if err != nil {
		return err
	}
	for _, b := range rows {
		if len(w.report.Removed) >= w.limit {
			return errStopped
		}
		r, known := w.repos[b.RepositoryID]
		if !known { // not read, or the repository is gone
			continue
		}
		e, err := w.q().GetEntity(ctx, b.EntityID)
		if errors.Is(err, pgx.ErrNoRows) { // deleted just now, and the row with it
			continue
		}
		if err != nil {
			return err
		}
		switch head, err := w.D.Githost.BranchHead(ctx, r.at.slug, r.at.repository, b.Branch); {
		case err == nil && head == b.CommitSha:
			w.dropClaim(ctx, b)
			continue
		case err == nil:
			switch kept, err := w.D.Githost.Keeps(ctx, r.at.slug, r.at.repository, b.Branch, b.CommitSha); {
			case err != nil:
				w.failed(r.at, b.Branch, err)
			case kept:
				if _, err := w.confirmKept(context.WithoutCancel(ctx), giver{quiet: true}, caller.Caller{}, e, r.at, b); err != nil {
					w.failed(r.at, b.Branch, err)
				}
			default: // never deleted by the sweep, or replaced by the push
				w.dropClaim(ctx, b)
			}
			continue
		case ctx.Err() != nil:
			return ctx.Err()
		case !errors.Is(err, githost.ErrNotFound):
			w.failed(r.at, b.Branch, err)
			continue
		}
		why, err := w.remove(ctx, e, r.at, b, &seenBranch{})
		if err != nil {
			return err
		}
		if why == (keptReason{}) {
			w.removed(r.at, w.qualifiedIDOf(ctx, e), b, nil)
		}
	}
	return nil
}
