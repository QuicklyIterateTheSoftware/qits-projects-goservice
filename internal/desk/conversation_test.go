package desk_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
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

// setBrief updates the desk's live brief prompt and returns the new desk guide hash.
func (f *fixture) setBrief(t *testing.T, prompt string) string {
	t.Helper()
	cfg := agentdefaults.Shipped(agentdefaults.ProjectDelivery)
	cfg.SystemPrompt = prompt
	if _, err := (agentconfig.Service{D: f.env.Deps}).Save(bg, agentdefaults.ProjectDelivery, cfg, nil); err != nil {
		t.Fatal(err)
	}
	return guide.RenderHash(bg, f.env.Deps, "desk")
}

// TestBriefHashSeedAndUnchangedNoReset covers AC 1, 2, 7:
// NULL session_brief_hash seeds on first pass without resetting, and an unchanged
// brief across passes or service restarts never triggers a wrap-up or reset.
func TestBriefHashSeedAndUnchangedNoReset(t *testing.T) {
	f, l, c := conversing(t)
	h0 := guide.RenderHash(bg, f.env.Deps, "desk")
	if row := f.row(); row.SessionBriefHash == nil || *row.SessionBriefHash != h0 {
		t.Fatalf("expected initial session_brief_hash %q, got %+v", h0, row.SessionBriefHash)
	}
	// Simulate pre-migration row with NULL session_brief_hash.
	f.sql("update front_desk set session_brief_hash = null")
	c.add(time.Minute)
	f.svc.Pass(bg)
	if row := f.row(); row.SessionBriefHash == nil || *row.SessionBriefHash != h0 ||
		row.WrapUpSessionID != nil || row.WrapUpSentAt != nil || l.stated() != nil || len(l.told["id-desk"]) != 0 {
		t.Fatalf("null hash should seed without reset: %+v stated=%+v told=%v", row, l.stated(), l.told)
	}
	// Service restart with unchanged brief does not reset.
	restarted := desk.Attach(f.env.Deps)
	restarted.Runner = l
	c.add(time.Hour)
	restarted.Pass(bg)
	if row := f.row(); row.WrapUpSessionID != nil || l.stated() != nil || len(l.told["id-desk"]) != 0 {
		t.Fatalf("unchanged brief after restart should not reset: %+v stated=%+v told=%v", row, l.stated(), l.told)
	}
}

// TestBriefChangeIdleWrapUpThenReset covers AC 1, 3, 4, 8:
// brief change while idle sends 1 wrap-up prompt without setting EndSession yet,
// waits until the wrap-up turn finishes idle, then requests non-forced EndSession
// with askedBy == "a brief change", and records the new hash when s-2 starts.
func TestBriefChangeIdleWrapUpThenReset(t *testing.T) {
	f, l, c := conversing(t)
	f.sql("delete from desk_trigger_window")
	before := c.now()
	l.idle = &before

	newHash := f.setBrief(t, "Updated desk brief v2.")
	c.add(time.Minute)
	wrapUpAt := c.now()

	// Phase 1: sends 1 wrap-up prompt, does NOT set EndSession yet.
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || !strings.HasPrefix(l.told["id-desk"][0], "<q.n>\n") ||
		!strings.HasSuffix(l.told["id-desk"][0], "\n</q.n>") || !strings.Contains(l.told["id-desk"][0], "guide "+newHash) {
		t.Fatalf("expected 1 wrapped wrap-up prompt with guide hash %s, got %v", newHash, l.told["id-desk"])
	}
	if l.stated() != nil {
		t.Fatalf("EndSession must not be set on Phase 1 pass: %+v", l.stated())
	}
	if row := f.row(); row.WrapUpSessionID == nil || *row.WrapUpSessionID != "s-1" || row.WrapUpSentAt == nil || !row.WrapUpSentAt.Equal(wrapUpAt) {
		t.Fatalf("wrap_up state not persisted: %+v", row)
	}

	// Still waiting: WaitingSince is still before wrapUpAt, so no second prompt and no EndSession yet.
	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("should still wait for wrap-up turn: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	// Wrap-up turn completes: WaitingSince advances past wrapUpAt, !MessageUnheard, idle.
	c.add(time.Minute)
	doneAt := c.now()
	l.idle = &doneAt
	f.svc.Pass(bg)
	asked := l.stated()
	if asked == nil || asked.SessionID != "s-1" || asked.Force {
		t.Fatalf("expected non-forced EndSession for s-1, got %+v", asked)
	}
	if got := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any); got["askedBy"] != "a brief change" || got["forced"] != false {
		t.Fatalf("expected askedBy='a brief change', got %v", got)
	}

	// New session s-2 starts: stamps newHash, clears wrap_up_*, owes opening, no repeat reset.
	c.add(time.Minute)
	l.session = "s-2"
	f.svc.Pass(bg)
	row := f.row()
	if *row.SessionID != "s-2" || row.SessionBriefHash == nil || *row.SessionBriefHash != newHash ||
		row.WrapUpSessionID != nil || row.WrapUpSentAt != nil || row.EndSessionAskedAt != nil || f.openings() != "OWED" {
		t.Fatalf("new session state wrong: %+v openings=%s", row, f.openings())
	}
	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("should not repeat reset on s-2: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}
}

// TestBriefChangeWhileBusyAndUnheard waits until the queued wrap-up turn finishes.
func TestBriefChangeWhileBusyAndUnheard(t *testing.T) {
	f, l, c := conversing(t)
	l.activity = "BUSY"
	l.idle = nil
	f.setBrief(t, "Updated brief while busy.")

	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("expected queued wrap-up prompt without EndSession: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	// Prompt is queued/unheard even if WaitingSince advances: still wait.
	c.add(time.Minute)
	t1 := c.now()
	l.unheard = true
	l.activity = "IDLE"
	l.idle = &t1
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatalf("must wait while MessageUnheard is true: %+v", l.stated())
	}

	// Heard, still working: still wait.
	l.unheard = false
	l.activity = "BUSY"
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatalf("must wait while desk works: %+v", l.stated())
	}

	// Idle after wrap-up turn: promotes to non-forced EndSession.
	l.activity = "IDLE"
	f.svc.Pass(bg)
	if asked := l.stated(); asked == nil || asked.Force || asked.SessionID != "s-1" {
		t.Fatalf("expected non-forced EndSession, got %+v", asked)
	}
}

// TestBriefChangeTellFailureRollsBackAndRetries verifies that a failed s.tell clears
// the wrap-up claim so the next pass retries.
func TestBriefChangeTellFailureRollsBackAndRetries(t *testing.T) {
	f, l, c := conversing(t)
	f.setBrief(t, "Updated brief with transient tell error.")
	l.tellErr = errors.New("workspace unreachable")

	c.add(time.Minute)
	f.svc.Pass(bg)
	if row := f.row(); row.WrapUpSessionID != nil || row.WrapUpSentAt != nil || l.stated() != nil {
		t.Fatalf("claim should be cleared on tell failure: %+v stated=%+v", row, l.stated())
	}

	// Next pass succeeds.
	l.tellErr = nil
	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || f.row().WrapUpSessionID == nil || l.stated() != nil {
		t.Fatalf("retry should send wrap-up prompt: told=%d row=%+v stated=%+v", len(l.told["id-desk"]), f.row(), l.stated())
	}
}

// TestBriefChangeWrapUpTimeoutPromotesNonForced covers AC 4 timeout fail-safe.
func TestBriefChangeWrapUpTimeoutPromotesNonForced(t *testing.T) {
	f, l, c := conversing(t)
	f.setBrief(t, "Updated brief timeout.")
	l.activity = "IDLE"
	l.idle = nil // WaitingSince never advances

	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("Phase 1 failed: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	c.add(15*time.Minute - time.Second)
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatalf("should not time out before 15m: %+v", l.stated())
	}

	c.add(time.Second)
	f.svc.Pass(bg)
	if asked := l.stated(); asked == nil || asked.Force || asked.SessionID != "s-1" {
		t.Fatalf("expected non-forced EndSession after 15m timeout, got %+v", asked)
	}
}

// TestBriefChangeRestartMidWrapUp covers AC 5: a service restart mid-wrap-up
// neither sends a second wrap-up prompt nor loses track of the pending reset.
func TestBriefChangeRestartMidWrapUp(t *testing.T) {
	f, l, c := conversing(t)
	f.setBrief(t, "Updated brief before restart.")

	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("Phase 1 failed: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	// Simulate service restart on the same DB.
	restarted := desk.Attach(f.env.Deps)
	restarted.Runner = l
	c.add(time.Minute)
	restarted.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("restart must not send second prompt: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	// Wrap-up turn ends idle: restarted service completes the reset.
	c.add(time.Minute)
	doneAt := c.now()
	l.idle = &doneAt
	restarted.Pass(bg)
	if asked := l.stated(); asked == nil || asked.Force || asked.SessionID != "s-1" {
		t.Fatalf("restarted service should complete reset: %+v", asked)
	}
}

// TestBriefChangeCancelUpdatesHash covers AC 6: cancelling a brief-change reset
// clears wrap_up_* and updates session_brief_hash so the same brief does not re-trigger.
func TestBriefChangeCancelUpdatesHash(t *testing.T) {
	f, l, c := conversing(t)
	h2 := f.setBrief(t, "Updated brief to cancel.")

	c.add(time.Minute)
	f.svc.Pass(bg)
	c.add(time.Minute)
	doneAt := c.now()
	l.idle = &doneAt
	f.svc.Pass(bg)
	if l.stated() == nil {
		t.Fatal("expected EndSession before cancel")
	}

	// Cancel the reset.
	if got := f.must(200, "DELETE", conversation, f.admin, nil); got["request"] != nil {
		t.Fatalf("expected request cleared, got %v", got)
	}
	if row := f.row(); row.SessionBriefHash == nil || *row.SessionBriefHash != h2 || row.WrapUpSessionID != nil || row.WrapUpSentAt != nil {
		t.Fatalf("cancel should update brief hash and clear wrap_up: %+v", row)
	}

	// Next pass with same brief does not re-trigger.
	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 1 || l.stated() != nil {
		t.Fatalf("same brief must not re-trigger after cancel: told=%d stated=%+v", len(l.told["id-desk"]), l.stated())
	}

	// Changing the brief again triggers a new wrap-up.
	f.setBrief(t, "Updated brief v3 after cancel.")
	c.add(time.Minute)
	f.svc.Pass(bg)
	if len(l.told["id-desk"]) != 2 {
		t.Fatalf("new brief after cancel should trigger wrap-up: told=%d", len(l.told["id-desk"]))
	}
}
