package work

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Workers that hold items and do nothing (qits-5422). The desk hears of each
// once and decides; only one that never ran is ended by the queue itself, as
// nothing can be lost there. It is judged by signs of life, never by how long an
// item takes.

const (
	// neverRanAfter is how long after its creation a worker may take to run.
	neverRanAfter = 10 * time.Minute
	// haltedAfter is how long a worker may be stopped or refused before it is said.
	haltedAfter = 5 * time.Minute
	// silentAfter is how long a worker with open items may show no sign of life,
	// silentAtWork while its harness reports a turn or background work: nothing is
	// reported from within a turn but what the worker pushes and writes.
	silentAfter  = 30 * time.Minute
	silentAtWork = time.Hour
)

// The kinds of trouble.
const (
	neverRan = "never ran"
	refused  = "refused"
	stopped  = "stopped"
	silent   = "silent"
)

// queueMemory is what the queue remembers from pass to pass. It is stored with
// the report, and is no part of the page.
type queueMemory struct {
	// Troubles are the present ones, by the worker's id and the kind.
	Troubles map[string]trouble `json:"troubles,omitempty"`
	// NeverRan are the workers that were ended without a turn: what they gave back
	// says nothing of the items. NeverRanAt is when the last one was, until
	// another worker runs; NeverRanTold, that the desk knows.
	NeverRan     map[string]time.Time `json:"neverRan,omitempty"`
	NeverRanAt   *time.Time           `json:"neverRanAt,omitempty"`
	NeverRanTold bool                 `json:"neverRanTold,omitempty"`
	// NeedMet is when an item was last seen with a need that was met after it was
	// given back: it goes on, so what was before does not count as going round.
	NeedMet map[string]time.Time `json:"needMet,omitempty"`
}

type trouble struct {
	Since time.Time  `json:"since"`
	Told  *time.Time `json:"told,omitempty"`
}

// memoryOf is the stored memory, without what is too old to matter.
func memoryOf(raw []byte, now time.Time) queueMemory {
	var stored struct {
		Memory queueMemory `json:"memory"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &stored) // unreadable is empty: the desk may hear a thing twice
	}
	m := stored.Memory
	if m.Troubles == nil {
		m.Troubles = map[string]trouble{}
	}
	for _, x := range []*map[string]time.Time{&m.NeverRan, &m.NeedMet} {
		if *x == nil {
			*x = map[string]time.Time{}
		}
		for k, at := range *x {
			if now.Sub(at) > 2*returnsWithin {
				delete(*x, k)
			}
		}
	}
	return m
}

func (p *queuePass) store(ctx context.Context, q *store.Queries, report apigen.WorkQueue) error {
	raw, err := json.Marshal(struct {
		apigen.WorkQueue
		Memory queueMemory `json:"memory"`
	}{report, p.memory})
	if err != nil {
		return err
	}
	return q.SetQueueReport(ctx, raw)
}

func instant(t time.Time) string { return events.Instant(t.Truncate(time.Second)) }

// trouble is what is wrong with w, since when, and after what time that counts;
// no kind for nothing. since is zero when only the queue can remember it.
func (p *queuePass) trouble(ctx context.Context, w *queueWorker) (kind string, since time.Time, after time.Duration, why string, err error) {
	switch {
	case w.State == workspaces.WorkerStarted:
		why = "it has not run since it was created at " + instant(w.CreatedAt)
		if w.StartRefusal != "" {
			why += ", and does not start: " + w.StartRefusal
		}
		return neverRan, w.CreatedAt, neverRanAfter, why, nil
	case w.State == workspaces.WorkerWorking && w.StartRefusal != "":
		return refused, since, haltedAfter, "it does not start: " + w.StartRefusal, nil
	case w.State == workspaces.WorkerWorking && w.Stopped():
		return stopped, since, haltedAfter, "it is stopped", nil
	case w.open == 0:
		return "", since, 0, "", nil
	}
	after = silentAfter
	if w.Activity == "BUSY" {
		after = silentAtWork
	}
	since = w.CreatedAt
	for _, at := range append([]*time.Time{w.WorkingAt, w.EndingAt, w.LastActivityAt}, p.pushes[w.ID]...) {
		if at != nil && at.After(since) {
			since = *at
		}
	}
	if p.now.Sub(since) < after {
		return "", since, 0, "", nil
	}
	said, err := p.s.q().LastWordOfAgent(ctx, w.ID)
	if err != nil {
		return "", since, 0, "", err
	}
	if said.After(since) {
		since = said
	}
	why = "it has shown no sign of life since " + instant(since) + ": no turn, no push, no comment"
	if w.State == workspaces.WorkerEnding {
		why += ". It is to end, and has not"
		if w.HeldBecause != "" {
			why += ": " + strings.TrimSuffix(w.HeldBecause, ".")
		}
	}
	return silent, since, after, why, nil
}

// watch finds the workers that do nothing, and tells the desk once of each that
// holds items.
func (p *queuePass) watch(ctx context.Context) error {
	present := map[string]bool{}
	for _, w := range p.workers {
		if at := p.memory.NeverRanAt; at != nil && w.State == workspaces.WorkerWorking {
			ran := w.CreatedAt
			if w.WorkingAt != nil {
				ran = *w.WorkingAt
			}
			if ran.After(*at) {
				p.memory.NeverRanAt, p.memory.NeverRanTold = nil, false
			}
		}
		kind, since, after, why, err := p.trouble(ctx, w)
		if err != nil {
			return err
		}
		if kind == "" {
			continue
		}
		key := w.ID + " " + kind
		present[key] = true
		if _, known := p.memory.Troubles[key]; !known {
			p.memory.Troubles[key] = trouble{Since: p.now}
		}
		if since.IsZero() {
			since = p.memory.Troubles[key].Since
		}
		if p.now.Sub(since) < after {
			continue
		}
		w.trouble = why
		p.troubles = append(p.troubles, w.Name+": "+why)
		if err := p.tell(ctx, w, kind); err != nil {
			return err
		}
	}
	for key := range p.memory.Troubles {
		if !present[key] {
			delete(p.memory.Troubles, key)
		}
	}
	return nil
}

// tell writes the trouble of w to the desk, on the thread of the first open item
// w holds, once. Of workers that never ran it hears once until one runs.
func (p *queuePass) tell(ctx context.Context, w *queueWorker, kind string) error {
	key := w.ID + " " + kind
	t := p.memory.Troubles[key]
	if w.open == 0 || t.Told != nil || kind == neverRan && p.memory.NeverRanTold {
		return nil
	}
	var first *row
	var names []string
	for _, r := range p.inWork {
		if p.worker(r.AssigneeID) == w {
			if first == nil {
				first = r
			}
			names = append(names, p.name(r))
		}
	}
	slices.Sort(names)
	p.did("@desk is told that %s holds %d open items and does not work: %s.", w.Name, w.open, w.trouble)
	if p.dry() {
		return nil
	}
	text := fmt.Sprintf("The worker %s holds %d open items (%s) and does not work on them: %s. ", w.Name, w.open, strings.Join(names, ", "), w.trouble)
	if kind == neverRan {
		text += "The queue ends it, so its items go back to the queue, and creates the next worker an hour later, or once another one has run. " +
			"Look why it did not run."
		p.memory.NeverRanTold = true
	} else {
		text += "Look what it does. Start it again, or end it, by force when it does not answer: then its items go back to the queue."
	}
	t.Told = &p.now
	p.memory.Troubles[key] = t
	var said *toldComment
	err := p.write(ctx, func(q *store.Queries) (err error) {
		if said, err = p.s.writeToHolder(ctx, q, first.Entity, true, text); err != nil {
			return err
		}
		// With the comment, so that a pass that breaks off does not say it again.
		return p.store(ctx, q, p.before)
	})
	if err == nil {
		p.s.announce(ctx, said)
	}
	return err
}

// endedUnrun remembers that w was ended without a turn.
func (p *queuePass) endedUnrun(ctx context.Context, w *queueWorker) error {
	p.memory.NeverRan[w.ID], p.memory.NeverRanAt = p.now, &p.now
	return p.write(ctx, func(q *store.Queries) error { return p.store(ctx, q, p.before) })
}

// returns are the times r was left to nobody that speak of r going round: not
// those from before a need of it was met, nor those by a worker that never ran.
func (p *queuePass) returns(r *row) []store.ItemHold {
	var out []store.ItemHold
	for _, h := range p.gaveBack[r.ID] {
		_, unrun := p.memory.NeverRan[strings.ToLower(h.AgentID)]
		if met, ok := p.memory.NeedMet[r.ID]; !unrun && (!ok || h.Until.After(met)) {
			out = append(out, h)
		}
	}
	return out
}

// noteNeedsMet remembers which of the items had a need met since they were last
// given back. It is seen here, as the next holder may replace the needs.
func (p *queuePass) noteNeedsMet(ctx context.Context, q *store.Queries) error {
	var ids []string
	for id := range p.gaveBack {
		ids = append(ids, id)
	}
	needs, err := q.ListNeedsAtReturn(ctx, ids)
	if err != nil {
		return err
	}
	met, err := q.ListOutsideNeedsMetSinceReturn(ctx, ids)
	if err != nil {
		return err
	}
	for _, n := range needs {
		if lifecycle.NeedReached(n.Present, n.Wanted) && !lifecycle.NeedReached(n.AtReturn, n.Wanted) {
			met = append(met, n.EntityID)
		}
	}
	for _, id := range met {
		p.memory.NeedMet[id] = p.now
	}
	return nil
}
