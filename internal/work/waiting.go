package work

import (
	"context"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The agent-waiting settings (Java qits.projects.agent-waiting.*).
const (
	// waitingSkew is how much older than the row's last activity a frame
	// may be and still count.
	waitingSkew = 5 * time.Second
	// WaitingSweepInterval is how often the sweep looks for waits that
	// crossed the debounce.
	WaitingSweepInterval = 10 * time.Second
	// declaredWaitCause is the cause of a declared wait; one with no label
	// reads as unnamedDeclaredWait.
	declaredWaitCause   = "Wait"
	unnamedDeclaredWait = "a declared wait"
)

// waitingFrame is one frame from the agent session on an item (Java
// WorkAgentWaitingReport).
type waitingFrame struct {
	Waiting   *bool   `json:"waiting"`
	Cause     *string `json:"cause"`
	SessionID *string `json:"sessionId"`
	WaitingOn *string `json:"waitingOn"`
	At        *int64  `json:"at"`
}

func trimmed(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	t := strings.TrimSpace(*s)
	return &t
}

// effectiveWait: the agent's wait reads as a block (Java
// EntityBlockState.agentWaitingEffective).
func effectiveWait(e store.Entity, now time.Time) bool {
	return e.AgentWaitingSince != nil && e.AgentWaitingOn == nil && !now.Before(e.AgentWaitingSince.Add(AgentWaitingDebounce))
}

// reportWaiting is Java AgentWaiting.report over AgentWaitingService.record:
// the frame is written unless it is older than the row's activity or the
// row takes none; a change of the derived block or of what it waits on is
// announced.
func (s Service) reportWaiting(ctx context.Context, id string, f waitingFrame) error {
	now := s.D.Clock()
	stamped := now
	if f.At != nil {
		if at := time.UnixMilli(*f.At).UTC(); !at.After(now) {
			stamped = at
		}
	}
	waiting := *f.Waiting
	var changed bool
	var written store.Entity
	err := s.inTx(ctx, func(q *store.Queries) error {
		e, err := q.GetEntityForUpdate(ctx, id)
		if err != nil {
			return notFound(id)
		}
		was, wasOn := effectiveWait(e, now), deref(e.AgentWaitingOn)
		deriving := phaseOf(e) != ""
		labelOnly := !deriving && (trimmed(f.WaitingOn) != nil || !waiting) &&
			e.Status != "" && e.Status != lifecycle.Dropped && !lifecycle.IsTerminal(e.Status)
		if (!deriving && !labelOnly) || (e.AgentActivityAt != nil && stamped.Before(e.AgentActivityAt.Add(-waitingSkew))) {
			return nil
		}
		activity := stamped
		if e.AgentActivityAt != nil && !stamped.After(*e.AgentActivityAt) {
			activity = *e.AgentActivityAt
		}
		var since *time.Time
		if waiting && !labelOnly {
			since = &stamped
			if e.AgentWaitingSince != nil {
				since = e.AgentWaitingSince
			}
		}
		var said *string
		if waiting {
			said = trimmed(f.Cause)
		}
		on := trimmed(f.WaitingOn)
		if on == nil && !labelOnly && f.Cause != nil && strings.TrimSpace(*f.Cause) == declaredWaitCause {
			v := unnamedDeclaredWait
			on = &v
		}
		if err := q.RecordAgentWaiting(ctx, store.RecordAgentWaitingParams{AgentActivityAt: &activity, AgentWaitingSince: since,
			AgentWaitingCause: said, AgentWaitingOn: on, ID: e.ID}); err != nil {
			return err
		}
		e.AgentActivityAt, e.AgentWaitingSince, e.AgentWaitingCause, e.AgentWaitingOn = &activity, since, said, on
		changed = was != effectiveWait(e, now) || wasOn != deref(on)
		written = e
		return nil
	})
	if err != nil {
		return err
	}
	s.D.Log.Debug("an agent session reported", "session", deref(f.SessionID), "item", id, "waiting", waiting)
	if changed {
		s.announceWait(ctx, written)
	}
	return nil
}

// announceWait tells the board and the item's agent the item's new state.
func (s Service) announceWait(ctx context.Context, e store.Entity) {
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	s.signalTheAgent(ctx, e, s.D.Clock())
	s.noteTheRoom(ctx, e)
}

// SweepWaiting is Java AgentWaiting.sweep: it announces the rows whose
// agent's wait crossed the debounce since the last sweep (last; the zero
// time for none) and answers how many, and the time to pass next.
func (s Service) SweepWaiting(ctx context.Context, last, now time.Time) (int, time.Time) {
	upTo := now.Add(-AgentWaitingDebounce)
	after := upTo.Add(-AgentWaitingDebounce - WaitingSweepInterval)
	if !last.IsZero() {
		after = last.Add(-AgentWaitingDebounce)
	}
	if !after.Before(upTo) {
		return 0, last
	}
	rows, err := s.q().ListAgentWaitingBetween(ctx, store.ListAgentWaitingBetweenParams{After: &after, UpTo: &upTo})
	if err != nil {
		s.D.Log.Error("the agent-waiting sweep failed; retried on the next interval", "error", err)
		return 0, last
	}
	for _, e := range rows {
		s.announceWait(ctx, e)
	}
	return len(rows), now
}

// KeepSweepingWaits runs SweepWaiting every interval until ctx ends.
func (s Service) KeepSweepingWaits(ctx context.Context, interval time.Duration) {
	var last time.Time
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_, last = s.SweepWaiting(ctx, last, s.D.Clock())
		}
	}
}

// noteTheRoom tells the refinement room of an epic or a ticket that it
// changed (Java AgentEntitySignals.tell, its second target).
func (s Service) noteTheRoom(ctx context.Context, e store.Entity) {
	if lifecycle.RunsPhases(e.Archetype) {
		s.D.Desks().EntityChanged(ctx, e.ProjectID, e.ID)
	}
}

// signalTheAgent tells e's agent its new state (Java
// WorkspaceAgentSignals), only when this service owns the dispatch: until
// the cutover the Java service tells the agents.
func (s Service) signalTheAgent(ctx context.Context, e store.Entity, now time.Time) {
	if s.D.Dispatch == nil {
		return
	}
	s.D.Agents().EntityChanged(ctx, signalOf(e, blockOf(e, now)))
}
