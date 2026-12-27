package work_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"qits.wohlben.eu/qits-integrations-golib/refs"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// orphanage is a fixture with a clock, its own users and agents, and items
// that some of them hold.
type orphanage struct {
	*fixture
	h   *testkit.Holders
	led *ledger
	mu  sync.Mutex
	now time.Time
}

func orphans(t *testing.T) *orphanage {
	t.Helper()
	o := &orphanage{fixture: setup(t), now: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}
	o.env.Deps.Now = func() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.now }
	o.env.Deps.Config.Domain = "example.test"
	o.h, o.led = o.holders(), &ledger{}
	o.env.Deps.Releases = o.led
	return o
}

// item is a new ticket of project that the holder holds; its qualified id.
func (o *orphanage) item(project, title, holder string) string {
	o.t.Helper()
	q := str(o.ticket(project, title), "qualifiedId")
	if holder != "" {
		o.give(q, holder)
	}
	return q
}

func (o *orphanage) give(q string, holder any) {
	o.t.Helper()
	o.must(200, "PATCH", "/work/"+q+overwrite, o.admin, map[string]any{"assignee": holder})
}

func (o *orphanage) after(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.now = o.now.Add(d)
}

// sweep runs one sweep d later.
func (o *orphanage) sweep(d time.Duration) {
	o.t.Helper()
	o.after(d)
	if err := (work.Service{D: o.env.Deps}).SweepOrphans(context.Background()); err != nil {
		o.t.Fatal(err)
	}
}

// listed are the orphaned items the API shows, each with since when.
func (o *orphanage) listed(project string) string {
	o.t.Helper()
	var out []string
	for _, e := range o.must(200, "GET", "/projects/"+project+"/work/orphaned", o.admin, nil)["entities"].([]any) {
		m := e.(map[string]any)
		since, there := m["holderGoneSince"]
		if !there {
			o.t.Fatal("no holderGoneSince", m)
		}
		s := "-"
		if since != nil {
			s = strings.TrimPrefix(since.(string), "2026-12-23T")
		}
		out = append(out, str(m, "qualifiedId")+" "+s)
	}
	return strings.Join(out, ", ")
}

type issue struct {
	id, status, text string
	comments         []string
}

// issues are the project's issues, oldest first.
func (o *orphanage) issues(project string) []issue {
	o.t.Helper()
	var out []issue
	for _, e := range o.must(200, "GET", "/projects/"+project+"/work?archetype=ISSUE", o.admin, nil)["entities"].([]any) {
		q := str(e.(map[string]any), "qualifiedId")
		it := o.must(200, "GET", "/work/"+q, o.admin, nil)
		if str(it, "title") != work.OrphanIssueTitle || str(it, "createdBy") != work.IssuePrincipal {
			o.t.Fatal(it)
		}
		i := issue{id: q, status: str(it, "status"), text: str(it, "description")}
		for _, c := range o.must(200, "GET", "/work/"+q+"/comments", o.admin, nil)["entries"].([]any) {
			i.comments = append(i.comments, str(c.(map[string]any)["comment"].(map[string]any), "body"))
		}
		out = append(out, i)
	}
	return out
}

// only is the project's one issue.
func (o *orphanage) only(project string) issue {
	o.t.Helper()
	all := o.issues(project)
	if len(all) != 1 {
		o.t.Fatalf("%d issues: %+v", len(all), all)
	}
	return all[0]
}

func want[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

const askFor = "Answer here for each: a new holder, unassign, dispatch an agent, or drop. To leave them all as they are, resolve this issue."
const tab = "https://qits.example.test/projects/alpha/work/orphaned"

// The API shows an item as soon as its holder is gone, the newest change
// first, and since when once a sweep saw it.
func TestTheOrphanedWorkOfAProject(t *testing.T) {
	o := orphans(t)
	want(t, o.listed("alpha"), "")
	o.item("alpha", "One", "dana")
	o.after(time.Minute)
	o.item("alpha", "Two", "red-fox")
	o.item("alpha", "Three", "")
	o.item("beta", "Other", "far")
	want(t, o.listed("alpha"), "")
	o.h.RemoveUser("dana")
	o.h.SetAgentState("red-fox", "REMOVED")
	want(t, o.listed("alpha"), "alpha-2 -, alpha-1 -")
	want(t, o.listed("beta"), "")
	o.sweep(time.Minute)
	want(t, o.listed(o.alpha), "alpha-2 09:02:00Z, alpha-1 09:02:00Z")
	// An edit is a newer change; the time stays.
	o.after(time.Minute)
	o.must(200, "PATCH", "/work/alpha-1", o.admin, map[string]any{"title": "One more"})
	want(t, o.listed("alpha"), "alpha-1 09:02:00Z, alpha-2 09:02:00Z")
	// Another holder who is gone starts anew.
	id := o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil))
	o.store(id, "old helper", nil, nil)
	want(t, o.listed("alpha"), "alpha-1 -, alpha-2 09:02:00Z")
	// Each as the work list shows it.
	row := func(path string) map[string]any {
		for _, e := range o.must(200, "GET", path, o.admin, nil)["entities"].([]any) {
			if m := e.(map[string]any); str(m, "qualifiedId") == "alpha-2" {
				delete(m, "holderGoneSince")
				return m
			}
		}
		t.Fatal(path)
		return nil
	}
	a, b := row("/projects/alpha/work"), row("/projects/alpha/work/orphaned")
	if len(a) != len(b) || a["assignee"] != "red-fox" || a["assigneeId"] != b["assigneeId"] || a["title"] != b["title"] {
		t.Fatal(a, b)
	}
	// Verified and closed work is nobody's to take over.
	for _, status := range []string{"VERIFIED", "DONE", "DROPPED"} {
		o.set(id, "status", status)
		want(t, o.listed("alpha"), "alpha-2 09:02:00Z")
	}
	o.refused(404, "Project not found: nope", "GET", "/projects/nope/work/orphaned", o.admin, nil)
	// An archetype without an assignee is never orphaned.
	o.set(id, "status", "REPORTED")
	o.set(id, "archetype", "TASK")
	want(t, o.listed("alpha"), "alpha-2 09:02:00Z")
}

// When a system does not answer, or answers what cannot be right, the API
// says so and names it.
func TestOrphanedWorkIsNotKnown(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.item("alpha", "Two", "red-fox")
	path, rest := "/projects/alpha/work/orphaned", ", so it is not known which work is orphaned. Try again."
	o.h.Fail(errors.New("down"), nil)
	o.refused(503, "qits-idp does not answer"+rest, "GET", path, o.admin, nil)
	o.h.Fail(nil, errors.New("down"))
	o.refused(503, "qits-workspaces does not answer"+rest, "GET", path, o.admin, nil)
	o.h.Fail(nil, nil)
	o.h.RemoveUser("dana")
	o.h.RemoveUser("both")
	o.refused(503, "qits-idp lists no users at all, which cannot be right"+rest, "GET", path, o.admin, nil)
}

// A dispatched agent holds its item while it is ACTIVE, by its token too.
func TestADispatchedAgentHoldsItsItem(t *testing.T) {
	o := orphans(t)
	id := o.idOf(o.ticket("alpha", "One"))
	o.store(id, "tok-workspace-agent-0194c0de-0000-7000-8000-000000000001", nil, nil)
	o.set(id, "assignee_claimed", false)
	want(t, o.listed("alpha"), "alpha-1 -")
	o.h.AddAgent(workspaces.LiveAgent{EntityID: "alpha-1"})
	want(t, o.listed("alpha"), "")
	o.h.SetAgentState("alpha-1", "REMOVED")
	o.sweep(0)
	o.sweep(time.Hour)
	if c := o.only("alpha").comments; len(c) != 1 || c[0] != "The holder of these items is gone:\n- alpha-1 (REPORTED, held by an agent without a name): One" {
		t.Fatal(c)
	}
}

// After an hour there is one issue for all; more items are a comment, and the
// number stays right until nothing is left.
func TestOneIssueForAllOrphanedWork(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One for @desk\nand @dana", "dana")
	o.item("alpha", "Two", "red-fox")
	o.item("alpha", "Three", "red-fox")
	o.item("beta", "Other", "far")
	o.h.RemoveUser("dana")
	o.sweep(0)
	o.sweep(59 * time.Minute)
	if got := o.issues("alpha"); len(got) != 0 {
		t.Fatal(got)
	}
	o.h.SetAgentState("red-fox", "REMOVED")
	o.sweep(time.Minute) // 10:00: alpha-1 for an hour, the agent's seen now
	i := o.only("alpha")
	want(t, i.status, "OPEN")
	want(t, i.text, "1 item is assigned to a user or an agent that is gone: "+tab+" "+askFor)
	want(t, strings.Join(i.comments, "|"), "The holder of these items is gone:\n- alpha-1 (REPORTED, held by dana): One for @ desk and @ dana")
	if m := refs.Mentions(i.comments[0]); len(m) != 0 {
		t.Fatal(m)
	}
	o.sweep(59 * time.Minute)
	if got := o.only("alpha"); len(got.comments) != 1 {
		t.Fatal(got)
	}
	o.sweep(time.Minute)
	i = o.only("alpha")
	if len(i.comments) != 2 || i.comments[1] != "The holder of these items is gone too:\n- alpha-2 (REPORTED, held by red-fox): Two\n- alpha-3 (REPORTED, held by red-fox): Three" ||
		!strings.HasPrefix(i.text, "3 items are assigned") {
		t.Fatal(i)
	}
	// Nothing new: nothing is written.
	o.env.Bus.Reset()
	audits := o.count("select count(*) from audit_entry")
	o.sweep(5 * time.Minute)
	if len(o.env.Bus.Names()) != 0 || o.count("select count(*) from audit_entry") != audits {
		t.Fatal(o.env.Bus.Names())
	}
	o.give("alpha-1", nil)
	o.set(o.idOf(o.must(200, "GET", "/work/alpha-2", o.admin, nil)), "status", "VERIFIED")
	o.sweep(5 * time.Minute)
	if i = o.only("alpha"); !strings.HasPrefix(i.text, "1 item is assigned") || len(i.comments) != 2 {
		t.Fatal(i)
	}
	o.give("alpha-3", "user:both")
	o.sweep(5 * time.Minute)
	i = o.only("alpha")
	want(t, i.status, "RESOLVED")
	want(t, i.comments[2], "Nothing is left to answer: each item has a new holder or an open external branch, is unassigned, or is verified or closed.")
	want(t, o.count("select count(*) from orphaned_work"), 0)
	want(t, o.count("select count(*) from orphaned_work_issue"), 0)
	if got := o.issues("beta"); len(got) != 0 {
		t.Fatal(got)
	}
}

// Who resolves the issue leaves its items as they are: they come back once
// their status or their holder changes, and new ones make a new issue.
func TestAnAnswerHolds(t *testing.T) {
	for _, target := range []string{"RESOLVED", "OBSOLETE"} {
		t.Run(target, func(t *testing.T) {
			o := orphans(t)
			o.item("alpha", "One", "dana")
			o.item("alpha", "Two", "dana")
			o.item("alpha", "Three", "red-fox")
			o.h.RemoveUser("dana")
			o.sweep(0)
			o.sweep(time.Hour)
			first := o.only("alpha")
			o.must(200, "POST", "/work/"+first.id+"/status", o.admin, map[string]any{"target": target, "reason": "Leave them."})
			o.sweep(time.Minute)
			o.sweep(24 * time.Hour)
			o.only("alpha")
			want(t, o.listed("alpha"), "alpha-2 09:00:00Z, alpha-1 09:00:00Z")

			o.h.SetAgentState("red-fox", "")
			o.sweep(time.Minute)
			o.sweep(time.Hour)
			all := o.issues("alpha")
			if len(all) != 2 || all[0].status != target || !strings.HasPrefix(all[1].text, "1 item is") ||
				len(all[1].comments) != 1 || !strings.HasSuffix(all[1].comments[0], ":\n- alpha-3 (REPORTED, held by red-fox): Three") {
				t.Fatal(all)
			}
			// The status of an answered item changes: it counts again at once, in the open issue.
			o.set(o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil)), "status", "IMPLEMENTING")
			o.sweep(time.Minute)
			all = o.issues("alpha")
			if len(all) != 2 || !strings.HasPrefix(all[1].text, "2 items are") ||
				!strings.HasSuffix(all[1].comments[1], " too:\n- alpha-1 (IMPLEMENTING, held by dana): One") {
				t.Fatal(all)
			}
			// Its holder changes, and that one is gone as well: an hour later.
			o.give("alpha-2", "user:both")
			o.h.AddUser("erin")
			o.h.RemoveUser("both")
			o.sweep(time.Minute)
			o.sweep(59 * time.Minute)
			if all = o.issues("alpha"); !strings.HasPrefix(all[1].text, "2 items are") {
				t.Fatal(all)
			}
			o.sweep(time.Minute)
			if all = o.issues("alpha"); len(all) != 2 || !strings.HasPrefix(all[1].text, "3 items are") {
				t.Fatal(all)
			}
		})
	}
}

// What is not known changes nothing, and an hour goes on.
func TestNotKnownChangesNothing(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.item("beta", "Two", "far")
	o.h.RemoveUser("dana")
	o.sweep(0)
	o.h.Fail(errors.New("down"), nil)
	o.sweep(time.Hour)
	want(t, len(o.issues("alpha")), 0)
	// Another project is swept meanwhile: its holder is an agent.
	o.h.SetAgentState("far", "REMOVED")
	o.sweep(0)
	want(t, o.count("select count(*) from orphaned_work"), 2)
	o.h.Fail(nil, nil)
	o.sweep(time.Minute)
	want(t, o.only("alpha").status, "OPEN")
	want(t, o.listed("alpha"), "alpha-1 09:00:00Z")

	// An empty list of users opens and resolves nothing either.
	o.h.RemoveUser("both")
	o.give("alpha-1", nil)
	o.item("alpha", "Three", "red-fox")
	id := o.idOf(o.must(200, "GET", "/work/alpha-1", o.admin, nil))
	o.store(id, "old", nil, nil)
	o.sweep(time.Minute)
	want(t, o.only("alpha").status, "OPEN")
	want(t, o.listedRows(), "dana")
}

// listedRows are the holders remembered for alpha.
func (o *orphanage) listedRows() string {
	o.t.Helper()
	var s string
	if err := o.env.Deps.DB.QueryRow(context.Background(),
		"select coalesce(string_agg(assignee, ',' order by assignee), '') from orphaned_work where project_id = $1", o.alpha).Scan(&s); err != nil {
		o.t.Fatal(err)
	}
	return s
}

// Sweeps at the same time, and a failure at any write, never make a second
// open issue, name an item twice, or lose one.
func TestNeverTwoOpenIssues(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.item("alpha", "Two", "dana")
	o.h.RemoveUser("dana")
	o.sweep(0)
	o.after(time.Hour)
	s := work.Service{D: o.env.Deps}
	// The issue and what is remembered of it are written together, or neither.
	for _, table := range []string{"orphaned_work_issue", "entity"} {
		mend := o.failing(table, "insert", "true")
		o.sweep(0)
		mend()
		want(t, len(o.issues("alpha")), 0)
	}
	// The issue is there, its comment is not: the next sweep writes it.
	for _, broken := range [][2]string{{"entity_comment", "insert"}, {"orphaned_work", "update"}} {
		mend := o.failing(broken[0], broken[1], "true")
		o.sweep(0)
		mend()
		if i := o.only("alpha"); len(i.comments) != 0 {
			t.Fatal(i)
		}
	}
	var all sync.WaitGroup
	for range 6 {
		all.Go(func() {
			if err := s.SweepOrphans(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	o.sweep(0)
	if i := o.only("alpha"); len(i.comments) != 1 || strings.Count(i.comments[0], "\n- ") != 2 {
		t.Fatal(i)
	}
	// The new number cannot be written: the next sweep does.
	o.give("alpha-1", nil)
	mend := o.failing("orphaned_work_issue", "update", "true")
	o.sweep(0)
	mend()
	want(t, strings.HasPrefix(o.only("alpha").text, "2 items are"), true)
	o.sweep(0)
	want(t, strings.HasPrefix(o.only("alpha").text, "1 item is"), true)
	// Resolving fails: tried again.
	o.give("alpha-2", nil)
	mend = o.failing("entity", "update", "true")
	o.sweep(0)
	mend()
	want(t, o.only("alpha").status, "OPEN")
	// Resolved, and then not remembered: the next sweep notices.
	mend = o.failing("orphaned_work_issue", "delete", "true")
	o.sweep(0)
	mend()
	want(t, o.only("alpha").status, "RESOLVED")
	o.sweep(0)
	want(t, o.count("select count(*) from orphaned_work_issue"), 0)
}

// A sweep leaves the work to the replica that sweeps already.
func TestOneReplicaSweeps(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.h.RemoveUser("dana")
	ctx := context.Background()
	tx, err := o.env.Deps.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(hashtextextended('orphaned-work-sweep', 0))"); err != nil {
		t.Fatal(err)
	}
	o.sweep(0)
	want(t, o.count("select count(*) from orphaned_work"), 0)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	o.sweep(0)
	want(t, o.count("select count(*) from orphaned_work"), 1)
}

// The sweep runs at the start, then every interval, until it is stopped.
func TestTheOrphanSweepKeepsRunning(t *testing.T) {
	o := orphans(t)
	o.item("alpha", "One", "dana")
	o.h.RemoveUser("dana")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); work.Service{D: o.env.Deps}.KeepSweepingOrphans(ctx, 10*time.Millisecond) }()
	await := func(query string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); o.count(query) == 0; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(query)
			}
		}
	}
	await("select count(*) from orphaned_work")
	o.after(time.Hour)
	await("select count(*) from orphaned_work where issue_id is not null")
	stop()
	<-done
	// Stopped already, it ends after one try, also without an interval.
	work.Service{D: o.env.Deps}.KeepSweepingOrphans(ctx, 0)
}

// The description holds the link and never more than an issue may.
func TestALongSlugShortensTheIssue(t *testing.T) {
	o := orphans(t)
	for n, slug := range map[int]string{70: strings.Repeat("a", 70), 140: strings.Repeat("b", 140), 250: strings.Repeat("c", 250)} {
		if _, err := o.env.Deps.DB.Exec(context.Background(), "update project set slug = $1 where id = 'p-alpha'", slug); err != nil {
			t.Fatal(err)
		}
		q := o.item("p-alpha", "One", "dana")
		o.h.RemoveUser("dana")
		o.sweep(0)
		o.sweep(time.Hour)
		all := o.issues("p-alpha")
		last := all[len(all)-1]
		if l := utf8.RuneCountInString(last.text); l > 280 || strings.Contains(last.text, "/"+slug+"/work/orphaned") != (n < 250) {
			t.Fatal(l, last.text)
		}
		o.give(q, nil)
		o.sweep(0)
		o.h.AddUser("dana")
	}
}
