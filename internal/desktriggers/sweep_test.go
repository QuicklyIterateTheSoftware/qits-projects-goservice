package desktriggers_test

import (
	"context"
	"strings"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// fading is a source whose lines stop holding once told.
type fading struct{ gone bool }

func (fading) ID() string            { return "fading" }
func (fading) Order() int            { return 99 }
func (fading) Names() []string       { return nil }
func (fading) RequestedByDesk() bool { return false }
func (fading) Qualify(context.Context, *store.Queries, string, eventstream.Frame) ([]desktriggers.Trigger, error) {
	return nil, nil
}
func (s *fading) Resolved(_ context.Context, _ string, lines []store.DeskTriggerEvent) map[string]bool {
	out := map[string]bool{}
	for _, l := range lines {
		out[l.ID] = s.gone
	}
	return out
}
func (fading) Render(_ string, lines []store.DeskTriggerEvent) string {
	return "Fading:\n- " + lines[0].ItemRef
}

func (f *fixture) fading() *fading {
	src := &fading{}
	f.s.Sources = append(f.s.Sources, src)
	return src
}

func (f *fixture) admit(src desktriggers.Source, projectID, ref string) string {
	f.t.Helper()
	id, err := f.s.Admit(src, desktriggers.Trigger{ProjectID: projectID, ItemRef: ref, EventID: "00000000-0000-4000-8000-0000000000" +
		ref[len(ref)-2:]}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

// A verified item: the window closes after its span into one message, which
// is typed into the desk and confirmed taken.
func TestAWindowIsDeliveredAndConfirmed(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w := f.only("p1")
	f.pass(time.Minute)
	if f.window(w.ID).State != desktriggers.Open || len(f.p.prompts) != 0 {
		t.Fatal("not due yet")
	}
	cmd := "cmd-1"
	taken := f.now.Add(15 * time.Minute)
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptDelivered, CommandID: &cmd}
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(14 * time.Minute)
	got := f.window(w.ID)
	want := "You are the delivery desk of project alpha. " + guide.Pointer(guide.RenderHash(bg, f.env.Deps, "desk")) +
		" Then act on what happened below. (desk trigger " + w.ID + ", 2026-12-08T10:00:00Z to 2026-12-08T10:15:00Z)" +
		"\n\nMoved to VERIFIED:\n- alpha-7 (Fix)"
	if len(f.p.prompts) != 1 || f.p.prompts[0] != want || text(got.Message) != want {
		t.Fatalf("%q", f.p.prompts)
	}
	if got.State != desktriggers.Delivered || !got.ConfirmedAt.Equal(taken) || text(got.CommandID) != cmd || got.Attempts != 1 ||
		*got.LastStatus != 200 || got.SentAt == nil || f.p.turns[0] != desktriggers.Marker(w.ID) {
		t.Fatalf("%+v", got)
	}
	f.pass(time.Minute)
	if len(f.p.prompts) != 1 {
		t.Fatal("delivered once")
	}
}

// A refusal or no daemon stays owed and is retried; past the give-up it
// fails; a malformed prompt fails at once.
func TestAWindowNotTaken(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.project("p2", "beta")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.on("EntityTransitioned", verified("p2", 7, "Fix", "dana"))
	w1, w2 := f.only("p1"), f.only("p2")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409, Detail: "busy"}
	f.pass(15 * time.Minute)
	if got := f.window(w1.ID); got.State != desktriggers.Owed || got.Attempts != 1 || *got.LastStatus != 409 || *got.LastDetail != "busy" {
		t.Fatalf("%+v", got)
	}
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: "no daemon"}
	f.pass(time.Minute)
	if got := f.window(w1.ID); got.State != desktriggers.Owed || got.Attempts != 2 || *got.LastStatus != 503 || len(f.p.prompts) != 4 {
		t.Fatalf("%+v", got)
	}
	f.pass(4 * time.Hour)
	got := f.window(w1.ID)
	if got.State != desktriggers.Failed || *got.LastDetail != "Owed for longer than PT4H (QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP); given up. Last: no daemon" ||
		len(f.p.prompts) != 4 {
		t.Fatalf("%+v", got)
	}
	if got := f.window(w2.ID); got.State != desktriggers.Failed {
		t.Fatalf("%+v", got)
	}
	f.on("EntityTransitioned", verified("p2", 8, "More", "dana"))
	w3 := f.windows("p2")[0]
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Detail: "too long"}
	f.pass(15 * time.Minute)
	if got := f.window(w3.ID); got.State != desktriggers.Failed || *got.LastStatus != 400 || *got.LastDetail != "too long" {
		t.Fatalf("%+v", got)
	}
	f.exec("update desk_trigger_window set state = 'OWED', closed_at = $2, last_detail = null where id = $1", w3.ID,
		f.now.Add(-5*time.Hour))
	f.pass(time.Second)
	if got := f.window(w3.ID); got.State != desktriggers.Failed || *got.LastDetail != "Owed for longer than PT4H (QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP); given up." {
		t.Fatalf("%+v", got)
	}
}

// Queued behind a running turn: seen in the daemon's queue, then out of
// it and sent; nudged once per project; undelivered with one shared issue,
// which a later turn resolves.
func TestQueuedThenUndeliveredThenSettled(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w1 := f.only("p1")
	pos := int32(2)
	cmd := "cmd-1"
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptQueued, CommandID: &cmd, Position: &pos}
	f.p.reading = desktriggers.Reading{Queued: true}
	f.pass(15 * time.Minute)
	if got := f.window(w1.ID); got.State != desktriggers.Queued || *got.QueuePosition != 2 || got.QueueSeenAt == nil {
		t.Fatalf("%+v", got)
	}
	f.pass(time.Second)
	f.p.reading = desktriggers.Reading{KeptCommandID: cmd}
	f.pass(10 * time.Second)
	sent := f.now
	if got := f.window(w1.ID); got.State != desktriggers.Sent || !got.SentAt.Equal(sent) {
		t.Fatalf("%+v", got)
	}
	// A second window of the project typed at the same time.
	w2 := "00000000-0000-4000-8000-0000000000b2"
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, sent_at, command_id)
		values ($1, 'p1', $2, $2, 'SENT', 1, $2, $2, 'cmd-1')`, w2, sent)
	f.pass(59 * time.Second)
	if f.p.submits != 0 {
		t.Fatal("not yet")
	}
	f.pass(2 * time.Second)
	a, b := f.window(w1.ID), f.window(w2)
	if f.p.submits != 1 || a.NudgedAt == nil || b.NudgedAt == nil || *a.LastDetail != "Not taken within the bound; a lone Enter was sent." ||
		*b.LastDetail != "Not taken within the bound; covered by the lone Enter sent this pass for window "+w1.ID+"." {
		t.Fatalf("%+v %+v", a, b)
	}
	f.pass(30 * time.Second)
	if f.window(w1.ID).State != desktriggers.Sent {
		t.Fatal("nudged, waiting")
	}
	f.pass(31 * time.Second)
	a, b = f.window(w1.ID), f.window(w2)
	if a.State != desktriggers.Undelivered || b.State != desktriggers.Undelivered || a.Issue == nil || text(b.Issue) != *a.Issue ||
		!strings.HasPrefix(*a.LastDetail, "Typed at ") {
		t.Fatalf("%+v %+v", a, b)
	}
	issue, err := resolve.Entity(bg, f.q(), *a.Issue)
	if err != nil || issue.Archetype != "ISSUE" || issue.Status != "OPEN" || issue.Title != desktriggers.IssueTitle("alpha", w1.ID) {
		t.Fatal(issue, err)
	}
	f.pass(time.Second)
	if f.window(w1.ID).IssueResolvedAt != nil {
		t.Fatal("nothing landed yet")
	}
	later := f.now.Add(time.Second)
	f.p.reading = desktriggers.Reading{LastPromptAt: &later, KeptCommandID: cmd}
	f.pass(5 * time.Second)
	a, b = f.window(w1.ID), f.window(w2)
	if a.IssueResolvedAt == nil || b.IssueResolvedAt == nil || a.State != desktriggers.Undelivered {
		t.Fatalf("%+v %+v", a, b)
	}
	if issue, _ = resolve.Entity(bg, f.q(), *a.Issue); issue.Status != "RESOLVED" {
		t.Fatal(issue.Status)
	}
	turns := len(f.p.turns)
	f.pass(time.Minute)
	if len(f.p.turns) != turns {
		t.Fatal("settled windows are not asked about")
	}
}

// The other readings: a daemon too old to confirm, a transcript that cannot
// be read, a queued prompt the daemon lost, a late turn, a replaced
// session and an issue somebody closed.
func TestTheReadings(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	put := func(id, state string, change string) {
		t.Helper()
		f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, accepted_at, command_id)
			values ($1, 'p1', $2, $2, $3, 1, $2, $2, 'cmd-1')`, id, f.now, state)
		if change != "" {
			f.exec("update desk_trigger_window set "+change+" where id = $1", id)
		}
	}
	id := func(n string) string { return "00000000-0000-4000-8000-0000000000" + n }
	// Too old: typed and queued windows count delivered unconfirmed; an
	// undelivered one waits.
	f.p.reading = desktriggers.Reading{Kind: desktriggers.TurnTooOld}
	put(id("01"), "SENT", "sent_at = accepted_at")
	put(id("02"), "QUEUED", "")
	put(id("03"), "UNDELIVERED", "issue = 'x-1'")
	f.s.Issues = &issues{open: true}
	f.pass(time.Second)
	if a, b, c := f.window(id("01")), f.window(id("02")), f.window(id("03")); a.State != desktriggers.Delivered ||
		!strings.HasPrefix(*a.LastDetail, "Typed; not confirmed") || b.State != desktriggers.Delivered ||
		!strings.HasPrefix(*b.LastDetail, "Queued; not confirmed") || c.State != desktriggers.Undelivered {
		t.Fatalf("%+v %+v %+v", a, b, c)
	}
	// Unknown: nothing changes.
	f.p.reading = desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: "no daemon"}
	put(id("04"), "SENT", "sent_at = null, accepted_at = null")
	f.pass(time.Hour)
	if got := f.window(id("04")); got.SentAt != nil {
		t.Fatalf("%+v", got)
	}
	// A sent window without its time gets one; a queued one never seen is
	// owed again past the bound.
	f.p.reading = desktriggers.Reading{}
	put(id("05"), "QUEUED", "accepted_at = now() + interval '1 day'")
	f.pass(time.Second)
	if got := f.window(id("04")); got.SentAt == nil {
		t.Fatalf("%+v", got)
	}
	if got := f.window(id("02")); got.State != desktriggers.Delivered {
		t.Fatal(got)
	}
	f.exec("update desk_trigger_window set accepted_at = $2 where id = $1", id("05"), f.now.Add(-time.Hour))
	f.pass(time.Second)
	if got := f.window(id("05")); got.State != desktriggers.Owed || got.CommandID != nil || got.AcceptedAt != nil ||
		!strings.HasPrefix(*got.LastDetail, "Queued at ") {
		t.Fatalf("%+v", got)
	}
	// An undelivered window whose turn turns up is delivered late; one
	// whose session was replaced is settled; one whose issue somebody
	// closed is settled.
	taken := f.now
	f.exec("delete from desk_trigger_window")
	is := &issues{open: true}
	f.s.Issues = is
	put(id("06"), "UNDELIVERED", "issue = 'x-1', sent_at = accepted_at")
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if got := f.window(id("06")); got.State != desktriggers.Delivered || got.IssueResolvedAt == nil || is.resolved != 1 {
		t.Fatalf("%+v", got)
	}
	put(id("07"), "UNDELIVERED", "issue = 'x-2', sent_at = accepted_at")
	is.open = true
	f.p.reading = desktriggers.Reading{KeptCommandID: "cmd-2"}
	f.pass(time.Second)
	if got := f.window(id("07")); got.IssueResolvedAt == nil || is.resolved != 2 {
		t.Fatalf("%+v", got)
	}
	put(id("08"), "UNDELIVERED", "issue = 'x-3', sent_at = accepted_at")
	is.open = false
	f.pass(time.Second)
	if got := f.window(id("08")); got.IssueResolvedAt == nil || is.resolved != 2 || !strings.Contains(f.log.String(), "closed by somebody") {
		t.Fatalf("%+v", got)
	}
	// An undelivered window without an issue files one; the filing can
	// fail and is tried again.
	put(id("09"), "UNDELIVERED", "")
	is.openErr = errBoom
	f.pass(time.Second)
	if got := f.window(id("09")); got.Issue != nil || !strings.Contains(f.log.String(), "could not file the issue") {
		t.Fatalf("%+v", got)
	}
	is.openErr = nil
	f.pass(time.Second)
	if got := f.window(id("09")); text(got.Issue) != "p-99" {
		t.Fatalf("%+v", got)
	}
	// Resolving can fail, and an issue that cannot be read is treated as
	// open.
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	is.resolveErr, is.readErr = errBoom, errBoom
	f.pass(time.Second)
	if got := f.window(id("09")); got.State != desktriggers.Delivered || got.IssueResolvedAt != nil ||
		!strings.Contains(f.log.String(), "could not resolve issue p-99") {
		t.Fatalf("%+v", got)
	}
	// Without an issue filer nothing is filed and every issue reads open.
	f.s.Issues = nil
	put(id("10"), "UNDELIVERED", "")
	f.p.reading = desktriggers.Reading{}
	f.pass(time.Second)
	if got := f.window(id("10")); got.Issue != nil {
		t.Fatalf("%+v", got)
	}
	put(id("11"), "UNDELIVERED", "issue = 'x-4'")
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if got := f.window(id("11")); got.State != desktriggers.Delivered || got.IssueResolvedAt != nil {
		t.Fatalf("%+v", got)
	}
}

// A lone Enter the daemon refuses is recorded as such.
func TestARefusedEnter(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, sent_at)
		values ('00000000-0000-4000-8000-000000000001', 'p1', $1, $1, 'SENT', 1, $1, $1)`, f.now)
	f.p.refuse = "too old"
	f.pass(time.Hour)
	if got := f.window("00000000-0000-4000-8000-000000000001"); text(got.LastDetail) != "Not taken within the bound; the lone Enter could not be sent: too old" {
		t.Fatalf("%+v", got)
	}
}

// Lines that stop holding are dropped: a window left with none closes
// redundant, as does an owed one at its retry; a line of a source this
// service lacks is left out.
func TestLinesThatNoLongerHold(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	src := f.fading()
	w := f.admit(src, "p1", "x-01")
	src.gone = true
	f.pass(15 * time.Minute)
	if got := f.window(w); got.State != desktriggers.Redundant || len(f.lines(w)) != 0 || len(f.p.prompts) != 0 {
		t.Fatalf("%+v", got)
	}
	src.gone = false
	w = f.admit(src, "p1", "x-02")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 503}
	f.pass(15 * time.Minute)
	if got := f.window(w); got.State != desktriggers.Owed || !strings.HasSuffix(*got.Message, "Fading:\n- x-02") {
		t.Fatalf("%+v", got)
	}
	src.gone = true
	f.pass(time.Minute)
	if got := f.window(w); got.State != desktriggers.Redundant || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
	f.s.Sources = f.s.Sources[:len(f.s.Sources)-1]
	w = f.admit(src, "p1", "x-03")
	f.pass(15 * time.Minute)
	if got := f.window(w); got.State != desktriggers.Redundant || !strings.Contains(f.log.String(), "source this service does not have") {
		t.Fatalf("%+v", got)
	}
}

// Without a prompter the sweep closes windows and types nothing.
func TestWithoutAPrompter(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.s.Prompter = nil
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.pass(15 * time.Minute)
	if got := f.only("p1"); got.State != desktriggers.Owed {
		t.Fatalf("%+v", got)
	}
}

// A wait alone opens without the delivery desk's preamble and without the
// Slots section; news ends with it.
func TestTheMessage(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 999, time.UTC)
	w := store.DeskTriggerWindow{ID: "w", OpenedAt: at, ClosesAt: at.Add(time.Minute)}
	label := "Go on."
	waits := map[string][]store.DeskTriggerEvent{"wait": {{ItemRef: "w-1", Label: &label}}}
	if got := f.s.Message("alpha", "h", w, waits, "Slots: running 1"); got != "A wait you declared has closed. "+guide.Pointer("h")+
		" (desk trigger w, 2026-12-08T10:00:00Z to 2026-12-08T10:01:00Z)\n\nWaits you declared:\nGo on." {
		t.Fatal(got)
	}
	waits["work-verified"] = []store.DeskTriggerEvent{{ItemRef: "alpha-1"}}
	if got := f.s.Message("alpha", "h", w, waits, "Slots: running 1"); !strings.HasSuffix(got,
		"Waits you declared:\nGo on.\n\nMoved to VERIFIED:\n- alpha-1\n\nSlots: running 1") {
		t.Fatal(got)
	}
}

// A database that does not answer: every step warns and the pass goes on.
func TestADatabaseThatDoesNotAnswer(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.project("p2", "beta")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, sent_at)
		values ('00000000-0000-4000-8000-000000000001', 'p1', $1, $1, 'SENT', 1, $1, $1)`, f.now)
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at)
		values ('00000000-0000-4000-8000-000000000002', 'p2', $1, $1, 'OWED', 1, $1)`, f.now)
	f.exec(`create function boom() returns trigger language plpgsql as $$ begin raise exception 'boom'; end $$;
		create trigger boom before update on desk_trigger_window for each row execute function boom()`)
	f.pass(time.Hour)
	for _, want := range []string{"could not be closed", "could not be confirmed", "could not be delivered"} {
		if !strings.Contains(f.log.String(), want) {
			t.Error(want, f.log.String())
		}
	}
	gone, cancel := context.WithCancel(bg)
	cancel()
	f.s.Pass(gone)
	for _, want := range []string{"could not list the open windows", "could not list the due windows",
		"could not list the typed windows", "could not list the owed windows"} {
		if !strings.Contains(f.log.String(), want) {
			t.Error(want)
		}
	}
}

// Keep sweeps until its context ends.
func TestKeep(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "label": "ci", "state": "MATCHED"})
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { f.s.Keep(ctx, 0); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for f.only("p1").State == desktriggers.Open && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if got := f.only("p1"); got.State == desktriggers.Open || !strings.Contains(f.log.String(), "the desk trigger sweep runs") {
		t.Fatalf("%+v", got)
	}
}

// sentWindow inserts a window typed into p1's desk at the fixture's time.
func (f *fixture) sentWindow(id string) {
	f.t.Helper()
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, sent_at, command_id)
		values ($1, 'p1', $2, $2, 'SENT', 1, $2, $2, 'cmd-1')`, id, f.now)
}

// A typed prompt held in Claude Code's own input queue behind a running turn
// is waiting, not lost: no nudge, no UNDELIVERED, no issue; the turn that
// takes it confirms it delivered.
func TestASentWindowStillQueuedIsWaiting(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	w := "00000000-0000-4000-8000-0000000000c1"
	f.sentWindow(w)
	f.p.reading = desktriggers.Reading{Queued: true, KeptCommandID: "cmd-1"}
	f.pass(61 * time.Second)
	f.pass(61 * time.Second)
	f.pass(10 * time.Minute)
	got := f.window(w)
	if got.State != desktriggers.Sent || got.NudgedAt != nil || f.p.submits != 0 || iss.filed != 0 || got.Issue != nil ||
		text(got.LastDetail) != "Typed; waiting in the desk's input queue behind a running turn." {
		t.Fatalf("%+v", got)
	}
	taken := f.now.Add(-time.Minute)
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	got = f.window(w)
	if got.State != desktriggers.Delivered || got.ConfirmedAt == nil || got.Issue != nil || iss.filed != 0 || f.p.submits != 0 {
		t.Fatalf("%+v", got)
	}
}

// A typed prompt neither taken nor queued keeps today's path: one lone
// Enter, then UNDELIVERED with an issue.
func TestASentWindowNeitherTakenNorQueuedIsUndelivered(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	w := "00000000-0000-4000-8000-0000000000c2"
	f.sentWindow(w)
	f.p.reading = desktriggers.Reading{KeptCommandID: "cmd-1"}
	f.pass(61 * time.Second)
	if got := f.window(w); got.State != desktriggers.Sent || got.NudgedAt == nil || f.p.submits != 1 {
		t.Fatalf("%+v", got)
	}
	f.pass(61 * time.Second)
	got := f.window(w)
	if got.State != desktriggers.Undelivered || got.Issue == nil || iss.filed != 1 {
		t.Fatalf("%+v", got)
	}
}

// A prompt the daemon holds while the desk has sat idle past IdleWithin is
// lost, not waiting (qits-4738).
func TestAQueuedWindowHeldWhileTheDeskIsIdleIsUndelivered(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w := f.only("p1")
	pos := int32(1)
	cmd := "cmd-1"
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptQueued, CommandID: &cmd, Position: &pos}
	idle := f.now.Add(15*time.Minute - 10*time.Minute)
	f.p.reading = desktriggers.Reading{Queued: true, IdleSince: &idle}
	f.pass(15 * time.Minute)
	got := f.window(w.ID)
	if got.State != desktriggers.Undelivered || got.Issue == nil || iss.filed != 1 || got.QueueSeenAt == nil ||
		!strings.HasPrefix(text(got.LastDetail), "Held in the desk daemon's queue since ") ||
		!strings.Contains(text(got.LastDetail), "while the desk was idle since 2026-12-08T10:05:00Z; never typed.") || f.p.submits != 0 {
		t.Fatalf("%+v", got)
	}
}

// A typed prompt held in Claude Code's queue while the desk is idle gets the
// lone Enter, then is raised.
func TestASentWindowHeldWhileTheDeskIsIdleIsNudgedThenUndelivered(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	w := "00000000-0000-4000-8000-0000000000d1"
	f.sentWindow(w)
	idle := f.now.Add(-time.Hour)
	f.p.reading = desktriggers.Reading{Queued: true, IdleSince: &idle, KeptCommandID: "cmd-1"}
	f.pass(30 * time.Second)
	if got := f.window(w); got.NudgedAt != nil || f.p.submits != 0 {
		t.Fatalf("%+v", got)
	}
	f.pass(31 * time.Second)
	if got := f.window(w); got.State != desktriggers.Sent || got.NudgedAt == nil || f.p.submits != 1 {
		t.Fatalf("%+v", got)
	}
	f.pass(61 * time.Second)
	got := f.window(w)
	if got.State != desktriggers.Undelivered || got.Issue == nil || iss.filed != 1 {
		t.Fatalf("%+v", got)
	}
}

// Without idleSince (a turn running, or an older daemon) a held prompt waits
// however long it takes (qits-4370), and is delivered once taken.
func TestAHeldWindowWithoutIdleSinceKeepsWaiting(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	sent := "00000000-0000-4000-8000-0000000000d2"
	f.sentWindow(sent)
	queued := "00000000-0000-4000-8000-0000000000d3"
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, accepted_at, command_id)
		values ($1, 'p1', $2, $2, 'QUEUED', 1, $2, $2, 'cmd-1')`, queued, f.now)
	f.p.reading = desktriggers.Reading{Queued: true, KeptCommandID: "cmd-1"}
	for range 20 {
		f.pass(10 * time.Minute)
	}
	if a, b := f.window(sent), f.window(queued); a.State != desktriggers.Sent || b.State != desktriggers.Queued ||
		f.p.submits != 0 || iss.filed != 0 || a.Issue != nil || b.Issue != nil {
		t.Fatalf("%+v %+v", a, b)
	}
	taken := f.now.Add(-time.Minute)
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if a, b := f.window(sent), f.window(queued); a.State != desktriggers.Delivered || b.State != desktriggers.Delivered {
		t.Fatalf("%+v %+v", a, b)
	}
}

// An idle stretch shorter than IdleWithin is not yet a loss.
func TestAHeldWindowIdleForLessThanTheBoundKeepsWaiting(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	iss := &issues{}
	f.s.Issues = iss
	sent := "00000000-0000-4000-8000-0000000000d4"
	f.sentWindow(sent)
	queued := "00000000-0000-4000-8000-0000000000d5"
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts, closed_at, accepted_at, command_id)
		values ($1, 'p1', $2, $2, 'QUEUED', 1, $2, $2, 'cmd-1')`, queued, f.now)
	idle := f.now.Add(30*time.Second - f.s.IdleWithin + time.Minute)
	f.p.reading = desktriggers.Reading{Queued: true, IdleSince: &idle, KeptCommandID: "cmd-1"}
	f.pass(30 * time.Second)
	if a, b := f.window(sent), f.window(queued); a.State != desktriggers.Sent || b.State != desktriggers.Queued ||
		f.p.submits != 0 || iss.filed != 0 || a.Issue != nil || b.Issue != nil {
		t.Fatalf("%+v %+v", a, b)
	}
}

// unread has p1's one window typed once, with an answer that was 200 and
// broke off (qits-4770).
func (f *fixture) unread() string {
	f.t.Helper()
	f.project("p1", "alpha")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnread, Status: 200, Detail: "broke off"}
	f.pass(15 * time.Minute)
	w := f.only("p1")
	if w.State != desktriggers.Owed || w.Attempts != 1 || *w.LastStatus != 200 || text(w.LastDetail) != "broke off" || w.AcceptedAt == nil {
		f.t.Fatalf("%+v", w)
	}
	cmd := "cmd-2"
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptDelivered, CommandID: &cmd}
	return w.ID
}

// The desk took it, and its transcript shows it a little later: it is not
// typed again, also by a service started in between.
func TestAnUnreadPromptTheDeskTookIsNotTypedAgain(t *testing.T) {
	f := setup(t)
	w := f.unread()
	fresh := desktriggers.New(f.env.Deps)
	fresh.Prompter = f.p
	f.s = fresh
	f.pass(30 * time.Second)
	if got := f.window(w); got.State != desktriggers.Owed || len(f.p.prompts) != 1 || f.p.turns[0] != desktriggers.Marker(w) {
		t.Fatalf("not shown yet: %+v", got)
	}
	taken := f.now.Add(-20 * time.Second)
	f.p.reading = desktriggers.Reading{TakenAt: &taken, KeptCommandID: "cmd-1"}
	f.pass(20 * time.Second)
	f.pass(time.Hour)
	if got := f.window(w); got.State != desktriggers.Delivered || !got.ConfirmedAt.Equal(taken) || text(got.CommandID) != "cmd-1" ||
		got.LastDetail != nil || got.Attempts != 1 || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
}

// The desk holds it behind a running turn: it is followed as a queued one.
func TestAnUnreadPromptTheDeskHoldsIsFollowed(t *testing.T) {
	f := setup(t)
	w := f.unread()
	f.p.reading = desktriggers.Reading{Queued: true, KeptCommandID: "cmd-1"}
	f.pass(30 * time.Second)
	f.pass(time.Hour)
	if got := f.window(w); got.State != desktriggers.Queued || got.QueueSeenAt == nil || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(30 * time.Second)
	if got := f.window(w); got.State != desktriggers.Delivered || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
}

// The desk did not take it: typed again once the transcript had its time,
// and looked for again when that attempt gets no answer.
func TestAnUnreadPromptTheDeskDidNotTakeIsTypedAgain(t *testing.T) {
	f := setup(t)
	w := f.unread()
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: "no daemon"}
	f.pass(59 * time.Second)
	if len(f.p.prompts) != 1 {
		t.Fatal("too early")
	}
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Owed || got.Attempts != 2 || len(f.p.prompts) != 2 {
		t.Fatalf("%+v", got)
	}
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(30 * time.Second)
	if got := f.window(w); got.State != desktriggers.Delivered || len(f.p.prompts) != 2 {
		t.Fatalf("%+v", got)
	}
}

// A transcript that cannot be read proves nothing: the window waits its
// time, then is typed again rather than lost or called delivered. A daemon
// too old to say is not waited for.
func TestAnUnreadPromptWithoutATranscriptIsTypedAgain(t *testing.T) {
	f := setup(t)
	w := f.unread()
	f.p.reading = desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: "down"}
	f.pass(30 * time.Second)
	if got := f.window(w); got.State != desktriggers.Owed || len(f.p.prompts) != 1 {
		t.Fatalf("%+v", got)
	}
	f.pass(30 * time.Second)
	if got := f.window(w); got.State != desktriggers.Sent || len(f.p.prompts) != 2 {
		t.Fatalf("%+v", got)
	}
	f.exec("update desk_trigger_window set state = 'OWED', accepted_at = $2 where id = $1", w, f.now)
	f.p.reading = desktriggers.Reading{Kind: desktriggers.TurnTooOld}
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409, Detail: "busy"}
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Owed || len(f.p.prompts) != 3 {
		t.Fatalf("%+v", got)
	}
}
