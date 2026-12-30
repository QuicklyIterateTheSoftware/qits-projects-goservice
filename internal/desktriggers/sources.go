package desktriggers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// itemTitleMax is the longest an item's title is in a message to the desk.
const itemTitleMax = 80

// each is say of every line, on one line.
func each(events []store.DeskTriggerEvent, say func(e store.DeskTriggerEvent) string) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = oneLine(say(e), lineMax)
	}
	return out
}

// bracketed is " (<s>)"; "" for a blank s.
func bracketed(s string) string {
	if blank(s) {
		return ""
	}
	return " (" + s + ")"
}

// follows is ", <s>"; "" for a blank s.
func follows(s string) string {
	if blank(s) {
		return ""
	}
	return ", " + s
}

// parted undoes join: the title of a label and what stands after it, which
// starts with one of begins. The last one counts, as a title may hold any text,
// but none in a quoted name at the end.
func parted(label string, begins ...string) (title, what string) {
	at, own := -1, label[:lastQuoted(label)]
	for _, b := range begins {
		if i := strings.LastIndex(own, "; "+b); i > at {
			at = i
		}
	}
	if at >= 0 {
		return label[:at], label[at+2:]
	}
	for _, b := range begins {
		if strings.HasPrefix(label, b) {
			return "", label
		}
	}
	return label, ""
}

// lastQuoted is where the quoted text begins that ends s (including inside
// "'s agent" or " (...)"); the end of s when none does.
func lastQuoted(s string) int {
	end := s
	for _, tail := range []string{"'s agent", ")"} {
		if trimmed, ok := strings.CutSuffix(end, tail); ok {
			end = trimmed
			break
		}
	}
	if !strings.HasSuffix(end, `"`) {
		return len(s)
	}
	for at := len(end) - 2; at >= 0; at-- {
		if end[at] == '"' && (at == 0 || end[at-1] != '\\') {
			return at
		}
	}
	return len(s)
}

// shown is who did it, as an event names them: the name, else the principal;
// "" for nobody and for an id.
func shown(name, principal *string) string {
	for _, s := range []*string{name, principal} {
		if !blank(text(s)) && !assignees.HoldsID(*s) {
			return *s
		}
	}
	return ""
}

// somebody is who, or "somebody" for a who that is not known.
func somebody(who string) string {
	if who == "" {
		return "somebody"
	}
	return who
}

// join is "<title>; <what>", or what alone for no title. The title is cut, so
// that what is never lost at the end of a stored label.
func join(title, what string) string {
	if blank(title) {
		return what
	}
	return oneLine(title, detailMax) + "; " + what
}

// commentCause is "comment <first 8 of the id>"; "" for none (Java
// DeskMentionedSource.cause).
func commentCause(commentID string) string {
	if blank(commentID) {
		return ""
	}
	return "comment " + id8(commentID)
}

// transitioned reads an EntityTransitioned: its entries and when.
func transitioned(f eventstream.Frame) ([]events.TransitionedEntity, time.Time, string, error) {
	var ev events.EntityTransitioned
	if err := f.Decode(&ev); err != nil {
		return nil, time.Time{}, "", err
	}
	id, err := eventID(f)
	return ev.Entities, occurred(ev.TransitionedAt, f), id, err
}

// commented reads an EntityCommented.
func commented(f eventstream.Frame) (events.EntityCommented, string, error) {
	var ev events.EntityCommented
	if err := f.Decode(&ev); err != nil {
		return ev, "", err
	}
	id, err := eventID(f)
	return ev, id, err
}

// qualifiedOf is the item's qualified id, and its project's id, when the
// event's project is known and has a slug.
func qualifiedOf(ctx context.Context, q *store.Queries, projectID string, number int64) (ref, id string, err error) {
	p, err := project(ctx, q, projectID)
	if err != nil || p == nil || p.Slug == "" {
		return "", "", err
	}
	return p.Slug + "-" + strconv.FormatInt(number, 10), p.ID, nil
}

// workVerified: an epic or a ticket moved to VERIFIED (Java
// WorkVerifiedSource).
type workVerified struct{ news }

func (workVerified) ID() string      { return "work-verified" }
func (workVerified) Order() int      { return 10 }
func (workVerified) Names() []string { return []string{events.NameEntityTransitioned} }

func (workVerified) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	entries, at, id, err := transitioned(f)
	if err != nil {
		return nil, err
	}
	var out []Trigger
	for _, e := range entries {
		if e.Status != "VERIFIED" || text(e.StatusBefore) == "VERIFIED" || (e.Archetype != "EPIC" && e.Archetype != "TICKET") ||
			e.ProjectID == "" {
			continue
		}
		ref, pid, err := qualifiedOf(ctx, q, e.ProjectID, e.Number)
		if err != nil {
			return nil, err
		}
		if ref == "" {
			continue
		}
		out = append(out, Trigger{ProjectID: pid, ItemRef: ref, ItemID: e.EntityID, Cause: shown(e.ChangedByName, e.ChangedBy),
			Label: e.Title, EventID: id, OccurredAt: at, Principal: text(e.ChangedBy)})
	}
	return out, nil
}

func (workVerified) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Moved to VERIFIED: " + e.ItemRef + bracketed(quoted(text(e.Label), itemTitleMax))
	})
}

// issueAnswered: a person or an admin agent resolved an issue or commented on
// it (Java IssueAnsweredSource). The event's name says when it was an admin
// agent, so that the desk does not take it for a person (qits-5558). An agent's comment does not count, nor does what this
// service writes itself, such as the items it names in an issue: a person has
// yet to answer that.
type issueAnswered struct{ news }

func (issueAnswered) ID() string { return "issue-answered" }
func (issueAnswered) Order() int { return 25 }
func (issueAnswered) Names() []string {
	return []string{events.NameEntityTransitioned, events.NameEntityCommented}
}

func (issueAnswered) Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error) {
	if name == events.NameEntityTransitioned {
		entries, at, id, err := transitioned(f)
		if err != nil {
			return nil, err
		}
		var out []Trigger
		for _, e := range entries {
			if e.Archetype != "ISSUE" || e.Status != "RESOLVED" || text(e.StatusBefore) == "RESOLVED" || e.ProjectID == "" ||
				text(e.ChangedBy) == work.IssuePrincipal {
				continue
			}
			ref, pid, err := qualifiedOf(ctx, q, e.ProjectID, e.Number)
			if err != nil {
				return nil, err
			}
			if ref == "" {
				continue
			}
			by := shown(e.ChangedByName, e.ChangedBy)
			cause, who := by, somebody(nameOf(by))
			if e.ChangedByAdminAgent != nil {
				who = adminAgent(*e.ChangedByAdminAgent)
				cause = cmp.Or(by, who)
			}
			out = append(out, Trigger{ProjectID: pid, ItemRef: ref, ItemID: e.EntityID, Cause: cause,
				Label: join(e.Title, "resolved by "+who), EventID: id, OccurredAt: at, Principal: text(e.ChangedBy)})
		}
		return out, nil
	}
	c, id, err := commented(f)
	if err != nil || c.Archetype != "ISSUE" || c.AuthorAgentOf != nil || c.ProjectID == "" || text(c.ChangedBy) == work.IssuePrincipal {
		return nil, err
	}
	ref, pid, err := qualifiedOf(ctx, q, c.ProjectID, c.Number)
	if err != nil || ref == "" {
		return nil, err
	}
	who := somebody(nameOf(shown(c.AuthorName, c.Author)))
	if c.AuthorAdminAgent != nil {
		who = adminAgent(*c.AuthorAdminAgent)
	}
	return []Trigger{{ProjectID: pid, ItemRef: ref, ItemID: c.EntityID, Cause: commentCause(c.CommentID),
		Label: join(c.Title, "comment from "+who), EventID: id, OccurredAt: occurred(c.CommentedAt, f),
		CommentID: c.CommentID, Principal: text(c.ChangedBy)}}, nil
}

func (issueAnswered) Render(events []store.DeskTriggerEvent) []string {
	var out []string
	for _, t := range talks(events, func(label string) (title, kind, by string) {
		title, what := parted(label, "resolved by ", "comment from ")
		if by, ok := strings.CutPrefix(what, "comment from "); ok {
			return title, "comment", by
		}
		return title, what, ""
	}) {
		what := t.kind
		if what == "comment" {
			what = t.comments("comment", "comments") + " from " + listed(t.by)
		}
		out = append(out, oneLine("Issue answered: "+t.ref+bracketed(quoted(t.title, itemTitleMax))+follows(what), lineMax))
	}
	return out
}

// deskMentioned: a comment mentions @desk (Java DeskMentionedSource).
type deskMentioned struct{ news }

func (deskMentioned) ID() string      { return "desk-mentioned" }
func (deskMentioned) Order() int      { return 30 }
func (deskMentioned) Names() []string { return []string{events.NameEntityCommented} }

func (deskMentioned) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	c, id, err := commented(f)
	if err != nil || !slices.Contains(c.Mentions, "desk") || c.ProjectID == "" {
		return nil, err
	}
	ref, pid, err := qualifiedOf(ctx, q, c.ProjectID, c.Number)
	if err != nil || ref == "" {
		return nil, err
	}
	// Always said, so that a title cannot say it (parted).
	var who string
	switch {
	case c.AuthorAgentOf != nil:
		who = somebody(agentOf(*c.AuthorAgentOf))
	case c.AuthorAdminAgent != nil:
		who = adminAgent(*c.AuthorAdminAgent)
	default:
		who = somebody(nameOf(shown(c.AuthorName, c.Author)))
	}
	return []Trigger{{ProjectID: pid, ItemRef: ref, ItemID: c.EntityID, Cause: commentCause(c.CommentID), Label: join(c.Title, "from "+who),
		EventID: id, OccurredAt: occurred(c.CommentedAt, f), CommentID: c.CommentID, Principal: text(c.ChangedBy)}}, nil
}

func (deskMentioned) Render(events []store.DeskTriggerEvent) []string {
	var out []string
	for _, t := range talks(events, func(label string) (title, kind, by string) {
		title, from := parted(label, "from ")
		return title, "", strings.TrimPrefix(from, "from ")
	}) {
		out = append(out, oneLine(t.comments("Comment", "comments")+" to @desk: "+t.ref+t.from(), lineMax))
	}
	return out
}

// reviewMentioned: a comment on a release request's review thread mentions
// @desk (qits-3639). The desk's
// own comment is dropped there, by the author's principal.
type reviewMentioned struct {
	news
	// names finds the username of an author; the event has none.
	names func(ctx context.Context, principal string) string
}

func (reviewMentioned) ID() string      { return "review-mentioned" }
func (reviewMentioned) Order() int      { return 32 }
func (reviewMentioned) Names() []string { return []string{events.NameReleaseRequestThreadCommented} }

func (r reviewMentioned) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c events.ReleaseRequestThreadCommented
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if !slices.Contains(c.Mentions, "desk") || blank(c.ReleaseRequestQualifiedID) {
		return nil, nil
	}
	p, err := project(ctx, q, c.Named())
	if err != nil || p == nil {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	verb := "comment"
	if c.Edited {
		verb = "edited comment"
	}
	name := r.names(ctx, c.Author)
	label := "review thread " + id8(c.ThreadID) + "; " + verb + " from " + somebody(nameOf(shown(&name, &c.Author)))
	return []Trigger{{ProjectID: p.ID, ItemRef: c.ReleaseRequestQualifiedID,
		Cause: commentCause(c.CommentID), Label: label, EventID: id, OccurredAt: occurred("", f), CommentID: c.CommentID,
		Principal: c.Author}}, nil
}

func (reviewMentioned) Render(events []store.DeskTriggerEvent) []string {
	var out []string
	// The label is "review thread <id>; [edited ]comment from <who>".
	for _, t := range talks(events, func(label string) (title, kind, by string) {
		thread, comment, _ := strings.Cut(strings.TrimPrefix(label, "review "), "; ")
		comment, edited := strings.CutPrefix(comment, "edited ")
		if edited {
			kind = "edited"
		}
		// The thread is of the kind: each has a line of its own.
		return thread, kind + " " + thread, strings.TrimPrefix(comment, "comment from ")
	}) {
		what := t.comments("Review comment", "review comments")
		if strings.HasPrefix(t.kind, "edited ") {
			what = t.comments("Edited review comment", "edited review comments")
		}
		out = append(out, oneLine(what+" to @desk: "+t.ref+follows(t.title)+t.from(), lineMax))
	}
	return out
}

// WaitPublishers are the publishers a DeskWaitClosed is read from:
// qits-workspaces, the Java service (its Maven coordinates, the
// eventstream library's default) and its Go successor. A wait's turn goes
// into the desk's prompt and skips the drops, so an event under any other
// publisher is not read. The publisher is what the event says: qits-events
// takes it as written, from any qits:system caller and, on its createEvent
// API, from a person or a desk; it narrows, it does not prove. Java reads
// every publisher.
var WaitPublishers = []string{"eu.wohlben.qits:qits-workspaces-service", "qits-workspaces-goservice"}

// waitClosed: a qits wait the desk declared closed (Java WaitClosedSource,
// qits-workspaces' DeskWaitClosed). It answers the desk: like Java
// (DeskTriggerListener.java:169), it is admitted with delivery off.
// Nothing here records which waits a desk declared (qits-workspaces holds
// them), so a wait id is not checked against one.
type waitClosed struct{ d *app.Deps }

func (waitClosed) ID() string            { return SourceWait }
func (waitClosed) Order() int            { return 0 }
func (waitClosed) Names() []string       { return []string{"DeskWaitClosed"} }
func (waitClosed) RequestedByDesk() bool { return true }

func (waitClosed) Resolved(context.Context, string, []store.DeskTriggerEvent) map[string]bool {
	return nil
}

type deskWaitClosed struct {
	WaitID string `json:"waitId"`
	projectNamed
	Label     string `json:"label"`
	State     string `json:"state"`
	EventName string `json:"eventName"`
	Turn      string `json:"turn"`
	ClosedAt  string `json:"closedAt"`

	MatchedEventID string `json:"matchedEventId"`
	waitSubject
}

func (w waitClosed) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	if !slices.Contains(WaitPublishers, f.Publisher) {
		return nil, fmt.Errorf("a DeskWaitClosed published by %q, not by qits-workspaces, is not read", f.Publisher)
	}
	var c deskWaitClosed
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if blank(c.WaitID) || c.projectNamed.named() == "" {
		return nil, nil
	}
	p, err := project(ctx, q, c.projectNamed.named())
	if err != nil || p == nil {
		return nil, err
	}
	// A wait closes once: a redelivery after its window closed would wake
	// the desk twice. Only the project's own windows count; Java counts
	// every project's (WaitClosedSource.java:88).
	n, err := q.CountDeskTriggerLinesOfRef(ctx, store.CountDeskTriggerLinesOfRefParams{Source: w.ID(), ItemRef: c.WaitID,
		ProjectID: p.ID})
	if err != nil || n > 0 {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	turn := c.Turn
	if blank(turn) {
		// As qits-workspaces words it.
		turn = "Wait closed"
		if c.State == "TIMED_OUT" {
			turn = "Wait timed out"
		} else if !blank(c.EventName) {
			turn += ": " + oneLine(c.EventName, detailMax)
		}
		turn += ". Your label: \"" + oneLine(c.Label, detailMax) + "\""
	}
	cause := "wait \"" + oneLine(c.Label, detailMax) + "\" " + oneLine(c.State, detailMax)
	if matched, err := ids.Parse(c.MatchedEventID); err == nil && c.State == "MATCHED" {
		// Read by ListUnmatchedDeskTriggerLines and FindToldWaitWindow.
		cause += " by event " + matched.String()
	}
	shown := Shown{Label: shownLabel(c.Label, c.State)}
	shown.Ref, shown.ProjectID = w.shownSubject(ctx, q, c.WaitID, c.waitSubject)
	return []Trigger{{ProjectID: p.ID, ItemRef: c.WaitID, ItemID: c.WaitID, Cause: cause, Label: turn, EventID: id,
		OccurredAt: occurred(c.ClosedAt, f), Principal: cause, Shown: shown}}, nil
}

func (waitClosed) Render(events []store.DeskTriggerEvent) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = turnLines(text(e.Label))
	}
	return out
}

// turnLines is a wait's turn as qits-workspaces wrote it. An older one has many
// lines: those after the first are set in, so that none looks like a line of
// the message.
func turnLines(turn string) string {
	lines := strings.FieldsFunc(turn, func(r rune) bool { return r == '\n' || r == '\u2028' || r == '\u2029' })
	out := slices.DeleteFunc(lines, blank)
	return strings.Join(out, "\n  ")
}

// detailMax is the longest a label's part is (Java RequestFailedSource.DETAIL_MAX).
const detailMax = 300

// lineMax is the longest an item, a cause or a label is stored; turnMax
// the longest a wait's turn is.
const (
	lineMax = 1000
	turnMax = 4000
)

// cut is detail on one line, at most detailMax characters.
func cut(detail string) string { return oneLine(detail, detailMax) }

// oneLine is s on one line: each run of white space and control
// characters is one space, and format characters, which do not show, are dropped;
// at most max characters, the last "…" when cut.
func oneLine(s string, max int) string {
	var b strings.Builder
	gap := false
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			gap = true
			continue
		}
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte(' ')
		}
		gap = false
		b.WriteRune(r)
	}
	return capped(b.String(), max)
}

// block is s with its lines kept and every other control and format character
// dropped, at most max characters.
func block(s string, max int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return capped(s, max)
}

func capped(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// waitBroken: an agent's qits wait broke (Java WaitBrokenSource,
// qits-workspaces' AgentWaitClosed in state BROKEN).
//
// Java drops a line once its agent is no longer active. Here the line
// always holds: qits-workspaces' agent read answers no agents when it
// fails, which would drop lines on no evidence.
type waitBroken struct{ news }

func (waitBroken) ID() string      { return "wait-broken" }
func (waitBroken) Order() int      { return 56 }
func (waitBroken) Names() []string { return []string{"AgentWaitClosed"} }

type agentWaitClosed struct {
	AgentID string `json:"agentId"`
	itemNamed
	projectNamed
	WaitID     string `json:"waitId"`
	State      string `json:"state"`
	Label      string `json:"label"`
	Reason     string `json:"reason"`
	OccurredAt string `json:"occurredAt"`
}

func (waitBroken) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c agentWaitClosed
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if c.State != "BROKEN" || c.projectNamed.named() == "" || blank(c.WaitID) || blank(c.AgentID) {
		return nil, nil
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	ref, about, err := agentShown(ctx, q, c.itemNamed, "agent "+id8(c.AgentID), c.projectNamed.named())
	if err != nil {
		return nil, err
	}
	label := "broken wait " + cmp.Or(quoted(c.Label, detailMax), `""`)
	if !blank(c.Reason) {
		label += ": " + cut(strings.TrimSpace(c.Reason))
	}
	return []Trigger{{ProjectID: about, ItemRef: ref, ItemID: c.WaitID, Cause: "agent " + id8(c.AgentID),
		Label: label, EventID: id, OccurredAt: occurred(c.OccurredAt, f)}}, nil
}

func (waitBroken) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Wait of an agent broke: " + e.ItemRef + follows(strings.TrimPrefix(text(e.Label), "broken wait "))
	})
}

// agentShown is what a line about an agent names it by, and the project the line is about: the agent's
// work item when it is known, whose project need not be the agent's; else agent and project.
func agentShown(ctx context.Context, q *store.Queries, item itemNamed, agent, project string) (ref, about string, err error) {
	ref, about = agent, project
	if item.named() == "" {
		return ref, about, nil
	}
	e, known, err := item.find(ctx, q)
	if err != nil || !known {
		return ref, about, err
	}
	about = e.ProjectID
	if p, err := q.GetProject(ctx, e.ProjectID); err == nil && p.Slug != "" && e.Number >= 1 {
		ref = p.Slug + "-" + strconv.FormatInt(e.Number, 10)
	}
	return ref, about, nil
}

// dialogOpen: an agent stands at a dialog that only a person can answer, for 5 minutes at least
// (qits-5596, qits-workspaces' AgentAttentionChanged with the code DIALOG_OPEN). No other attention
// is a line, nor is a cleared one. Like waitBroken's, the line always holds.
type dialogOpen struct{ news }

func (dialogOpen) ID() string      { return "dialog-open" }
func (dialogOpen) Order() int      { return 57 }
func (dialogOpen) Names() []string { return []string{"AgentAttentionChanged"} }

type agentAttentionChanged struct {
	AgentID string `json:"agentId"`
	// AgentName is a worker's or a desk's name; an item's agent has none.
	AgentName string `json:"agentName"`
	itemNamed
	projectNamed
	Code  string `json:"code"`
	Since string `json:"since"`
}

func (d dialogOpen) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c agentAttentionChanged
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if c.Code != "DIALOG_OPEN" || blank(c.AgentID) {
		return nil, nil
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	since := occurred(c.Since, f).UTC()
	// The attention may give way to another one and come back for the same dialog.
	dialog := c.AgentID + " " + since.Format(time.RFC3339Nano)
	if n, err := q.CountDeskTriggerLinesOfItem(ctx, store.CountDeskTriggerLinesOfItemParams{Source: d.ID(), ItemID: &dialog}); err != nil || n > 0 {
		return nil, err
	}
	agent := "agent " + id8(c.AgentID)
	// A worker may be of no project: then it is the platform's.
	ref, about, err := agentShown(ctx, q, c.itemNamed, "agent "+cmp.Or(cut(strings.TrimSpace(c.AgentName)), id8(c.AgentID)),
		cmp.Or(c.projectNamed.named(), caller.PlatformProject))
	if err != nil {
		return nil, err
	}
	return []Trigger{{ProjectID: about, ItemRef: ref, ItemID: dialog, Cause: agent,
		Label: "dialog open since " + since.Format("15:04Z"), EventID: id, OccurredAt: occurred("", f)}}, nil
}

func (dialogOpen) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		// The cause has the agent's id, by which it is found.
		who := e.ItemRef
		if cause := text(e.Cause); cause != who {
			who += bracketed(cause)
		}
		return "An agent stands at a dialog that only a person can answer: " + who + follows(strings.TrimPrefix(text(e.Label), "dialog "))
	})
}

// oomKilled: a machine lost processes to the out-of-memory killer. Of
// qits-system's TargetOomKilled one trigger per project whose lease was on it
// (Java TargetOomKilledSource), of the nodes control service's
// NodeContainerOomKilled one (nodes-144). The desk hears of a kill from one of them.
type oomKilled struct{ news }

func (oomKilled) ID() string      { return "target-oom-killed" }
func (oomKilled) Order() int      { return 45 }
func (oomKilled) Names() []string { return []string{nameTargetOomKilled, NameNodeContainerOomKilled} }

// The events that a process was killed for memory: qits-system's of a machine, and
// the nodes control service's of a container or a service on it (nodes-144).
const (
	nameTargetOomKilled        = "TargetOomKilled"
	NameNodeContainerOomKilled = "NodeContainerOomKilled"
)

// oomApart is how far apart the two services may tell of the same kill.
// qits-system's runner counts the kills about once a minute.
const oomApart = 3 * time.Minute

type targetOomKilled struct {
	TargetID       string   `json:"targetId"`
	TargetName     string   `json:"targetName"`
	NodeOomKills   *int64   `json:"nodeOomKills"`
	KernelOomKills *int64   `json:"kernelOomKills"`
	Delta          *int64   `json:"delta"`
	ProjectIDs     []string `json:"projectIds"`
	LeaseIDs       []string `json:"leaseIds"`
	OccurredAt     string   `json:"occurredAt"`
}

type nodeContainerOomKilled struct {
	NodeID      string `json:"nodeId"`
	NodeName    string `json:"nodeName"`
	ContainerID string `json:"containerId"`
	Reference   string `json:"reference"`
	ServiceID   string `json:"serviceId"`
	ServiceName string `json:"serviceName"`
	Consumer    string `json:"consumer"`
	MemoryMb    int64  `json:"memoryMb"`
	Runs        bool   `json:"runs"`
	KilledAt    string `json:"killedAt"`
}

// ofNode is the line of the nodes control service's event, about the platform's
// own project: it names what was killed, and no project. None when qits-system
// has told of a kill on the machine at that time.
func (o oomKilled) ofNode(ctx context.Context, q *store.Queries, f eventstream.Frame) ([]Trigger, error) {
	var k nodeContainerOomKilled
	if err := f.Decode(&k); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(k.NodeName)
	if name == "" {
		name = strings.TrimSpace(k.NodeID)
	}
	if name == "" {
		return nil, nil
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	at := occurred(k.KilledAt, f)
	told, err := o.around(ctx, q, "target ", name, k.NodeID, at)
	if err != nil || told > 0 {
		return nil, err
	}
	p, err := deskProject(ctx, q)
	if err != nil || p == nil {
		return nil, err
	}
	what := "a swarm task"
	switch {
	case !blank(k.ServiceName):
		what = "the service " + nameOf(k.ServiceName)
	case !blank(k.ContainerID):
		what = "the container " + nameOf(k.ContainerID)
		if !blank(k.Reference) {
			what += " (" + quoted(oneLine(k.Reference, detailMax), detailMax) + ")"
		}
	}
	if !blank(k.Consumer) {
		what += " of " + nameOf(k.Consumer)
	}
	if k.MemoryMb > 0 {
		what += fmt.Sprintf(", which may use %d MiB", k.MemoryMb)
	}
	label := "the out-of-memory killer killed " + what
	if k.Runs {
		label = "the out-of-memory killer killed a process in " + what + "; it runs on"
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: "node " + name, ItemID: strings.TrimSpace(k.NodeID), Cause: "oom " + id8(strings.TrimSpace(k.NodeID)), Label: label,
		EventID: nameUUID(o.ID() + "|" + id + "|" + p.ID), OccurredAt: at}}, nil
}

// around counts the lines of a kind ("target " or "node ") about the machine of that name or id, for events of about that time.
func (o oomKilled) around(ctx context.Context, q *store.Queries, kind, name, id string, at time.Time) (int64, error) {
	return q.CountDeskTriggerLinesOfRefBetween(ctx, store.CountDeskTriggerLinesOfRefBetweenParams{Source: o.ID(),
		ItemRef: kind + strings.TrimSpace(name), ItemID: strings.TrimSpace(id), Kind: kind, After: at.Add(-oomApart), Before: at.Add(oomApart)})
}

func (o oomKilled) Qualify(ctx context.Context, q *store.Queries, event string, f eventstream.Frame) ([]Trigger, error) {
	if event == NameNodeContainerOomKilled {
		return o.ofNode(ctx, q, f)
	}
	var k targetOomKilled
	if err := f.Decode(&k); err != nil {
		return nil, err
	}
	if len(k.ProjectIDs) == 0 || (blank(k.TargetID) && blank(k.TargetName)) || k.Delta == nil || *k.Delta < 1 {
		return nil, nil
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	ref, cause := "target "+k.TargetName, "oom "+id8(k.TargetID)
	if blank(k.TargetName) {
		ref = "target " + k.TargetID
	}
	if blank(k.TargetID) {
		cause = "oom " + id8(k.TargetName)
	}
	at := occurred(k.OccurredAt, f)
	// The nodes control service tells of each container; what it told of already
	// is left out, more kills than those are not.
	told, err := o.around(ctx, q, "node ", k.TargetName, k.TargetID, at)
	if err != nil || told >= *k.Delta {
		return nil, err
	}
	var out []Trigger
	var seen []string
	for _, named := range k.ProjectIDs {
		if blank(named) {
			continue
		}
		pid := named
		p, err := project(ctx, q, named)
		if err != nil {
			return nil, err
		}
		if p != nil {
			pid = p.ID
		}
		if slices.Contains(seen, pid) {
			continue
		}
		seen = append(seen, pid)
		out = append(out, Trigger{ProjectID: pid, ItemRef: ref, ItemID: k.TargetID, Cause: cause, Label: oomLabel(k),
			EventID: nameUUID(o.ID() + "|" + id + "|" + pid), OccurredAt: at})
	}
	return out, nil
}

// oomLabel is "the out-of-memory killer killed 3 processes in lease
// 01a2624f-… (node counter 292 → 295)". The leases are the ones qits-system's
// inventory credited with the kill (qits-3739); with none, or a payload from
// before the field, the text names none.
func oomLabel(k targetOomKilled) string {
	what := fmt.Sprintf("the out-of-memory killer killed %d process", *k.Delta)
	if *k.Delta != 1 {
		what += "es"
	}
	var leases []string
	for _, l := range k.LeaseIDs {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(leases, l) {
			leases = append(leases, l)
		}
	}
	switch len(leases) {
	case 0:
	case 1:
		what += " in lease " + leases[0]
	default:
		what += " in leases " + strings.Join(leases, ", ")
	}
	counter, which := k.NodeOomKills, "node counter"
	if counter == nil {
		counter, which = k.KernelOomKills, "kernel counter"
	}
	if counter == nil {
		return what
	}
	return fmt.Sprintf("%s (%s %d → %d)", what, which, *counter-*k.Delta, *counter)
}

func (oomKilled) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Out of memory: " + e.ItemRef + follows(strings.TrimPrefix(text(e.Label), "the out-of-memory killer "))
	})
}
