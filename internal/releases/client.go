// Package releases calls qits-release-service for the phase advance and
// ticket completion flows (app.ReleaseRequests, qits-3397), and for the
// desk triggers' read of a release request (qits-4031).
package releases

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// BranchLister reads the branches of a project's repository on the githost, and
// whether the githost still has a repository.
type BranchLister interface {
	ListBranches(ctx context.Context, slug, repository string) ([]githost.Branch, error)
	Repository(ctx context.Context, repoID string) (githost.Repository, error)
	// Contains tells whether the commit is in the history of the ref in.
	Contains(ctx context.Context, slug, repository, commit, in string) (bool, error)
}

// Client implements app.ReleaseRequests against qits-release-service.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Githost BranchLister
}

// New returns a client for qits-release-service at base.
func New(base string, tokens httpx.TokenSource, gh BranchLister) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{
		BaseURL: base,
		HTTP:    &http.Client{Transport: t, Timeout: 60 * time.Second},
		Githost: gh,
	}
}

type requestSummary struct {
	QualifiedID string `json:"qualifiedId"`
	State       string `json:"state"`
	Version     string `json:"version"`
	Detail      string `json:"detail"`
	// Sources are the request's branches.
	Sources []requestSource `json:"sources"`
}

// requestSource is one branch of a release request; HeadSha is its commit in
// the last fold that used it, "" before the first.
type requestSource struct {
	Name    string `json:"name"`
	HeadSha string `json:"headSha"`
}

// endedState tells whether a request in state is over.
func endedState(state string) bool {
	switch state {
	case "FINALIZED", "WITHDRAWN", "DECLINED", "OBSOLETE", "SUPERSEDED":
		return true
	}
	return false
}

// OpenCarrying returns the qualified id of the open release request on
// repositoryID naming branch as a source, or "" when none does.
func (c *Client) OpenCarrying(ctx context.Context, repositoryID, branch string) (string, error) {
	reqs, err := c.listRepositoryRequests(ctx, repositoryID, "")
	if err != nil {
		return "", err
	}
	for _, r := range reqs {
		if endedState(r.State) {
			continue
		}
		for _, s := range r.Sources {
			if s.Name == branch {
				return r.QualifiedID, nil
			}
		}
	}
	return "", nil
}

// OpenOfItem is an open release request of the project, in any repository,
// that carries a branch of the item whose wrapper branch is given: that name,
// or it with a suffix (ticket/x-47-pact, never ticket/x-471). "" for none.
func (c *Client) OpenOfItem(ctx context.Context, projectID, wrapperBranch string) (qid, branch string, err error) {
	reqs, err := c.listRequests(ctx, "/release/api/projects/"+url.PathEscape(projectID)+"/release-requests")
	if err != nil {
		return "", "", err
	}
	for _, r := range reqs {
		if endedState(r.State) {
			continue
		}
		for _, s := range r.Sources {
			if s.Name == wrapperBranch || strings.HasPrefix(s.Name, wrapperBranch+"-") {
				return r.QualifiedID, s.Name, nil
			}
		}
	}
	return "", "", nil
}

// target is a branch of an item in one repository.
type target struct{ repoID, branch string }

// ReleaseVerified asks qits-release-service to release the branches of a
// VERIFIED item that no request carries and whose commit is not released,
// non-wrapper repositories first and the wrapper last, and says whether
// anything is left to release (qits-4666). The branches are the ones the
// item's agents pushed, the item's in the wrapper, and those the delivery
// ledger names in the project; the last are only looked at, since no agent of
// the item reported them. All of it is about the one project of item.
func (c *Client) ReleaseVerified(ctx context.Context, item app.VerifiedItem) (app.Released, error) {
	var out app.Released
	hold := func(format string, args ...any) { out.Held = append(out.Held, fmt.Sprintf(format, args...)) }
	withdrew := func(format string, args ...any) {
		hold(format, args...)
		out.Withdrawn = append(out.Withdrawn, out.Held[len(out.Held)-1])
	}
	fail := func(cause error, format string, args ...any) {
		hold(format, args...)
		out.Failed, out.Cause = true, errors.Join(out.Cause, cause)
	}
	// The sentences name the project where it is not the item's own.
	at := func(branch string) string { return "`" + branch + "`" }
	shown := func(repoID string) string { return cmp.Or(item.Repositories[repoID], repoID) }
	// An item's branch in another project's repository cannot be given up, and
	// only a person or an admin agent may delete one (qits-5460).
	unwanted := "give the branch up (`qits work branch give-up`)"
	if item.InProject != "" {
		at = func(branch string) string { return "`" + branch + "` in project `" + item.InProject + "`" }
		shown = func(repoID string) string { return item.InProject + "/" + cmp.Or(item.Repositories[repoID], repoID) }
		unwanted = "have a person or an admin agent delete the branch"
	}
	nameOf := func(repoID string) string { return cmp.Or(item.Repositories[repoID], repoID) }
	idOf := make(map[string]string, len(item.Repositories))
	for id := range item.Repositories {
		idOf[nameOf(id)] = id
	}

	var targets []target
	ours := map[target]bool{}
	add := func(t target, isOurs bool) {
		if t.repoID == "" || t.branch == "" {
			return
		}
		if _, ok := ours[t]; !ok {
			targets = append(targets, t)
			ours[t] = isOurs && !item.ReadOnly
		}
	}
	for _, b := range item.Branches {
		add(target{b.RepositoryID, b.Branch}, true)
	}
	wrapper := target{item.WrapperRepositoryID, item.WrapperBranch}
	add(wrapper, !item.Fixed)
	late := map[target]bool{}
	for _, l := range item.Late {
		t := target{l.RepositoryID, l.Branch}
		late[t] = true
		add(t, false)
	}
	ledger := map[string][]deliveryRow{}
	rowOf := func(t target) (*deliveryRow, error) {
		rows, ok := ledger[t.branch]
		if !ok {
			var err error
			if rows, err = c.deliveries(ctx, item.ProjectID, "", t.branch); err != nil {
				return nil, err
			}
			ledger[t.branch] = rows
		}
		return deliveryOf(rows, nameOf(t.repoID)), nil
	}
	var renamed []string // the branches the ledger has in a repository the project has not, or no more by that name
	const unreadLedger = "qits-release could not say where %s stands, so its release was not asked for."
	if item.WrapperBranch != "" {
		if _, err := rowOf(wrapper); err != nil {
			fail(err, unreadLedger, at(item.WrapperBranch))
			return out, nil
		}
		for _, d := range ledger[item.WrapperBranch] {
			repoID, known := idOf[d.Repository]
			if !known && !slices.Contains(renamed, item.WrapperBranch) {
				renamed = append(renamed, item.WrapperBranch)
			}
			add(target{repoID, item.WrapperBranch}, false)
		}
	}
	for _, l := range item.Listed {
		if l.RepositoryID == "" && !slices.Contains(renamed, l.Branch) {
			renamed = append(renamed, l.Branch)
		}
		add(target{l.RepositoryID, l.Branch}, false)
	}
	// The branches are read before anything is asked for: a repository whose
	// branches cannot be read is not one without them (qits-4626).
	heads := map[target]githost.Branch{}
	read := map[string]bool{}
	readBranches := func(repoID string) bool {
		if read[repoID] {
			return true
		}
		read[repoID] = true
		var branches []githost.Branch
		err := githost.Insist(ctx, func() (err error) { branches, err = c.branchesOf(ctx, item, repoID); return err })
		if err != nil {
			fail(err, "The branches of repository `%s` could not be read from the git host, so no release was asked for.", shown(repoID))
			return false
		}
		for _, b := range branches {
			heads[target{repoID, b.Name}] = b
			if repoID == item.WrapperRepositoryID && item.WrapperBranch != "" && strings.HasPrefix(b.Name, item.WrapperBranch+"-") {
				add(target{repoID, b.Name}, false) // a suffix can mean that it is held back
			}
		}
		return true
	}
	for i := 0; i < len(targets) && c.Githost != nil; i++ { // targets grows by the wrapper's branches
		if !readBranches(targets[i].repoID) {
			return out, nil
		}
	}
	// The ledger keeps the name a repository had at the branch's last step, and
	// a rename or an archiving changes it. So the branch is looked for in all
	// repositories of the project: where none has it, the repository is gone.
	if len(renamed) > 0 && c.Githost != nil {
		for _, repoID := range slices.Sorted(maps.Keys(item.Repositories)) {
			if !readBranches(repoID) {
				return out, nil
			}
			for _, branch := range renamed {
				if t := (target{repoID, branch}); heads[t].Name != "" {
					add(t, false)
				}
			}
		}
	}
	slices.SortStableFunc(targets, func(a, b target) int {
		last := func(t target) int {
			if t.repoID == item.WrapperRepositoryID {
				return 1
			}
			return 0
		}
		return last(a) - last(b)
	})

	moved := !item.Again && !item.ReadOnly // somebody moved the item to VERIFIED now
	var asked, carried []string
	left := false
	for _, t := range targets {
		head, exists := heads[t]
		branch := app.ItemBranch{RepositoryID: t.repoID, Branch: t.branch}
		exists = exists || c.Githost == nil && slices.Contains(item.Branches, branch)
		if !exists && slices.Contains(item.GivenUp, branch) {
			continue // somebody said that it is never released, and it was not pushed again
		}
		if ours[t] && head.Sha != "" {
			if out.Heads == nil {
				out.Heads = map[app.ItemBranch]string{}
			}
			out.Heads[branch] = head.Sha
		}
		row, err := rowOf(t)
		var where standing
		var qid, detail string
		if err == nil {
			where, qid, detail, err = c.standingOf(ctx, item.ProjectID, t, row, head, exists)
		}
		if err != nil {
			fail(err, unreadLedger, at(t.branch))
			continue
		}
		external := app.IsExternal(t.branch)
		if where == lost && !external || where == withdrawn && !exists && t == wrapper && !moved {
			merged, err := c.onMain(ctx, item, t, row)
			if err != nil {
				fail(err, "The git host could not say whether `%s` in repository `%s` reached main, so no release was asked for.", t.branch, shown(t.repoID))
				continue
			}
			if merged {
				where = settled
			}
		}
		// This move asks anew for what the one who makes it withdrew, and, when
		// it is not the first one, for any other. A withdrawal with a reason does
		// not say whose it is.
		if where == withdrawn && exists && ours[t] && !item.Again &&
			(detail == withdrawnBy+item.Requester || !slices.Contains(item.FirstTime, branch)) {
			if out.Reopened == nil {
				out.Reopened = map[app.ItemBranch]string{}
			}
			out.Reopened[branch] = qid
		}
		without := unwanted
		if external {
			without = "have whoever works on the branch delete it"
		}
		switch {
		case where == settled:
			out.Taken = append(out.Taken, branch)
			continue
		case where == underway:
			out.Taken = append(out.Taken, branch)
			left = true
			carried = append(carried, fmt.Sprintf("`%s` (%s)", qid, at(t.branch)))
			continue
		case where == withdrawn && !exists && t == wrapper && !moved:
			withdrew("Release request `%s` of %s was withdrawn and the branch is gone, which does not say that its work reached main."+
				" Push the branch again and ask for its release, or drop the item.", qid, at(t.branch))
			continue
		case where == lost && !external:
			withdrew("`%s` in repository `%s` was deleted while release request `%s` carried it, and nothing shows that its work is on main."+
				" If it is needed, push the branch again and ask for its release; if not, push main's commit as that branch, and the platform goes on.",
				t.branch, shown(t.repoID), qid)
			continue
		case !exists: // whoever worked on an external branch may delete it
			continue
		case external && where == unasked:
			hold("`%s` in repository `%s` is not released, so this %s stays VERIFIED. The platform never asks for the release of an `external/` branch:"+
				" whoever works on it does, or deletes it.", t.branch, shown(t.repoID), strings.ToLower(item.Archetype))
			continue
		case where == withdrawn && cmp.Or(out.Reopened[branch], item.Reopen[branch]) != qid:
			withdrew("Release request `%s` of `%s` in repository `%s` was withdrawn, so the platform does not ask for it again."+
				" Ask for its release, or "+without+" if it needs none.", qid, t.branch, shown(t.repoID))
			continue
		case late[t] || ours[t] && item.Commits[branch] != "" && head.Sha != "" && head.Sha != item.Commits[branch]:
			noun := strings.ToLower(item.Archetype)
			hold("The platform does not ask for the release of `%s` in repository `%s`: it was not there when this "+noun+" was moved to VERIFIED,"+
				" has changed since, or was asked for already. To release it as it is now, move the "+noun+" back and to VERIFIED again, or ask for its release;"+
				" or "+unwanted+" if it needs none.", t.branch, shown(t.repoID))
			continue
		case !ours[t]:
			hold("No release request carries `%s` in repository `%s`. Ask for its release, or "+unwanted+" if it needs none.",
				t.branch, shown(t.repoID))
			continue
		}
		if item.Wait {
			out.Waiting, left = true, true
			continue
		}
		qid, refusal, err := c.openOrJoin(ctx, t.repoID, t.branch)
		switch {
		case err != nil:
			fail(err, "qits-release could not be asked to release `%s` in repository `%s`.", t.branch, shown(t.repoID))
		case refusal != "":
			hold("qits-release refuses to release `%s` in repository `%s`: %s", t.branch, shown(t.repoID), refusal)
		default:
			left = true
			out.Taken = append(out.Taken, branch)
			asked = append(asked, fmt.Sprintf("`%s` (%s)", qid, at(t.branch)))
		}
	}
	// Somebody else may have put a branch of the item on a request, one that
	// no agent of it reported (qits-4802).
	if !left && len(out.Held) == 0 && item.WrapperBranch != "" {
		qid, branch, err := c.OpenOfItem(ctx, item.ProjectID, item.WrapperBranch)
		switch {
		case err != nil:
			fail(err, "qits-release could not say which open release requests carry a branch of %s.", at(item.WrapperBranch))
		case qid != "":
			left = true
			carried = append(carried, fmt.Sprintf("`%s` (%s)", qid, at(branch)))
		}
	}
	out.NothingToRelease = !left && len(out.Held) == 0

	var parts []string
	if len(asked) > 0 {
		parts = append(parts, "Asked qits-release to release "+strings.Join(asked, ", ")+".")
	}
	if moved {
		if len(carried) > 0 {
			parts = append(parts, "Already on a release request: "+strings.Join(carried, ", ")+".")
		}
		if len(item.OutOfScope) > 0 {
			parts = append(parts, "Branches outside this item's scope were not released: "+strings.Join(item.OutOfScope, ", ")+".")
		}
		if out.NothingToRelease && !item.Elsewhere && len(parts) == 0 {
			parts = append(parts, "Nothing was left to release for this "+strings.ToLower(item.Archetype)+".")
		}
	}
	out.Sentence = strings.Join(parts, " ")
	return out, nil
}

// branchesOf reads the branches of a repository of the item's project. One that
// the project's list does not hold has none only when the githost knows its id
// no more; the id is asked for, as only it tells that it is the same repository.
func (c *Client) branchesOf(ctx context.Context, item app.VerifiedItem, repoID string) ([]githost.Branch, error) {
	name, listed := item.Repositories[repoID]
	if !listed {
		switch _, err := c.Githost.Repository(ctx, repoID); {
		case errors.Is(err, githost.ErrNotFound):
			return nil, nil
		case err != nil:
			return nil, err
		}
		return nil, fmt.Errorf("githost: it has the repository %s, but not in the list of project %s", repoID, item.ProjectSlug)
	}
	return c.Githost.ListBranches(ctx, item.ProjectSlug, cmp.Or(name, repoID))
}

// standing is where a branch stands with qits-release.
type standing int

const (
	unasked   standing = iota // no request carries the branch at its commit
	underway                  // a request carries it, and has not ended
	settled                   // its commit is released, or adds nothing to main
	withdrawn                 // its request was withdrawn with something to release
	lost                      // it was deleted, and its request goes on or ended without it
)

// standingOf is where t stands, by its ledger row, else by the repository's
// requests that name it, and the request concerned. head is the branch at the
// git host; its commit may be unknown. A new request for a commit that is released already would
// be a second one: qits-release looks for open requests only.
func (c *Client) standingOf(ctx context.Context, projectID string, t target, row *deliveryRow, head githost.Branch, exists bool) (where standing, qid, detail string, err error) {
	var ended *requestSummary
	// The row stays when the branch is taken off its request, so only the request
	// says whether it still carries the branch (qits-5549).
	if row != nil && row.QualifiedID != nil && !slices.Contains([]string{"PUSHED", "LIVE", "WITHDRAWN"}, row.Step) {
		qid = *row.QualifiedID
		r, err := c.projectRequest(ctx, projectID, qid)
		if err != nil {
			return unasked, "", "", err
		}
		released := row.Version != nil && strings.TrimSpace(*row.Version) != ""
		switch {
		case r == nil || len(r.Sources) == 0 || slices.ContainsFunc(r.Sources, func(s requestSource) bool { return s.Name == t.branch }),
			released && !endedState(r.State):
			return underway, qid, "", nil
		case released && r.State == "FINALIZED" && !exists:
			return settled, qid, "", nil
		case !exists:
			return lost, qid, "", nil
		}
		row, qid = nil, "" // it is there again: the other requests say more
	}
	switch {
	case row != nil && row.Step == "PUSHED" && !exists:
	// A row that does not name its request says too little, and a push makes
	// one PUSHED whose request was withdrawn.
	case row == nil || row.QualifiedID == nil || row.Step == "PUSHED":
		reqs, err := c.listRepositoryRequests(ctx, t.repoID, "all")
		if err != nil {
			return unasked, "", "", err
		}
		for _, r := range reqs { // the ended ones newest first
			if !slices.ContainsFunc(r.Sources, func(s requestSource) bool { return s.Name == t.branch }) {
				continue
			}
			if !endedState(r.State) {
				return underway, r.QualifiedID, "", nil
			}
			if ended == nil {
				ended = &r
			}
		}
		if ended == nil {
			break
		}
		qid = ended.QualifiedID
	case row.Step == "LIVE" && !exists:
		return settled, "", "", nil
	default: // LIVE or WITHDRAWN
		qid = *row.QualifiedID
		ended = &requestSummary{State: "FINALIZED"}
		if row.Step == "WITHDRAWN" {
			ended.State = "WITHDRAWN"
		}
		r, err := c.projectRequest(ctx, projectID, qid)
		if err != nil {
			return unasked, "", "", err
		}
		if r != nil {
			ended.Detail, ended.Sources = r.Detail, r.Sources
		}
	}
	if ended == nil {
		if !exists || head.Ahead != nil && *head.Ahead == 0 { // it adds nothing to main
			return settled, "", "", nil
		}
		return unasked, "", "", nil
	}
	// A branch that only took main in after its release has another commit, and
	// nothing to release.
	same := !exists || head.Sha == "" || head.Ahead != nil && *head.Ahead == 0 || !slices.ContainsFunc(ended.Sources, func(s requestSource) bool {
		return s.Name == t.branch && s.HeadSha != "" && s.HeadSha != head.Sha
	})
	switch {
	case ended.State == "FINALIZED" && same, ended.State == "WITHDRAWN" && withdrawnEmpty(ended.Detail) && same:
		return settled, qid, "", nil
	case ended.State == "WITHDRAWN" && !withdrawnEmpty(ended.Detail):
		return withdrawn, qid, ended.Detail, nil
	}
	return unasked, qid, "", nil
}

// onMain tells whether main has the deleted branch t's last commit: the commit
// qits-release recorded when the branch was deleted, or else the commit the
// branch stood at when the item was moved to VERIFIED; false when neither is
// known.
func (c *Client) onMain(ctx context.Context, item app.VerifiedItem, t target, row *deliveryRow) (bool, error) {
	var commit string
	if row != nil && row.DeletedCommit != nil {
		commit = strings.TrimSpace(*row.DeletedCommit)
	}
	if commit == "" {
		commit = strings.TrimSpace(item.Commits[app.ItemBranch{RepositoryID: t.repoID, Branch: t.branch}])
	}
	if commit == "" || c.Githost == nil {
		return false, nil
	}
	var repo githost.Repository
	err := githost.Insist(ctx, func() (err error) {
		repo, err = c.Githost.Repository(ctx, t.repoID)
		return err
	})
	if errors.Is(err, githost.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var contains bool
	err = githost.Insist(ctx, func() (err error) {
		contains, err = c.Githost.Contains(ctx, item.ProjectSlug, cmp.Or(item.Repositories[t.repoID], t.repoID), commit, repo.Main())
		return err
	})
	if err != nil {
		return false, err
	}
	return contains, nil
}

// WrapperEnded checks whether the wrapper release request carrying branch has
// ended (Java TicketWrapperDone.settled and reconciled). The wrapper's
// ledger row decides when there is one: LIVE is FINALIZED, WITHDRAWN with
// its request withdrawn as the empty wrapper is EMPTY, and every other row
// has not ended — the git host's DELETED_MERGED proof is not made here, and
// NO_BRANCH is for a branch with no row at all, as in Java. With no row, the
// repository's requests naming branch and the githost's branches decide.
func (c *Client) WrapperEnded(ctx context.Context, projectID, projectSlug, wrapperRepositoryID, branch string) (app.WrapperEnding, error) {
	held, err := c.ledgerRow(ctx, projectID, githost.WrapperName(projectSlug), branch)
	if err != nil {
		return app.WrapperEnding{}, err
	}
	if held != nil {
		row := held.wrapperRow()
		// Only a WITHDRAWN row needs its request: the empty wrapper's proof.
		if row.Step == "WITHDRAWN" && row.QualifiedID != nil {
			if row.Request, err = c.wrapperRequest(ctx, projectID, *row.QualifiedID); err != nil {
				return app.WrapperEnding{}, err
			}
		}
		ended, _ := row.Ended()
		return ended, nil
	}
	reqs, err := c.listRepositoryRequests(ctx, wrapperRepositoryID, "all")
	if err != nil {
		return app.WrapperEnding{}, err
	}
	for _, r := range reqs {
		matched := false
		for _, s := range r.Sources {
			if s.Name == branch {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		switch r.State {
		case "FINALIZED":
			return app.WrapperEnding{Ending: "FINALIZED", QualifiedID: r.QualifiedID, Version: r.Version}, nil
		case "WITHDRAWN":
			if withdrawnEmpty(r.Detail) {
				return app.WrapperEnding{Ending: "EMPTY", QualifiedID: r.QualifiedID}, nil
			}
		case "DECLINED", "OBSOLETE", "SUPERSEDED":
		default:
			return app.WrapperEnding{}, nil
		}
	}
	if c.Githost != nil {
		// A ticket is closed on NO_BRANCH: only a list without the branch is one.
		branches, err := c.Githost.ListBranches(ctx, projectSlug, githost.WrapperName(projectSlug))
		if err != nil {
			return app.WrapperEnding{}, err
		}
		if !slices.ContainsFunc(branches, func(b githost.Branch) bool { return b.Name == branch }) {
			return app.WrapperEnding{Ending: "NO_BRANCH"}, nil
		}
	}
	return app.WrapperEnding{}, nil
}

// WrapperRow is the wrapper repository's ledger row for branch and the
// request it names, read off qits-release; nil when there is no row. A
// request qits-release no longer knows leaves Request nil.
func (c *Client) WrapperRow(ctx context.Context, projectID, projectSlug, branch string) (*app.WrapperRow, error) {
	held, err := c.ledgerRow(ctx, projectID, githost.WrapperName(projectSlug), branch)
	if err != nil || held == nil {
		return nil, err
	}
	row := held.wrapperRow()
	if row.QualifiedID != nil {
		if row.Request, err = c.wrapperRequest(ctx, projectID, *row.QualifiedID); err != nil {
			return nil, err
		}
	}
	return &row, nil
}

// deliveryRow is one row of qits-release's branch deliveries
// (BranchDeliveryRow there).
type deliveryRow struct {
	// Repository is the repository's name, which follows a rename (qits-5157)
	// and is unique in its project only; its id when it has no name.
	Repository string `json:"repository"`
	Step       string `json:"step"`
	// QualifiedID names the request that carries the branch; nil on PUSHED.
	QualifiedID *string `json:"qualifiedId"`
	Version     *string `json:"version"`
	// DeletedCommit is the commit the branch stood at when qits-githost last
	// deleted it; nil when not deleted since last pushed or not recorded.
	DeletedCommit *string `json:"deletedCommit"`
	// ChangedAt is when the step was written.
	ChangedAt time.Time `json:"changedAt"`
}

func (d deliveryRow) wrapperRow() app.WrapperRow {
	return app.WrapperRow{Step: d.Step, QualifiedID: d.QualifiedID, Version: d.Version}
}

// ItemBranches are the branches of the work item with this wrapper branch in
// every project, as the delivery ledger names them. A qits-release that has not
// this read answers a 404, which is an error like any other: what it does not
// say is not known.
func (c *Client) ItemBranches(ctx context.Context, wrapperBranch string) ([]app.ListedBranch, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/release/api/branch-deliveries/family?"+url.Values{"branch": {wrapperBranch}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Deliveries *[]struct {
			deliveryRow
			ProjectSlug string `json:"projectSlug"`
			// ProjectID is read only where the slug is not known, as in an old row.
			ProjectID string `json:"projectId"`
			Branch    string `json:"branch"`
		} `json:"deliveries"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a branch family that is no JSON: %w", err)
	}
	if answer.Deliveries == nil {
		return nil, errors.New("release: a branch family without its deliveries")
	}
	out := make([]app.ListedBranch, 0, len(*answer.Deliveries))
	for _, d := range *answer.Deliveries {
		if d.ProjectSlug != "" {
			d.ProjectID = ""
		}
		if d.ProjectSlug == "" && d.ProjectID == "" || d.Repository == "" || d.Branch == "" {
			return nil, errors.New("release: a delivery of a branch family names no project, repository or branch")
		}
		if app.BranchOfItem(wrapperBranch, d.Branch) {
			out = append(out, app.ListedBranch{ProjectSlug: d.ProjectSlug, ProjectID: d.ProjectID, Repository: d.Repository, Branch: d.Branch, Row: d.wrapperRow(), ChangedAt: d.ChangedAt})
		}
	}
	return out, nil
}

// ledgerRow is the delivery ledger's row of branch in the project's repository
// of that name; nil when there is none. Any answer but a 200 is an error.
func (c *Client) ledgerRow(ctx context.Context, projectID, repository, branch string) (*deliveryRow, error) {
	rows, err := c.deliveries(ctx, projectID, repository, branch)
	if err != nil {
		return nil, err
	}
	return deliveryOf(rows, repository), nil
}

// deliveryOf is the row of the repository with this name among one project's
// rows of a branch; nil when there is none. Two rows of one name, a renamed
// repository's and its successor's, do not say whose is whose: nil too, so that
// the repository's requests decide.
func deliveryOf(rows []deliveryRow, repository string) *deliveryRow {
	var found *deliveryRow
	for _, d := range rows {
		if d.Repository != repository {
			continue
		}
		if found != nil {
			return nil
		}
		found = &d
	}
	return found
}

// deliveries are the delivery ledger's rows of branch in the project, of one
// repository, by its name, when repository is not "".
func (c *Client) deliveries(ctx context.Context, projectID, repository, branch string) ([]deliveryRow, error) {
	q := url.Values{"branch": {branch}}
	if repository != "" {
		q.Set("repository", repository)
	}
	if projectID != "" {
		q.Set("project", projectID)
	}
	status, body, err := c.do(ctx, http.MethodGet, "/release/api/branch-deliveries?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Deliveries []deliveryRow `json:"deliveries"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: branch deliveries that are no JSON: %w", err)
	}
	return answer.Deliveries, nil
}

// wrapperRequest is the project's release request with this qualified id; nil
// when qits-release knows none.
func (c *Client) wrapperRequest(ctx context.Context, projectID, qid string) (*app.WrapperRequest, error) {
	r, err := c.projectRequest(ctx, projectID, qid)
	if err != nil || r == nil {
		return nil, err
	}
	return &app.WrapperRequest{QualifiedID: r.QualifiedID, State: r.State, ApprovalState: r.ApprovalState,
		WithdrawnEmpty: r.State == "WITHDRAWN" && withdrawnEmpty(r.Detail)}, nil
}

// RequestState is the project's release request ref names, its id or its
// qualified id, as qits-release reads it now; nil when it knows none.
func (c *Client) RequestState(ctx context.Context, projectID, ref string) (*app.RequestState, error) {
	r, err := c.projectRequest(ctx, projectID, ref)
	if err != nil || r == nil {
		return nil, err
	}
	out := &app.RequestState{QualifiedID: r.QualifiedID, State: r.State, MergedSha: r.MergedSha, Hold: r.hold()}
	for _, req := range r.ApprovalRequirements {
		out.Requirements = append(out.Requirements, app.RequirementState{ID: req.ID, Satisfied: req.Satisfied})
	}
	return out, nil
}

// projectRequest is the part of qits-release's ReleaseRequestDto read here.
type projectRequest struct {
	QualifiedID          string          `json:"qualifiedId"`
	State                string          `json:"state"`
	ApprovalState        string          `json:"approvalState"`
	Detail               string          `json:"detail"`
	MergedSha            string          `json:"mergedSha"`
	Sources              []requestSource `json:"sources"`
	ApprovalRequirements []struct {
		ID        string `json:"id"`
		Satisfied bool   `json:"satisfied"`
	} `json:"approvalRequirements"`
	heldDeploy
}

// noSuchReleaseRequest is the code of qits-release's 404 for a request it does
// not know (qits-4385).
const noSuchReleaseRequest = "NO_SUCH_RELEASE_REQUEST"

// unknownRequest tells whether the answer is the 404 that names the request
// ref of projectID as unknown: by its code, or, when it has none (a
// qits-release before qits-4385), by its exact sentence. The desk's lines about
// the request are dropped on it, so any other 404 is a failure (qits-4626).
func unknownRequest(status int, body []byte, projectID, ref string) bool {
	var answer struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	return status == http.StatusNotFound && json.Unmarshal(body, &answer) == nil && (answer.Code == noSuchReleaseRequest ||
		answer.Code == "" && answer.Message == "No release request "+ref+" in project "+projectID+".")
}

// projectRequest is the project's release request ref names
// (ProjectReleaseRequest there); nil when qits-release knows none.
func (c *Client) projectRequest(ctx context.Context, projectID, ref string) (*projectRequest, error) {
	path := "/release/api/projects/" + url.PathEscape(projectID) + "/release-requests/" + url.PathEscape(ref)
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if unknownRequest(status, body, projectID, ref) {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Request projectRequest `json:"request"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a release request that is no JSON: %w", err)
	}
	return &answer.Request, nil
}

// javaEmptyWrapperWithdrawn is the detail Java's ReleaseRequests wrote on a
// wrapper request it withdrew because its fold added nothing to main
// (EMPTY_WRAPPER_WITHDRAWN); requests carried over from it still say so.
const javaEmptyWrapperWithdrawn = "Withdrawn: the fold adds nothing to main and the estate pins are fresh"

// emptyFoldWithdrawn begins what both services write on a request whose fold
// added nothing to main (qits-release's EmptyFoldReason, qits-3995).
const emptyFoldWithdrawn = "Withdrawn: the fold adds nothing to main"

// withdrawnBy begins the detail that qits-release writes on a request withdrawn
// without a reason; the principal's name follows.
const withdrawnBy = "Withdrawn by "

// withdrawnEmpty is whether a WITHDRAWN request's detail says it was
// withdrawn as the empty wrapper.
func withdrawnEmpty(detail string) bool {
	lower := strings.ToLower(detail)
	return strings.HasPrefix(detail, emptyFoldWithdrawn) || strings.Contains(lower, "empty") || strings.Contains(lower, "no changes")
}

// openOrJoin asks qits-release to release branch: the qualified id of the
// request that carries it now, else the words of a refusal. A refusal is a 400
// or a 409 with qits-release's message; any other answer is a failure, a
// gateway's too, and asking again may help.
func (c *Client) openOrJoin(ctx context.Context, repoID, branch string) (qid, refusal string, err error) {
	raw, err := json.Marshal(map[string]string{"branch": branch, "priority": "MEDIUM"})
	if err != nil {
		return "", "", err
	}
	status, body, err := c.do(ctx, http.MethodPost, "/release/api/repositories/"+url.PathEscape(repoID)+"/release-requests", raw)
	if err != nil {
		return "", "", err
	}
	if status == http.StatusCreated || status == http.StatusOK {
		var answer struct {
			Request requestSummary `json:"request"`
		}
		if err := json.Unmarshal(body, &answer); err != nil {
			return "", "", fmt.Errorf("release answered non-JSON: %w", err)
		}
		if answer.Request.QualifiedID == "" {
			return "", "", errors.New("release answered no request")
		}
		return answer.Request.QualifiedID, "", nil
	}
	if status == http.StatusConflict || status == http.StatusBadRequest {
		var problem struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &problem)
		if open, oerr := c.OpenCarrying(ctx, repoID, branch); oerr == nil && open != "" {
			return open, "", nil
		}
		if msg := strings.TrimSpace(problem.Message); msg != "" {
			return "", msg, nil
		}
	}
	return "", "", answered(status, body)
}

func (c *Client) listRepositoryRequests(ctx context.Context, repoID, state string) ([]requestSummary, error) {
	path := "/release/api/repositories/" + url.PathEscape(repoID) + "/release-requests"
	if state != "" {
		path += "?state=" + url.QueryEscape(state)
	}
	return c.listRequests(ctx, path)
}

func (c *Client) listRequests(ctx context.Context, path string) ([]requestSummary, error) {
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Requests []requestSummary `json:"requests"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a request list that is no JSON: %w", err)
	}
	return answer.Requests, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("release: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("release: %s %s: %w", method, path, err)
	}
	return res.StatusCode, raw, nil
}

func answered(status int, body []byte) error {
	text := strings.TrimSpace(string(body))
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return fmt.Errorf("release answered %d: %s", status, text)
}
