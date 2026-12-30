package desk_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const harness = "/projects/p-qits/front-desk/harness"

// reports is what a container says of who is signed in.
func reports(signedIn map[string]bool) workspaces.CapabilityReport {
	r := workspaces.CapabilityReport{ReportedBy: "d", ImageVersion: "1"}
	for h, in := range signedIn {
		r.Capabilities = append(r.Capabilities, workspaces.HarnessReport{Harness: &h, Authenticated: &in})
	}
	return r
}

func (f *fixture) signedIn(is map[string]bool) {
	f.t.Helper()
	if _, err := (agentconfig.Service{D: f.env.Deps}).Record(bg, reports(is)); err != nil {
		f.t.Fatal(err)
	}
}

// onClaude is conversing on a qits-workspaces that knows the harnesses.
func onClaude(t *testing.T) (*fixture, *live, *clock) {
	t.Helper()
	f, l, c := conversing(t)
	l.harness = "CLAUDE"
	f.signedIn(map[string]bool{"CLAUDE": true, "AGY": true})
	return f, l, c
}

// asks is the desk's entry in the last statement.
func (l *live) asks() workspaces.ProjectAgent {
	agents, _ := l.last()
	return agents["desk"]
}

func (f *fixture) asked() map[string]any {
	f.t.Helper()
	r, _ := f.must(200, "GET", conversation, f.admin, nil)["request"].(map[string]any)
	return r
}

func code(s string) *string { return &s }

var forced = map[string]any{"force": true}

func TestUntilSomebodyChoosesNoHarnessIsStated(t *testing.T) {
	f, l, _ := onClaude(t)
	f.svc.Pass(bg)
	got := f.must(200, "PUT", harness, f.admin, nil) // without a value it only shows
	if l.asks().Harness != "" || f.row().NextHarness != nil || got["harness"] != "CLAUDE" || got["nextHarness"] != "CLAUDE" ||
		got["nextHarnessChosen"] != false || got["nextHarnessRefusal"] != nil || got["state"] != "IDLE" || got["startRefusal"] != nil {
		t.Fatal(l.asks(), got)
	}
	want := "[map[displayName:Claude Code effort:<nil> harness:CLAUDE model:<nil> quotaUsedUp:<nil> refusal:<nil> usable:true] map[displayName:Antigravity effort:<nil> harness:AGY model:<nil> quotaUsedUp:<nil> refusal:<nil> usable:true]]"
	if fmt.Sprint(got["harnesses"]) != want {
		t.Fatal(got["harnesses"])
	}
}

// The choice is stated at once and ends nothing; the next new conversation, the daily one too, is asked for with it.
func TestTheChoiceHoldsFromTheNextConversationOn(t *testing.T) {
	f, l, c := onClaude(t)
	f.daily()
	got := f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "AGY"})
	if got["harness"] != "CLAUDE" || got["nextHarness"] != "AGY" || got["nextHarnessChosen"] != true || got["request"] != nil {
		t.Fatal(got)
	}
	if a := l.asks(); a.Harness != "AGY" || a.EndSession != nil {
		t.Fatalf("%+v", a)
	}
	c.add(24 * time.Hour)
	f.svc.Pass(bg)
	if a := l.asks(); a.Harness != "AGY" || a.EndSession == nil || a.EndSession.SessionID != "s-1" || a.EndSession.Force {
		t.Fatalf("the daily one: %+v", a)
	}
	// Chosen while a request waits, it is the harness of that one.
	f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "CLAUDE"})
	if a := l.asks(); a.Harness != "CLAUDE" || a.EndSession == nil {
		t.Fatalf("%+v", a)
	}
	// It stays after the change, and no other agent gets one.
	l.session = "s-2"
	f.svc.Pass(bg)
	f.must(200, "POST", "/projects/p-qits/agents/ui-builder/start", f.admin, nil)
	agents, _ := l.last()
	if agents["desk"].Harness != "CLAUDE" || agents["ui-builder"].Name == "" || agents["ui-builder"].Harness != "" {
		t.Fatalf("%+v", agents)
	}
	for _, bad := range []any{"KIMI", "claude", 7} {
		if status, body := f.call("PUT", harness, f.admin, map[string]any{"harness": bad}); status != 400 {
			t.Error(bad, status, body)
		}
	}
}

func TestAHarnessThatIsNotSignedInIsRefused(t *testing.T) {
	f, l, c := onClaude(t)
	f.daily()
	f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "AGY"})
	f.signedIn(map[string]bool{"AGY": false})
	why := "Antigravity is not signed in"
	for _, x := range []struct {
		method, path string
		body         any
	}{{"PUT", harness, map[string]any{"harness": "AGY"}}, {"POST", conversation, nil}, {"POST", conversation, forced}} {
		status, body := f.call(x.method, x.path, f.admin, x.body)
		if status != 409 || body["error"] != "NO_HARNESS_USABLE" || !strings.HasPrefix(fmt.Sprint(body["message"]), why) {
			t.Fatal(x, status, body)
		}
	}
	// The daily one is asked for and waits here: qits-workspaces must not begin it.
	c.add(24 * time.Hour)
	f.svc.Pass(bg)
	got := f.must(200, "GET", conversation, f.admin, nil)
	r := got["request"].(map[string]any)
	if l.stated() != nil || r["waitsFor"] != "HARNESS_NOT_USABLE" || r["waitsForText"] != why || r["askedBy"] != "the schedule" ||
		got["nextHarnessRefusal"] != why || got["harnesses"].([]any)[1].(map[string]any)["usable"] != false {
		t.Fatal(l.stated(), got)
	}
	f.signedIn(map[string]bool{"AGY": true})
	f.svc.Pass(bg)
	if e := l.stated(); e == nil || e.SessionID != "s-1" {
		t.Fatal("signed in, it goes on", e)
	}
}

// Another choice frees a request that waits for a sign-in.
func TestTheWayBackIsNotHeldByTheOtherHarness(t *testing.T) {
	f, l, c := onClaude(t)
	f.daily()
	f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "AGY"})
	f.signedIn(map[string]bool{"AGY": false})
	c.add(24 * time.Hour)
	f.svc.Pass(bg)
	f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "CLAUDE"})
	if a := l.asks(); a.Harness != "CLAUDE" || a.EndSession == nil {
		t.Fatalf("%+v", a)
	}
}

// Who signed in since the hourly report is not refused for it.
func TestARefusalAsksTheDaemonAgainFirst(t *testing.T) {
	p := &probed{live: &live{session: "s-1", harness: "CLAUDE"}, placed: true, report: reports(map[string]bool{"AGY": false})}
	f := setup(t, elsewhere(p))
	f.alwaysOn(true)
	f.svc.Pass(bg)
	if status, body := f.call("PUT", harness, f.admin, map[string]any{"harness": "AGY"}); status != 409 {
		t.Fatal(status, body)
	}
	p.report = reports(map[string]bool{"AGY": true})
	f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "AGY"})
}

func TestAForcedConversation(t *testing.T) {
	f, l, c := onClaude(t)
	f.sql("delete from desk_trigger_window")
	l.waitsFor = code("STARTING")
	got := f.must(200, "POST", conversation, f.admin, forced)["request"].(map[string]any)
	at := c.now()
	if e := l.stated(); e == nil || !e.Force || e.SessionID != "" || !e.AskedAt.Equal(at) {
		t.Fatalf("%+v", e)
	}
	if got["forced"] != true || got["ended"] != false || got["waitsFor"] != "STARTING" {
		t.Fatal(got)
	}
	// Until it is done it is stated with its time, also by a service that began anew.
	c.add(time.Minute)
	other := desk.Attach(f.env.Deps)
	other.Runner = l
	other.Pass(bg)
	if e := l.stated(); e == nil || !e.AskedAt.Equal(at) || !e.Force {
		t.Fatalf("%+v", e)
	}
	// Done: the old conversation has ended, and the new one has no name yet.
	l.waitsFor, l.noSession = nil, true
	f.svc.Pass(bg)
	if r := f.asked(); r["ended"] != true || r["forced"] != true || r["waitsFor"] != nil || !strings.HasPrefix(fmt.Sprint(r["waitsForText"]), "nothing: ") {
		t.Fatal(r)
	}
	if desk := (desk.Prompter{S: f.svc}); desk.Rest(bg, "p-qits").Idle {
		t.Fatal("its opening message comes first")
	}
	f.svc.Pass(bg)
	if f.openings() != "" {
		t.Fatal(f.openings())
	}
	l.noSession, l.session = false, "s-2"
	f.svc.Pass(bg)
	if row := f.row(); *row.SessionID != "s-2" || row.EndSessionAskedAt != nil || row.EndSessionAskedBy != nil || f.openings() != "OWED" {
		t.Fatalf("%+v %s", row, f.openings())
	}
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal("s-2 must not end too", l.stated())
	}
}

// A request that waits already becomes a forced one of this moment, and a plain one does not undo that.
func TestForceTakesOverAWaitingRequest(t *testing.T) {
	f, l, c := onClaude(t)
	f.daily()
	c.add(24 * time.Hour)
	l.waitsFor = code("WORKING")
	f.svc.Pass(bg)
	if r := f.asked(); r["forced"] != false || r["askedBy"] != "the schedule" {
		t.Fatal(r)
	}
	c.add(time.Hour)
	l.waitsFor = code("DAEMON_UNREACHABLE")
	r := f.must(200, "POST", conversation, f.admin, forced)["request"].(map[string]any)
	if r["forced"] != true || r["askedBy"] == "the schedule" || r["askedAt"] != "2026-12-28T09:00:00Z" {
		t.Fatal(r)
	}
	c.add(time.Hour)
	again := f.must(200, "POST", conversation, f.admin, nil)["request"].(map[string]any)
	f.svc.Pass(bg) // nor does the schedule
	if again["forced"] != true || again["askedAt"] != r["askedAt"] || !l.stated().Force {
		t.Fatal(again, l.stated())
	}
	// Taken back, it is stated no more, and the next one is a plain one again.
	if got := f.must(200, "DELETE", conversation, f.admin, nil); got["request"] != nil || l.stated() != nil {
		t.Fatal(got, l.stated())
	}
	c.add(time.Minute)
	f.must(200, "POST", conversation, f.admin, nil)
	if e := l.stated(); e == nil || e.Force || e.SessionID != "s-1" {
		t.Fatalf("%+v", e)
	}
}

// Each forced request has a later time than the one before: qits-workspaces does each time once.
func TestForcedTwiceInARow(t *testing.T) {
	f, l, _ := onClaude(t) // the clock stands still
	l.waitsFor = code("STARTING")
	f.must(200, "POST", conversation, f.admin, forced)
	first := *l.stated()
	f.must(200, "POST", conversation, f.admin, forced)
	if second := l.stated(); !second.AskedAt.After(first.AskedAt) || !second.Force {
		t.Fatal(first, second)
	}
	// Also once the one before is done, while the new desk has not begun yet.
	l.waitsFor, l.noSession = nil, true
	f.svc.Pass(bg)
	second := *l.stated()
	l.waitsFor = code("STARTING")
	f.must(200, "POST", conversation, f.admin, forced)
	if third := l.stated(); !third.AskedAt.After(second.AskedAt) || third.SessionID != "" || !third.Force {
		t.Fatal(second, third)
	}
}

// A desk that never began has no conversation to name.
func TestADeskWithoutAConversationIsForced(t *testing.T) {
	f, l, c := onClaude(t)
	f.sql("update front_desk set session_id = null, session_since = null, next_harness = 'CLAUDE'")
	l.noSession, l.harness, l.refusal = true, "AGY", "Antigravity has begun no turn within 3 minutes"
	got := f.must(200, "GET", conversation, f.admin, nil)
	if got["state"] != "FAILED" || got["startRefusal"] != l.refusal || got["harness"] != "AGY" || got["nextHarness"] != "CLAUDE" {
		t.Fatal(got)
	}
	l.waitsFor = code("STARTING")
	if r := f.must(200, "POST", conversation, f.admin, forced)["request"].(map[string]any); r["forced"] != true || r["ended"] != false {
		t.Fatal(r)
	}
	if a := l.asks(); a.Harness != "CLAUDE" || a.EndSession == nil || !a.EndSession.Force {
		t.Fatalf("%+v", a)
	}
	// A plain one is that request.
	if r := f.must(200, "POST", conversation, f.admin, nil)["request"].(map[string]any); r["forced"] != true {
		t.Fatal(r)
	}
	// It names its conversation just before it is ended: the request is about that one too.
	c.add(time.Minute)
	l.noSession = false
	f.svc.Pass(bg)
	f.svc.Pass(bg)
	if e := l.stated(); e == nil || !e.Force || *f.row().SessionID != "s-1" {
		t.Fatalf("%+v", e)
	}
	// Done, and the new one is there within the same minute.
	l.waitsFor, l.session, l.harness, l.refusal = nil, "s-2", "CLAUDE", ""
	f.svc.Pass(bg)
	if got := f.must(200, "GET", conversation, f.admin, nil); got["request"] != nil || got["sessionId"] != "s-2" || got["state"] != "IDLE" {
		t.Fatal(got)
	}
}

// Done, with nothing recorded before and nothing named yet, nothing is left to ask for.
func TestAForcedStartIsOver(t *testing.T) {
	f, l, _ := onClaude(t)
	f.sql("update front_desk set session_id = null, session_since = null")
	l.noSession = true
	if got := f.must(200, "POST", conversation, f.admin, forced); got["request"] != nil || got["sessionId"] != nil {
		t.Fatal(got)
	}
	f.svc.Pass(bg)
	if l.stated() != nil {
		t.Fatal(l.stated())
	}
}

// What qits-workspaces did not hear of is no change that is done.
func TestAForcedRequestStandsWhileQitsWorkspacesIsAway(t *testing.T) {
	f, l, _ := onClaude(t)
	l.err = errors.New("not reachable")
	got := f.must(200, "POST", conversation, f.admin, forced)
	if r := got["request"].(map[string]any); r["forced"] != true || r["ended"] != false || r["waitsForText"] != "not known: qits-workspaces could not be asked" ||
		got["state"] != nil || got["harness"] != nil {
		t.Fatal(got)
	}
	l.err, l.waitsFor = nil, code("STARTING")
	f.svc.Pass(bg)
	if e := l.stated(); e == nil || !e.Force {
		t.Fatalf("%+v", e)
	}
}

// The qits-workspaces from before says no harness. It would refuse a statement with a request that names no
// conversation, and ignore the choice; a plain request works with it as before.
func TestAQitsWorkspacesThatKnowsNoHarness(t *testing.T) {
	f, l, _ := onClaude(t)
	l.harness = ""
	for path, x := range map[string]struct {
		method string
		body   any
	}{harness: {"PUT", map[string]any{"harness": "AGY"}}, conversation: {"POST", forced}} {
		if status, body := f.call(x.method, path, f.admin, x.body); status != 409 || !strings.HasPrefix(fmt.Sprint(body["message"]), "qits-workspaces is too old") {
			t.Fatal(path, status, body)
		}
	}
	got := f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "CLAUDE"})
	if got["harness"] != nil || got["nextHarness"] != "CLAUDE" {
		t.Fatal(got)
	}
	f.must(200, "POST", conversation, f.admin, nil)
	if e := l.stated(); e == nil || e.Force || e.SessionID != "s-1" {
		t.Fatalf("%+v", e)
	}
	// It was set back while a forced one stood.
	l.harness, l.waitsFor = "CLAUDE", code("DAEMON_UNREACHABLE")
	f.must(200, "POST", conversation, f.admin, forced)
	l.harness, l.waitsFor = "", nil
	f.svc.Pass(bg)
	if l.stated() != nil || f.asked()["forced"] != true {
		t.Fatal(l.stated(), f.asked())
	}
}

func TestNobodyWithTheAgentsRoleAloneChangesTheDesk(t *testing.T) {
	f, _, _ := onClaude(t)
	agent := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-a", "project": "p-qits"}, "qits:agent")
	f.must(403, "PUT", harness, agent, map[string]any{"harness": "AGY"})
	f.must(403, "PUT", harness, agent, nil)
	f.must(403, "POST", conversation, agent, forced)
	f.must(200, "GET", conversation, agent, nil)
	f.must(200, "PUT", harness, f.deskToken("p-qits"), map[string]any{"harness": "AGY"})
	f.must(404, "PUT", "/projects/nope/front-desk/harness", f.admin, nil)
}

func TestHarnessQuotaUsedUp(t *testing.T) {
	f, l, c := onClaude(t)
	w := &testkit.Workers{}
	f.env.Deps.Workers = w
	now := c.now()
	fiveH := now.Add(3 * time.Hour)
	weekly := now.Add(48 * time.Hour)
	past := now.Add(-time.Minute)
	gemini := "gemini"

	harnessesOf := func(body map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, item := range body["harnesses"].([]any) {
			m := item.(map[string]any)
			out[m["harness"].(string)] = m
		}
		return out
	}

	// Below 99% or past reset: quotaUsedUp is null.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 98.9, ResetsAt: &fiveH, ReportedAt: now},
			{Harness: "CLAUDE", Group: "", Window: "WEEKLY", UsedPercent: 100, ResetsAt: &past, ReportedAt: now.Add(-time.Hour)},
		},
	}
	got := harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	if got["CLAUDE"]["quotaUsedUp"] != nil || got["AGY"]["quotaUsedUp"] != nil {
		t.Fatalf("expected nil quotaUsedUp, got %+v", got)
	}

	// 5-hour used up at >= 99%.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 99, ResetsAt: &fiveH, ReportedAt: now},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	q, ok := got["CLAUDE"]["quotaUsedUp"].(map[string]any)
	if !ok || q["window"] != "FIVE_HOUR" || q["resetsAt"] != fiveH.Format(time.RFC3339) || got["CLAUDE"]["usable"] != true || got["CLAUDE"]["refusal"] != nil {
		t.Fatalf("5-hour used up: %+v", got["CLAUDE"])
	}

	// Both 5-hour and weekly used up: picks the one that resets latest (weekly).
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 100, ResetsAt: &fiveH, ReportedAt: now},
			{Harness: "CLAUDE", Group: "", Window: "WEEKLY", UsedPercent: 100, ResetsAt: &weekly, ReportedAt: now},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	q = got["CLAUDE"]["quotaUsedUp"].(map[string]any)
	if q["window"] != "WEEKLY" || q["resetsAt"] != weekly.Format(time.RFC3339) {
		t.Fatalf("expected latest reset (WEEKLY), got %+v", q)
	}

	// Choosing a harness whose quota is used up still succeeds (usable stays true, no 409).
	chosen := f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "CLAUDE"})
	if chosen["nextHarness"] != "CLAUDE" || l.asks().Harness != "CLAUDE" {
		t.Fatalf("choosing used-up harness failed: %+v %+v", chosen, l.asks())
	}

	// Unknown resetsAt within window length: non-null with resetsAt: null.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 100, ResetsAt: nil, ReportedAt: now.Add(-2 * time.Hour)},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	q, ok = got["CLAUDE"]["quotaUsedUp"].(map[string]any)
	if !ok || q["window"] != "FIVE_HOUR" || q["resetsAt"] != nil {
		t.Fatalf("unknown reset within window: %+v", got["CLAUDE"])
	}

	// Known resetsAt is preferred over nil even if the nil limit's inferred end is later.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "WEEKLY", UsedPercent: 100, ResetsAt: nil, ReportedAt: now},
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 100, ResetsAt: &fiveH, ReportedAt: now},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	q = got["CLAUDE"]["quotaUsedUp"].(map[string]any)
	if q["window"] != "FIVE_HOUR" || q["resetsAt"] != fiveH.Format(time.RFC3339) {
		t.Fatalf("expected known resetsAt preferred over nil, got %+v", q)
	}

	// Unknown resetsAt past window length: null.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "CLAUDE", Group: "", Window: "FIVE_HOUR", UsedPercent: 100, ResetsAt: nil, ReportedAt: now.Add(-5 * time.Hour)},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	if got["CLAUDE"]["quotaUsedUp"] != nil {
		t.Fatalf("expired unknown reset should be nil, got %+v", got["CLAUDE"])
	}

	// AGY model group filtering: only matches active group from Harnesses; unknown group -> nil.
	w.Quota = workspaces.Quotas{
		Quotas: []workspaces.ProviderQuota{
			{Harness: "AGY", Group: "3p", Window: "FIVE_HOUR", UsedPercent: 100, ResetsAt: &fiveH, ReportedAt: now},
			{Harness: "AGY", Group: "gemini", Window: "WEEKLY", UsedPercent: 100, ResetsAt: &weekly, ReportedAt: now},
		},
	}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	if got["AGY"]["quotaUsedUp"] != nil {
		t.Fatalf("AGY without active group should be nil, got %+v", got["AGY"])
	}
	w.Quota.Harnesses = []struct {
		Harness string  `json:"harness"`
		Group   *string `json:"group"`
	}{{Harness: "AGY", Group: &gemini}}
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	q, ok = got["AGY"]["quotaUsedUp"].(map[string]any)
	if !ok || q["window"] != "WEEKLY" || q["resetsAt"] != weekly.Format(time.RFC3339) {
		t.Fatalf("AGY gemini group: %+v", got["AGY"])
	}

	// Workspaces quota error degrades gracefully to quotaUsedUp: null and 200 OK.
	w.QuotasErr = errors.New("workspaces unreachable")
	got = harnessesOf(f.must(200, "GET", conversation, f.admin, nil))
	if got["CLAUDE"]["quotaUsedUp"] != nil || got["AGY"]["quotaUsedUp"] != nil {
		t.Fatalf("expected nil on error, got %+v", got)
	}
}

func TestPerHarnessModelAndEffortConfiguration(t *testing.T) {
	harnessesOf := func(resp map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, item := range resp["harnesses"].([]any) {
			m := item.(map[string]any)
			out[m["harness"].(string)] = m
		}
		return out
	}
	f, l, _ := onClaude(t)
	l.model, l.effort = "claude-sonnet-4-6", "high"

	// Model or effort without harness is refused with 400.
	for _, body := range []map[string]any{
		{"model": "gemini-4-neon"},
		{"effort": "medium"},
		{"model": nil},
		{"effort": ""},
	} {
		if status, resp := f.call("PUT", harness, f.admin, body); status != 400 {
			t.Fatalf("%v: want 400, got %d %v", body, status, resp)
		}
	}

	// Configure AGY with model and effort, switching nextHarness to AGY.
	got := f.must(200, "PUT", harness, f.admin, map[string]any{
		"harness": "AGY",
		"model":   "gemini-4-neon",
		"effort":  "medium",
	})
	if got["model"] != "claude-sonnet-4-6" || got["effort"] != "high" {
		t.Fatalf("active model/effort: %+v", got)
	}
	if got["nextHarness"] != "AGY" || got["nextModel"] != "gemini-4-neon" || got["nextEffort"] != "medium" {
		t.Fatalf("next model/effort: %+v", got)
	}
	if a := l.asks(); a.Harness != "AGY" || a.Model != "gemini-4-neon" || a.Effort != "medium" {
		t.Fatalf("wanted desk agent: %+v", a)
	}

	// Configure CLAUDE with keepHarness: true — nextHarness stays AGY, CLAUDE gets effort only.
	got = f.must(200, "PUT", harness, f.admin, map[string]any{
		"harness":     "CLAUDE",
		"effort":      "medium",
		"keepHarness": true,
	})
	if got["nextHarness"] != "AGY" || got["nextModel"] != "gemini-4-neon" || got["nextEffort"] != "medium" {
		t.Fatalf("keepHarness should preserve AGY as nextHarness: %+v", got)
	}
	h := harnessesOf(got)
	if h["AGY"]["model"] != "gemini-4-neon" || h["AGY"]["effort"] != "medium" {
		t.Fatalf("AGY option: %+v", h["AGY"])
	}
	if h["CLAUDE"]["model"] != nil || h["CLAUDE"]["effort"] != "medium" {
		t.Fatalf("CLAUDE option: %+v", h["CLAUDE"])
	}
	// Wanted agent still carries AGY's model/effort, not CLAUDE's.
	if a := l.asks(); a.Harness != "AGY" || a.Model != "gemini-4-neon" || a.Effort != "medium" {
		t.Fatalf("wanted desk agent after keepHarness: %+v", a)
	}

	// Switching nextHarness to CLAUDE sends CLAUDE's own (model="", effort="medium") without leaking AGY's model.
	got = f.must(200, "PUT", harness, f.admin, map[string]any{"harness": "CLAUDE"})
	if got["nextHarness"] != "CLAUDE" || got["nextModel"] != nil || got["nextEffort"] != "medium" {
		t.Fatalf("switched to CLAUDE: %+v", got)
	}
	if a := l.asks(); a.Harness != "CLAUDE" || a.Model != "" || a.Effort != "medium" {
		t.Fatalf("wanted desk agent on CLAUDE: %+v", a)
	}

	// Omitting model leaves existing AGY model unchanged; passing "" or null clears back to default.
	got = f.must(200, "PUT", harness, f.admin, map[string]any{
		"harness":     "AGY",
		"effort":      "",
		"keepHarness": true,
	})
	h = harnessesOf(got)
	if h["AGY"]["model"] != "gemini-4-neon" || h["AGY"]["effort"] != nil {
		t.Fatalf("AGY after clearing effort only: %+v", h["AGY"])
	}
	got = f.must(200, "PUT", harness, f.admin, map[string]any{
		"harness":     "AGY",
		"model":       nil,
		"keepHarness": true,
	})
	h = harnessesOf(got)
	if h["AGY"]["model"] != nil || h["AGY"]["effort"] != nil {
		t.Fatalf("AGY after clearing model with null: %+v", h["AGY"])
	}
}
