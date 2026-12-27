package desktriggers_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// noBranches is a qits-release whose ledger has no branch.
type noBranches struct{ app.NoReleases }

func (noBranches) ItemBranches(context.Context, string) ([]app.ListedBranch, error) { return nil, nil }

// The issue about orphaned work (qits-5036): filing it, naming items in it and
// resolving it, which this service does itself, tell the desk nothing. A
// person's comment on it and a person's resolving it do.
func TestThePersonsAnswerToOrphanedWorkWakesTheDesk(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	h := testkit.NewHolders("dana", "erin")
	f.env.Deps.Assignees = h.Directory()
	f.env.Deps.Releases = noBranches{}
	person := f.env.Idp.MintClaims(t, map[string]any{"credential_type": "cli", "preferred_username": "erin", "sub": "erin"}, "qits:admin")
	call := func(want int, method, path string, body any) {
		t.Helper()
		if code, raw := f.env.Call(t, method, "/projects/api"+path, person, body); code != want {
			t.Fatalf("%s %s: %d %s", method, path, code, raw)
		}
	}
	// hear gives the triggers what was announced since the last time.
	hear := func() []string {
		t.Helper()
		for _, e := range f.env.Bus.Snapshot() {
			f.on(e.Name, e.Payload)
		}
		f.env.Bus.Reset()
		return f.said("p1")
	}
	sweep := func(d time.Duration) {
		t.Helper()
		f.now = f.now.Add(d)
		if err := (work.Service{D: f.env.Deps}).SweepOrphans(bg); err != nil {
			t.Fatal(err)
		}
	}
	item := func(title string) {
		t.Helper()
		h.AddUser("gone")
		call(201, "POST", "/work", map[string]any{"archetype": "TICKET", "project": "qits", "title": title, "ticketType": "BUG",
			"impetus": "x", "assignee": "gone"})
		h.RemoveUser("gone")
	}
	item("Tell @desk")
	sweep(0)
	sweep(time.Hour) // files qits-2 and names qits-1 in it
	if got := hear(); len(got) != 0 {
		t.Fatal(got)
	}
	call(200, "POST", "/work/qits-2/comments", map[string]any{"body": "Give qits-1 to erin."})
	got := hear()
	if len(got) != 1 || !strings.HasPrefix(got[0], "issue-answered qits-2 ("+work.OrphanIssueTitle+"; comment from erin)") {
		t.Fatal(got)
	}
	call(200, "PATCH", "/work/qits-1", map[string]any{"assignee": "erin", "expectedAssignee": "gone"})
	sweep(time.Minute) // resolves qits-2
	if code, raw := f.env.Call(t, "GET", "/projects/api/work/qits-2", person, nil); code != 200 || !strings.Contains(string(raw), `"RESOLVED"`) {
		t.Fatal(string(raw))
	}
	if got := hear(); len(got) != 1 {
		t.Fatal(got)
	}
	item("Another")
	sweep(0)
	sweep(time.Hour) // files qits-4
	call(200, "POST", "/work/qits-4/status", map[string]any{"target": "RESOLVED", "reason": "Leave it."})
	if got := strings.Join(hear(), "\n"); !strings.Contains(got, "issue-answered qits-4 ("+work.OrphanIssueTitle+"; resolved by erin)") {
		t.Fatal(got)
	}
}
