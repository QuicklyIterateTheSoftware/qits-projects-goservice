package desktriggers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The opening message (qits-5515): what a desk is told whose conversation is
// new. It names everything that is open for the desk, read from the platform's
// data at that moment. There is no handover note (owner ruling): what is
// missing here is missing on its entity.

const (
	// OpeningCap is how many lines a section of the opening message has at most.
	OpeningCap = 20
	// readsAtOnce is how many requests one section makes side by side.
	readsAtOnce = 5
	// nameMax and titleMax are the longest a name and a text are in it.
	nameMax, titleMax = 100, 200
	// quietFor is how long an agent has had no turn before it is counted.
	quietFor = 30 * time.Minute
	// mentionsFor is how long a comment to @desk on a work item is listed. An
	// older one is only counted.
	mentionsFor = 24 * time.Hour
)

// openingWithin bounds all its reads together.
var openingWithin = 30 * time.Second

// The commands that show what a section shortens. <slug> is the desk's to fill in.
const (
	cmdRequests  = "qits release-request list --project <slug>"
	cmdReleased  = "qits release-request list --project <slug> --state RELEASED"
	cmdMessages  = "qits projects desk triggers --limit 100"
	cmdWaits     = "qits wait list --desk " + caller.PlatformProject + " --state OPEN"
	cmdWork      = "qits work list --project <slug>"
	cmdIssues    = "qits work list --archetype ISSUE --status OPEN"
	cmdAgents    = "qits agents list --state ACTIVE"
	cmdUnheld    = "qits work orphaned --project <slug> (their holder is gone), and qits work list --project <slug> --status IMPLEMENTING, also IMPLEMENTED and VERIFYING (epics and tickets that are not blocked and whose ASSIGNEE is -)"
	cmdTargets   = "qits targets list"
	cmdCapacity  = "qits workspaces capacity"
	openingIntro = "Your conversation is new. Run qits help guide first: your brief is there. This is everything that is open for you."
	openingClose = "Read the ticket behind a line before you act on it. A hold stays until its ticket says that it may go. Then do one whole pass of the delivery loop."
)

// deskOpening is the source of the opening message's one line. No event raises
// it: a new conversation of the desk does (OweOpening). Its window is composed,
// not rendered from lines.
type deskOpening struct{ news }

// SourceOpening is its id; queries/desktriggers.sql names it too.
const SourceOpening = "desk-opening"

func (deskOpening) ID() string      { return SourceOpening }
func (deskOpening) Order() int      { return 1 }
func (deskOpening) Names() []string { return nil }

func (deskOpening) Qualify(context.Context, *store.Queries, string, eventstream.Frame) ([]Trigger, error) {
	return nil, nil
}

func (deskOpening) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(store.DeskTriggerEvent) string { return "Your conversation is new" })
}

// OweOpening owes the desk its opening message, in q's transaction, because its
// conversation sessionID is new. It answers whether it did: not while the
// platform's delivery is off, not twice for one conversation, and not while an
// earlier one is still OWED, which serves this conversation. The caller wakes
// the sweep once it committed.
func OweOpening(ctx context.Context, q *store.Queries, projectID, sessionID string, now time.Time) (bool, error) {
	desk, err := deskProject(ctx, q)
	if err != nil || desk == nil || desk.ID != projectID {
		return false, err
	}
	if _, err := q.LockOwedDeskOpening(ctx, projectID); !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	at := now.UTC().Truncate(time.Microsecond)
	window := ids.New().String()
	if err := q.OweDeskTriggerWindow(ctx, store.OweDeskTriggerWindowParams{ID: window, ProjectID: projectID, At: at}); err != nil {
		return false, err
	}
	n, err := q.AdmitDeskTriggerEvent(ctx, store.AdmitDeskTriggerEventParams{ID: ids.New().String(), WindowID: window,
		Source: SourceOpening, ItemRef: "opening message", Label: optional("the desk's conversation is new"),
		EventID: nameUUID(SourceOpening + "|" + sessionID), OccurredAt: at, AdmittedAt: at, ProjectID: &projectID})
	if err != nil {
		return false, err
	}
	if n == 0 { // this conversation got it before
		return false, q.DeleteDeskTriggerWindow(ctx, window)
	}
	return true, nil
}

// openingOf is the text of an opening message's window, composed now; ok is
// false for every other window.
func (s *Service) openingOf(ctx context.Context, id string) (msg string, ok bool, err error) {
	live, err := s.q().ListLiveDeskTriggerLines(ctx, id)
	if err != nil || !slices.ContainsFunc(live, func(l store.DeskTriggerEvent) bool { return l.Source == SourceOpening }) {
		return "", false, err
	}
	w, err := s.q().GetDeskTriggerWindow(ctx, id)
	if err != nil {
		return "", false, err
	}
	p, err := s.q().GetProject(ctx, w.ProjectID)
	if err != nil {
		return "", false, err
	}
	return s.opening(ctx, p, head(w.ID, s.deskHash(ctx))), true, nil
}

// Opening is the opening message as it would be now. Nothing is sent and
// nothing is written. It is "" for another project than the platform's, which
// has no desk.
func (s *Service) Opening(ctx context.Context, projectID string) (string, error) {
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil || p.Slug != caller.PlatformProject {
		return "", err
	}
	head := "What a new conversation of the delivery desk is told"
	if mark := guide.Mark(s.deskHash(ctx)); mark != "" {
		head += " · " + mark
	}
	return s.opening(ctx, p, head), nil
}

// deskHash is the hash of the desk's guide.
func (s *Service) deskHash(ctx context.Context) string { return guide.RenderHash(ctx, s.D, "desk") }

// opening composes the message below its first line. A section that cannot be read says so; it never
// fails the message.
func (s *Service) opening(ctx context.Context, home store.Project, head string) string {
	head += "\n" + openingIntro
	ctx, cancel := context.WithTimeout(ctx, openingWithin)
	defer cancel()
	r := &openingReads{s: s, home: home, now: s.D.Clock()}
	r.open = sync.OnceValue(func() openRequests { return r.readOpen(ctx) })
	read := []func(context.Context) string{r.held, r.holds, r.told(approvalNeeded{}.ID(), "Needs your approval"),
		r.told(requestFailed{}.ID(), "Release requests that failed, with no active agent told"),
		r.told(requestStalled{}.ID(), "Release requests that stopped moving"),
		r.mentions, r.reviews, r.waits, r.blocked, r.issues, r.agents, r.unheld, r.targets, r.slots}
	sections := make([]string, len(read))
	var wg sync.WaitGroup
	for i, section := range read {
		wg.Go(func() { sections[i] = section(ctx) })
	}
	wg.Wait()
	out := []string{head}
	for _, section := range append(sections, openingClose) {
		if section != "" {
			out = append(out, section)
		}
	}
	return strings.Join(out, "\n\n")
}

// part is a section of the message.
type part struct {
	title string
	lines []string
	// all is the command that shows everything the section is about.
	all string
	// unread is why the section could not be read at all, missing what of it
	// could not be.
	unread  error
	missing []string
	// older is how many comments are too old to be listed.
	older int
}

func (p part) text() string {
	if p.unread != nil {
		return p.title + ": could not be read: " + shortly(p.unread) + ". Look with: " + p.all
	}
	out := p.title + ":"
	switch {
	case len(p.lines) == 0 && p.older > 0:
		out += " none of the last " + hours(mentionsFor) + "."
	case len(p.lines) == 0 && len(p.missing) == 0:
		return out + " none."
	case len(p.lines) == 0:
		out += " none found."
	}
	for _, l := range p.lines[:min(len(p.lines), OpeningCap)] {
		out += "\n" + l
	}
	if more := len(p.lines) - OpeningCap; more > 0 {
		out += "\n(" + strconv.Itoa(more) + " more left out. All: " + p.all + ")"
	}
	if p.older > 0 {
		are := "are"
		if p.older == 1 {
			are = "is"
		}
		out += "\n(" + strconv.Itoa(p.older) + " older than " + hours(mentionsFor) + " " + are + " not listed; most only report something. All messages: " + p.all + ")"
	}
	if len(p.missing) > 0 {
		missing := p.missing
		if more := len(missing) - 3; more > 0 {
			missing = append(slices.Clone(missing[:3]), strconv.Itoa(more)+" more")
		}
		out += "\n(Incomplete, this could not be read: " + strings.Join(missing, "; ") + ". Look with: " + p.all + ")"
	}
	return out
}

func hours(d time.Duration) string { return strconv.Itoa(int(d/time.Hour)) + " hours" }

// shortly is why a read failed, short enough for a line.
func shortly(err error) string {
	var down *assignees.Unavailable
	var refused *pgconn.PgError
	var away *pgconn.ConnectError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "it took too long"
	case errors.As(err, &down):
		return down.Why()
	case errors.As(err, &refused), errors.As(err, &away): // it names the database and its user
		return "the database of qits-projects does not answer"
	}
	return strings.TrimSuffix(oneLine(err.Error(), titleMax), ".")
}

// openingReads makes the sections of one message.
type openingReads struct {
	s    *Service
	home store.Project
	now  time.Time
	open func() openRequests
}

func (r *openingReads) work() work.Service { return work.Service{D: r.s.D} }

// unread logs why a section is not whole; the message says it shortly.
func (r *openingReads) unread(what string, err error) error {
	if err != nil {
		r.s.D.Log.Warn("the desk's opening message goes without a part that could not be read", "part", what, "error", err)
	}
	return err
}

// tag ends the item of a line about another project than the desk's.
func (r *openingReads) tag(slug string) string {
	if slug == "" || slug == r.home.Slug {
		return ""
	}
	return " [project " + slug + "]"
}

// actor is how the opening message names who did something: "<item>'s agent"
// when known to be an item's agent, else a name checked via nameOf.
func actor(a work.Actor) string {
	if a.AgentOf != "" {
		return somebody(agentOf(a.AgentOf))
	}
	return somebody(nameOf(a.Name))
}

// who is who did something, for the desk to read.
func (r *openingReads) who(ctx context.Context, projectID, principal, agentID string) string {
	return actor(r.work().Who(ctx, projectID, principal, agentID))
}

// sideBySide runs do for each of n, readsAtOnce at a time.
func sideBySide(n int, do func(i int)) {
	var wg sync.WaitGroup
	free := make(chan struct{}, readsAtOnce)
	for i := range n {
		free <- struct{}{}
		wg.Go(func() {
			defer func() { <-free }()
			do(i)
		})
	}
	wg.Wait()
}

// openRequests are the open release requests of every project.
type openRequests struct {
	// err: not even the projects could be read.
	err      error
	projects []store.Project
	// by is by the project's id; a project that could not be read has none, and
	// is named in missing.
	by      map[string][]app.OpenRequest
	missing []string
}

func (r *openingReads) readOpen(ctx context.Context) openRequests {
	out := openRequests{by: map[string][]app.OpenRequest{}}
	if out.projects, out.err = r.s.q().ListProjects(ctx); out.err != nil {
		return out
	}
	rows, errs := make([][]app.OpenRequest, len(out.projects)), make([]error, len(out.projects))
	sideBySide(len(out.projects), func(i int) {
		rows[i], errs[i] = r.s.D.ReleasesOf().OpenRequests(ctx, out.projects[i].Slug)
	})
	for i, p := range out.projects {
		if r.unread("the open release requests of "+p.Slug, errs[i]) != nil {
			out.missing = append(out.missing, "the release requests of "+p.Slug+" ("+shortly(errs[i])+")")
			continue
		}
		out.by[p.ID] = rows[i]
	}
	return out
}

// held are the deployments that wait for somebody to start them. Only
// qits-deployments knows that: the flag on a release request stays after the
// start.
func (r *openingReads) held(ctx context.Context) string {
	p := part{title: "Held deployments", all: cmdReleased}
	list, err := r.s.D.DeploymentsOf().HeldDeployments(ctx)
	if p.unread = r.unread("the held deployments", err); err != nil {
		return p.text()
	}
	type request struct {
		*app.NeededRequest
		err error
	}
	var refs []string
	environments := map[string]bool{}
	for i, h := range list {
		environments[h.Environment] = true
		if i < OpeningCap && h.ReleaseRequest != "" && !slices.Contains(refs, h.ReleaseRequest) {
			refs = append(refs, h.ReleaseRequest)
		}
	}
	read := make([]request, len(refs))
	sideBySide(len(refs), func(i int) {
		read[i].NeededRequest, read[i].err = r.s.D.ReleasesOf().NeededRequest(ctx, refs[i])
		_ = r.unread("the release request "+refs[i], read[i].err)
	})
	p.lines = make([]string, len(list))
	for i, h := range list[:min(len(list), OpeningCap)] {
		what := oneLine(h.Application, nameMax)
		if h.Variant != "" {
			what += " (variant " + oneLine(h.Variant, nameMax) + ")"
		}
		what += " " + oneLine(h.Version, nameMax)
		if len(environments) > 1 {
			what += " in " + oneLine(cmp.Or(h.Environment, "a deleted environment"), nameMax)
		}
		why, project := "its release request is not known", h.Project
		if at := slices.Index(refs, h.ReleaseRequest); at >= 0 {
			what += " (" + oneLine(h.ReleaseRequest, nameMax) + ")"
			rr := read[at]
			if project == "" && rr.NeededRequest != nil {
				project = rr.ProjectSlug
			}
			switch {
			case rr.err != nil:
				why = "its release request could not be read, so why and by whom is not known: " + shortly(rr.err)
			case rr.NeededRequest == nil:
				why = "qits-release does not know its release request"
			case rr.Hold == nil:
				why = "its release request names no hold"
			default:
				why = r.hold(ctx, *rr.Hold)
			}
		}
		p.lines[i] = "- " + what + r.tag(oneLine(project, nameMax)) + ": " + why + "; " + startsWhen(h.AutoResolve) +
			"; start it with qits deployments requests approve --request " + oneLine(h.ID, nameMax)
	}
	return p.text()
}

// hold is why a deploy is held, and who holds it.
func (r *openingReads) hold(ctx context.Context, h app.DeployHold) string {
	return cmp.Or(quoted(h.Reason, detailMax), "no reason given") + "; held by " + r.who(ctx, r.home.ID, h.By, h.ByAgentID)
}

// startsWhen is what a held deployment waits for to start by itself.
func startsWhen(a *deployments.AutoResolve) string {
	if a == nil || a.State == "NOT_USED" {
		return "does not start by itself"
	}
	when := "toggle " + oneLine(a.Toggle, nameMax)
	switch {
	case a.ReleaseRequest != "" && a.Follows != "":
		when = oneLine(a.Follows, nameMax) + ", which took the place of " + oneLine(a.ReleaseRequest, nameMax) + ", is FINALIZED"
	case a.ReleaseRequest != "":
		when = oneLine(a.ReleaseRequest, nameMax) + " is FINALIZED"
	case a.Value != nil:
		when += " = " + strconv.FormatBool(*a.Value)
	}
	detail := oneLine(a.Detail, titleMax)
	switch a.State {
	case "IMPOSSIBLE":
		return "does not start by itself any more, as it waits for what cannot be met (" + when + "): " + cmp.Or(detail, "no detail given")
	case "MET":
		return "starts by itself now (" + when + ")"
	}
	if detail != "" {
		detail = " (the last look failed: " + detail + ")"
	}
	return "starts by itself when " + when + detail
}

// holds are the open release requests whose deploy is held and that are not
// released yet. Of a released one the held deployments tell.
func (r *openingReads) holds(ctx context.Context) string {
	open := r.open()
	p := part{title: "Held release requests that are not released yet", all: cmdRequests, unread: open.err, missing: open.missing}
	for _, of := range open.projects {
		for _, rr := range open.by[of.ID] {
			if rr.Hold == nil || slices.Contains([]string{"RELEASED", "FINALIZED", "OBSOLETE", "WITHDRAWN"}, rr.State) {
				continue
			}
			line := "" // only counted
			if len(p.lines) < OpeningCap {
				line = "- " + oneLine(rr.QualifiedID, nameMax) + r.tag(of.Slug) + " (" + oneLine(rr.State, nameMax) + ", not released yet): " + r.hold(ctx, *rr.Hold)
			}
			p.lines = append(p.lines, line)
		}
	}
	return p.text()
}

// linesAbout are the stored lines of the source about the open requests of all
// projects, by project, newest first. A line that no longer held is left out.
func (r *openingReads) linesAbout(ctx context.Context, source string, open openRequests) (map[string][]store.DeskTriggerEvent, error) {
	of := map[string]string{}
	refs := []string{}
	for id, requests := range open.by {
		for _, rr := range requests {
			of[rr.QualifiedID] = id
			refs = append(refs, rr.QualifiedID)
		}
	}
	rows, err := r.s.q().ListDeskTriggerLinesAbout(ctx, store.ListDeskTriggerLinesAboutParams{ProjectID: r.home.ID, Sources: []string{source}, Refs: refs})
	out := map[string][]store.DeskTriggerEvent{}
	for _, l := range rows {
		out[of[l.ItemRef]] = append(out[of[l.ItemRef]], l)
	}
	return out, err
}

// told is the section of a source about release requests: what the desk was
// told, or is yet to be, and that holds still. The newest line of a request
// counts, and of each requirement it waits on.
func (r *openingReads) told(source, title string) func(context.Context) string {
	src := r.s.source(source)
	return func(ctx context.Context) string {
		open := r.open()
		p := part{title: title, all: cmdRequests, unread: open.err, missing: open.missing}
		if p.unread != nil {
			return p.text()
		}
		stored, err := r.linesAbout(ctx, src.ID(), open)
		if p.unread = r.unread(src.ID(), err); err != nil {
			return p.text()
		}
		var events []store.DeskTriggerEvent
		for _, project := range open.projects {
			var newest []store.DeskTriggerEvent
			seen := map[string]bool{}
			for _, l := range stored[project.ID] {
				key := l.ItemRef
				if source == (approvalNeeded{}).ID() {
					key += " " + requirementOf(l.Label)
				}
				if !seen[key] {
					seen[key] = true
					newest = append(newest, l)
				}
			}
			gone := src.Resolved(ctx, project.ID, newest)
			for _, l := range newest {
				if gone[l.ID] {
					continue
				}
				l.ItemRef = oneLine(l.ItemRef, nameMax) + r.tag(project.Slug)
				events = append(events, l)
			}
		}
		if ctx.Err() != nil {
			p.missing = append(slices.Clone(p.missing), "whether each line holds still ("+shortly(ctx.Err())+")")
		}
		slices.SortStableFunc(events, func(a, b store.DeskTriggerEvent) int { return b.OccurredAt.Compare(a.OccurredAt) })
		for _, e := range events {
			line := "- " + e.ItemRef + bracketed(oneLine(text(e.Label), lineMax)) // its reason is cut already
			if source == (approvalNeeded{}).ID() {
				line += follows(oneLine(text(e.Cause), nameMax)) // its fold
			}
			p.lines = append(p.lines, line)
		}
		return p.text()
	}
}

// asked is the end of a line about a comment: who wrote it, and when.
func asked(by string, at time.Time) string {
	return "; from " + by + ", " + events.Instant(at.Truncate(time.Second)) + ")"
}

// mentions are the comments to @desk on work items that it did not answer: the
// new ones, and how many are older.
func (r *openingReads) mentions(ctx context.Context) string {
	p := part{title: "Comments to @desk without an answer", all: cmdMessages}
	list, older, err := r.work().MentionsToDesk(ctx, r.now.Add(-mentionsFor), OpeningCap)
	p.older, p.unread = older, r.unread("the comments to @desk", err)
	for _, m := range list {
		p.lines = append(p.lines, "- "+m.QualifiedID+r.itemTag(m)+" ("+quoted(m.Title, itemTitleMax)+asked(actor(m.By), m.At))
	}
	return p.text()
}

// itemTag is tag for a work item, whose qualified id begins with its project.
func (r *openingReads) itemTag(m work.ToDesk) string {
	if m.ProjectID == r.home.ID {
		return ""
	}
	return r.tag(m.QualifiedID[:strings.LastIndex(m.QualifiedID, "-")])
}

// reviews are the comments to @desk in the review threads of open release
// requests that it did not answer. The stored lines say where to look.
func (r *openingReads) reviews(ctx context.Context) string {
	open := r.open()
	p := part{title: "Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read)", all: cmdMessages, unread: open.err, missing: open.missing}
	if p.unread != nil {
		return p.text()
	}
	stored, err := r.linesAbout(ctx, reviewMentioned{}.ID(), open)
	var byDesk func(string) bool
	if err == nil {
		byDesk, err = r.work().ByDesk(ctx)
	}
	if p.unread = r.unread("the review comments to @desk", err); err != nil {
		return p.text()
	}
	type request struct {
		ref      string
		of       store.Project
		comments []app.RequestComment
		err      error
	}
	var requests []request
	for _, project := range open.projects {
		for _, l := range stored[project.ID] {
			if !slices.ContainsFunc(requests, func(q request) bool { return q.ref == l.ItemRef }) {
				requests = append(requests, request{ref: l.ItemRef, of: project})
			}
		}
	}
	sideBySide(len(requests), func(i int) {
		requests[i].comments, requests[i].err = r.s.D.ReleasesOf().RequestComments(ctx, requests[i].ref)
	})
	type question struct {
		request
		app.RequestComment
	}
	var questions []question
	p.missing = slices.Clone(p.missing)
	for _, q := range requests {
		if r.unread("the review comments of "+q.ref, q.err) != nil {
			p.missing = append(p.missing, "the comments of "+oneLine(q.ref, nameMax)+" ("+shortly(q.err)+")")
			continue
		}
		var threads []string
		by := map[string][]app.RequestComment{}
		for _, c := range q.comments {
			if by[c.ThreadID] == nil {
				threads = append(threads, c.ThreadID)
			}
			by[c.ThreadID] = append(by[c.ThreadID], c)
		}
		for _, id := range threads {
			c, ok := work.Unanswered(by[id], func(c app.RequestComment) string { return c.Body },
				func(c app.RequestComment) bool { return byDesk(c.Author) || byDesk(c.AuthorAgentID) })
			if ok && !c.Resolved {
				questions = append(questions, question{q, c})
			}
		}
	}
	slices.SortStableFunc(questions, func(a, b question) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for i, q := range questions {
		line := "" // only counted
		if i < OpeningCap {
			line = "- " + oneLine(q.ref, nameMax) + r.tag(q.of.Slug) + " (review thread " + id8(q.ThreadID) + asked(r.who(ctx, q.of.ID, q.Author, q.AuthorAgentID), q.CreatedAt)
		}
		p.lines = append(p.lines, line)
	}
	return p.text()
}

// waits are the desk's own open waits: a new conversation does not know them.
func (r *openingReads) waits(ctx context.Context) string {
	p := part{title: "Your open waits", all: cmdWaits}
	list, err := r.s.D.Agents().DeskWaits(ctx, r.home.Slug)
	p.unread = r.unread("the desk's waits", err)
	for _, w := range list {
		until := "without an end"
		if w.ExpiresAt != nil {
			until = "until " + events.Instant(w.ExpiresAt.Truncate(time.Second))
		}
		p.lines = append(p.lines, "- "+cmp.Or(quoted(w.Label, titleMax), "a wait without a label")+" (waits on "+waitsOn(w)+", "+until+")")
	}
	return p.text()
}

func waitsOn(w workspaces.DeskWait) string {
	on := "a timer"
	switch {
	case w.Subject != "":
		on = strings.ToLower(strings.ReplaceAll(oneLine(w.SubjectKind, nameMax), "_", " ")) + " " + oneLine(w.Subject, nameMax)
	case w.Event != "":
		on = "event " + oneLine(w.Event, nameMax)
	}
	if len(w.TargetStates) > 0 {
		on += " for " + oneLine(strings.Join(w.TargetStates, " or "), nameMax)
	}
	return strings.TrimSpace(on)
}

func (r *openingReads) blocked(ctx context.Context) string {
	p := part{title: "Blocked items", all: cmdWork}
	list, err := r.work().BlockedWork(ctx)
	p.unread = r.unread("the blocked items", err)
	for _, b := range list {
		p.lines = append(p.lines, "- "+b.QualifiedID+r.itemTag(b)+" ("+quoted(b.Title, itemTitleMax)+"): "+cmp.Or(quoted(b.Reason, detailMax), "no reason given"))
	}
	return p.text()
}

func (r *openingReads) issues(ctx context.Context) string {
	p := part{title: "Open issues you filed", all: cmdIssues}
	list, err := r.work().IssuesOfDesk(ctx)
	p.unread = r.unread("the desk's issues", err)
	for _, i := range list {
		p.lines = append(p.lines, "- "+i.QualifiedID+r.itemTag(i)+" ("+quoted(i.Title, itemTitleMax)+"; since "+events.Instant(i.At.Truncate(time.Second))+")")
	}
	return p.text()
}

// count is a section that only counts, with names of what it counts.
func count(title, command string, n int, names []string, err error) string {
	if err != nil || n == 0 {
		return part{title: title, all: command, unread: err}.text()
	}
	out := title + ": " + strconv.Itoa(n)
	if len(names) > 0 {
		shown := make([]string, min(len(names), OpeningCap))
		for i := range shown {
			shown[i] = oneLine(names[i], nameMax)
		}
		out += " (" + strings.Join(shown, ", ")
		if more := len(names) - len(shown); more > 0 {
			out += fmt.Sprintf(" and %d more", more)
		}
		out += ")"
	}
	return out + ". List them with: " + command
}

// agents counts who could be stuck. The project agents, as the desk, are idle
// by nature.
func (r *openingReads) agents(ctx context.Context) string {
	list, err := r.s.D.Agents().LiveAgents(ctx, "")
	n := 0
	for _, a := range list {
		if a.Active() && a.RunState == "RUNNING" && a.Kind != "PROJECT" && a.WaitingSince != nil && r.now.Sub(*a.WaitingSince) >= quietFor {
			n++
		}
	}
	return count("Agents without a turn for "+strconv.Itoa(int(quietFor/time.Minute))+" minutes or more", cmdAgents, n, nil, r.unread("the agents", err))
}

// unheld counts the items without a holder. Those that others work on have a
// line of their own, which names every one: no command shows them.
func (r *openingReads) unheld(ctx context.Context) string {
	const title = "Items in work without a holder"
	found, err := r.work().WithoutHolder(ctx)
	out := count(title, cmdUnheld, len(found.Nobody), found.Nobody, r.unread("the items without a holder", err))
	if n := len(found.Others); n > 0 {
		out += "\n" + title + " that others work on, on an external/ branch: " + strconv.Itoa(n) + " (" + strings.Join(found.Others, ", ") +
			"). Do not dispatch them and ask nobody to resume them."
	}
	return out
}

func (r *openingReads) targets(ctx context.Context) string {
	list, err := r.s.D.TargetsOf().Targets(ctx)
	var names []string
	for _, t := range list {
		if t.Maintenance.Active {
			names = append(names, t.Name)
		}
	}
	return count("Targets in maintenance", cmdTargets, len(names), names, r.unread("the targets", err))
}

// slots is the Slots line of the other messages; "" while delivery is off.
func (r *openingReads) slots(ctx context.Context) string {
	out, err := r.s.slotsOf(ctx, r.home, r.now)
	if r.unread("the slots", err) != nil {
		return part{title: "Slots", all: cmdCapacity, unread: err}.text()
	}
	return out
}
