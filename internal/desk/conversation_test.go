package desk_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// clock is the service's time in a test.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

const conversation = "/projects/p-qits/front-desk/conversation"

// conversing is a delivery desk that is up, idle and in the conversation s-1,
// recorded at the clock's start.
func conversing(t *testing.T) (*fixture, *live, *clock) {
	t.Helper()
	l := &live{session: "s-1", activity: "IDLE"}
	c := &clock{at: time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)}
	f := setup(t, elsewhere(l), func(*fixture) func(*app.Deps) { return func(d *app.Deps) { d.Now = c.now } })
	f.alwaysOn(true)
	f.svc.Pass(bg)
	return f, l, c
}

// daily turns the setting on.
func (f *fixture) daily() {
	f.sql("update project set new_conversation_seconds = 86400 where id = 'p-qits'")
}

// stated is what the last statement asks to end; nil for nothing.
func (l *live) stated() *workspaces.EndSession {
	agents, _ := l.last()
	return agents["desk"].EndSession
}

func TestTheKeeperAsksOnceADay(t *testing.T) {
	f, l, c := conversing(t)
	c.add(100 * time.Hour)
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal("the setting is off", l.stated())
	}
	c.add(-100 * time.Hour)
	f.daily()
	c.add(24*time.Hour - time.Second)
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal("not due yet", l.stated())
	}
	c.add(time.Second)
	f.svc.Pass(bg)
	asked := l.stated()
	if asked == nil || asked.SessionID != "s-1" || !asked.AskedAt.Equal(c.now()) {
		t.Fatalf("due: %+v", asked)
	}
	// It is asked once, and stated until it is done.
	c.add(time.Hour)
	f.svc.Pass(bg)
	if again := l.stated(); again == nil || *again != *asked {
		t.Fatalf("%+v, not %+v", again, asked)
	}
	if got := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any); got["askedBy"] != "the schedule" {
		t.Fatal(got)
	}
	// Another one than the desk is asked nothing.
	f.must(200, "POST", "/projects/p-qits/agents/ui-builder/start", f.admin, nil)
	if agents, _ := l.last(); agents["ui-builder"].Name == "" || agents["ui-builder"].EndSession != nil {
		t.Fatalf("%+v", agents)
	}
}

// The conversation from before the first recording is of an unknown age.
func TestAConversationOfAnUnknownAgeIsDue(t *testing.T) {
	f, l, c := conversing(t)
	f.sql("update front_desk set session_since = null")
	f.daily()
	got := f.must(200, "GET", conversation, f.admin, nil)
	if got["since"] != nil || got["nextDueAt"] != c.now().Format(time.RFC3339) || got["request"] != nil {
		t.Fatal(got)
	}
	f.svc.Pass(bg)
	if l.stated() == nil {
		t.Fatal("it is due")
	}
}

func TestADeskWithoutAConversationIsNotDue(t *testing.T) {
	f, l, _ := conversing(t)
	f.sql("update front_desk set session_id = null, session_since = null")
	l.noSession = true
	f.daily()
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal(l.stated())
	}
	got := f.must(200, "GET", conversation, f.admin, nil)
	if got["sessionId"] != nil || got["nextDueAt"] != nil {
		t.Fatal(got)
	}
	if code, body := f.call("POST", conversation, f.admin, nil); code != 409 || body["message"] != "The desk has no conversation yet, so there is none to replace." {
		t.Fatal(code, body)
	}
}

func TestACancelRestartsTheCount(t *testing.T) {
	f, l, c := conversing(t)
	f.daily()
	// Without a request a cancel changes nothing.
	c.add(23 * time.Hour)
	if got := f.must(200, "DELETE", conversation, f.admin, nil); got["nextDueAt"] != "2026-12-28T08:00:00Z" || got["request"] != nil {
		t.Fatal(got)
	}
	c.add(time.Hour)
	f.svc.Pass(bg)
	if l.stated() == nil {
		t.Fatal("it is due")
	}
	c.add(time.Hour)
	if got := f.must(200, "DELETE", conversation, f.admin, nil); got["nextDueAt"] != "2026-12-29T09:00:00Z" || got["request"] != nil || got["since"] != "2026-12-27T08:00:00Z" {
		t.Fatal(got)
	}
	if l.stated() != nil {
		t.Fatal("qits-workspaces was not told", l.stated())
	}
	c.add(24*time.Hour - time.Second)
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal("the count began again with the cancel")
	}
	c.add(time.Second)
	f.svc.Pass(bg)
	if l.stated() == nil {
		t.Fatal("it is due again")
	}
}

func TestAPersonAsksForANewConversation(t *testing.T) {
	f, l, c := conversing(t)
	first := f.must(200, "POST", conversation, f.env.Idp.Person(t, "qits:admin"), nil)
	asked := first["request"].(map[string]any)
	if first["sessionId"] != "s-1" || first["newConversationEvery"] != nil || first["nextDueAt"] != nil ||
		asked["askedAt"] != "2026-12-27T08:00:00Z" || asked["askedBy"] == "" || asked["askedBy"] == "the schedule" ||
		asked["waitsFor"] != nil || asked["waitsForText"] != "qits-workspaces has not said yet what it waits for" || asked["ended"] != false {
		t.Fatal(first)
	}
	if e := l.stated(); e == nil || e.SessionID != "s-1" {
		t.Fatal("qits-workspaces was not told at once", e)
	}
	// Asked again, by another one and through another project, it is the same request.
	c.add(time.Minute)
	f.project("beta")
	again := f.must(200, "POST", "/projects/beta/front-desk/conversation", f.env.Idp.MintClaims(t, map[string]any{"sub": "u-2", "upn": "erin"}, "qits:admin"), nil)
	if fmt.Sprint(again) != fmt.Sprint(first) {
		t.Fatal(again, first)
	}
	for code, text := range map[string]string{"DRAFT": "a half-typed prompt stands in the desk's session", "SOMETHING_NEW": "SOMETHING_NEW"} {
		l.waitsFor = &code
		if got := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any); got["waitsFor"] != code || got["waitsForText"] != text {
			t.Fatal(got)
		}
	}
	l.err = errors.New("not reachable")
	if got := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any); got["waitsFor"] != nil || got["waitsForText"] != "not known: qits-workspaces could not be asked" {
		t.Fatal(got)
	}
	f.must(404, "GET", "/projects/nope/front-desk/conversation", f.admin, nil)
	f.must(404, "POST", "/projects/nope/front-desk/conversation", f.admin, nil)
	f.must(404, "DELETE", "/projects/nope/front-desk/conversation", f.admin, nil)
}

// The new session ends the request and is owed one opening message; the same
// session, as after a restart, neither.
func TestTheNewConversationEndsTheRequest(t *testing.T) {
	f, l, c := conversing(t)
	f.sql("delete from desk_trigger_window")
	f.must(200, "POST", conversation, f.admin, nil)
	f.svc.Pass(bg)
	if f.openings() != "" || l.stated() == nil {
		t.Fatal("the same conversation", f.openings())
	}
	l.noSession = true // between the two
	if got := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any); got["ended"] != true || got["waitsFor"] != nil ||
		got["waitsForText"] != "nothing: the old conversation has ended, and the new one begins" {
		t.Fatal(got)
	}
	f.svc.Pass(bg)
	if f.openings() != "" || l.stated() == nil {
		t.Fatal("no conversation yet", f.openings())
	}
	c.add(time.Hour)
	l.noSession, l.session = false, "s-2"
	f.svc.Pass(bg)
	row := f.row()
	if *row.SessionID != "s-2" || row.EndSessionID != nil || row.EndSessionAskedAt != nil || row.EndSessionAskedBy != nil ||
		!row.SessionSince.Equal(c.now()) || f.openings() != "OWED" {
		t.Fatalf("%+v %s", row, f.openings())
	}
	c.add(time.Hour)
	f.svc.Pass(bg)
	if l.stated() != nil || f.openings() != "OWED" || !f.row().SessionSince.Equal(c.now().Add(-time.Hour)) {
		t.Fatal("a restart of the workspace goes on with s-2", l.stated(), f.openings())
	}
}

// The request, the session and the opening are one transaction.
func TestARequestStaysWhenTheReportIsNotRecorded(t *testing.T) {
	f, l, _ := conversing(t)
	f.must(200, "POST", conversation, f.admin, nil)
	f.sql("delete from desk_trigger_window")
	f.sql("alter table desk_trigger_window rename to away")
	l.session = "s-2"
	f.svc.Pass(bg)
	f.sql("alter table away rename to desk_trigger_window")
	if row := f.row(); *row.SessionID != "s-1" || row.EndSessionID == nil {
		t.Fatalf("%+v", row)
	}
	f.svc.Pass(bg)
	if row := f.row(); *row.SessionID != "s-2" || row.EndSessionID != nil || f.openings() != "OWED" {
		t.Fatalf("%+v %s", row, f.openings())
	}
}

// A request that the version before left behind, for a session that is gone,
// counts for nothing.
func TestARequestForAnotherConversationIsNone(t *testing.T) {
	f, l, _ := conversing(t)
	f.sql("update front_desk set end_session_id = 's-0', end_session_asked_at = now()")
	f.svc.Pass(bg)
	if l.stated() != nil || f.must(200, "GET", conversation, f.admin, nil)["request"] != nil {
		t.Fatal(l.stated())
	}
	if got := f.must(200, "POST", conversation, f.admin, nil); got["request"] == nil || l.stated().SessionID != "s-1" {
		t.Fatal(got)
	}
}

// Two replicas make one request, whoever is first.
func TestTwoReplicasAskOnce(t *testing.T) {
	f, l, c := conversing(t)
	f.daily()
	c.add(25 * time.Hour)
	other := desk.Attach(f.env.Deps) // on the same database
	other.Runner = l
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, svc := range []*desk.Service{f.svc, other} {
		wg.Go(func() {
			<-start
			for range 5 {
				svc.Pass(bg)
			}
		})
	}
	close(start)
	wg.Wait()
	if n := strings.Count(f.log.String(), "it is older than front_desk.new_conversation_every"); n != 1 {
		t.Fatal(n, "requests")
	}
	if l.stated() == nil {
		t.Fatal("nothing was asked")
	}
}

// While a desk that had a conversation reports none, nothing is typed: its
// opening message comes first. That ends by itself, so a harness that never
// says its session gets its triggers.
func TestADeskBetweenTwoConversationsIsNotIdle(t *testing.T) {
	f, l, c := conversing(t)
	p := desk.Prompter{S: f.svc}
	if !p.Rest(bg, "p-qits").Idle {
		t.Fatal("it is idle in s-1")
	}
	l.noSession = true
	if p.Rest(bg, "p-qits").Idle {
		t.Fatal("between two conversations")
	}
	c.add(10*time.Minute - time.Second)
	if p.Rest(bg, "p-qits").Idle {
		t.Fatal("still between them")
	}
	c.add(time.Second)
	if !p.Rest(bg, "p-qits").Idle {
		t.Fatal("it says no conversation at all")
	}
	// Seen with one, the next time counts anew.
	l.noSession = false
	f.svc.Pass(bg)
	l.noSession = true
	if p.Rest(bg, "p-qits").Idle {
		t.Fatal("between two conversations again")
	}
	// One that never had a conversation waits for nothing.
	f.sql("update front_desk set session_id = null")
	if !p.Rest(bg, "p-qits").Idle {
		t.Fatal("it never said one")
	}
}

// What waits while the conversation is replaced is not lost: the opening goes
// first, then the window with its line, in a message of its own.
func TestTheWaitingTriggersFollowTheOpening(t *testing.T) {
	for _, state := range []string{"OPEN", "OWED"} {
		t.Run(state, func(t *testing.T) {
			f, l, c := conversing(t)
			triggers := f.svc.Triggers
			triggers.Prompter = desk.Prompter{S: f.svc}
			f.sql("delete from desk_trigger_window") // s-1 had its opening
			f.must(200, "POST", conversation, f.admin, nil)
			f.sql(`insert into desk_trigger_window (id, project_id, opened_at, closed_at, state, attempts)
				values ('55130000-0000-4000-8000-000000000001', 'p-qits', $1, case when $2 = 'OWED' then $1::timestamptz end, $2, 0)`, c.now(), state)
			f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, label, event_id, occurred_at, admitted_at)
				values ('55130000-0000-4000-8000-000000000002', '55130000-0000-4000-8000-000000000001', 'desk-mentioned', 'qits-7', 'Look at this',
				'55130000-0000-4000-8000-000000000003', $1, $1)`, c.now())
			c.add(time.Minute)
			told := func() []string { return l.told["id-desk"] }
			l.noSession = true
			triggers.Pass(bg)
			l.noSession, l.session = false, "s-2" // up, but not recorded
			triggers.Pass(bg)
			if len(told()) != 0 {
				t.Fatal("told before the opening is owed", told())
			}
			f.svc.Pass(bg)
			for range 5 {
				triggers.Pass(bg)
				c.add(2 * time.Minute)
			}
			if len(told()) != 2 || !strings.Contains(told()[0], "Your conversation is new.") || !strings.Contains(told()[1], "qits-7") ||
				strings.Contains(told()[1], "Your conversation is new.") {
				t.Fatal(len(told()), told())
			}
		})
	}
}
