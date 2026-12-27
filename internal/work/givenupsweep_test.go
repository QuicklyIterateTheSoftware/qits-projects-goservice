package work_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// push is the git host's event of a push, for the listener.
func (b *branches) push(repoID, branch, sha string, at time.Time) (eventstream.Listener, eventstream.Frame) {
	b.t.Helper()
	raw, err := json.Marshal(m{"repoId": repoID, "projectId": "alpha", "branch": branch, "sha": sha, "receivedAt": at.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		b.t.Fatal(err)
	}
	all := work.Listeners(b.env.Deps)
	i := slices.IndexFunc(all, func(l eventstream.Listener) bool { return l.ConsumerID == work.ReturnedBranchesConsumer })
	return all[i], eventstream.Frame{ID: "e1", Name: "SCMPublishCommit", Payload: string(raw)}
}

// pushed has the listener handle that event.
func (b *branches) pushed(repoID, branch, sha string, at time.Time) {
	b.t.Helper()
	l, f := b.push(repoID, branch, sha, at)
	if !l.Selects(f) {
		b.t.Fatal("not selected")
	}
	if err := l.Handle(b.t.Context(), nil, f); err != nil {
		b.t.Fatal(err)
	}
}

func (b *branches) sweepGivenUp() { work.Service{D: b.env.Deps}.SweepGivenUp(b.t.Context()) }

func (b *branches) mustGiveUp() map[string]any {
	b.t.Helper()
	code, row, _, msg := b.giveUp(b.admin)
	if code != 200 {
		b.t.Fatal(code, msg)
	}
	return row
}

// A branch that is pushed again is not shown as given up, whatever the status
// of its item, by the event or by the pass; and it can be given up again.
func TestAReturnedBranchIsOpenWork(t *testing.T) {
	notice := map[string]func(*branches){
		"event": func(b *branches) { b.pushed("repo-a", "ticket/alpha-1", tip2, time.Now()) },
		"pass":  (*branches).sweepGivenUp,
	}
	for _, status := range []string{"IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE", "DROPPED"} {
		for how, noticed := range notice {
			t.Run(status+" "+how, func(t *testing.T) {
				b := withBranch(t)
				b.set(b.id, "status", status)
				b.mustGiveUp()
				noticed(b) // the branch is gone, though a push from before is heard of now
				if len(b.shown()) != 1 {
					t.Fatal("a branch that is gone was taken for one that is back")
				}
				b.gh.SetBranch(b.key, tip2)
				noticed(b)
				noticed(b)
				said := b.said(b.q)
				if len(b.shown()) != 0 || len(said) != 2 || !strings.Contains(said[1], tip2) || !strings.Contains(said[1], "open work") {
					t.Fatalf("%v %q", b.shown(), said)
				}
				if b.gh.Kept[b.key+" "+tip1] != tip1 {
					t.Fatal("the kept commit is gone")
				}
				b.request["reason"] = "Not after all."
				row := b.mustGiveUp()
				if rows := b.shown(); len(rows) != 1 || !mapsEqual(rows[0].(map[string]any), row) || str(row, "commit") != tip2 || str(row, "reason") != "Not after all." {
					t.Fatalf("%v %v", row, rows)
				}
				if noticed(b); len(b.shown()) != 1 || len(b.said(b.q)) != 3 {
					t.Fatalf("%v %q", b.shown(), b.said(b.q))
				}
			})
		}
	}
}

// The branch came back, was released and is gone again before the event is
// handled. Then it cannot be given up: there is none.
func TestABranchThatReturnedAndWasReleased(t *testing.T) {
	b := withBranch(t)
	b.mustGiveUp()
	b.pushed("repo-a", "ticket/alpha-1", tip2, time.Now().Add(-time.Minute)) // from before the giving up
	if len(b.shown()) != 1 {
		t.Fatal("an old push counts")
	}
	b.pushed("repo-a", "ticket/alpha-1", tip2, time.Now().Add(time.Minute))
	if said := b.said(b.q); len(b.shown()) != 0 || len(said) != 2 || !strings.Contains(said[1], tip2) || strings.Contains(said[1], "ask for its release") {
		t.Fatalf("%v %q", b.shown(), said)
	}
	if code, _, _, msg := b.giveUp(b.admin); code != 404 {
		t.Fatal(code, msg)
	}
}

func TestWhatPushesTheListenerReads(t *testing.T) {
	b := withBranch(t)
	b.mustGiveUp()
	for branch, want := range map[string]bool{"ticket/alpha-1": true, "epic/alpha-2-x": true, "main": false, "release/1": false, "Ticket/alpha-1": false} {
		if l, f := b.push("repo-a", branch, tip2, time.Now()); l.Selects(f) != want {
			t.Error(branch, !want)
		}
	}
	l, f := b.push("repo-a", "ticket/alpha-1", tip2, time.Now())
	if l.Selects(eventstream.Frame{Payload: "nope"}) || l.Handle(t.Context(), nil, eventstream.Frame{Payload: "nope"}) != nil {
		t.Error("an unreadable event")
	}
	// Without a given-up branch the git host is not asked; else its silence leaves the event owed.
	b.gh.Err = errors.New("down")
	b.pushed("repo-a", "ticket/alpha-1-other", tip2, time.Now())
	b.pushed("repo-b", "ticket/alpha-1", tip2, time.Now())
	if l.Handle(t.Context(), nil, f) == nil {
		t.Error("the event is not offered again")
	}
	b.gh.Err = nil
	b.on("head", func() error { return errors.New("down") })
	if l.Handle(t.Context(), nil, f) == nil {
		t.Error("the event is not offered again")
	}
	b.sweepGivenUp()
	if len(b.shown()) != 1 || len(b.said(b.q)) != 1 {
		t.Error("an unread branch was taken for one that is there")
	}
}

// One pass asks about 50 branches, the next one about others.
func TestAPassIsBounded(t *testing.T) {
	b := withBranch(t)
	b.exec(`insert into given_up_branch (entity_id, repository_id, repository, branch, commit_sha, reason, given_up_at, kept_at)
		select $1, 'repo-a', 'repo-a', 'ticket/alpha-1-' || n, $2, 'r', now(), now() from generate_series(1, 120) n`, b.id, tip1)
	asked := 0
	b.on("head", func() error { asked++; return nil })
	for _, want := range []int{50, 100, 120} { // while all are gone: the next pass takes the ones after
		asked = 0
		b.sweepGivenUp()
		var looked int
		if err := b.env.Deps.DB.QueryRow(t.Context(), "select count(looked_at) from given_up_branch").Scan(&looked); err != nil || looked != want || asked != 50 {
			t.Fatalf("looked at %d, want %d, asked %d, %v", looked, want, asked, err)
		}
	}
	for n := range 120 {
		b.gh.SetBranch(fmt.Sprintf("%s-%d", b.key, n+1), tip2)
	}
	for _, want := range []int{70, 20, 0} {
		if b.sweepGivenUp(); len(b.shown()) != want {
			t.Fatalf("%d left, want %d", len(b.shown()), want)
		}
	}
}

// broken is a call that broke off after the deletion, ten minutes ago.
func (b *branches) broken(bearer string) {
	b.t.Helper()
	b.on("contains", func() error { return errors.New("no answer") })
	if code, _, _, msg := b.giveUp(bearer); code != 503 {
		b.t.Fatal(code, msg)
	}
	b.gh.OnBranch = nil
	b.sweepGivenUp()
	if len(b.shown()) != 0 || len(b.said(b.q)) != 0 {
		b.t.Fatal("completed while it could be at work still")
	}
	b.exec("update given_up_branch set given_up_at = given_up_at - interval '10 minutes'")
}

func TestABrokenOffCallIsCompleted(t *testing.T) {
	b := withBranch(t)
	b.broken(b.admin)
	b.env.Bus.Events = nil
	var passes sync.WaitGroup
	for range 2 { // two at once say it once
		passes.Go(b.sweepGivenUp)
	}
	passes.Wait()
	rows, said := b.shown(), b.said(b.q)
	if len(rows) != 1 || len(said) != 1 || !strings.Contains(said[0], tip1) || !strings.Contains(said[0], "The other approach was released.") {
		t.Fatalf("%v %q", rows, said)
	}
	if row := rows[0].(map[string]any); str(row, "by") != "dev" || str(row, "commit") != tip1 {
		t.Fatal(row)
	}
	var author string
	if err := b.env.Deps.DB.QueryRow(t.Context(), "select author from entity_comment").Scan(&author); err != nil || author != "dev" {
		t.Fatal(author, err)
	}
	if evs := b.env.Bus.Events; len(evs) != 1 || evs[0].Name != events.NameEntityCommented {
		t.Fatalf("%+v", evs)
	}
}

// An agent's call: the comment is the agent's, by its name.
func TestABrokenOffCallOfAnAgent(t *testing.T) {
	b := withBranch(t)
	b.freeHolders()
	b.give(b.id, "fox")
	b.broken(b.freeWorker("fox"))
	b.exec("update given_up_branch set given_up_by_name = 'fox'") // nobody here knows the names
	b.env.Bus.Events = nil
	b.sweepGivenUp()
	if rows := b.shown(); len(rows) != 1 || str(rows[0].(map[string]any), "by") != "fox" {
		t.Fatal(rows)
	}
	evs := b.env.Bus.Events
	if len(evs) != 1 {
		t.Fatalf("%+v", evs)
	}
	raw, _ := json.Marshal(evs[0].Payload)
	var ev events.EntityCommented
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Author == nil || *ev.Author != testkit.HolderID("agent fox") || ev.AuthorName == nil || *ev.AuthorName != "fox" {
		t.Fatalf("%s %v", raw, err)
	}
}

// What the pass finds of a call that broke off, beside a branch that is gone and kept.
func TestABrokenOffCallThatWentAnotherWay(t *testing.T) {
	rows := func(b *branches) (n int) {
		if err := b.env.Deps.DB.QueryRow(t.Context(), "select count(*) from given_up_branch").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Run("not deleted", func(t *testing.T) {
		b := withBranch(t)
		b.broken(b.admin)
		b.gh.Kept = nil
		b.gh.SetBranch(b.key, tip1)
		b.sweepGivenUp()
		b.untouched("the pass")
		if rows(b) != 0 {
			t.Fatal("the row is still there")
		}
	})
	t.Run("not kept", func(t *testing.T) {
		b := withBranch(t)
		b.gh.KeepsNothing = true
		b.broken(b.admin)
		var passes sync.WaitGroup
		for range 2 {
			passes.Go(b.sweepGivenUp)
		}
		passes.Wait()
		if said := b.said(b.q); rows(b) != 0 || len(said) != 1 || !strings.Contains(said[0], "git push origin "+tip1) {
			t.Fatalf("%q", said)
		}
	})
	for name, tip := range map[string]string{"pushed again as it was": tip1, "pushed again with more": tip2} {
		t.Run(name, func(t *testing.T) {
			b := withBranch(t)
			b.broken(b.admin)
			b.gh.SetBranch(b.key, tip)
			b.sweepGivenUp()
			if said := b.said(b.q); len(b.shown()) != 0 || rows(b) != 1 || b.gh.Branch(b.key) != tip || len(said) != 2 || !strings.Contains(said[1], "there again") {
				t.Fatalf("%v %q", b.shown(), said)
			}
		})
	}
	// Somebody asks again while the pass looks at it: that call goes on.
	t.Run("asked for again meanwhile", func(t *testing.T) {
		b := withBranch(t)
		b.broken(b.admin)
		once := false
		b.on("contains", func() error {
			if !once {
				once = true
				b.mustGiveUp()
			}
			return nil
		})
		b.sweepGivenUp()
		if len(b.shown()) != 1 || len(b.said(b.q)) != 1 {
			t.Fatalf("%v %q", b.shown(), b.said(b.q))
		}
	})
	// The git host does not say: nothing changes, and a later pass goes on.
	t.Run("unread", func(t *testing.T) {
		b := withBranch(t)
		b.broken(b.admin)
		for _, op := range []string{"head", "contains"} {
			b.on(op, func() error { return errors.New("down") })
			b.sweepGivenUp()
			if len(b.shown()) != 0 || len(b.said(b.q)) != 0 || rows(b) != 1 {
				t.Fatal(op)
			}
		}
		b.gh.OnBranch = nil
		if b.sweepGivenUp(); len(b.shown()) != 1 {
			t.Fatal("not completed")
		}
	})
}

// The version before gives up a returned branch: it does not know the mark.
func TestTheVersionBeforeGivesUpAReturnedBranch(t *testing.T) {
	b := withBranch(t)
	b.mustGiveUp()
	b.gh.SetBranch(b.key, tip2)
	b.sweepGivenUp()
	b.exec("update given_up_branch set commit_sha = $1, kept_at = null", tip2)
	b.exec("update given_up_branch set kept_at = now()")
	if len(b.shown()) != 1 {
		t.Fatal("not shown")
	}
}

// The clean-up also gives up branches in other projects than the item's.
func TestABranchInAnotherProjectReturns(t *testing.T) {
	b := withBranch(t)
	b.exec(`insert into given_up_branch (entity_id, repository_id, repository, branch, commit_sha, reason, given_up_at, kept_at)
		values ($1, $3, 'beta/repo-b', 'ticket/alpha-1', $2, 'r', now(), now())`, b.id, tip1, b.repoB)
	if b.sweepGivenUp(); len(b.shown()) != 1 {
		t.Fatal("not given up")
	}
	b.gh.SetBranch(testkit.BranchKey("beta", "repo-b", "ticket/alpha-1"), tip2)
	b.sweepGivenUp()
	if said := b.said(b.q); len(b.shown()) != 0 || len(said) != 1 || !strings.Contains(said[0], "`beta/repo-b`") {
		t.Fatalf("%v %q", b.shown(), said)
	}
}
