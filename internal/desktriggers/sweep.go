package desktriggers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The window states (Java DeskTriggerWindowState).
const (
	Open        = "OPEN"
	Owed        = "OWED"
	Sent        = "SENT"
	Queued      = "QUEUED"
	Delivered   = "DELIVERED"
	Undelivered = "UNDELIVERED"
	Failed      = "FAILED"
	Redundant   = "REDUNDANT"
)

// resolved is the dropped_reason of a line that no longer holds.
const resolved = "resolved"

// toldByWait is the dropped_reason of a line whose event a wait of the desk
// matched, as a message before this line told it.
const toldByWait = "wait"

// OutcomeKind is what became of a prompt.
type OutcomeKind int

// The outcomes of a prompt (Java FrontDeskPrompter.Outcome).
const (
	// PromptDelivered: handed to the desk session at once.
	PromptDelivered OutcomeKind = iota
	// PromptQueued: taken behind a running turn.
	PromptQueued
	// PromptRefused: not taken for now; Status says what a door would answer.
	PromptRefused
	// PromptUnreachable: the daemon could not be asked.
	PromptUnreachable
	// PromptInvalid: the daemon called the prompt malformed (400).
	PromptInvalid
	// PromptUnread: the daemon answered 2xx and the rest could not be read, so
	// the desk may have the prompt.
	PromptUnread
)

// Outcome is what became of a prompt.
type Outcome struct {
	Kind      OutcomeKind
	CommandID *string
	Position  *int32
	Status    int32
	Detail    string
}

// ReadingKind is what the desk's transcript said of a typed turn.
type ReadingKind int

// The readings of a turn (Java FrontDeskPrompter.TurnReading).
const (
	// TurnAnswered: the daemon answered.
	TurnAnswered ReadingKind = iota
	// TurnTooOld: the daemon predates the route.
	TurnTooOld
	// TurnUnknown: no answer worth acting on.
	TurnUnknown
)

// Reading is what the desk's transcript says of a typed turn.
type Reading struct {
	Kind ReadingKind
	// TakenAt is when the transcript shows the turn; nil if it does not.
	TakenAt *time.Time
	// Queued: a turn carrying it still waits, either untyped in the daemon's
	// inbox queue or typed and held in Claude Code's own input queue behind a
	// running turn.
	Queued bool
	// IdleSince is when the desk's transcript shows its last turn ended; nil
	// while a turn runs or from an older daemon.
	IdleSince *time.Time
	// LastPromptAt is the kept command's latest user turn.
	LastPromptAt *time.Time
	// KeptCommandID is the desk's command now; "" for none.
	KeptCommandID string
	Detail        string
}

// Rest is whether the desk could begin a turn now.
type Rest struct {
	// Idle: it is up, runs no turn and has heard all it was told. A desk that
	// is stopped, starting or cannot be asked is not idle.
	Idle bool
	// Since is when its last turn ended; nil when that is not known, as of a
	// session that was only just started.
	Since *time.Time
}

// Prompter types into a project's desk (Java FrontDeskPrompter). No method
// fails.
type Prompter interface {
	// Rest asks whether the desk is idle.
	Rest(ctx context.Context, projectID string) Rest
	// Prompt hands the desk text.
	Prompt(ctx context.Context, projectID, text string) Outcome
	// Turn asks whether a turn carrying marker reached commandID's
	// transcript, the kept command's when commandID is nil.
	Turn(ctx context.Context, projectID, marker string, commandID *string) Reading
	// Submit sends one lone Enter; "" when it was written, else why not.
	Submit(ctx context.Context, projectID string) string
}

// Issues files and resolves the issue of a window that never reached the
// desk (Java DeskTriggerIssues), as the platform service qits-projects.
type Issues interface {
	OpenIssue(ctx context.Context, projectID, title, description string) (string, error)
	IssueOpen(ctx context.Context, qualifiedID string) (bool, error)
	ResolveIssue(ctx context.Context, qualifiedID, reason string) error
}

// Keep makes a pass whenever Wake asks for one, until ctx ends. The pass every
// interval is the floor under a signal that was lost. A nil Service runs
// nothing.
func (s *Service) Keep(ctx context.Context, interval time.Duration) {
	if s == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultSweepInterval
	}
	s.D.Log.Info("the desk trigger sweep runs: this service owns the desks", "interval", interval)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		var due <-chan time.Time
		if left := s.Pass(ctx); left > 0 {
			due = time.After(left)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-due:
		case <-t.C:
		}
	}
}

// Pass confirms the typed windows, closes the open window of each desk that
// is ready for a message, and delivers the oldest owed window of each
// project. One window's failure is logged and the rest go on. It answers in how
// long a line it left to gather is due, 0 for none.
func (s *Service) Pass(ctx context.Context) time.Duration {
	if s.Prompter == nil {
		return 0
	}
	now := s.D.Clock()
	q := s.q()
	entered := map[string]string{}
	unconfirmed, err := q.ListUnconfirmedDeskTriggerWindowIDs(ctx)
	s.warn(err, "the desk trigger sweep could not list the typed windows")
	for _, id := range unconfirmed {
		s.warn(s.confirm(ctx, id, now, entered), "a desk trigger window could not be confirmed", "window", id)
	}
	open, err := q.ListOpenDeskTriggerWindows(ctx)
	s.warn(err, "the desk trigger sweep could not list the open windows")
	var due time.Duration
	for _, w := range open {
		left, err := s.close(ctx, w.ID, w.ProjectID, now)
		s.warn(err, "a desk trigger window could not be closed", "window", w.ID)
		if left > 0 && (due == 0 || left < due) {
			due = left
		}
	}
	owed, err := q.ListOwedDeskTriggerWindows(ctx)
	s.warn(err, "the desk trigger sweep could not list the owed windows")
	seen := map[string]bool{}
	for _, w := range owed {
		if !seen[w.ProjectID] {
			seen[w.ProjectID] = true
			s.warn(s.deliver(ctx, w.ID, w.ProjectID, now), "a desk trigger window could not be delivered", "window", w.ID)
		}
	}
	return due
}

// ready: the desk is idle, and not only because it has not yet reported the
// turn of the message it took last. That turn is over when one ended after the
// message was taken; where none shows, it had ConfirmWithin to show.
func (s *Service) ready(ctx context.Context, projectID string, now time.Time) (bool, error) {
	rest := s.Prompter.Rest(ctx, projectID)
	if !rest.Idle {
		return false, nil
	}
	last, err := s.q().LastDeskTriggerTaken(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	taken := *last.AcceptedAt
	if last.ConfirmedAt != nil && last.ConfirmedAt.After(taken) {
		taken = *last.ConfirmedAt // held for a while, behind a person's half-typed prompt
	}
	return rest.Since != nil && rest.Since.After(taken) || !now.Before(taken.Add(s.ConfirmWithin)), nil
}

// awaited are the sources whose events the desk's own waits are on: an item
// that moves, a request that fails, a target that goes or comes. Everything
// else, as a comment, never stays back.
var awaited = []string{workVerified{}.ID(), issueAnswered{}.ID(), requestFailed{}.ID(), (*targetConnectivity)(nil).ID()}

// afterRead is the least a line stays back once it is admitted. After an
// outage its event is old, and the wait's stands right behind it in the log.
const afterRead = 3 * time.Second

// gathering is what of a window stays back for a wait of the desk.
type gathering struct {
	lines []string
	// all: the window holds nothing else.
	all bool
	// since is when the first of the lines was admitted; left is in how long the
	// next of them is due.
	since time.Time
	left  time.Duration
}

// gather finds the lines whose event a wait of the desk may yet match: they
// stay back until Gather after that event, or until the wait's line is there,
// with which they go in one message (qits-5096).
func (s *Service) gather(ctx context.Context, q *store.Queries, id string, now time.Time) (gathering, error) {
	var g gathering
	lines, err := q.ListUnmatchedDeskTriggerLines(ctx, store.ListUnmatchedDeskTriggerLinesParams{WindowID: id, Sources: awaited})
	if err != nil {
		return g, err
	}
	for _, l := range lines {
		due := l.AdmittedAt.Add(min(afterRead, s.Gather))
		if byEvent := l.OccurredAt.Add(s.Gather); byEvent.After(due) {
			due = byEvent
		}
		if last := l.AdmittedAt.Add(s.Gather); due.After(last) {
			due = last // an event from the future
		}
		left := due.Sub(now)
		if left <= 0 {
			continue
		}
		g.lines = append(g.lines, l.ID)
		if g.since.IsZero() || l.AdmittedAt.Before(g.since) {
			g.since = l.AdmittedAt
		}
		if g.left == 0 || left < g.left {
			g.left = left
		}
	}
	if len(g.lines) > 0 {
		live, err := q.ListLiveDeskTriggerLines(ctx, id)
		if err != nil {
			return g, err
		}
		g.all = len(live) <= len(g.lines)
	}
	return g, nil
}

// close closes the OPEN window of a desk that is ready for it: from here on
// further triggers open the next one, which waits until this one is taken.
// Lines that still gather move on to that next one; it answers in how long the
// first of them is due.
func (s *Service) close(ctx context.Context, id, projectID string, now time.Time) (time.Duration, error) {
	g, err := s.gather(ctx, s.q(), id, now)
	if err != nil || g.all {
		return g.left, err
	}
	if ready, err := s.ready(ctx, projectID, now); err != nil || !ready {
		return g.left, err
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		// No line is admitted while the window is locked.
		open, err := q.LockOpenDeskTriggerWindow(ctx, projectID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && open != id {
			return nil
		}
		if err != nil {
			return err
		}
		if g, err = s.gather(ctx, q, id, now); err != nil || g.all {
			return err
		}
		n, err := q.CloseDeskTriggerWindow(ctx, store.CloseDeskTriggerWindowParams{ID: id, At: &now})
		if err != nil || n == 0 {
			return err
		}
		s.D.Log.Info("a desk trigger window closed; owed to the desk", "window", id, "project", projectID, "gathering", len(g.lines))
		if len(g.lines) == 0 {
			return nil
		}
		next := ids.New().String()
		n, err = q.OpenDeskTriggerWindow(ctx, store.OpenDeskTriggerWindowParams{ID: next, ProjectID: projectID, OpenedAt: g.since})
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("another window opened while this one closed")
		}
		return q.MoveDeskTriggerLines(ctx, store.MoveDeskTriggerLinesParams{WindowID: next, Ids: g.lines})
	})
	return g.left, err
}

func (s *Service) warn(err error, msg string, args ...any) {
	if err != nil {
		s.D.Log.Warn(msg+"; tried again next pass", append(args, "error", err)...)
	}
}

// locked runs fn on the window under its row lock, then saves it when fn
// answers true. A window that is gone runs nothing.
func (s *Service) locked(ctx context.Context, id string, fn func(q *store.Queries, w *store.DeskTriggerWindow) (bool, error)) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		w, err := q.LockDeskTriggerWindow(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		changed, err := fn(q, &w)
		if err != nil || !changed {
			return err
		}
		return save(ctx, q, w)
	})
}

func save(ctx context.Context, q *store.Queries, w store.DeskTriggerWindow) error {
	return q.SaveDeskTriggerWindow(ctx, store.SaveDeskTriggerWindowParams{ID: w.ID, State: w.State, Message: w.Message,
		ClosedAt: w.ClosedAt, Attempts: w.Attempts, LastAttemptAt: w.LastAttemptAt, LastStatus: w.LastStatus,
		LastDetail: w.LastDetail, AcceptedAt: w.AcceptedAt, CommandID: w.CommandID, QueuePosition: w.QueuePosition,
		SentAt: w.SentAt, NudgedAt: w.NudgedAt, ConfirmedAt: w.ConfirmedAt, Issue: w.Issue,
		IssueResolvedAt: w.IssueResolvedAt, QueueSeenAt: w.QueueSeenAt})
}

// recheck drops the live lines of an OWED window that no longer hold (Java DeskTriggerSweep.recheck): the checks run outside any
// transaction, the stamps under the window's lock.
func (s *Service) recheck(ctx context.Context, id string, now time.Time) error {
	w, err := s.q().GetDeskTriggerWindow(ctx, id)
	if err != nil {
		return err
	}
	live, err := s.q().ListLiveDeskTriggerLines(ctx, id)
	if err != nil {
		return err
	}
	// A source reads what its lines name in their own project.
	type about struct{ source, project string }
	groups := map[about][]store.DeskTriggerEvent{}
	for _, l := range live {
		key := about{l.Source, projectOf(l, w)}
		groups[key] = append(groups[key], l)
	}
	dropped := map[string]bool{}
	for key, lines := range groups {
		src := s.source(key.source)
		if src == nil {
			continue
		}
		for lineID, gone := range src.Resolved(ctx, key.project, lines) {
			if gone {
				dropped[lineID] = true
			}
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	return s.locked(ctx, id, func(q *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.State != Owed {
			return false, nil
		}
		reason := resolved
		n := 0
		for lineID := range dropped {
			hit, err := q.DropDeskTriggerLine(ctx, store.DropDeskTriggerLineParams{ID: lineID, DroppedAt: &now, DroppedReason: &reason})
			if err != nil {
				return false, err
			}
			n += int(hit)
		}
		s.D.Log.Info("a desk trigger window dropped lines that no longer hold", "window", id, "project", w.ProjectID, "lines", n)
		return false, nil
	})
}

// projectOf is the project the line is about: its own, else its window's.
func projectOf(l store.DeskTriggerEvent, w store.DeskTriggerWindow) string {
	if l.ProjectID != nil {
		return *l.ProjectID
	}
	return w.ProjectID
}

// render is the window's message from its live lines (Java
// DeskTriggerSweep.render); "" when no live line of a known source is
// left, which the Slots section alone does not change. A line about another
// project than the desk's own names it after its item: the desk passes it as
// --project.
func (s *Service) render(ctx context.Context, q *store.Queries, w store.DeskTriggerWindow, slots string) (string, int, error) {
	live, err := q.ListLiveDeskTriggerLines(ctx, w.ID)
	if err != nil {
		return "", 0, err
	}
	grouped := map[string][]store.DeskTriggerEvent{}
	n := 0
	for _, l := range live {
		if s.source(l.Source) == nil {
			s.D.Log.Warn("a desk trigger window holds a line of a source this service does not have; left out",
				"window", w.ID, "source", l.Source)
			continue
		}
		if about := projectOf(l, w); about != w.ProjectID {
			l.ItemRef += " [project " + resolve.SlugOrID(ctx, q, about) + "]"
		}
		grouped[l.Source] = append(grouped[l.Source], l)
		n++
	}
	if n == 0 {
		return "", 0, nil
	}
	slug := w.ProjectID
	if p, err := q.GetProject(ctx, w.ProjectID); err == nil && p.Slug != "" {
		slug = p.Slug
	}
	return s.message(slug, guide.RenderHash(ctx, s.D, "desk"), w, grouped, slots), n, nil
}

// message is a window's message (Java DeskTriggerMessage.render): the
// preamble, then each source's section in order, then the Slots section.
// A window holding only what the desk asked for opens without the
// delivery desk's preamble and goes without the Slots section.
func (s *Service) message(slug, hash string, w store.DeskTriggerWindow, grouped map[string][]store.DeskTriggerEvent, slots string) string {
	waitsOnly := true
	for id := range grouped {
		if !s.source(id).RequestedByDesk() {
			waitsOnly = false
		}
	}
	var b strings.Builder
	if waitsOnly {
		b.WriteString("A wait you declared has closed. " + guide.Pointer(hash))
	} else {
		b.WriteString("You are the delivery desk of project " + slug + ". " + guide.Pointer(hash) + " Then act on what happened below.")
	}
	b.WriteString(" (" + Marker(w.ID) + ", since " + events.Instant(w.OpenedAt.Truncate(time.Second)) + ")")
	for _, src := range s.Sources {
		if l := grouped[src.ID()]; len(l) > 0 {
			b.WriteString("\n\n" + src.Render(slug, l))
		}
	}
	if !waitsOnly && strings.TrimSpace(slots) != "" {
		b.WriteString("\n\n" + slots)
	}
	return b.String()
}

// isoDuration writes d as Java's Duration.toString does: PT4H, PT1M30S.
func isoDuration(d time.Duration) string {
	out := "PT"
	if h := d / time.Hour; h > 0 {
		out += fmt.Sprintf("%dH", h)
	}
	if m := d % time.Hour / time.Minute; m > 0 {
		out += fmt.Sprintf("%dM", m)
	}
	if sec := d % time.Minute; sec > 0 || out == "PT" {
		out += strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", sec.Seconds()), "0"), ".") + "S"
	}
	return out
}

// held looks for an OWED window in the desk's transcript when its last prompt
// was answered 2xx but unread, and answers whether it must not be typed now.
// Such a window is known by its accepted_at, which survives a restart; no
// other OWED window has one. It is typed again only once the transcript had
// ConfirmWithin to show it, and also when the desk cannot say: a lost trigger
// is worse than a doubled one.
func (s *Service) held(ctx context.Context, id string, now time.Time) (bool, error) {
	w, err := s.q().GetDeskTriggerWindow(ctx, id)
	if err != nil || w.State != Owed || w.AcceptedAt == nil {
		return false, err
	}
	r := s.Prompter.Turn(ctx, w.ProjectID, Marker(id), nil)
	hold := false
	err = s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.State != Owed || w.AcceptedAt == nil {
			return false, nil
		}
		if r.Kind == TurnAnswered && (r.TakenAt != nil || r.Queued) {
			hold = true
			w.State, w.LastDetail = Queued, nil
			if r.KeptCommandID != "" {
				w.CommandID = &r.KeptCommandID
			}
			s.read(w, now, r) // an issue it asks for is filed by the next pass
			return true, nil
		}
		hold = r.Kind != TurnTooOld && now.Before(w.AcceptedAt.Add(s.ConfirmWithin))
		if !hold {
			s.D.Log.Info("the desk does not show a desk trigger window it may have taken; typed again", "window", w.ID,
				"project", w.ProjectID, "detail", r.Detail)
		}
		return false, nil
	})
	return hold, err
}

// deliver types an OWED window into the desk (Java DeskTriggerSweep.deliver):
// looked for first when the desk may have it, held while the desk is not ready,
// re-checked and rendered, and typed under the window's lock, so no other
// process types it too.
func (s *Service) deliver(ctx context.Context, id, projectID string, now time.Time) error {
	if hold, err := s.held(ctx, id, now); err != nil || hold {
		return err
	}
	if ready, err := s.ready(ctx, projectID, now); err != nil || !ready {
		return err
	}
	if err := s.recheck(ctx, id, now); err != nil {
		return err
	}
	slots := s.slots(ctx, id, now)
	var out *Outcome
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := q.LimitDeskTriggerClaim(ctx); err != nil {
			return err
		}
		untried := now.Add(-time.Minute)
		w, err := q.ClaimOwedDeskTriggerWindow(ctx, store.ClaimOwedDeskTriggerWindowParams{ID: id, UntriedSince: &untried})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		m, n, err := s.render(ctx, q, w, slots)
		if err != nil {
			return err
		}
		if n == 0 {
			w.State = Redundant
			s.D.Log.Info("a desk trigger window has no line still holding; redundant", "window", w.ID, "project", w.ProjectID)
			return save(ctx, q, w)
		}
		w.Message = &m
		o := s.Prompter.Prompt(ctx, projectID, m)
		out = &o
		s.record(&w, s.D.Clock(), o)
		return save(ctx, q, w)
	})
	if err != nil && out != nil {
		// The transaction's connection went while the desk answered: not kept,
		// the answer would have it typed again.
		err = s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
			if w.State != Owed {
				return false, nil
			}
			s.record(w, s.D.Clock(), *out)
			return true, nil
		})
	}
	if err != nil || out == nil {
		return err
	}
	if out.Kind == PromptDelivered || out.Kind == PromptQueued {
		return s.confirm(ctx, id, now, map[string]string{})
	}
	return nil
}

// record writes on the locked OWED window what became of its prompt. One the
// desk did not take stays owed, until the desk has refused it past GiveUp.
func (s *Service) record(w *store.DeskTriggerWindow, now time.Time, out Outcome) {
	w.Attempts++
	w.LastAttemptAt = &now
	ok := int32(200)
	status := out.Status
	detail := out.Detail
	switch out.Kind {
	case PromptDelivered:
		w.State, w.LastStatus, w.LastDetail, w.AcceptedAt, w.SentAt, w.CommandID = Sent, &ok, nil, &now, &now, out.CommandID
	case PromptQueued:
		w.State, w.LastStatus, w.LastDetail, w.AcceptedAt, w.CommandID, w.QueuePosition = Queued, &ok, nil, &now, out.CommandID, out.Position
	case PromptInvalid:
		status = 400
		w.State, w.LastStatus, w.LastDetail = Failed, &status, &detail
	case PromptUnread:
		w.LastStatus, w.LastDetail, w.AcceptedAt = &status, &detail, &now
	case PromptUnreachable:
		status = 503
		fallthrough
	default:
		w.LastStatus, w.LastDetail = &status, &detail
	}
	switch {
	case w.State == Owed && w.ClosedAt != nil && w.ClosedAt.Add(s.GiveUp).Before(now):
		detail = "Owed for longer than " + isoDuration(s.GiveUp) + " (QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP); given up. Last: " + detail
		w.State = Failed
		s.D.Log.Warn("a desk trigger window was owed too long; given up", "window", w.ID, "project", w.ProjectID,
			"attempts", w.Attempts)
	case w.State == Owed:
		s.D.Log.Info("a desk trigger window was not taken; tried again next pass", "window", w.ID, "project", w.ProjectID,
			"attempt", w.Attempts, "status", status, "detail", detail)
	case w.State == Failed:
		s.D.Log.Warn("a desk trigger window was refused as malformed; not retried", "window", w.ID, "project", w.ProjectID,
			"detail", detail)
	default:
		s.D.Log.Info("a desk trigger window was typed or queued; waiting for its turn", "window", w.ID, "project", w.ProjectID,
			"state", w.State, "command", text(w.CommandID))
	}
}

// Marker is the text every window's message carries and the desk's
// transcript is searched for.
func Marker(windowID string) string { return "desk trigger " + windowID }

// follow is what the sweep does once a reading is recorded.
type follow int

const (
	nothing follow = iota
	nudge
	file
	settle
)

// waitingInQueue is the detail of a typed window whose prompt still waits.
const waitingInQueue = "Typed; waiting in the desk's input queue behind a running turn."

func awaits(w store.DeskTriggerWindow) bool {
	return w.State == Sent || w.State == Queued || (w.State == Undelivered && w.IssueResolvedAt == nil)
}

// confirm asks the desk's daemon whether the window's turn landed (Java
// DeskTriggerSweep.confirm), records the reading, then sends the one lone
// Enter, files the issue or resolves it. entered holds, per project, the
// window whose Enter this pass already sent.
func (s *Service) confirm(ctx context.Context, id string, now time.Time, entered map[string]string) error {
	w, err := s.q().GetDeskTriggerWindow(ctx, id)
	if err != nil {
		return err
	}
	if !awaits(w) {
		return nil
	}
	if w.State == Undelivered && w.Issue != nil && !s.issueOpen(ctx, *w.Issue) {
		return s.issueSettled(ctx, id, now, "closed by somebody")
	}
	reading := s.Prompter.Turn(ctx, w.ProjectID, Marker(id), w.CommandID)
	next, reason := nothing, ""
	err = s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if !awaits(*w) {
			return false, nil
		}
		var save bool
		next, reason, save = s.read(w, now, reading)
		return save, nil
	})
	if err != nil {
		return err
	}
	switch next {
	case nudge:
		if pressedFor, ok := entered[w.ProjectID]; ok {
			return s.nudged(ctx, id, now, "", pressedFor)
		}
		refused := s.Prompter.Submit(ctx, w.ProjectID)
		entered[w.ProjectID] = id
		return s.nudged(ctx, id, now, refused, "")
	case file:
		return s.file(ctx, id)
	case settle:
		return s.resolve(ctx, id, now, reason)
	}
	return nil
}

// read applies one reading to the locked window; it answers what follows,
// a resolve's reason, and whether the window changed.
func (s *Service) read(w *store.DeskTriggerWindow, now time.Time, r Reading) (follow, string, bool) {
	switch r.Kind {
	case TurnUnknown:
		s.D.Log.Debug("the desk's transcript could not be read; asked again next pass", "window", w.ID, "detail", r.Detail)
		return nothing, "", false
	case TurnTooOld:
		if w.State == Undelivered {
			return nothing, "", false
		}
		how := "Typed"
		if w.State == Queued {
			how = "Queued"
		}
		detail := how + "; not confirmed: the desk's daemon predates front-desk/turn (qits-2839) and cannot say whether the" +
			" turn was taken."
		w.State, w.LastDetail = Delivered, &detail
		s.D.Log.Info("a desk trigger window counted delivered unconfirmed: the daemon is too old", "window", w.ID)
		return nothing, "", true
	}
	if r.TakenAt != nil {
		was := w.State
		at := r.TakenAt.UTC().Truncate(time.Microsecond)
		w.State, w.ConfirmedAt, w.LastDetail = Delivered, &at, nil
		if w.SentAt == nil {
			w.SentAt = &now
		}
		s.D.Log.Info("a desk trigger window was delivered: the desk's transcript shows its turn", "window", w.ID, "at", at)
		if was == Undelivered && w.Issue != nil {
			return settle, "The turn landed at " + events.Instant(at) + ".", true
		}
		return nothing, "", true
	}
	sent := w.SentAt
	if sent == nil {
		sent = w.AcceptedAt
	}
	// held: the desk daemon reports the prompt as not yet typed or taken.
	held := r.Queued && r.TakenAt == nil
	idle := held && r.IdleSince != nil && !now.Before(r.IdleSince.Add(s.IdleWithin))
	switch w.State {
	case Queued:
		if r.Queued {
			// The desk may have been idle for long when it was given the prompt.
			if idle && sent != nil && !now.Before(sent.Add(s.IdleWithin)) {
				seen := w.QueueSeenAt == nil
				if seen {
					w.QueueSeenAt = &now
				}
				detail := "Held in the desk daemon's queue since " + instantOrNull(w.AcceptedAt) + " while the desk was idle since " +
					events.Instant(*r.IdleSince) + "; never typed."
				w.State, w.LastDetail = Undelivered, &detail
				s.D.Log.Warn("a desk trigger window is undelivered: the daemon holds it while the desk is idle", "window", w.ID,
					"project", w.ProjectID)
				return file, "", true
			}
			if w.QueueSeenAt == nil {
				w.QueueSeenAt = &now
				return nothing, "", true
			}
			return nothing, "", false
		}
		if w.QueueSeenAt != nil {
			w.State, w.SentAt = Sent, &now
			s.D.Log.Info("a desk trigger window left the desk's queue; waiting for its turn", "window", w.ID)
			return nothing, "", true
		}
		accepted := now
		if w.AcceptedAt != nil {
			accepted = *w.AcceptedAt
		}
		if now.Before(accepted.Add(s.ConfirmWithin)) {
			return nothing, "", false
		}
		detail := "Queued at " + instantOrNull(w.AcceptedAt) + ", but the desk's daemon no longer holds it and its transcript" +
			" does not show it; owed again, to be typed afresh."
		w.State, w.LastDetail, w.AcceptedAt, w.CommandID, w.QueuePosition = Owed, &detail, nil, nil, nil
		s.D.Log.Info("a queued desk trigger window was lost by the daemon; owed again", "window", w.ID)
		return nothing, "", true
	case Sent:
		if sent == nil {
			w.SentAt = &now
			return nothing, "", true
		}
		if r.Queued && !idle {
			// Claude Code holds the typed prompt in its own input queue until
			// the running turn takes it: waiting, not lost. No nudge, no
			// UNDELIVERED; a later reading with TakenAt confirms it.
			if w.LastDetail != nil && *w.LastDetail == waitingInQueue {
				return nothing, "", false
			}
			detail := waitingInQueue
			w.LastDetail = &detail
			return nothing, "", true
		}
		if w.NudgedAt == nil {
			if now.Before(sent.Add(s.ConfirmWithin)) {
				return nothing, "", false
			}
			return nudge, "", false
		}
		if now.Before(w.NudgedAt.Add(s.ConfirmWithin)) {
			return nothing, "", false
		}
		detail := "Typed at " + events.Instant(*sent) + " and given a lone Enter at " + events.Instant(*w.NudgedAt) +
			", but no turn carrying it reached the desk's transcript."
		w.State, w.LastDetail = Undelivered, &detail
		s.D.Log.Warn("a desk trigger window is undelivered: no turn carrying it reached the desk's transcript", "window", w.ID,
			"project", w.ProjectID)
		return file, "", true
	}
	// UNDELIVERED.
	if w.Issue == nil {
		return file, "", false
	}
	if r.LastPromptAt != nil && sent != nil && r.LastPromptAt.After(*sent) {
		return settle, "A later turn landed at " + events.Instant(*r.LastPromptAt) + ".", false
	}
	if r.KeptCommandID != "" && w.CommandID != nil && r.KeptCommandID != *w.CommandID {
		return settle, "The desk session it was typed into was replaced by " + r.KeptCommandID + ".", false
	}
	return nothing, "", false
}

func instantOrNull(t *time.Time) string {
	if t == nil {
		return "null"
	}
	return events.Instant(*t)
}

// nudged records the lone Enter: sent here, refused, or covered by the one
// pressedFor's window sent this pass.
func (s *Service) nudged(ctx context.Context, id string, now time.Time, refused, pressedFor string) error {
	return s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.State != Sent || w.NudgedAt != nil {
			return false, nil
		}
		detail := "Not taken within the bound; a lone Enter was sent."
		switch {
		case pressedFor != "":
			detail = "Not taken within the bound; covered by the lone Enter sent this pass for window " + pressedFor + "."
		case refused != "":
			detail = "Not taken within the bound; the lone Enter could not be sent: " + refused
		}
		w.NudgedAt, w.LastDetail = &now, &detail
		s.D.Log.Info("a desk trigger window was not taken in time", "window", w.ID, "project", w.ProjectID, "detail", detail)
		return true, nil
	})
}

// descriptionLimit is an issue's longest description
// (Archetypes.ISSUE_DESCRIPTION_LIMIT).
const descriptionLimit = 280

func clip(text string) string {
	r := []rune(text)
	if len(r) <= descriptionLimit {
		return text
	}
	return string(r[:descriptionLimit-1]) + "…"
}

// IssueTitle and IssueDescription are the issue of an undelivered window.
func IssueTitle(slug, windowID string) string {
	return "Desk trigger " + id8(windowID) + " typed into the " + slug + " desk but never taken"
}

// IssueDescription is the issue's description, clipped to its limit.
func IssueDescription(slug, windowID string, sentAt *time.Time) string {
	at := "?"
	if sentAt != nil {
		at = events.Instant(sentAt.Truncate(time.Second))
	}
	return clip("Desk trigger " + windowID + " was typed at " + at + "; even after a lone Enter no turn carrying it reached" +
		" the transcript. Later windows wait until a turn lands. `qits projects desk triggers --project " + slug + "`")
}

// file files the issue of an undelivered window, or shares the open one
// another window of the project holds.
func (s *Service) file(ctx context.Context, id string) error {
	if s.Issues == nil {
		return nil
	}
	var projectID, slug string
	var sentAt *time.Time
	err := s.locked(ctx, id, func(q *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.State != Undelivered || w.Issue != nil {
			return false, nil
		}
		sibling, err := q.FindOpenDeskTriggerIssue(ctx, store.FindOpenDeskTriggerIssueParams{ProjectID: w.ProjectID, ID: w.ID})
		if err == nil {
			w.Issue = sibling.Issue
			s.D.Log.Info("an undelivered desk trigger window shares the open issue of another", "window", w.ID,
				"issue", text(sibling.Issue))
			return true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		projectID, slug = w.ProjectID, w.ProjectID
		if p, err := q.GetProject(ctx, w.ProjectID); err == nil && p.Slug != "" {
			slug = p.Slug
		}
		sentAt = w.SentAt
		if sentAt == nil {
			sentAt = w.AcceptedAt
		}
		return false, nil
	})
	if err != nil || projectID == "" {
		return err
	}
	issue, err := s.Issues.OpenIssue(ctx, projectID, IssueTitle(slug, id), IssueDescription(slug, id, sentAt))
	if err != nil {
		return fmt.Errorf("could not file the issue of an undelivered desk trigger window: %w", err)
	}
	s.D.Log.Warn("a desk trigger window is undelivered; filed an issue", "window", id, "issue", issue)
	return s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.Issue != nil {
			return false, nil
		}
		w.Issue = &issue
		return true, nil
	})
}

// resolve resolves the window's issue and records it settled.
func (s *Service) resolve(ctx context.Context, id string, now time.Time, reason string) error {
	w, err := s.q().GetDeskTriggerWindow(ctx, id)
	if err != nil || w.IssueResolvedAt != nil || w.Issue == nil || s.Issues == nil {
		return err
	}
	if s.issueOpen(ctx, *w.Issue) {
		if err := s.Issues.ResolveIssue(ctx, *w.Issue, reason); err != nil {
			return fmt.Errorf("could not resolve issue %s: %w", *w.Issue, err)
		}
	}
	return s.issueSettled(ctx, id, now, reason)
}

// issueOpen reads whether the issue is open; one that cannot be read is
// treated as open, so nothing is settled on a guess.
func (s *Service) issueOpen(ctx context.Context, issue string) bool {
	if s.Issues == nil {
		return true
	}
	open, err := s.Issues.IssueOpen(ctx, issue)
	if err != nil {
		s.D.Log.Debug("could not read a desk trigger issue; treated as open", "issue", issue, "error", err)
		return true
	}
	return open
}

func (s *Service) issueSettled(ctx context.Context, id string, now time.Time, reason string) error {
	return s.locked(ctx, id, func(_ *store.Queries, w *store.DeskTriggerWindow) (bool, error) {
		if w.IssueResolvedAt != nil {
			return false, nil
		}
		w.IssueResolvedAt = &now
		s.D.Log.Info("the issue of a desk trigger window is resolved", "window", w.ID, "issue", text(w.Issue), "reason", reason)
		return true, nil
	})
}
