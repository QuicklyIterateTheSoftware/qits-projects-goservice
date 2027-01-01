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
	"qits.wohlben.eu/qits-projects-goservice/internal/notify"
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
	// PromptTaken: qits-workspaces keeps it until the desk's session took it.
	PromptTaken OutcomeKind = iota
	// PromptRefused: not taken for now; Status says what a door would answer.
	PromptRefused
	// PromptUnreachable: the desk could not be told.
	PromptUnreachable
	// PromptInvalid: the prompt was called malformed (400).
	PromptInvalid
)

// Outcome is what became of a prompt.
type Outcome struct {
	Kind   OutcomeKind
	Status int32
	Detail string
}

// Reading is whether the desk's session took what it was told.
type Reading struct {
	// Unknown: the desk could not be asked; Detail says why.
	Unknown bool
	Detail  string
	// TakenAt is when it was seen to have taken everything; nil while
	// something is still unheard.
	TakenAt *time.Time
	// IdleSince is when the desk's last turn ended; nil while a turn runs or
	// its session is not up.
	IdleSince *time.Time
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

// Prompter types into the platform's desk (Java FrontDeskPrompter). No method
// fails.
type Prompter interface {
	// Rest asks whether the desk is idle.
	Rest(ctx context.Context, projectID string) Rest
	// Prompt hands the desk text.
	Prompt(ctx context.Context, projectID, text string) Outcome
	// Turn asks whether the desk took what it was told.
	Turn(ctx context.Context, projectID string) Reading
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
	unconfirmed, err := q.ListUnconfirmedDeskTriggerWindowIDs(ctx)
	s.warn(err, "the desk trigger sweep could not list the typed windows")
	for _, id := range unconfirmed {
		s.warn(s.confirm(ctx, id, now), "a desk trigger window could not be confirmed", "window", id)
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
var awaited = []string{workVerified{}.ID(), issueAnswered{}.ID(), requestFailed{}.ID(), (*nodeConnectivity)(nil).ID()}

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
		rest, err := flapping(ctx, q, l)
		if err != nil {
			return g, err
		}
		if rest.After(due) {
			due = rest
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

// flapping is until when a line stays back because its node comes and goes and the
// desk was told of that lately (nodes-144): the newest line then stands for all. Zero for any other line.
func flapping(ctx context.Context, q *store.Queries, l store.ListUnmatchedDeskTriggerLinesRow) (time.Time, error) {
	source := (*nodeConnectivity)(nil).ID()
	if l.Source != source || !strings.HasPrefix(text(l.Cause), connectionCause) {
		return time.Time{}, nil
	}
	n, err := q.CountDeskTriggerChangesOfItem(ctx, store.CountDeskTriggerChangesOfItemParams{Source: source, ItemID: l.ItemID, ItemRef: l.ItemRef,
		Cause: connectionCause, After: l.OccurredAt.Add(-flapsWithin), Before: l.OccurredAt})
	if err != nil || n < 2 {
		return time.Time{}, err
	}
	told, err := q.LastDeskTriggerCloseOfItem(ctx, store.LastDeskTriggerCloseOfItemParams{Source: source, ItemID: l.ItemID, ItemRef: l.ItemRef,
		Cause: connectionCause})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return told.Add(flapsWithin), err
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

// window is a window's row, as every query of whole windows selects it.
type window = store.DeskTriggerWindow

// locked runs fn on the window under its row lock, then saves it when fn
// answers true. A window that is gone runs nothing.
func (s *Service) locked(ctx context.Context, id string, fn func(q *store.Queries, w *window) (bool, error)) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		row, err := q.LockDeskTriggerWindow(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		w := row
		changed, err := fn(q, &w)
		if err != nil || !changed {
			return err
		}
		return save(ctx, q, w)
	})
}

func save(ctx context.Context, q *store.Queries, w window) error {
	return q.SaveDeskTriggerWindow(ctx, store.SaveDeskTriggerWindowParams{ID: w.ID, State: w.State, Message: w.Message,
		ClosedAt: w.ClosedAt, Attempts: w.Attempts, LastAttemptAt: w.LastAttemptAt, LastStatus: w.LastStatus,
		LastDetail: w.LastDetail, AcceptedAt: w.AcceptedAt, CommandID: w.CommandID, QueuePosition: w.QueuePosition,
		SentAt: w.SentAt, NudgedAt: w.NudgedAt, ConfirmedAt: w.ConfirmedAt, Issue: w.Issue,
		IssueResolvedAt: w.IssueResolvedAt})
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
	return s.locked(ctx, id, func(q *store.Queries, w *window) (bool, error) {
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
func projectOf(l store.DeskTriggerEvent, w window) string {
	if l.ProjectID != nil {
		return *l.ProjectID
	}
	return w.ProjectID
}

// render is the window's message from its live lines (Java
// DeskTriggerSweep.render); "" when no live line of a known source is
// left. A line about another
// project than the desk's own names it after its item: the desk passes it as
// --project.
func (s *Service) render(ctx context.Context, q *store.Queries, w window) (string, int, error) {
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
	return s.message(guide.RenderHash(ctx, s.D, "desk"), w, grouped), n, nil
}

// message is a window's message: its head, one line for each thing that
// happened, by source.
func (s *Service) message(hash string, w window, grouped map[string][]store.DeskTriggerEvent) string {
	out := []string{head(w.ID, hash)}
	for _, src := range s.Sources {
		if l := grouped[src.ID()]; len(l) > 0 {
			for _, happened := range src.Render(l) {
				out = append(out, "- "+happened)
			}
		}
	}
	return notify.WrapNotification(strings.Join(out, "\n"))
}

// head is the first line of a message to the desk.
func head(windowID, hash string) string {
	if mark := guide.Mark(hash); mark != "" {
		return Marker(windowID) + " · " + mark
	}
	return Marker(windowID)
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

// deliver types an OWED window into the desk (Java DeskTriggerSweep.deliver):
// held while the desk is not ready, re-checked and rendered, and typed under
// the window's lock, so no other process types it too. An opening message is
// composed right before, outside the transaction as it asks other services.
func (s *Service) deliver(ctx context.Context, id, projectID string, now time.Time) error {
	if ready, err := s.ready(ctx, projectID, now); err != nil || !ready {
		return err
	}
	if err := s.recheck(ctx, id, now); err != nil {
		return err
	}
	opening, isOpening, err := s.openingOf(ctx, id)
	if err != nil {
		return err
	}
	var out *Outcome
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.LimitDeskTriggerClaim(ctx); err != nil {
			return err
		}
		untried := now.Add(-time.Minute)
		row, err := q.ClaimOwedDeskTriggerWindow(ctx, store.ClaimOwedDeskTriggerWindowParams{ID: id, UntriedSince: &untried})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		w := row
		m, n := opening, 1
		if !isOpening {
			if m, n, err = s.render(ctx, q, w); err != nil {
				return err
			}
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
		err = s.locked(ctx, id, func(_ *store.Queries, w *window) (bool, error) {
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
	if out.Kind == PromptTaken {
		return s.confirm(ctx, id, now)
	}
	return nil
}

// record writes on the locked OWED window what became of its prompt. One the
// desk did not take stays owed, until the desk has refused it past GiveUp.
func (s *Service) record(w *window, now time.Time, out Outcome) {
	w.Attempts++
	w.LastAttemptAt = &now
	ok := int32(200)
	status := out.Status
	detail := out.Detail
	switch out.Kind {
	case PromptTaken:
		w.State, w.LastStatus, w.LastDetail, w.AcceptedAt = Queued, &ok, nil, &now
	case PromptInvalid:
		status = 400
		w.State, w.LastStatus, w.LastDetail = Failed, &status, &detail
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
		s.D.Log.Info("the desk was told a desk trigger window; waiting for its session to take it", "window", w.ID, "project", w.ProjectID)
	}
}

// Marker starts every window's message and names it for a reader. Nothing
// confirms a delivery by it: qits-workspaces says whether the desk took what it
// was told, whatever the text (Prompter.Turn).
func Marker(windowID string) string { return "Desk trigger " + windowID }

// follow is what the sweep does once a reading is recorded.
type follow int

const (
	nothing follow = iota
	file
	settle
)

// awaits: the desk was told the window and not yet seen to have taken it. The
// versions that typed into the desk themselves left windows SENT; they are
// followed as QUEUED ones.
func awaits(w window) bool {
	return w.State == Sent || w.State == Queued || (w.State == Undelivered && w.IssueResolvedAt == nil)
}

// confirm asks whether the desk took the window (Java
// DeskTriggerSweep.confirm), records the reading, then files the issue or
// resolves it.
func (s *Service) confirm(ctx context.Context, id string, now time.Time) error {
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
	reading := s.Prompter.Turn(ctx, w.ProjectID)
	next, reason := nothing, ""
	err = s.locked(ctx, id, func(_ *store.Queries, w *window) (bool, error) {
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
	case file:
		return s.file(ctx, id)
	case settle:
		return s.resolve(ctx, id, now, reason)
	}
	return nil
}

// read applies one reading to the locked window; it answers what follows,
// a resolve's reason, and whether the window changed.
func (s *Service) read(w *window, now time.Time, r Reading) (follow, string, bool) {
	if r.Unknown {
		s.D.Log.Debug("the desk could not be asked whether it took a trigger window; asked again next pass", "window", w.ID, "detail", r.Detail)
		return nothing, "", false
	}
	if r.TakenAt != nil {
		was := w.State
		at := r.TakenAt.UTC().Truncate(time.Microsecond)
		w.State, w.ConfirmedAt, w.LastDetail = Delivered, &at, nil
		if w.SentAt == nil {
			w.SentAt = &now
		}
		s.D.Log.Info("a desk trigger window was delivered: the desk took it", "window", w.ID, "at", at)
		if was == Undelivered && w.Issue != nil {
			return settle, "The turn landed at " + events.Instant(at) + ".", true
		}
		return nothing, "", true
	}
	if w.State == Undelivered {
		if w.Issue == nil {
			return file, "", false
		}
		return nothing, "", false
	}
	// A desk that works takes it once its turn ends, however long that takes. An
	// idle one takes it at once; it may have been idle for long when it was told.
	told := w.AcceptedAt
	if told == nil {
		told = w.SentAt
	}
	if r.IdleSince == nil || now.Before(r.IdleSince.Add(s.IdleWithin)) || told == nil || now.Before(told.Add(s.IdleWithin)) {
		return nothing, "", false
	}
	detail := "Told at " + events.Instant(*told) + ", and not taken while the desk was idle since " + events.Instant(*r.IdleSince) + "."
	w.State, w.LastDetail = Undelivered, &detail
	s.D.Log.Warn("a desk trigger window is undelivered: the desk is idle and does not take it", "window", w.ID, "project", w.ProjectID)
	return file, "", true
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

// IssueTitle is the title of an undelivered window's issue.
func IssueTitle(slug, windowID string) string {
	return "Desk trigger " + id8(windowID) + " told to the " + slug + " desk but never taken"
}

// IssueDescription is the issue's description, clipped to its limit.
func IssueDescription(slug, windowID string, toldAt *time.Time) string {
	at := "?"
	if toldAt != nil {
		at = events.Instant(toldAt.Truncate(time.Second))
	}
	return clip("The desk was told trigger " + windowID + " at " + at + " and is idle, but its session does not take it. Later" +
		" windows wait until it does. `qits projects desk triggers --project " + slug + "`")
}

// file files the issue of an undelivered window, or shares the open one
// another window of the project holds.
func (s *Service) file(ctx context.Context, id string) error {
	if s.Issues == nil {
		return nil
	}
	var projectID, slug string
	var toldAt *time.Time
	err := s.locked(ctx, id, func(q *store.Queries, w *window) (bool, error) {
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
		if toldAt = w.AcceptedAt; toldAt == nil {
			toldAt = w.SentAt
		}
		return false, nil
	})
	if err != nil || projectID == "" {
		return err
	}
	issue, err := s.Issues.OpenIssue(ctx, projectID, IssueTitle(slug, id), IssueDescription(slug, id, toldAt))
	if err != nil {
		return fmt.Errorf("could not file the issue of an undelivered desk trigger window: %w", err)
	}
	s.D.Log.Warn("a desk trigger window is undelivered; filed an issue", "window", id, "issue", issue)
	return s.locked(ctx, id, func(_ *store.Queries, w *window) (bool, error) {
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
	return s.locked(ctx, id, func(_ *store.Queries, w *window) (bool, error) {
		if w.IssueResolvedAt != nil {
			return false, nil
		}
		w.IssueResolvedAt = &now
		s.D.Log.Info("the issue of a desk trigger window is resolved", "window", w.ID, "issue", text(w.Issue), "reason", reason)
		return true, nil
	})
}
