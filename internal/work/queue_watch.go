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
	// silentAtWork while its harness reports a turn or background work: a
	// single step of it may take that long.
	silentAfter  = 30 * time.Minute
	silentAtWork = time.Hour
	// stillAfter is how long the items in work may stay the same while others wait
	// for the next worker.
	stillAfter = 12 * time.Hour
)

// The kinds of trouble.
const (
	neverRan = "never ran"
	refused  = "refused"
	stopped  = "stopped"
	silent   = "silent"
	// unknown: whether it is silent could not be read.
	unknown = "unknown"
)

// queueMemory is what the queue remembers from pass to pass. It is stored with
// the report, and is no part of the page.
type queueMemory struct {
	// Troubles are the present ones, by the worker's id and the kind.
	Troubles map[string]trouble `json:"troubles,omitempty"`
	// NeverRan are the workers that were ended without a turn: what they gave back
	// says nothing of the items. NeverRanBy is the last one of each harness, until
	// a worker of that harness runs.
	NeverRan   map[string]time.Time `json:"neverRan,omitempty"`
	NeverRanBy map[string]failedRun `json:"neverRanBy,omitempty"`
	// NotRunning are the workers that had not run or were refused when they were
	// last seen: one that is gone since, by whoever's hand, counts as NeverRan.
	NotRunning map[string]notRunning `json:"notRunning,omitempty"`
	// NeedMet is when an item was last seen with a need that was met after it was
	// given back: it goes on, so what was before does not count as going round.
	NeedMet map[string]time.Time `json:"needMet,omitempty"`
	// Used are the tokens of the workers without another sign of life, by the
	// worker's id.
	Used map[string]used `json:"used,omitempty"`
	// Still are the items in work with their holders, and since when they are the
	// same while others wait.
	Still *still `json:"still,omitempty"`
	// Others are the items that were asked about at qits-release.
	Others map[string]others `json:"others,omitempty"`
	// Parked is how many items in work a worker holds that waits for the reset of a usage limit.
	Parked int `json:"parked,omitempty"`
}

// used is what a worker had used when that was first read or last seen to change.
// Changed: it was seen to.
type used struct {
	Tokens  int64     `json:"tokens"`
	At      time.Time `json:"at"`
	Changed bool      `json:"changed,omitempty"`
}

// others is why an item is left to others who work on it, "" when nobody does,
// and when that was asked.
type others struct {
	At  time.Time `json:"at"`
	Why string    `json:"why,omitempty"`
}

type still struct {
	Items []string `json:"items"`
	trouble
}

// notRunning is a worker that does not run: SeenAt is when it was last seen so.
// Failed: it did not start, and was not merely young.
type notRunning struct {
	SeenAt  time.Time `json:"seenAt"`
	Failed  bool      `json:"failed,omitempty"`
	Harness string    `json:"harness,omitempty"`
}

// failedRun is when a worker was ended without a turn, or was created with the
// harness Instead. Told: the desk knows.
type failedRun struct {
	At      time.Time `json:"at"`
	Told    bool      `json:"told,omitempty"`
	Instead string    `json:"instead,omitempty"`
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
	if m.NotRunning == nil {
		m.NotRunning = map[string]notRunning{}
	}
	if m.NeverRanBy == nil {
		m.NeverRanBy = map[string]failedRun{}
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
	for _, w := range p.workers {
		if w.ID == "" {
			continue // the one a dry pass would make
		}
		was := p.memory.NotRunning[w.ID]
		delete(p.memory.NotRunning, w.ID)
		switch started := w.State == workspaces.WorkerStarted; {
		case started, w.StartRefusal != "":
			p.memory.NotRunning[w.ID] = notRunning{SeenAt: p.now, Harness: harnessOf(w.Worker).String(), Failed: w.StartRefusal != "" || p.now.Sub(w.CreatedAt) >= neverRanAfter}
		case w.State == workspaces.WorkerEnding && w.WorkingAt == nil:
			// It is ending before its first run, so it was not given the time to fail.
			p.memory.NotRunning[w.ID] = notRunning{SeenAt: p.now, Harness: harnessOf(w.Worker).String(), Failed: was.Failed}
		}
	}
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
	defer func() {
		if atLimit(w, p.now) { // only now: its use of tokens is noted meanwhile, for when the reset is an hour ago
			kind, after, why = "", 0, ""
		}
	}()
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
	case w.open == 0 || p.waits[w.ID] != nil: // what it waits for is late, not the worker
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
	if p.now.Sub(since) < after {
		return "", since, 0, "", nil
	}
	// Only the use of tokens shows life within a turn. The sum has no time, so it is
	// compared with the one of an earlier pass, and the first counts as a sign.
	x, known := p.usedBefore[w.ID]
	tokens, err := p.s.D.Workers.UsedTokens(ctx, w.ID)
	switch {
	case err != nil:
		if known {
			p.memory.Used[w.ID] = x
		}
		// Unknown is not silent.
		p.s.D.Log.Warn("whether a worker uses tokens could not be read, so it is not called silent", "worker", w.Name, "error", err)
		return unknown, since, 0, "", nil
	case !known || tokens != x.Tokens:
		x = used{Tokens: tokens, At: p.now, Changed: known}
	}
	p.memory.Used[w.ID] = x
	if p.now.Sub(x.At) < after {
		return "", since, 0, "", nil
	}
	if x.Changed {
		since = x.At
	}
	why = "it has shown no sign of life since " + instant(since) + ": no turn, no use of tokens, no push, no comment"
	if w.State == workspaces.WorkerEnding {
		why += ". It is to end, and has not"
		if w.HeldBecause != "" {
			why += ": " + strings.TrimSuffix(w.HeldBecause, ".")
		}
	}
	return silent, since, after, why, nil
}

// gone finds the workers that did not run and are gone since the last pass, as
// when the desk ended them by force. What they gave back says nothing of the
// items, and the next worker would fare as they did.
func (p *queuePass) gone(context.Context) error {
	for id, x := range p.memory.NotRunning {
		if p.worker(&id) != nil {
			continue
		}
		delete(p.memory.NotRunning, id)
		if _, known := p.memory.NeverRan[id]; known {
			continue
		}
		p.memory.NeverRan[id] = x.SeenAt
		harness := harnessOf(workspaces.Worker{Harness: x.Harness}).String()
		if last := p.memory.NeverRanBy[harness]; x.Failed && x.SeenAt.After(last.At) {
			p.memory.NeverRanBy[harness] = failedRun{At: x.SeenAt, Told: last.Told}
		}
	}
	return nil
}

// watch finds the workers that do nothing, and tells the desk once of each that
// holds items.
func (p *queuePass) watch(ctx context.Context) error {
	present := map[string]bool{}
	// One that shows life again is forgotten: its next reading is a first one.
	p.usedBefore, p.memory.Used = p.memory.Used, map[string]used{}
	for _, w := range p.workers {
		harness := harnessOf(w.Worker).String()
		if last, failed := p.memory.NeverRanBy[harness]; failed && !last.At.IsZero() && w.State == workspaces.WorkerWorking {
			ran := w.CreatedAt
			if w.WorkingAt != nil {
				ran = *w.WorkingAt
			}
			if ran.After(last.At) {
				delete(p.memory.NeverRanBy, harness)
			}
		}
		kind, since, after, why, err := p.trouble(ctx, w)
		if err != nil {
			return err
		}
		if kind == "" {
			continue
		}
		if kind == unknown {
			// What was known stays, so that it is not said again.
			key := w.ID + " " + silent
			if present[key] = true; p.memory.Troubles[key].Told != nil {
				w.trouble = "it showed no sign of life when that could last be read"
				p.troubles = append(p.troubles, w.Name+": "+w.trouble)
			}
			continue
		}
		key := w.ID + " " + kind
		present[key] = true
		if _, known := p.memory.Troubles[key]; !known {
			p.memory.Troubles[key] = trouble{Since: p.now}
			if kind == silent {
				// A wait that was just met has its turn in some seconds: only a second
				// pass that sees the same calls it silent.
				continue
			}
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

// still tells the desk once when items that can start wait for long, and nothing
// was given out or finished meanwhile, whatever holds the next worker back. It is
// said again only after something moved or nothing waited any more.
func (p *queuePass) still(ctx context.Context) error {
	if p.dry() {
		return nil
	}
	items := make([]string, len(p.inWork))
	for i, r := range p.inWork {
		items[i] = r.ID + " " + strings.ToLower(deref(r.AssigneeID))
	}
	slices.Sort(items)
	x := p.memory.Still
	if x == nil || !slices.Equal(x.Items, items) {
		x = &still{Items: items, trouble: trouble{Since: p.now}}
		p.memory.Still = x
	}
	// The time counts while something waits, and anew after a change of the setting:
	// the queue may have been off.
	if len(p.next) == 0 || x.Told == nil && p.set.at != nil && p.set.at.After(x.Since) {
		x.Since, x.Told = p.now, nil // what waits later is news
	}
	if p.now.Sub(x.Since) < stillAfter {
		return nil
	}
	hint := ""
	why := p.note
	if p.busy() > p.set.newWorkerAt {
		hint = ": a worker made by hand gets up to " + itemCount(p.set.perWorker) + " at once"
		why = p.nextWorker() + " Look what holds them up: `qits work queue -o json`. " +
			"A worker made by hand (`qits workers create`) gets up to " + itemCount(p.set.perWorker) + " at once"
	}
	p.troubles = append(p.troubles, "Nothing was given out or finished since "+instant(x.Since)+hint)
	if x.Told != nil {
		return nil
	}
	oldest := slices.MinFunc(p.next, func(a, b *row) int { return a.CreatedAt.Compare(b.CreatedAt) })
	p.did("@desk is told that %d items wait and none was given out or finished since %s.", len(p.next), instant(x.Since))
	x.Told = &p.now
	return p.tellDesk(ctx, oldest, strings.TrimSpace(fmt.Sprintf("Items that can start wait (%d), this one the longest, and the queue has given out and finished nothing since %s. "+
		"%s. %s", len(p.next), instant(x.Since), inWorkCount(p.busy()), why)))
}

// tell writes the trouble of w to the desk, on the thread of the first open item
// w holds, once. Of the workers of a harness that never ran it hears once until one runs.
func (p *queuePass) tell(ctx context.Context, w *queueWorker, kind string) error {
	key, harness := w.ID+" "+kind, harnessOf(w.Worker).String()
	t := p.memory.Troubles[key]
	if w.open == 0 || t.Told != nil || kind == neverRan && p.memory.NeverRanBy[harness].Told {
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
		text += "The queue ends it, so its items go back to the queue, and creates the next worker" + p.madeWith(w.Worker) +
			" an hour later, or once another one has run. Look why it did not run."
		p.memory.NeverRanBy[harness] = failedRun{At: p.memory.NeverRanBy[harness].At, Told: true, Instead: p.memory.NeverRanBy[harness].Instead}
	} else {
		text += "Take the steps of your brief for an agent that does not go on."
	}
	t.Told = &p.now
	p.memory.Troubles[key] = t
	return p.tellDesk(ctx, first, text)
}

// tellDesk writes text to the desk on the thread of r.
func (p *queuePass) tellDesk(ctx context.Context, r *row, text string) error {
	var said *toldComment
	err := p.write(ctx, func(q *store.Queries) (err error) {
		if said, err = p.s.writeToHolder(ctx, q, r.Entity, true, text); err != nil {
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
	harness := harnessOf(w.Worker).String()
	p.memory.NeverRan[w.ID] = p.now
	p.memory.NeverRanBy[harness] = failedRun{At: p.now, Told: p.memory.NeverRanBy[harness].Told}
	return p.write(ctx, func(q *store.Queries) error { return p.store(ctx, q, p.before) })
}

// returns are the times r was left to nobody, but by a worker that did not run;
// and those of them since a need of it was last met.
func (p *queuePass) returns(r *row) (all, sinceMet []store.ItemHold) {
	for _, h := range p.gaveBack[r.ID] {
		_, unrun := p.memory.NeverRan[strings.ToLower(h.AgentID)]
		if unrun {
			continue
		}
		all = append(all, h)
		if met, ok := p.memory.NeedMet[r.ID]; !ok || h.Until.After(met) {
			sinceMet = append(sinceMet, h)
		}
	}
	return all, sinceMet
}

// noteNeedsMet remembers which of the items had a need met or made impossible
// since they were last given back. It is seen here, as the next holder may
// replace the needs.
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
		if (lifecycle.NeedReached(n.Present, n.Wanted) && !lifecycle.NeedReached(n.AtReturn, n.Wanted)) ||
			(lifecycle.NeedImpossible(n.Archetype, n.Present, n.Wanted) && !lifecycle.NeedImpossible(n.Archetype, n.AtReturn, n.Wanted)) {
			met = append(met, n.EntityID)
		}
	}
	for _, id := range met {
		p.memory.NeedMet[id] = p.now
	}
	return nil
}
