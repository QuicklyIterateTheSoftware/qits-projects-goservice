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

// A verified item: an idle desk is typed it at once, and confirmed to have
// taken it.
func TestAWindowIsDeliveredAndConfirmed(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w := f.only("p1")
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(0)
	got := f.window(w.ID)
	want := "You are the delivery desk of project qits. " + guide.Pointer(guide.RenderHash(bg, f.env.Deps, "desk")) +
		" Then act on what happened below. (desk trigger " + w.ID + ", since 2026-12-08T10:00:00Z)" +
		"\n\nMoved to VERIFIED:\n- qits-7 (Fix)"
	if len(f.p.prompts) != 1 || f.p.prompts[0] != want || text(got.Message) != want {
		t.Fatalf("%q", f.p.prompts)
	}
	if got.State != desktriggers.Delivered || !got.ConfirmedAt.Equal(taken) || got.Attempts != 1 ||
		*got.LastStatus != 200 || got.SentAt == nil || f.p.turns != 1 {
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
	f.project("p1", "qits")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w1 := f.only("p1")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409, Detail: "busy"}
	f.pass(15 * time.Minute)
	if got := f.window(w1.ID); got.State != desktriggers.Owed || got.Attempts != 1 || *got.LastStatus != 409 || *got.LastDetail != "busy" {
		t.Fatalf("%+v", got)
	}
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: "no daemon"}
	f.pass(time.Minute)
	if got := f.window(w1.ID); got.State != desktriggers.Owed || got.Attempts != 2 || *got.LastStatus != 503 || len(f.p.prompts) != 2 {
		t.Fatalf("%+v", got)
	}
	f.pass(4 * time.Hour)
	got := f.window(w1.ID)
	if got.State != desktriggers.Failed || *got.LastDetail != "Owed for longer than PT4H (QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP); given up. Last: no daemon" ||
		len(f.p.prompts) != 3 {
		t.Fatalf("%+v", got)
	}
	f.on("EntityTransitioned", verified("p1", 8, "More", "dana"))
	w3 := f.windows("p1")[0]
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Detail: "too long"}
	f.pass(15 * time.Minute)
	if got := f.window(w3.ID); got.State != desktriggers.Failed || *got.LastStatus != 400 || *got.LastDetail != "too long" {
		t.Fatalf("%+v", got)
	}
}

// put inserts a window of p1 that the desk was told at the fixture's time.
func (f *fixture) put(n, state, change string) string {
	f.t.Helper()
	id := "00000000-0000-4000-8000-0000000000" + n
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, state, attempts, closed_at, accepted_at)
		values ($1, 'p1', $2, $3, 1, $2, $2)`, id, f.now, state)
	if change != "" {
		f.exec("update desk_trigger_window set "+change+" where id = $1", id)
	}
	return id
}

// A message the desk does not take while a turn runs, or while its session is
// not up, waits however long that is (qits-4370) and is delivered once taken. A
// SENT window is one of a version that typed into the desk itself.
func TestAnUntakenWindowOfADeskThatIsNotIdleWaits(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	iss := &issues{}
	f.s.Issues = iss
	sent, queued := f.put("d2", "SENT", "sent_at = accepted_at"), f.put("d3", "QUEUED", "")
	for range 20 {
		f.pass(10 * time.Minute)
	}
	f.p.reading = desktriggers.Reading{Unknown: true, Detail: "down"}
	f.pass(time.Hour)
	if a, b := f.window(sent), f.window(queued); a.State != desktriggers.Sent || b.State != desktriggers.Queued || iss.filed != 0 ||
		a.LastDetail != nil || b.LastDetail != nil {
		t.Fatalf("%+v %+v", a, b)
	}
	taken := f.now.Add(-time.Minute)
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if a, b := f.window(sent), f.window(queued); a.State != desktriggers.Delivered || b.State != desktriggers.Delivered ||
		!b.ConfirmedAt.Equal(taken) || !b.SentAt.Equal(f.now) || iss.filed != 0 {
		t.Fatalf("%+v %+v", a, b)
	}
}

// A message the desk leaves untaken while it has sat idle past IdleWithin is
// undelivered, not waiting (qits-4738). The windows of a project share one
// issue, which the turn that takes them resolves.
func TestAWindowAnIdleDeskDoesNotTakeIsUndelivered(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	w := f.only("p1").ID
	idle := f.now.Add(-time.Hour)
	f.p.reading = desktriggers.Reading{IdleSince: &idle}
	f.pass(0)
	sent := f.put("d1", "SENT", "sent_at = accepted_at, accepted_at = null")
	f.pass(f.s.IdleWithin - time.Second)
	if got := f.window(w); got.State != desktriggers.Queued || got.Issue != nil {
		t.Fatalf("idle for long before it was told: %+v", got)
	}
	f.pass(time.Second)
	a, b := f.window(w), f.window(sent)
	if a.State != desktriggers.Undelivered || b.State != desktriggers.Undelivered || a.Issue == nil || text(b.Issue) != *a.Issue ||
		text(a.LastDetail) != "Told at 2026-12-08T10:00:00Z, and not taken while the desk was idle since 2026-12-08T09:00:00Z." {
		t.Fatalf("%+v %+v", a, b)
	}
	issue, err := resolve.Entity(bg, f.q(), *a.Issue)
	if err != nil || issue.Archetype != "ISSUE" || issue.Status != "OPEN" || issue.Title != desktriggers.IssueTitle("qits", w) {
		t.Fatal(issue, err)
	}
	f.pass(time.Minute)
	if f.window(w).IssueResolvedAt != nil {
		t.Fatal("nothing landed yet")
	}
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(5 * time.Second)
	a, b = f.window(w), f.window(sent)
	if a.State != desktriggers.Delivered || a.IssueResolvedAt == nil || b.IssueResolvedAt == nil {
		t.Fatalf("%+v %+v", a, b)
	}
	if issue, _ = resolve.Entity(bg, f.q(), *a.Issue); issue.Status != "RESOLVED" {
		t.Fatal(issue.Status)
	}
	turns := f.p.turns
	f.pass(time.Minute)
	if f.p.turns != turns {
		t.Fatal("settled windows are not asked about")
	}
}

// An idle stretch shorter than IdleWithin is not yet a loss.
func TestAWindowOfADeskIdleForLessThanTheBoundWaits(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	iss := &issues{}
	f.s.Issues = iss
	w := f.put("d5", "QUEUED", "")
	idle := f.now.Add(time.Minute)
	f.p.reading = desktriggers.Reading{IdleSince: &idle}
	f.pass(f.s.IdleWithin + 59*time.Second)
	if got := f.window(w); got.State != desktriggers.Queued || iss.filed != 0 {
		t.Fatalf("%+v", got)
	}
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Undelivered || iss.filed != 1 {
		t.Fatalf("%+v", got)
	}
}

// The issue of an undelivered window: closed by somebody, not filed, not
// resolved, not read, and without a filer.
func TestTheIssueOfAnUndeliveredWindow(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	taken := f.now
	is := &issues{open: true}
	f.s.Issues = is
	w := f.put("06", "UNDELIVERED", "issue = 'x-1'")
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Delivered || got.IssueResolvedAt == nil || is.resolved != 1 {
		t.Fatalf("%+v", got)
	}
	w = f.put("08", "UNDELIVERED", "issue = 'x-3'")
	f.p.reading = desktriggers.Reading{}
	is.open = false
	f.pass(time.Second)
	if got := f.window(w); got.IssueResolvedAt == nil || is.resolved != 1 || !strings.Contains(f.log.String(), "closed by somebody") {
		t.Fatalf("%+v", got)
	}
	// The filing can fail and is tried again.
	w = f.put("09", "UNDELIVERED", "")
	is.openErr = errBoom
	f.pass(time.Second)
	if got := f.window(w); got.Issue != nil || !strings.Contains(f.log.String(), "could not file the issue") {
		t.Fatalf("%+v", got)
	}
	is.openErr = nil
	f.pass(time.Second)
	if got := f.window(w); text(got.Issue) != "p-99" {
		t.Fatalf("%+v", got)
	}
	// Resolving can fail, and an issue that cannot be read is treated as open.
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	is.resolveErr, is.readErr = errBoom, errBoom
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Delivered || got.IssueResolvedAt != nil ||
		!strings.Contains(f.log.String(), "could not resolve issue p-99") {
		t.Fatalf("%+v", got)
	}
	// Without an issue filer nothing is filed and every issue reads open.
	f.s.Issues = nil
	w = f.put("10", "UNDELIVERED", "")
	f.p.reading = desktriggers.Reading{}
	f.pass(time.Second)
	if got := f.window(w); got.Issue != nil {
		t.Fatalf("%+v", got)
	}
	w = f.put("11", "UNDELIVERED", "issue = 'x-4'")
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(time.Second)
	if got := f.window(w); got.State != desktriggers.Delivered || got.IssueResolvedAt != nil {
		t.Fatalf("%+v", got)
	}
}

// Lines that stop holding are dropped: a window left with none closes
// redundant, as does an owed one at its retry; a line of a source this
// service lacks is left out.
func TestLinesThatNoLongerHold(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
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

// Without a prompter nobody knows of an idle desk: the windows wait.
func TestWithoutAPrompter(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.s.Prompter = nil
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.pass(15 * time.Minute)
	if got := f.only("p1"); got.State != desktriggers.Open {
		t.Fatalf("%+v", got)
	}
}

// A wait alone opens without the delivery desk's preamble and without the
// Slots section; news ends with it.
func TestTheMessage(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 999, time.UTC)
	w := store.GetDeskTriggerWindowRow{ID: "w", OpenedAt: at}
	label := "Go on."
	waits := map[string][]store.DeskTriggerEvent{"wait": {{ItemRef: "w-1", Label: &label}}}
	if got := f.s.Message("qits", "h", w, waits, "Slots: running 1"); got != "A wait you declared has closed. "+guide.Pointer("h")+
		" (desk trigger w, since 2026-12-08T10:00:00Z)\n\nWaits you declared:\nGo on." {
		t.Fatal(got)
	}
	waits["work-verified"] = []store.DeskTriggerEvent{{ItemRef: "qits-1"}}
	if got := f.s.Message("qits", "h", w, waits, "Slots: running 1"); !strings.HasSuffix(got,
		"Waits you declared:\nGo on.\n\nMoved to VERIFIED:\n- qits-1\n\nSlots: running 1") {
		t.Fatal(got)
	}
}

// A database that does not answer: every step warns and the pass goes on.
func TestADatabaseThatDoesNotAnswer(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.project("p2", "beta")
	f.project("p3", "gamma")
	f.on("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, state, attempts, closed_at, sent_at)
		values ('00000000-0000-4000-8000-000000000001', 'p3', $1, 'SENT', 1, $1, $1)`, f.now)
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, state, attempts, closed_at)
		values ('00000000-0000-4000-8000-000000000002', 'p2', $1, 'OWED', 1, $1)`, f.now)
	taken := f.now
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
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
	for _, want := range []string{"could not list the open windows",
		"could not list the typed windows", "could not list the owed windows"} {
		if !strings.Contains(f.log.String(), want) {
			t.Error(want)
		}
	}
}

// Keep sweeps until its context ends.
func TestKeep(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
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
