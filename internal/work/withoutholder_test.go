package work_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// ledger is a qits-release that knows branches by name; its other answers are
// the fake's.
type ledger struct {
	releases
	branches []app.ListedBranch
	families []string // the ones it was asked for
	// failing are the families that cannot be read, hanging those without an answer.
	failing, hanging map[string]bool
}

func (l *ledger) ItemBranches(ctx context.Context, branch string) ([]app.ListedBranch, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.families = append(l.families, branch)
	if l.hanging[branch] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if l.failing[branch] {
		return nil, errors.New("a row names no branch")
	}
	if l.err != nil {
		return nil, l.err
	}
	var out []app.ListedBranch
	for _, b := range l.branches {
		if app.BranchOfItem(branch, b.Branch) {
			out = append(out, b)
		}
	}
	return out, nil
}

// at has the ledger say where branch stands in a repository of beta.
func (l *ledger) at(branch, step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.branches = slices.DeleteFunc(l.branches, func(b app.ListedBranch) bool { return b.Branch == branch })
	l.branches = append(l.branches, app.ListedBranch{ProjectSlug: "beta", Repository: "beta-b", Branch: branch,
		Row: app.WrapperRow{Step: step}})
}

func (l *ledger) fail(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = err
}

// asked are the families it was asked for since the last time.
func (l *ledger) asked() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer func() { l.families = nil }()
	return strings.Join(l.families, ", ")
}

// withoutHolder is "<nobody works on> | <others work on>".
func (o *orphanage) withoutHolder() string {
	o.t.Helper()
	got, err := work.Service{D: o.env.Deps}.WithoutHolder(context.Background())
	if err != nil {
		o.t.Fatal(err)
	}
	return strings.Join(got.Nobody, ", ") + " | " + strings.Join(got.Others, ", ")
}

// giveUp has the item's branch external/alpha-1 given up in repo-b.
func (o *orphanage) giveUp(id string) {
	o.t.Helper()
	if _, err := o.env.Deps.DB.Exec(context.Background(), `insert into given_up_branch
		(entity_id, repository_id, repository, branch, commit_sha, reason, given_up_by_name, given_up_at, kept_at)
		values ($1, 'repo-b', 'beta-b', 'external/alpha-1', 'c1', 'no use', 'dana', now(), now())`, id); err != nil {
		o.t.Fatal(err)
	}
}

// An open external branch, of whatever project's repository, holds the item.
func TestAnOpenExternalBranchHoldsAnItem(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.item("alpha", "Two", "red-fox")
	o.h.RemoveUser("dana")
	o.led.at("external/alpha-10", "PUSHED") // of another item
	o.led.at("ticket/alpha-1", "PUSHED")
	want(t, o.listed("alpha"), "alpha-1 -")
	want(t, o.led.asked(), "external/alpha-1") // not for the item that is held
	for _, branch := range []string{"external/alpha-1", "external/alpha-1-pact"} {
		for step, open := range map[string]bool{"PUSHED": true, "JOINED": true, "MOVED": true, "FAILED": true, "CONFLICTED": true,
			"RELEASED": true, "LIVE": false, "WITHDRAWN": false} {
			o.led.at(branch, step)
			if got := o.listed("alpha"); (got == "") != open {
				t.Fatal(branch, step, got)
			}
		}
		o.led.at(branch, "LIVE")
	}
	// One that is given up holds nothing, until it is there again.
	o.led.at("external/alpha-1", "PUSHED")
	id := o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil))
	o.giveUp(id)
	want(t, o.listed("alpha"), "alpha-1 -")
	if _, err := o.env.Deps.DB.Exec(context.Background(), "update given_up_branch set returned_kept_at = kept_at where entity_id = $1", id); err != nil {
		t.Fatal(err)
	}
	want(t, o.listed("alpha"), "")
}

// The sweep files no issue about an item that an external branch holds, and
// takes one back that it filed before.
func TestTheSweepLeavesExternalWorkAlone(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.h.RemoveUser("dana")
	o.led.at("external/alpha-1-x", "JOINED")
	o.sweep(0)
	o.sweep(2 * time.Hour)
	want(t, len(o.issues("alpha")), 0)
	want(t, o.count("select count(*) from orphaned_work"), 0)
	o.led.at("external/alpha-1-x", "WITHDRAWN")
	o.sweep(0)
	o.sweep(time.Hour)
	want(t, o.only("alpha").status, "OPEN")
	o.led.at("external/alpha-1-y", "PUSHED")
	o.sweep(0)
	want(t, o.only("alpha").status, "RESOLVED")
}

// While the ledger cannot be read nobody knows whether an item is held: the
// read says so, and the sweep neither files, recounts nor resolves.
func TestAnUnreadLedgerMakesNoOrphan(t *testing.T) {
	o := orphans(t)
	path := "/projects/alpha/work/orphaned"
	o.item("alpha", "One", "dana")
	o.led.fail(errors.New("down"))
	want(t, o.listed("alpha"), "") // nothing would count, so nothing is asked
	want(t, o.led.asked(), "")
	o.h.RemoveUser("dana")
	o.refused(503, "qits-release does not answer, so it is not known which work is orphaned. Try again.", "GET", path, o.admin, nil)
	o.sweep(0)
	o.sweep(2 * time.Hour)
	want(t, o.count("select count(*) from orphaned_work"), 0)
	want(t, len(o.issues("alpha")), 0)
	var down *assignees.Unavailable
	if got, err := (work.Service{D: o.env.Deps}).WithoutHolder(context.Background()); got.Nobody != nil || got.Others != nil || !errors.As(err, &down) {
		t.Fatal(got, err)
	}

	o.led.fail(nil)
	o.sweep(0)
	o.sweep(time.Hour)
	before := o.only("alpha")
	o.led.at("external/alpha-1", "PUSHED")
	o.led.fail(errors.New("down"))
	o.sweep(time.Hour)
	want(t, o.only("alpha").status, before.status)
	want(t, o.count("select count(*) from orphaned_work"), 1)
}

// The items of all projects that nobody works on.
func TestTheItemsWithoutAHolder(t *testing.T) {
	o := orphans(t)
	want(t, o.withoutHolder(), " | ")
	at := func(q, status string) string {
		o.set(o.idOf(o.must(200, "GET", "/work/"+q, o.admin, nil)), "status", status)
		return q
	}
	at(o.item("beta", "Other", ""), "VERIFYING")
	at(o.item("alpha", "One", ""), "IMPLEMENTED")
	o.item("alpha", "Two", "dana") // REPORTED, and its holder goes
	at(o.item("alpha", "Three", ""), "IMPLEMENTING")
	at(o.item("alpha", "Four", "red-fox"), "IMPLEMENTING")
	blocked := at(o.item("alpha", "Five", ""), "IMPLEMENTING")
	o.set(o.idOf(o.must(200, "GET", "/work/"+blocked, o.admin, nil)), "blocked", true)
	for _, status := range []string{"REPORTED", "REFINED", "VERIFIED", "DONE", "DROPPED"} {
		at(o.item("alpha", status, ""), status)
	}
	feature := at(o.item("alpha", "Feature", ""), "IMPLEMENTING")
	o.set(o.idOf(o.must(200, "GET", "/work/"+feature, o.admin, nil)), "archetype", "FEATURE")
	epic := at(o.item("alpha", "Epic", ""), "IMPLEMENTING")
	o.set(o.idOf(o.must(200, "GET", "/work/"+epic, o.admin, nil)), "archetype", "EPIC")
	o.h.RemoveUser("dana")
	o.led.asked()
	want(t, o.withoutHolder(), "alpha-1, alpha-2, alpha-3, "+epic+", beta-1 | ")
	want(t, o.led.asked(), "external/alpha-1, external/alpha-2, external/alpha-3, external/"+epic+", external/beta-1") // once each
	o.led.at("external/alpha-3-api", "PUSHED")
	o.led.at("external/beta-1", "LIVE")
	want(t, o.withoutHolder(), "alpha-1, alpha-2, "+epic+" | alpha-3, beta-1")
}

// Any external branch says that others work on the item, a live one too, but
// not one that was withdrawn or given up.
func TestOthersWorkOnAnItemWithAnExternalBranch(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "")
	id := o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil))
	o.set(id, "status", "IMPLEMENTING")
	for step, others := range map[string]bool{"PUSHED": true, "RELEASED": true, "LIVE": true, "WITHDRAWN": false} {
		expected := "alpha-1 | "
		if others {
			expected = " | alpha-1"
		}
		o.led.at("external/alpha-1", step)
		want(t, o.withoutHolder(), expected)
	}
	o.led.at("external/alpha-1", "LIVE")
	o.giveUp(id)
	want(t, o.withoutHolder(), "alpha-1 | ")
	o.led.at("external/alpha-1-more", "LIVE") // another one counts still
	want(t, o.withoutHolder(), " | alpha-1")
}

// An item whose holder is gone and whose external branches are all live stays
// orphaned work, but others work on it.
func TestAnOrphanWithALiveExternalBranch(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.h.RemoveUser("dana")
	o.led.at("external/alpha-1", "LIVE")
	want(t, o.listed("alpha"), "alpha-1 -")
	o.led.asked()
	want(t, o.withoutHolder(), " | alpha-1")
	want(t, o.led.asked(), "external/alpha-1")
	o.led.at("external/alpha-1-more", "PUSHED")
	want(t, o.listed("alpha"), "")
	want(t, o.withoutHolder(), " | alpha-1")
}

// A given-up branch is known in the ledger by the name its repository has now,
// or had when it was deleted.
func TestAGivenUpBranchInARepositoryOfAnotherName(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "")
	id := o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil))
	o.set(id, "status", "IMPLEMENTING")
	o.giveUp(id)
	gh := o.env.Deps.Githost.(*testkit.Githost)
	at := func(project, repository string) {
		o.led.at("external/alpha-1", "PUSHED")
		o.led.branches[0].ProjectSlug, o.led.branches[0].Repository = project, repository
	}
	name := "beta-b"
	i := slices.IndexFunc(gh.Repos, func(r githost.Repository) bool { return r.ProjectSlug == "beta" })
	gh.Repos[i].ID, gh.Repos[i].Name = "repo-b", &name
	at("beta", "beta-b")
	want(t, o.withoutHolder(), "alpha-1 | ")
	at("alpha", "beta-b") // another project's
	want(t, o.withoutHolder(), " | alpha-1")
	at("beta", "before") // renamed a moment ago
	want(t, o.withoutHolder(), " | alpha-1")
	at("beta", "beta-b")
	gh.Repos = slices.Delete(gh.Repos, i, i+1) // deleted
	want(t, o.withoutHolder(), "alpha-1 | ")
	at("beta", "another")
	want(t, o.withoutHolder(), " | alpha-1")
	gh.Err = errors.New("githost answered 502")
	if _, err := (work.Service{D: o.env.Deps}).WithoutHolder(context.Background()); err == nil {
		t.Fatal("the git host did not answer, and yet it is known")
	}
}
