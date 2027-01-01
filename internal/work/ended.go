package work

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// EndedAgentsConsumer keys the listener's claims and watermark. It is storage:
// a new value is a new consumer.
const EndedAgentsConsumer = "projects-goservice-ended-agents"

// RemovedDiscarded is AgentRemoved's reason when somebody ended the agent on
// purpose.
const RemovedDiscarded = "DISCARDED"

// keepsHolder are the statuses at which an item goes on naming who did it.
var keepsHolder = []string{lifecycle.Verified, lifecycle.Done, lifecycle.Dropped}

// endedAgentsListener unassigns the open items of an agent that somebody ended
// on purpose (qits-5394). An agent that went for another reason stays the
// holder, so its items show as orphaned.
func (s Service) endedAgentsListener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: EndedAgentsConsumer,
		Names:      []string{"AgentRemoved"},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev struct {
				AgentID     string `json:"agentId"`
				Reason      string `json:"reason"`
				DiscardedBy string `json:"discardedBy"`
				// The item the agent was started for; a worker has none.
				WorkID          string `json:"workId"`
				WorkQualifiedID string `json:"workQualifiedId"`
			}
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable AgentRemoved is skipped", "event", f.ID, "error", err)
				return nil
			}
			if ev.Reason != RemovedDiscarded || strings.TrimSpace(ev.AgentID) == "" {
				return nil
			}
			// If this worker is undergoing a harness transition, spawn the replacement
			// and transfer its open items directly (falling back to the queue on failure).
			if active, err := s.hasActiveWorkerTransition(ctx, ev.AgentID); err != nil {
				return err
			} else if active {
				_, err := s.completeWorkerTransition(ctx, ev.AgentID)
				return err
			}
			worker := false
			if ev.WorkID == "" && ev.WorkQualifiedID == "" && uuidShape.MatchString(ev.AgentID) {
				// With the queue off, taking the items of today's agents back hangs on no
				// other service; a worker that somebody ended by hand is known.
				set, err := s.queueSettings(ctx, s.q())
				if err != nil {
					return err
				}
				ended, err := s.byHand(ctx, s.q(), []string{strings.ToLower(ev.AgentID)}, time.Time{}, handEnd, handForce)
				if err != nil {
					return err
				}
				worker = set.mode != apigen.WorkQueueModeOff || len(ended) > 0
			}
			return s.unassignEnded(ctx, ev.AgentID, blankToNil(&ev.DiscardedBy), worker)
		},
	}
}

// unassignEnded takes the ended agent off each open item it holds. An item that
// got another holder or was closed meanwhile stays as it is. An error has the
// event offered again; what is done already is not done twice. worker: it may be
// one of the platform's workers, so what it left behind is asked for.
func (s Service) unassignEnded(ctx context.Context, agentID string, by *string, worker bool) error {
	items, err := s.q().ListEntitiesHeldByAgent(ctx, agentID)
	if err != nil {
		return err
	}
	left := ""
	if worker && slices.ContainsFunc(items, func(e store.Entity) bool { return !slices.Contains(keepsHolder, e.Status) && !isRefinerHeld(e) }) {
		// Read first: once the items are nobody's, the event is not looked at again.
		if left, err = s.leftBehind(ctx, agentID); err != nil {
			return err
		}
	}
	for _, item := range items {
		var before held
		var said *toldComment
		done := false
		e, err := s.setColumnIf(ctx, item.ID, by, func(r *row) bool {
			before = heldBy(r.Entity)
			if done = before.isAgent(agentID, "") && !slices.Contains(keepsHolder, r.Status) && !isRefinerHeld(r.Entity); done {
				holderChange{verdict: clearHolder}.apply(&r.Entity, s.D.Clock())
			}
			return done
		}, func(q *store.Queries, e store.Entity) (err error) {
			if left != "" {
				said, err = s.leftBehindComment(ctx, q, e, deref(before.name), left)
			}
			return err
		})
		if err != nil {
			if err = transient(err); err != nil {
				return err
			}
			continue // deleted meanwhile
		}
		if !done {
			continue
		}
		s.announceAssigned(ctx, e, before, by, s.readableName(ctx, by))
		s.announce(ctx, said)
		s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
		s.D.Log.Info("an item is unassigned, for its agent was ended on purpose", "item", e.ID, "agent", agentID)
	}
	return nil
}

// leftBehind is what the ended worker with this id left on its node, as
// qits-workspaces knows it; "" for nothing, and for an agent that is no worker.
func (s Service) leftBehind(ctx context.Context, agentID string) (string, error) {
	if s.D.Workers == nil {
		return "", nil
	}
	list, err := s.D.Workers.Workers(ctx, true)
	if err != nil {
		return "", err
	}
	for _, w := range list.Workers {
		if strings.EqualFold(w.ID, agentID) {
			return strings.TrimSpace(w.LeftOver), nil
		}
	}
	return "", nil
}

// leftBehindComment tells whoever takes e up next what its worker left behind.
// It mentions nobody.
func (s Service) leftBehindComment(ctx context.Context, q *store.Queries, e store.Entity, worker, left string) (*toldComment, error) {
	self := caller.Self(platform)
	now := s.D.Clock()
	w := &toldComment{e: e, cm: store.EntityComment{ID: newID(), EntityID: e.ID, Author: commentAuthor(self), CreatedAt: now, UpdatedAt: now,
		Body: "The worker " + quietLine(worker) + " was ended by force. What it left behind, on any of its items: " + quietLine(left)}}
	return w, s.insertComment(ctx, q, w.cm, changedBy(self), &w.root)
}
