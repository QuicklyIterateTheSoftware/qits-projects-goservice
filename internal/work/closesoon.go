package work

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// A VERIFIED ticket is DONE soon after the last thing that held it, not at the
// next regular pass (qits-5572). What may have ended a hold asks for a check of
// the ticket; the check is the pass's own look at it (deliver), so every rule on
// what closes a ticket is there. The pass finds what was missed here.

// FinishedAgentsConsumer keys the listener's claims and watermark. It is
// storage: a new value is a new consumer.
const FinishedAgentsConsumer = "projects-goservice-finished-agents"

const (
	// closeAfter is how long after the move to VERIFIED the first check comes: a
	// commit made just before it reaches the git host some seconds later.
	closeAfter = 10 * time.Second
	// heldAgain is when a ticket is looked at again whose release another one
	// looks at now, and heldTries how often in a row.
	heldAgain, heldTries = 5 * time.Second, 12
	// closesAtOnce is how many tickets are looked at at once.
	closesAtOnce = 4
)

// checkSoon asks for a check of e, when it is a VERIFIED ticket: now, or
// closeAfter after its move to VERIFIED when that is later.
func (s Service) checkSoon(e store.Entity) {
	if e.Archetype != apigen.ArchetypeTicket.String() || e.Status != lifecycle.Verified {
		return
	}
	after := time.Duration(0)
	if e.ReleaseDueAt != nil {
		after = max(0, e.ReleaseDueAt.Add(closeAfter).Sub(s.D.Clock()))
	}
	s.D.CheckVerifiedSoon(e.ID, after)
}

// KeepClosingVerified runs the checks that are asked for (Deps.CheckVerifiedSoon)
// when they are due, until ctx ends and the ones that run have ended. It is apart
// from the regular pass, so that a long one holds up nothing.
func (s Service) KeepClosingVerified(ctx context.Context) { s.keepClosingVerified(ctx, func() {}) }

// keepClosingVerified calls idle each time nothing runs and nothing is due.
func (s Service) keepClosingVerified(ctx context.Context, idle func()) {
	type ended struct {
		id        string
		elsewhere bool
	}
	ends := make(chan ended, closesAtOnce) // one place for each, so none waits for the loop
	running, held := map[string]bool{}, map[string]int{}
	wake := s.D.VerifiedChecksWake()
	var checks sync.WaitGroup
	defer checks.Wait()
	for ctx.Err() == nil {
		ids, next := s.D.TakeVerifiedChecks(closesAtOnce-len(running), running)
		for _, id := range ids {
			running[id] = true
			checks.Go(func() { ends <- ended{id, s.checkVerified(ctx, id)} })
		}
		if len(running) == 0 {
			idle()
		}
		var due <-chan time.Time
		if next != nil && len(running) < closesAtOnce { // else the next one starts when one ends
			due = time.After(max(next.Sub(s.D.Clock()), time.Millisecond))
		}
		select {
		case <-ctx.Done():
		case <-due:
		case <-wake:
		case end := <-ends:
			delete(running, end.id)
			if end.elsewhere && held[end.id] < heldTries {
				held[end.id]++
				s.D.CheckVerifiedSoon(end.id, heldAgain)
			} else {
				delete(held, end.id)
			}
		}
	}
}

// checkVerified looks at the ticket as the pass does. It answers whether
// another one looks at it now, so that this look did not count.
func (s Service) checkVerified(ctx context.Context, id string) (elsewhere bool) {
	e, err := s.q().GetEntity(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.D.Log.Warn("a VERIFIED ticket could not be read; the regular pass looks at it", "ticket", id, "error", err)
		}
		return false
	}
	if e.Archetype != apigen.ArchetypeTicket.String() || e.Status != lifecycle.Verified {
		return false
	}
	_, elsewhere = s.deliver(ctx, e, "", true)
	return elsewhere
}

// branchLive asks for a check of each VERIFIED ticket that the branch, now LIVE
// in whatever repository, belongs to by its name. Only a database that cannot
// be read fails, so that the event is offered again.
func (s Service) branchLive(ctx context.Context, branch string) error {
	rows, err := s.q().ListVerifiedToReconcile(ctx, asksAgain)
	if err != nil || len(rows) == 0 {
		return err
	}
	all, err := s.q().ListProjects(ctx)
	if err != nil {
		return err
	}
	slugs := map[string]string{}
	for _, p := range all {
		slugs[p.ID] = p.Slug
	}
	for _, e := range rows {
		q := qualify(slugs[e.ProjectID], e.Number)
		if q != nil && (app.BranchOfItem(branchOf(e, *q), branch) || app.BranchOfItem(app.ExternalBranch(*q), branch)) {
			s.checkSoon(e)
		}
	}
	return nil
}

// agentActivity is the part of an AgentActivityChanged read here.
type agentActivity struct {
	Activity        string `json:"activity"`
	WorkQualifiedID string `json:"workQualifiedId"`
}

// finishedAgentsListener hears that the agent of an item is not busy any more: a
// ticket that it set to VERIFIED waited for that. It starts at the head of the log.
func (s Service) finishedAgentsListener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: FinishedAgentsConsumer,
		Names:      []string{"AgentActivityChanged"},
		Selects: func(f eventstream.Frame) bool {
			var ev agentActivity
			return f.Decode(&ev) == nil && ev.Activity != "BUSY" && strings.TrimSpace(ev.WorkQualifiedID) != ""
		},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev agentActivity
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable AgentActivityChanged is skipped", "event", f.ID, "error", err)
				return nil
			}
			e, err := s.resolve(ctx, ev.WorkQualifiedID)
			if err != nil {
				return transient(err)
			}
			s.checkSoon(e)
			return nil
		},
	}
}
