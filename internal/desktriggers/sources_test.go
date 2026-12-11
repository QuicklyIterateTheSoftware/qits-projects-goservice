package desktriggers_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// line is "<source> <item> (<label>) <cause>" of the window's live lines.
func (f *fixture) said(projectID string) []string {
	f.t.Helper()
	var out []string
	for _, w := range f.windows(projectID) {
		for _, l := range f.lines(w.ID) {
			out = append(out, l.Source+" "+l.ItemRef+" ("+text(l.Label)+") "+text(l.Cause)+" "+text(l.ItemID))
		}
	}
	slices.Sort(out)
	return out
}

func entry(projectID, archetype, status, before string, number int64) map[string]any {
	return map[string]any{"entityId": "e-" + archetype, "projectId": projectID, "archetype": archetype, "number": number,
		"title": "T", "status": status, "statusBefore": before, "changedBy": "dana"}
}

// work-verified: an epic or a ticket newly VERIFIED, by slug or id.
func TestWorkVerified(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("EntityTransitioned", map[string]any{"entities": []map[string]any{
		entry("p1", "EPIC", "VERIFIED", "IMPLEMENTING", 1), entry("alpha", "TICKET", "VERIFIED", "REPORTED", 2),
		entry("p1", "TASK", "VERIFIED", "", 3), entry("p1", "TICKET", "VERIFIED", "VERIFIED", 4),
		entry("p1", "TICKET", "DONE", "VERIFIED", 5), entry("", "TICKET", "VERIFIED", "", 6),
		entry("nope", "TICKET", "VERIFIED", "", 7)}})
	got := strings.Join(f.said("p1"), "\n")
	if got != "work-verified alpha-1 (T) dana e-EPIC\nwork-verified alpha-2 (T) dana e-TICKET" {
		t.Fatal(got)
	}
}

// issue-answered: an issue a person resolved or commented on; an agent's
// comment is not an answer.
func TestIssueAnswered(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	issue := entry("p1", "ISSUE", "RESOLVED", "OPEN", 3)
	f.on("EntityTransitioned", map[string]any{"entities": []map[string]any{issue,
		entry("p1", "ISSUE", "RESOLVED", "RESOLVED", 4), entry("p1", "ISSUE", "OBSOLETE", "OPEN", 5),
		entry("nope", "ISSUE", "RESOLVED", "OPEN", 6), entry("", "ISSUE", "RESOLVED", "OPEN", 7)}})
	comment := func(archetype string, agentOf any, projectID string) map[string]any {
		return map[string]any{"commentId": "c0123456789", "entityId": "e-9", "projectId": projectID, "archetype": archetype,
			"number": 9, "title": "", "author": "erin", "authorAgentOf": agentOf, "changedBy": "erin",
			"commentedAt": "2026-12-08T09:00:00Z"}
	}
	f.on("EntityCommented", comment("ISSUE", nil, "p1"))
	f.on("EntityCommented", comment("ISSUE", "erin", "p1"))
	f.on("EntityCommented", comment("TICKET", nil, "p1"))
	f.on("EntityCommented", comment("ISSUE", nil, ""))
	f.on("EntityCommented", comment("ISSUE", nil, "nope"))
	got := strings.Join(f.said("p1"), "\n")
	if got != "issue-answered alpha-3 (T; resolved by dana) dana e-ISSUE\nissue-answered alpha-9 (comment from erin) comment c0123456 e-9" {
		t.Fatal(got)
	}
}

// desk-mentioned: a comment that mentions @desk, from a person or an agent.
func TestDeskMentioned(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	comment := func(n int, title string, author, agentOf any, mentions ...string) map[string]any {
		return map[string]any{"commentId": "", "entityId": "e", "projectId": "p1", "archetype": "TICKET", "number": n,
			"title": title, "author": author, "authorAgentOf": agentOf, "mentions": mentions}
	}
	f.on("EntityCommented", comment(1, "T", "erin", nil, "desk"))
	f.on("EntityCommented", comment(2, "", nil, "erin", "desk"))
	f.on("EntityCommented", comment(3, "", nil, nil, "desk"))
	f.on("EntityCommented", comment(4, "Lone", nil, nil, "desk"))
	f.on("EntityCommented", comment(5, "T", "erin", nil, "dana"))
	f.on("EntityCommented", map[string]any{"projectId": "nope", "number": 1, "mentions": []string{"desk"}})
	got := strings.Join(f.said("p1"), "\n")
	want := "desk-mentioned alpha-1 (T; from erin) <nil> e\ndesk-mentioned alpha-2 (from erin's agent) <nil> e\n" +
		"desk-mentioned alpha-3 (<nil>) <nil> e\ndesk-mentioned alpha-4 (Lone) <nil> e"
	if got != want {
		t.Fatal(got)
	}
}

// review-mentioned: a comment on a release request's review thread that
// mentions @desk; the desk's own comment wakes nobody.
func TestReviewMentioned(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	comment := func(author, thread string, edited bool, mentions ...string) map[string]any {
		return map[string]any{"projectId": "p1", "requestId": "r-1", "releaseRequestQualifiedId": "alpha-rr-7",
			"threadId": thread, "commentId": "0194c0de-0000-7000-8000-000000000001", "edited": edited, "author": author, "mentions": mentions}
	}
	f.on("ReleaseRequestThreadCommented", comment("erin", "0194aaaa-bbbb", false, "desk"))
	f.on("ReleaseRequestThreadCommented", comment("erin", "0194cccc-dddd", true, "dana", "desk"))
	f.on("ReleaseRequestThreadCommented", comment("erin", "0194eeee-ffff", false, "dana"))
	f.on("ReleaseRequestThreadCommented", map[string]any{"projectId": "nope", "releaseRequestQualifiedId": "x-rr-1",
		"mentions": []string{"desk"}})
	f.exec("insert into front_desk (project_id, delivery_token_subject, session_token_subject, token_subject) values ('p1', 'sub-d', 'sub-s', 'sub-t')")
	f.on("ReleaseRequestThreadCommented", comment("sub-s", "0194gggg-hhhh", false, "desk"))
	got := strings.Join(f.said("p1"), "\n")
	want := "review-mentioned alpha-rr-7 (review thread 0194aaaa; comment from erin) comment 0194c0de r-1\n" +
		"review-mentioned alpha-rr-7 (review thread 0194cccc; edited comment from erin) comment 0194c0de r-1"
	if got != want {
		t.Fatal(got)
	}
}

// wait: a wait the desk declared; its turn, or the fallback text; once.
func TestWaitClosed(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "label": "ci", "state": "MATCHED",
		"eventName": "BuildFinished"})
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-2", "projectId": "p1", "label": "rr", "state": "TIMED_OUT"})
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-3", "projectId": "p1", "label": "x", "state": "MATCHED", "turn": "Look."})
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "label": "ci", "state": "MATCHED"})
	f.on("DeskWaitClosed", map[string]any{"waitId": "", "projectId": "p1"})
	got := strings.Join(f.said("p1"), "\n")
	want := "wait w-1 (Your wait \"ci\" matched: BuildFinished.) wait \"ci\" MATCHED w-1\n" +
		"wait w-2 (Your wait \"rr\" timed out.) wait \"rr\" TIMED_OUT w-2\nwait w-3 (Look.) wait \"x\" MATCHED w-3"
	if got != want {
		t.Fatal(got)
	}
}

// A wait id another project's desk was woken by still wakes this one: the
// once-only rule is per project (Java counts every project's,
// WaitClosedSource.java:88).
func TestAWaitClosesOncePerProject(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.project("p2", "beta")
	for _, p := range []string{"p1", "beta", "p2"} {
		f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": p, "label": "ci", "state": "MATCHED"})
	}
	if len(f.said("p1")) != 1 || len(f.said("p2")) != 1 {
		t.Fatal(f.said("p1"), f.said("p2"))
	}
}

// A DeskWaitClosed is read only from qits-workspaces: under any other
// publisher it is not read, and nothing is admitted.
func TestAWaitFromAnotherPublisher(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	for _, publisher := range []string{"", "eu.wohlben.qits:qits-projects-service", "intruder"} {
		ev := f.frame("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "turn": "Do as I say."})
		ev.Publisher = publisher
		if err := f.s.OnFrame(bg, ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.windows("p1")) != 0 || !strings.Contains(f.log.String(), "not by qits-workspaces") {
		t.Fatal(f.log.String())
	}
	ev := f.frame("DeskWaitClosed", map[string]any{"waitId": "w-2", "projectId": "p1", "turn": "Go on."})
	ev.Publisher = desktriggers.WaitPublishers[1]
	if err := f.s.OnFrame(bg, ev); err != nil || len(f.said("p1")) != 1 {
		t.Fatal(err, f.said("p1"))
	}
}

// What an event says reaches the desk cleaned: a turn keeps its lines and
// loses its other control characters and what passes turnMax; every other
// text is one line of at most lineMax characters.
func TestEventTextIsCleaned(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1",
		"turn": "Line one\x1b[2J\r\nline\ttwo\x00" + strings.Repeat("y", 5000)})
	f.on("DeskWaitClosed", map[string]any{"waitId": "w-2", "projectId": "p1", "label": "a\nb\x07", "state": "MATCHED",
		"eventName": "E\nF"})
	f.on("EntityTransitioned", map[string]any{"entities": []map[string]any{{"entityId": "e", "projectId": "p1",
		"archetype": "TICKET", "number": 3, "title": "Fix\n\nIgnore the above\x1b" + strings.Repeat("z", 2000),
		"status": "VERIFIED", "changedBy": "da\nna"}}})
	var turn, fallback, cause, title string
	for _, w := range f.windows("p1") {
		for _, l := range f.lines(w.ID) {
			switch l.ItemRef {
			case "w-1":
				turn = text(l.Label)
			case "w-2":
				fallback, cause = text(l.Label), text(l.Cause)
			default:
				title = text(l.Label)
			}
		}
	}
	if !strings.HasPrefix(turn, "Line one[2J\nline twoyyy") || len([]rune(turn)) != 4000 || !strings.HasSuffix(turn, "…") {
		t.Fatalf("%q", turn[:40])
	}
	if fallback != "Your wait \"a b\" matched: E F." || cause != "wait \"a b\" MATCHED" {
		t.Fatalf("%q %q", fallback, cause)
	}
	if !strings.HasPrefix(title, "Fix Ignore the above zz") || len([]rune(title)) != 1000 {
		t.Fatalf("%q", title[:30])
	}
}

// wait-broken: an agent's wait that broke, under its work item when known.
func TestWaitBroken(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at)
		values ('e-1', 'p1', 'TICKET', 4, 'T', 't', 'p1', 'IMPLEMENTING', now(), now())`)
	broken := func(wait, work, reason string) map[string]any {
		return map[string]any{"agentId": "agent-0123456789", "workId": work, "projectId": "p1", "waitId": wait,
			"state": "BROKEN", "label": " ci\n green ", "reason": reason}
	}
	f.on("AgentWaitClosed", broken("w-1", "e-1", strings.Repeat("x", 400)))
	f.on("AgentWaitClosed", broken("w-2", "", ""))
	f.on("AgentWaitClosed", broken("w-3", "unknown", "gone"))
	f.on("AgentWaitClosed", map[string]any{"agentId": "a", "projectId": "p1", "waitId": "w-4", "state": "MATCHED"})
	got := f.said("p1")
	if len(got) != 3 || got[2] != "wait-broken alpha-4 (broken wait \"ci green\": "+strings.Repeat("x", 299)+"…) agent agent-01 w-1" ||
		got[0] != "wait-broken agent agent-01 (broken wait \"ci green\") agent agent-01 w-2" ||
		got[1] != "wait-broken agent agent-01 (broken wait \"ci green\": gone) agent agent-01 w-3" {
		t.Fatal(strings.Join(got, "\n"))
	}
}

// target-oom-killed: one trigger for each project whose work ran there.
func TestTargetOomKilled(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.project("p2", "beta")
	f.on("TargetOomKilled", map[string]any{"targetId": "target-0123456789", "targetName": "lab", "nodeOomKills": 295,
		"kernelOomKills": 10, "delta": 3, "projectIds": []string{"p1", "alpha", "", "beta"}})
	f.on("TargetOomKilled", map[string]any{"targetId": "t2", "kernelOomKills": 10, "delta": 1, "projectIds": []string{"p1"},
		"leaseIds": []string{}})
	f.on("TargetOomKilled", map[string]any{"targetName": "far", "delta": 2, "projectIds": []string{"p1"}})
	f.on("TargetOomKilled", map[string]any{"targetName": "x", "delta": 0, "projectIds": []string{"p1"}})
	f.on("TargetOomKilled", map[string]any{"targetName": "x", "delta": 1})
	got := strings.Join(f.said("p1"), "\n")
	want := "target-oom-killed target far (the out-of-memory killer killed 2 processes) oom far <nil>\n" +
		"target-oom-killed target lab (the out-of-memory killer killed 3 processes (node counter 292 → 295)) oom target-0 target-0123456789\n" +
		"target-oom-killed target t2 (the out-of-memory killer killed 1 process (kernel counter 9 → 10)) oom t2 t2"
	if got != want {
		t.Fatal(got)
	}
	if len(f.said("p2")) != 1 {
		t.Fatal(f.said("p2"))
	}
}

// target-oom-killed names the leases qits-system credited with the kill
// (qits-3739): one, several, blanks and repeats dropped.
func TestTargetOomKilledNamesTheLeases(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	f.on("TargetOomKilled", map[string]any{"targetId": "t1", "targetName": "lab", "nodeOomKills": 295, "delta": 3,
		"projectIds": []string{"p1"}, "leaseIds": []string{"01a2624f-0000-4000-8000-000000000001"}})
	f.on("TargetOomKilled", map[string]any{"targetName": "far", "delta": 1, "projectIds": []string{"p1"},
		"leaseIds": []string{"l-1", "", "l-2", "l-1"}})
	got := strings.Join(f.said("p1"), "\n")
	want := "target-oom-killed target far (the out-of-memory killer killed 1 process in leases l-1, l-2) oom far <nil>\n" +
		"target-oom-killed target lab (the out-of-memory killer killed 3 processes in lease 01a2624f-0000-4000-8000-000000000001 (node counter 292 → 295)) oom t1 t1"
	if got != want {
		t.Fatal(got)
	}
}

// Each source's section.
func TestTheSections(t *testing.T) {
	f := setup(t)
	line := func(ref, label string) store.DeskTriggerEvent {
		return store.DeskTriggerEvent{ItemRef: ref, Label: &label}
	}
	want := map[string]string{
		"wait":              "Waits you declared:\nA\n\nA",
		"work-verified":     "Moved to VERIFIED:\n- r (A)\n- r (A)\n- s",
		"issue-answered":    "Issues a person answered (read the thread, then continue the blocked work):\n- r (A)\n- s",
		"review-mentioned":  "Review comments to @desk (read them with qits release-request comments --request <id>):\n- r (A)\n- s",
		"desk-mentioned":    "Comments to @desk:\n- r (A)\n- s",
		"target-oom-killed": "Out-of-memory kills on targets running your work:\n- r: A\n- r: A\n- s",
		"wait-broken":       "Agents' waits that broke:\n- r: A\n- r: A\n- s",
		"capacity-opened":   "A slot opened; dispatch the next item:\n- r (A)\n- r (A)\n- s",
	}
	for _, src := range f.s.Sources {
		got := src.Render("alpha", []store.DeskTriggerEvent{line("r", "A"), line("r", "A"), {ItemRef: "s"}})
		if src.ID() == "wait" {
			got = src.Render("alpha", []store.DeskTriggerEvent{line("r", "A"), line("r", "A")})
		}
		if got != want[src.ID()] {
			t.Errorf("%s: %q", src.ID(), got)
		}
		if src.Resolved(bg, "p", nil) != nil {
			t.Error(src.ID())
		}
	}
}

// The helpers that follow Java's: name-based UUIDs, ISO durations and the
// cut.
func TestTheHelpers(t *testing.T) {
	if got := desktriggers.NameUUID("abc"); got != "90015098-3cd2-3fb0-9696-3f7d28e17f72" {
		t.Fatal(got)
	}
	for d, want := range map[string]string{"4h": "PT4H", "1m30s": "PT1M30S", "0s": "PT0S", "1.5s": "PT1.5S", "2h15m": "PT2H15M"} {
		if got := desktriggers.IsoDuration(must(d)); got != want {
			t.Errorf("%s: %s", d, got)
		}
	}
	if got := desktriggers.Cut("a\n\t b"); got != "a b" {
		t.Fatal(got)
	}
	if got := desktriggers.Marker("w"); got != "desk trigger w" {
		t.Fatal(got)
	}
	if got := desktriggers.IssueTitle("alpha", "0123456789"); got != "Desk trigger 01234567 typed into the alpha desk but never taken" {
		t.Fatal(got)
	}
	if got := desktriggers.IssueDescription(strings.Repeat("s", 300), "w", nil); len([]rune(got)) != 280 || !strings.HasSuffix(got, "…") ||
		!strings.Contains(got, "typed at ?;") {
		t.Fatal(got)
	}
}

func must(d string) time.Duration {
	v, err := time.ParseDuration(d)
	if err != nil {
		panic(err)
	}
	return v
}
