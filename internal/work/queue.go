package work

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The queue (qits-5422): the platform gives its workers the items that can start,
// each worker up to a number of them at once, and creates the next worker when few
// are left in work, so that they come in batches. It ends those that are done. One pass at a time decides from what is stored and from what
// qits-workspaces answers; nothing is kept in memory between two.

const (
	// QueueInterval is how often a pass is made.
	QueueInterval = 30 * time.Second
	// refillTo is up to how many open items the worker created last gets, beyond
	// its number too, while no node has room for another worker.
	refillTo = 5
	// lingeringOpenLimit is the exclusive upper bound on open items for an older
	// worker to be handed over and decommissioned when capacity blocks spawning a
	// new worker (qits-5889).
	lingeringOpenLimit = 5
	// idleGrace is how long a new worker without an item stays although nothing
	// can start: somebody may have made it to assign something by hand.
	idleGrace = 10 * time.Minute
	// handGrace is that of a worker somebody made by hand.
	handGrace = time.Hour
	// refusedFor is after what time a worker that no node had room for is tried
	// again although the capacity reads as it did.
	refusedFor = time.Hour
	// An item that was left to nobody returnsMost times within returnsWithin
	// waits: it would go round for ever. One whose needs were met in between has
	// returnsCap times.
	returnsMost   = 3
	returnsCap    = 6
	returnsWithin = 24 * time.Hour
	// othersFor is how long it counts that nobody else works on an item, or who
	// does: one question for each item in each pass would be too many.
	othersFor = 10 * time.Minute
	// unansweredMost is how many unanswered questions of that kind end the asking,
	// and the giving out, for a pass.
	unansweredMost = 3
	// queueListMost bounds each list of the page.
	queueListMost = 50
)

// newFor is how long a REPORTED item is left alone after its author last wrote
// it, so that they can state its needs or take it.
var newFor = 5 * time.Minute

// othersWithin bounds one question whether others work on an item.
var othersWithin = 10 * time.Second

// errQueueLost: another pass began, so this one writes nothing more.
var errQueueLost = errors.New("another pass of the queue has begun")

// KeepQueue makes a pass now and every interval until ctx ends.
func (s Service) KeepQueue(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := s.PassQueue(ctx); err != nil && ctx.Err() == nil {
			s.D.Log.Warn("a pass of the queue failed; the next one tries again", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// PassQueue is one pass. It does nothing while the queue is off or another
// replica makes one.
func (s Service) PassQueue(ctx context.Context) error {
	// What a change of the setting could not write any more.
	agentconfig.Service{D: s.D}.FollowQueue(ctx)
	if s.D.Workers == nil || s.D.Assignees == nil || s.D.Assignees.Agents == nil {
		return nil
	}
	if set, err := s.queueSettings(ctx, s.q()); err != nil || set.mode == apigen.WorkQueueModeOff {
		return err
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		// This transaction holds the lock alone; every write has its own.
		if mine, err := q.TryWorkQueue(ctx); err != nil || !mine {
			return err
		}
		stored, err := s.q().BeginQueuePass(ctx)
		if err != nil {
			return err
		}
		// After the pass has begun: a later change takes the turn from it (setQueue).
		set, err := s.queueSettings(ctx, s.q())
		if err != nil || set.mode == apigen.WorkQueueModeOff {
			return err
		}
		p := &queuePass{s: s, mode: set.mode, stored: stored, now: s.D.Clock().UTC(), set: set,
			before: reportOf(stored.Report, set.mode), memory: memoryOf(stored.Report, s.D.Clock()), counted: map[string]bool{}, alive: map[string]bool{}}
		if err := p.run(ctx); !errors.Is(err, errQueueLost) {
			return err
		}
		return nil
	})
}

// reportOf is the stored report; an empty one when there is none of this mode.
func reportOf(raw []byte, mode apigen.WorkQueueMode) apigen.WorkQueue {
	var out apigen.WorkQueue
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil || out.Mode != mode {
		return apigen.WorkQueue{Mode: mode, PassedAt: nil, Settings: queueSet{}.shown(), Open: 0, Note: nil, Waiting: 0, Items: []apigen.WorkQueueItem{}, Workers: []apigen.WorkQueueWorker{},
			NextWorker: apigen.WorkQueueNextWorker{Harness: nil, ItemsLeft: 0, PassedOver: []apigen.WorkQueuePassedOver{}, Reason: nil},
			Quotas:     []apigen.WorkQueueQuota{},
			Next:       []apigen.WorkQueueItem{}, HeldUp: []apigen.WorkQueueItem{}, Actions: []apigen.WorkQueueAction{}}
	}
	// A report of the version before knows no harness.
	if out.NextWorker.PassedOver == nil {
		out.NextWorker.PassedOver = []apigen.WorkQueuePassedOver{}
	}
	for i := range out.Workers {
		if out.Workers[i].Harness.IsZero() {
			out.Workers[i].Harness = apigen.AgentHarnessClaude
		}
	}
	return out
}

// queue is GET /work/queue.
func (s Service) queue(ctx context.Context) (apigen.WorkQueue, error) {
	stored, err := s.q().GetWorkQueue(ctx)
	if err != nil {
		return apigen.WorkQueue{}, err
	}
	set, err := s.queueSettings(ctx, s.q())
	if err != nil {
		return apigen.WorkQueue{}, err
	}
	out := reportOf(stored.Report, set.mode)
	out.Settings = set.shown()
	now := s.D.Clock().UTC()
	if out.PassedAt == nil || out.Quotas == nil { // no pass read them, or one of the version before
		out.Quotas = s.quotas(ctx, now).shown
	}
	switch {
	case set.mode == apigen.WorkQueueModeOff:
		out.NextWorker.Reason = ptrTo("The queue is off, so it creates no worker.")
	case out.PassedAt == nil || set.at != nil && !set.at.Before(*out.PassedAt):
		out.NextWorker = s.nextSince(ctx, set, int(out.Open)-memoryOf(stored.Report, now).Parked)
	}
	return out, nil
}

// queueWorker is a worker with its items: open are those in work, had all it
// ever got but those it gave back.
type queueWorker struct {
	workspaces.Worker
	open, had int
	// trouble is why it does not work though it should (queue_watch.go).
	trouble string
	// wouldEnd is the state of a worker that the dry mode would end; State is ENDING then.
	wouldEnd string
}

// takes: the worker can be given an item. An ending one would hand it back, and
// a stopped one, one that does not start or a silent one would leave it lying.
func (w *queueWorker) takes() bool {
	return (w.State == workspaces.WorkerStarted || w.State == workspaces.WorkerWorking) && !w.Stopped() && w.StartRefusal == "" && w.trouble == "" &&
		w.WaitsForQuota == nil
}

// takes is w.takes for the queue itself: a worker with a harness that is not chosen
// any more, or whose quota runs low, goes on with what it has, and gets more by hand alone.
func (p *queuePass) takes(w *queueWorker) bool {
	return w.takes() && p.chosen(w) && p.heldHarness(w) == ""
}

func (p *queuePass) chosen(w *queueWorker) bool {
	return slices.Contains(p.set.harnesses, harnessOf(w.Worker).String())
}

type queuePass struct {
	s      Service
	mode   apigen.WorkQueueMode
	stored store.WorkQueue
	now    time.Time
	set    queueSet
	before apigen.WorkQueue
	memory queueMemory
	// usedBefore are the tokens that the workers had used in earlier passes.
	usedBefore map[string]used

	enabled bool
	// listed are the workers, with the ended ones when several harnesses are chosen;
	// unusable is why a harness cannot be used.
	listed   []workspaces.Worker
	unusable map[string]string
	quota    quotaState
	// workers are those that have not ended, the oldest first.
	workers []*queueWorker
	// transitions are active harness transitions by source worker id.
	transitions map[string]store.WorkerTransition
	// counted are the agents whose open items are in work; alive are all.
	counted, alive map[string]bool
	// standing are the items that an agent of their own stands on.
	standing map[string]bool
	// pushes are when the agents pushed.
	pushes map[string][]*time.Time
	// waits are the open waits that the agents declared.
	waits map[string]*workspaces.AgentWait
	// startRefined: a worker schedules a REFINED item it holds.
	startRefined bool

	slugs map[string]string
	needs map[string][]need
	rooms map[string]bool
	// gaveBack are the ends of an item's holds that left it to nobody, the newest first.
	gaveBack map[string][]store.ItemHold
	// begun are the items past READY_FOR_DEV that an agent held last, by id.
	begun map[string]bool

	// inWork, next and heldUp are the items: in work, able to start in their
	// order, and left alone.
	inWork, next []*row
	heldUp       []apigen.WorkQueueItem

	// unanswered are the items of which qits-release did not say whether others work
	// on them. halted: they were too many, so none is given out.
	unanswered int
	halted     bool

	note     string
	troubles []string
	actions  []apigen.WorkQueueAction
}

func (p *queuePass) dry() bool { return p.mode == apigen.WorkQueueModeDry }

func (p *queuePass) run(ctx context.Context) error {
	if err := p.askWorkspaces(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Unknown is never none: without the workers nothing is decided.
		report := p.before
		p.note = "qits-workspaces did not say which workers and agents there are, so nothing was done: " + err.Error()
		report.PassedAt, report.Settings, report.Note = &p.now, p.set.shown(), &p.note
		report.NextWorker = unknownNext(p.set, int(report.Open), errors.New(p.note))
		if report.Quotas == nil {
			report.Quotas = []apigen.WorkQueueQuota{}
		}
		if p.before.Note == nil || !strings.HasPrefix(*p.before.Note, p.note[:40]) {
			p.s.D.Log.Warn("the queue does nothing: the workers or the agents could not be read", "error", err)
		}
		return p.keep(ctx, report)
	}
	for _, step := range []func(context.Context) error{p.askHarnesses, p.gone, p.advanceTransitions, p.load, p.watch, p.end, p.weeklyQuota, p.assign, p.create, p.still} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return p.report(ctx)
}

// write runs fn in a transaction in which this pass is still the present one.
func (p *queuePass) write(ctx context.Context, fn func(q *store.Queries) error) error {
	return p.s.inTx(ctx, func(q *store.Queries) error {
		pass, err := q.LockQueuePass(ctx)
		if err != nil {
			return err
		}
		if pass != p.stored.Pass {
			return errQueueLost
		}
		return fn(q)
	})
}

// did notes an action: what was done, or in the dry mode would be.
func (p *queuePass) did(format string, args ...any) {
	p.actions = append(p.actions, apigen.WorkQueueAction{At: p.now, Text: fmt.Sprintf(format, args...)})
}

func (p *queuePass) askWorkspaces(ctx context.Context) error {
	list, err := p.s.workersForTurn(ctx, p.set.harnesses)
	if err != nil {
		return err
	}
	agents, err := p.s.D.Assignees.Agents.LiveAgents(ctx, "")
	if err != nil {
		return err
	}
	p.enabled, p.listed = list.Enabled, list.Workers
	for _, w := range list.Workers {
		if w.State != workspaces.WorkerEnded {
			p.join(w)
		}
	}
	slices.SortStableFunc(p.workers, func(a, b *queueWorker) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Name, b.Name))
	})
	p.standing, p.pushes, p.waits = map[string]bool{}, map[string][]*time.Time{}, map[string]*workspaces.AgentWait{}
	for _, a := range agents {
		id := strings.ToLower(a.AgentID)
		p.alive[id], p.waits[id] = true, a.OpenWait()
		for _, b := range a.Branches {
			p.pushes[id] = append(p.pushes[id], b.PushedAt)
		}
		// Until the change-over is done, what the agents of today hold counts too.
		if a.Kind == workspaces.KindStanding || a.Kind == workspaces.KindWork {
			p.counted[id] = true
		}
		if a.EntityID != "" {
			p.standing[strings.ToLower(a.EntityID)] = true
		}
	}
	return nil
}

func (p *queuePass) join(w workspaces.Worker) *queueWorker {
	w.ID = strings.ToLower(w.ID)
	out := &queueWorker{Worker: w}
	p.workers = append(p.workers, out)
	p.counted[w.ID], p.alive[w.ID] = true, true
	return out
}

// joinNew is join for one that this pass made: the next turn is after its harness.
func (p *queuePass) joinNew(w workspaces.Worker) *queueWorker {
	p.listed = append(slices.Clone(p.listed), w)
	return p.join(w)
}

func (p *queuePass) worker(id *string) *queueWorker {
	for _, w := range p.workers {
		if id != nil && strings.EqualFold(w.ID, *id) {
			return w
		}
	}
	return nil
}

func (p *queuePass) name(r *row) string { return renderQualified(p.slugs[r.ProjectID], r.Number) }

// load reads the items, and takes those of ended workers off them.
func (p *queuePass) load(ctx context.Context) error {
	ids := make([]string, len(p.workers))
	for i, w := range p.workers {
		ids[i] = w.ID
	}
	if !p.dry() {
		if err := p.write(ctx, func(q *store.Queries) error {
			if err := q.EndStaleHolds(ctx, &p.now); err != nil {
				return err
			}
			return q.BeginMissingHolds(ctx, store.BeginMissingHoldsParams{At: p.now, AgentIds: ids})
		}); err != nil {
			return err
		}
	}
	q := p.s.q()
	read, err := q.ListQueueEntities(ctx)
	if err != nil {
		return err
	}
	es, projects := make([]store.Entity, len(read)), []string{}
	for i, e := range read {
		es[i] = listEntity(store.ListProjectEntityRowsRow(e))
		if !slices.Contains(projects, e.ProjectID) {
			projects = append(projects, e.ProjectID)
		}
	}
	rows, err := attach(ctx, q, es)
	if err != nil {
		return err
	}
	named, err := q.ProjectSlugs(ctx, projects)
	if err != nil {
		return err
	}
	p.slugs = map[string]string{}
	for _, n := range named {
		p.slugs[n.ID] = n.Slug
	}
	rooms, err := q.ListRoomEntities(ctx)
	if err != nil {
		return err
	}
	p.rooms = map[string]bool{}
	for _, id := range rooms {
		p.rooms[id] = true
	}
	if platform, err := q.GetProjectBySlug(ctx, caller.PlatformProject); err == nil {
		p.startRefined = platform.DeliveryStartRefined
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	had, err := q.CountItemsHad(ctx, ids)
	if err != nil {
		return err
	}
	for _, h := range had {
		p.worker(&h.AgentID).had = int(h.Items)
	}

	var free, lost []*row
	for _, e := range es {
		r := rows[e.ID]
		switch {
		case !isOpenOfAgent(e):
			free = append(free, r)
		case p.counted[strings.ToLower(deref(e.AssigneeID))]:
			p.inWork = append(p.inWork, r)
			if w := p.worker(e.AssigneeID); w != nil {
				w.open++
			}
		case e.AssigneeID != nil && !p.alive[strings.ToLower(*e.AssigneeID)]:
			lost = append(lost, r)
		}
	}
	back, err := p.takeBack(ctx, lost)
	if err != nil {
		return err
	}
	return p.sort(ctx, append(free, back...))
}

// takeBack takes the items of ended workers off them: an item that left VERIFIED
// after its worker's end, or whose AgentRemoved was not heard. The items of any
// other agent that is gone stay orphaned.
func (p *queuePass) takeBack(ctx context.Context, lost []*row) ([]*row, error) {
	if len(lost) == 0 {
		return nil, nil
	}
	list, err := p.s.D.Workers.Workers(ctx, true)
	if err != nil {
		p.s.D.Log.Warn("the ended workers could not be read, so their items stay theirs for now", "error", err)
		return nil, nil
	}
	ended := map[string]bool{}
	for _, w := range list.Workers {
		if w.State == workspaces.WorkerEnded {
			ended[strings.ToLower(w.ID)] = true
		}
	}
	var out []*row
	done := map[string]bool{}
	for _, r := range lost {
		id := strings.ToLower(*r.AssigneeID)
		if known, asked := ended[id]; !asked && len(list.Workers) >= workspaces.EndedWorkersMost {
			// The list has only the newest, so the agent itself is asked.
			a, err := p.s.D.Assignees.Agents.AgentByID(ctx, id)
			if err != nil {
				continue
			}
			known = a != nil && a.Kind == workspaces.KindWorker && a.Removed()
			ended[id] = known
		}
		if !ended[id] {
			continue
		}
		if !done[id] && !p.dry() {
			by := platform
			if err := p.s.unassignEnded(ctx, id, &by, true); err != nil {
				return nil, err
			}
		}
		done[id] = true
		p.did("%s goes back to the front of the queue: its worker %s has ended.", p.name(r), deref(r.Assignee))
		holderChange{verdict: clearHolder}.apply(&r.Entity, p.now)
		out = append(out, r)
	}
	return out, nil
}

// startable: r can be given out, but for what p.why knows of it. A REFINED item
// waits for whoever schedules it, but one that an agent left had come further, or
// its worker was to schedule it.
func (p *queuePass) startable(r *row, needs []need) bool {
	as := *r
	if r.Status == lifecycle.Refined && r.ReturnedAt != nil {
		as.Status = lifecycle.ReadyForDev
	}
	return isTakeable(&as, p.s.D.Clock(), needs) && (r.Status != lifecycle.Reported || p.set.StartAt == lifecycle.Reported)
}

// sort puts those of free that can start in their order: returned ones first,
// then as the backlog is.
func (p *queuePass) sort(ctx context.Context, free []*row) error {
	ids := make([]string, len(free))
	for i, r := range free {
		ids[i] = r.ID
	}
	q := p.s.q()
	var err error
	if p.needs, err = needsOf(ctx, q, ids); err != nil {
		return err
	}
	ends, err := q.ListGivenBack(ctx, ids)
	if err != nil {
		return err
	}
	p.gaveBack, p.begun = map[string][]store.ItemHold{}, map[string]bool{}
	for _, h := range ends {
		p.gaveBack[h.EntityID] = append(p.gaveBack[h.EntityID], h)
	}
	if err := p.noteNeedsMet(ctx, q); err != nil {
		return err
	}
	apart, err := p.apart(ctx, q, free...)
	if err != nil {
		return err
	}
	slices.SortFunc(free, func(a, b *row) int {
		if (a.ReturnedAt != nil) != (b.ReturnedAt != nil) {
			if a.ReturnedAt != nil {
				return -1
			}
			return 1
		}
		if backlogLess(a, b) {
			return -1
		}
		return 1
	})
	asked := p.memory.Others
	p.memory.Others = map[string]others{}
	for _, r := range free {
		if !p.startable(r, p.needs[r.ID]) {
			continue
		}
		if x, ok := asked[r.ID]; ok {
			p.memory.Others[r.ID] = x
		}
		why, err := p.why(ctx, r, apart[r.ID])
		if err != nil {
			return err
		}
		if why == "" {
			p.next = append(p.next, r)
			continue
		}
		p.holdUp(r, why)
	}
	return nil
}

func (p *queuePass) holdUp(r *row, why string) {
	it := p.item(r)
	it.Note = &why
	p.heldUp = append(p.heldUp, it)
}

// ofOthers is the reason to leave r to whoever works on it on an open branch
// external/<id> or external/<id>-…, in any project's repository: none that is
// live, withdrawn, or given up; "" for none. An answer of qits-release counts
// for so long. Without one only r is left alone, until there are too many of
// them in a pass.
func (p *queuePass) ofOthers(ctx context.Context, r *row, counts time.Duration) string {
	if x, ok := p.memory.Others[r.ID]; ok && p.now.Sub(x.At) < counts {
		return x.Why
	}
	if p.halted { // one that does not answer is not asked for each item
		return ""
	}
	asked, cancel := context.WithTimeout(ctx, othersWithin)
	defer cancel()
	branches, err := p.s.openExternalBranches(asked, p.name(r), r.ID)
	if err != nil {
		var u *assignees.Unavailable
		if errors.As(err, &u) { // its own text is about an assignee
			err = fmt.Errorf("%s: %w", u.System, u.Err)
		}
		if p.unanswered++; p.unanswered >= unansweredMost {
			p.halted = true
			p.note = fmt.Sprintf("It is not known which items others work on, so nothing is given out. That could not be read %d times, last for %s: %s",
				p.unanswered, p.name(r), err)
		}
		if !slices.ContainsFunc(p.before.HeldUp, func(x apigen.WorkQueueItem) bool {
			return x.QualifiedID == p.name(r) && deref(x.Note) == othersUnknown
		}) {
			p.s.D.Log.Warn("the queue leaves an item alone: whether others work on it could not be read", "item", p.name(r), "error", err)
		}
		return othersUnknown
	}
	why := ""
	if len(branches) > 0 {
		b := branches[0]
		why = fmt.Sprintf("others work on it, on the branch %s in %s, so it is left to them", b.Branch, b.Repository)
	}
	p.memory.Others[r.ID] = others{At: p.now, Why: why}
	return why
}

const othersUnknown = "it is not known whether others work on it"

// No status leads back to READY_FOR_DEV, so assigning it is the only way out.
const (
	begunByOthers = "work on it has begun, but no agent held it last. The queue leaves it alone, in case somebody is still on it. " +
		"To give it to a worker, assign it to that worker by hand"
	begunByAgent = "work on it has begun, and an agent held it last, so a worker goes on with it"
)

// apart are the reasons to leave items to people, by the item's id: past
// READY_FOR_DEV one that no agent held last, and one that was only just written.
func (p *queuePass) apart(ctx context.Context, q *store.Queries, rows ...*row) (map[string]string, error) {
	out, status, ids := map[string]string{}, map[string]string{}, []string{}
	for _, r := range rows {
		if r.ReturnedAt == nil && r.Status != lifecycle.ReadyForDev && r.Status != lifecycle.Refined {
			ids, status[r.ID] = append(ids, r.ID), r.Status
		}
	}
	past, err := q.ListQueuePast(ctx, ids)
	for _, e := range past {
		switch until := e.WrittenAt.Add(newFor); {
		case status[e.ID] != lifecycle.Reported && !e.OfAgent:
			out[e.ID] = begunByOthers
		case status[e.ID] != lifecycle.Reported:
			p.begun[e.ID] = true
		case status[e.ID] == lifecycle.Reported && until.After(p.now):
			out[e.ID] = "it is new: until " + instant(until) + " its author can state its needs or take it"
		}
	}
	return out, err
}

// why is the reason to leave r alone although it can start; "" for none. apart is
// that of the items for people.
func (p *queuePass) why(ctx context.Context, r *row, apart string) (string, error) {
	switch {
	case r.Status == lifecycle.Reported && p.rooms[r.ID]:
		return "it has a refinement room", nil
	case p.standing[strings.ToLower(p.name(r))]:
		return "an agent of its own stands on it", nil
	case r.Status == lifecycle.Refined && !p.startRefined:
		return "it is refined, and the workers may not schedule it: a person or an admin agent does", nil
	case apart != "":
		return apart, nil
	}
	if why := p.ofOthers(ctx, r, othersFor); why != "" {
		return why, nil
	}
	often := func(ends []store.ItemHold, most int) bool {
		return len(ends) >= most && ends[most-1].Until.After(p.now.Add(-returnsWithin))
	}
	all, ends := p.returns(r)
	most, met := returnsMost, " and none of its needs was met since"
	if !often(ends, most) {
		ends, most, met = all, returnsCap, ", though a need of it was met in between"
		if !often(ends, most) {
			return "", nil
		}
	}
	why := fmt.Sprintf("it was left to nobody %d times within a day%s, so the queue leaves it alone until %s",
		most, met, instant(ends[most-1].Until.Add(returnsWithin)))
	if p.dry() || ends[0].ToldAt != nil {
		return why, nil
	}
	var said *toldComment
	err := p.write(ctx, func(q *store.Queries) error {
		n, err := q.TellGivenBack(ctx, store.TellGivenBackParams{At: &p.now, ID: ends[0].ID})
		if err != nil || n == 0 {
			return err
		}
		said, err = p.s.writeToHolder(ctx, q, r.Entity, true, strings.ToUpper(why[:1])+why[1:]+
			". Look why it comes back, and assign it by hand or change it.")
		return err
	})
	if err == nil {
		p.s.announce(ctx, said)
	}
	return why, err
}

// end ends workers in two phases: first mandatory ends (unhealthy, at their
// item limit, unchosen, or long-held), then on an empty queue surplus idle
// workers beyond at least one warm below-threshold worker. It is always the
// orderly end.
func (p *queuePass) end(ctx context.Context) error {
	ids := make([]string, len(p.workers))
	for i, w := range p.workers {
		ids[i] = w.ID
	}
	made, err := p.s.byHand(ctx, p.s.q(), ids, p.now.Add(-handGrace), handCreate)
	if err != nil {
		return err
	}
	endWorker := func(w *queueWorker, reason string, unrun bool) error {
		if !p.dry() {
			// Somebody may have assigned it something by hand meanwhile.
			if n, err := p.s.q().CountOpenHeld(ctx, []string{w.ID}); err != nil {
				return err
			} else if n > 0 && !unrun {
				w.open = int(n)
				return nil
			}
			if _, err := p.s.D.Workers.EndWorker(ctx, w.ID, reason, false); err != nil {
				p.s.D.Log.Warn("a worker could not be ended; the next pass tries again", "worker", w.Name, "error", err)
				return nil
			}
		}
		if p.dry() {
			w.wouldEnd = w.State
		}
		w.State = workspaces.WorkerEnding
		if unrun && !p.dry() {
			if err := p.endedUnrun(ctx, w); err != nil {
				return err
			}
		}
		p.did("%s is ended. %s", w.Name, reason)
		return nil
	}

	// Phase 1: mandatory ends, always enforced even if this is the last worker.
	tried := map[string]bool{}
	for _, w := range p.workers {
		unrun := w.State == workspaces.WorkerStarted && w.trouble != ""
		if w.State == workspaces.WorkerEnding || w.open > 0 && !unrun {
			continue
		}
		reason := ""
		switch {
		case w.trouble != "":
			reason = strings.ToUpper(w.trouble[:1]) + w.trouble[1:] + "."
		case w.had >= p.set.perWorker:
			reason = "It has had its " + itemCount(p.set.perWorker) + ", and none is open."
		case !p.chosen(w) && p.now.Sub(w.CreatedAt) >= idleGrace && !made[w.ID]:
			reason = "It has no open item and gets none, as " + p.notChosen(w) + "."
		case p.longHeld(w) && !made[w.ID]:
			reason = "It has no open item and gets none for now. " + p.heldHarness(w) + "."
		default:
			continue
		}
		tried[w.ID] = true
		if err := endWorker(w, reason, unrun); err != nil {
			return err
		}
	}

	// Phase 2: on an empty queue, trim surplus idle workers while keeping at least
	// one healthy, chosen, below-threshold worker warm.
	if len(p.next) != 0 || p.unanswered != 0 {
		return nil
	}
	warmEligible := func(w *queueWorker) bool {
		return w.takes() && p.transitions[w.ID].ID == 0 && p.chosen(w) && !p.longHeld(w) && w.had < p.set.perWorker
	}
	idleEmpty := func(w *queueWorker) bool {
		return w.State != workspaces.WorkerEnding && !tried[w.ID] && w.open == 0 &&
			p.now.Sub(w.CreatedAt) >= idleGrace && !made[w.ID]
	}
	covered := false
	for _, w := range p.workers {
		if !idleEmpty(w) && warmEligible(w) {
			covered = true
			break
		}
	}
	var keep *queueWorker
	if !covered {
		for _, w := range p.workers {
			if idleEmpty(w) && warmEligible(w) && (keep == nil || p.betterWarm(w, keep)) {
				keep = w
			}
		}
	}
	for _, w := range p.workers {
		if !idleEmpty(w) || w == keep {
			continue
		}
		if err := endWorker(w, "It has no open item, and nothing in the queue can start.", false); err != nil {
			return err
		}
	}
	return nil
}

// betterWarm reports whether a is preferred over b as the warm worker kept on an empty queue.
func (p *queuePass) betterWarm(a, b *queueWorker) bool {
	if aUnheld, bUnheld := p.heldHarness(a) == "", p.heldHarness(b) == ""; aUnheld != bUnheld {
		return aUnheld
	}
	if aWorking, bWorking := a.State == workspaces.WorkerWorking, b.State == workspaces.WorkerWorking; aWorking != bWorking {
		return aWorking
	}
	if a.had != b.had {
		return a.had < b.had
	}
	if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
		return c > 0
	}
	return a.Name > b.Name
}

// assign gives the next items to the workers that have a place, whatever the
// number in work: that only holds back a new worker.
func (p *queuePass) assign(ctx context.Context) error {
	return p.giveTo(ctx, func(w *queueWorker) bool { return w.had < p.set.perWorker })
}

// giveTo gives the next items to the oldest workers with room, as long as there
// are any.
func (p *queuePass) giveTo(ctx context.Context, room func(w *queueWorker) bool) error {
	for {
		i, to := p.pick(room)
		if to == nil {
			return nil
		}
		r := p.next[i]
		p.next = slices.Delete(p.next, i, i+1)
		given, err := p.give(ctx, r, to)
		if err != nil {
			return err
		}
		if given {
			to.open++
			to.had++
			p.inWork = append(p.inWork, r)
			p.did("%s (%s) is assigned to %s.", p.name(r), quietLine(r.Title), to.Name)
		}
	}
}

// pick is the first of the next items that a worker with room did not give back,
// and that worker. An item goes back to who gave it back only for want of another
// worker and of another item: what replaces it is something else.
func (p *queuePass) pick(room func(w *queueWorker) bool) (int, *queueWorker) {
	if p.halted {
		return 0, nil
	}
	var free *queueWorker
	for _, w := range p.workers {
		if p.takes(w) && room(w) {
			free = w
			break
		}
	}
	if free == nil {
		return 0, nil
	}
	for i, r := range p.next {
		for _, w := range p.workers {
			if p.takes(w) && room(w) && !slices.ContainsFunc(p.gaveBack[r.ID], func(h store.ItemHold) bool { return strings.EqualFold(h.AgentID, w.ID) }) {
				return i, w
			}
		}
	}
	if len(p.next) == 0 {
		return 0, nil
	}
	return 0, free
}

// give assigns r to w, unless something changed since it was read: r is judged
// again under its lock.
func (p *queuePass) give(ctx context.Context, r *row, w *queueWorker) (given bool, err error) {
	to := holderChange{setHolder, assignees.Holder{Type: apigen.AssigneeTypeAgent.String(), ID: w.ID, Name: w.Name}}
	if p.dry() {
		to.apply(&r.Entity, p.now)
		return true, nil
	}
	// Asked again, as the branch may be new. Not in the transaction: it is a call.
	if why := p.ofOthers(ctx, r, 0); why != "" || p.halted {
		if why != "" {
			p.holdUp(r, why)
		}
		return false, nil
	}
	var before held
	err = p.write(ctx, func(q *store.Queries) error {
		if _, err := q.LockEntities(ctx, []string{r.ID}); err != nil {
			return err
		}
		cur, err := loadOne(ctx, q, r.ID)
		if err != nil || cur == nil {
			return err
		}
		needs, err := needsOf(ctx, q, []string{r.ID})
		if err != nil || !p.startable(cur, needs[r.ID]) {
			return err
		}
		if apart, err := p.apart(ctx, q, cur); err != nil || apart[r.ID] != "" {
			return err
		}
		// Its end or harness transition may have been asked for by hand since the workers were read; later
		// they say so themselves.
		if ending, err := p.s.byHand(ctx, q, []string{w.ID}, p.now.Add(-time.Minute), handEnd, handForce); err != nil || ending[w.ID] {
			return err
		}
		if _, err := q.GetActiveWorkerTransition(ctx, w.ID); err == nil {
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if room, err := p.s.roomRefining(ctx, cur); err != nil || room != nil {
			return err
		}
		now := p.s.D.Clock()
		before = heldBy(cur.Entity)
		to.apply(&cur.Entity, now)
		cur.UpdatedAt = now
		if err := save(ctx, q, cur.Entity); err != nil {
			return err
		}
		if err := saveHolder(ctx, q, cur.Entity); err != nil {
			return err
		}
		by := platform
		if err := auditRow(ctx, q, now, cur, cur.ID, "UPDATE", &by); err != nil {
			return err
		}
		r.Entity, given = cur.Entity, true
		return nil
	})
	if err != nil || !given {
		return false, err
	}
	by := platform
	p.s.announceAssigned(ctx, r.Entity, before, &by, func() *string { return &by })
	p.s.hint(r.ProjectID, hints.TopicOf(r.Archetype))
	return true, nil
}

// create makes a worker when items wait, none has a place and few are in work, and
// gives it its first items. While no node has room for one, the worker created last
// gets more.
func (p *queuePass) create(ctx context.Context) error {
	if len(p.next) == 0 || p.halted {
		return nil
	}
	if p.busy() > p.set.newWorkerAt {
		return nil
	}
	turn := p.turn()
	for _, w := range p.workers {
		// One that cannot start would make a second one, and a third.
		if w.State == workspaces.WorkerStarted && p.chosen(w) && w.WaitsForQuota == nil && (w.StartRefusal == "" || harnessOf(w.Worker).String() == turn.next) {
			p.note = w.Name + " was created and has not run yet, so no further worker is created"
			if w.StartRefusal != "" {
				p.note += ". It does not start: " + w.StartRefusal
			}
			return nil
		}
		if w.State == workspaces.WorkerWorking && w.StartRefusal != "" && harnessOf(w.Worker).String() == turn.next {
			p.note = doesNotStart(w)
			return nil
		}
	}
	if turn.failed != nil {
		p.note = turn.failed.note
		return p.refill(ctx)
	}
	if !p.enabled {
		p.note = "Creating workers is switched off in qits-workspaces"
		if !p.dry() {
			return nil
		}
	}
	if why := turn.refusal(); why != "" {
		p.note = why + ". So no further worker is created"
		return p.refill(ctx)
	}
	if active, canJoin := p.activeWorkerWorkspaces(); active > p.set.maxWorkerWorkspaces || (active == p.set.maxWorkerWorkspaces && !canJoin) {
		switch {
		case active > p.set.maxWorkerWorkspaces:
			p.note = fmt.Sprintf("%d worker workspaces are active (limit %d), so no further worker workspace is created", active, p.set.maxWorkerWorkspaces)
		case p.set.maxWorkerWorkspaces == 1:
			p.note = "1 of 1 worker workspace is active, so no further worker workspace is created"
		default:
			p.note = fmt.Sprintf("%d of %d worker workspaces are active, so no further worker workspace is created", active, p.set.maxWorkerWorkspaces)
		}
		return nil
	}
	made, full, err := p.newWorker(ctx)
	switch {
	case err != nil:
		return err
	case made != nil:
		return p.assign(ctx)
	case !full:
		return nil
	}
	if p.handOverLingering(ctx) {
		return nil
	}
	return p.refill(ctx)
}

// activeWorkerWorkspaces counts the distinct workspaces currently occupied by
// live (STARTED, WORKING, ENDING) workers, and reports whether a new worker
// could still join an existing shared workspace without creating a new one
// (qits-6150).
func (p *queuePass) activeWorkerWorkspaces() (count int, canJoin bool) {
	type wsInfo struct {
		workers  int
		joinable bool
	}
	byWS := map[int64]*wsInfo{}
	unplaced := 0
	for _, w := range p.workers {
		if w.State == workspaces.WorkerEnded {
			continue
		}
		if w.WorkspaceID == nil {
			unplaced++
			continue
		}
		info := byWS[*w.WorkspaceID]
		if info == nil {
			info = &wsInfo{}
			byWS[*w.WorkspaceID] = info
		}
		info.workers++
		if w.State != workspaces.WorkerEnding && w.StartRefusal == "" {
			info.joinable = true
		}
	}
	count = len(byWS) + unplaced
	if p.set.perWorkspace > 1 {
		for _, info := range byWS {
			if info.workers < p.set.perWorkspace && info.joinable {
				canJoin = true
				break
			}
		}
	}
	return count, canJoin
}

// handOverLingering cleanly hands over and ends the oldest older working worker
// holding fewer than lingeringOpenLimit open items when capacity blocks spawning
// a new worker (qits-5889). It returns true when it handled the capacity refusal
// (or is waiting for an already-ending worker) so create skips refill.
func (p *queuePass) handOverLingering(ctx context.Context) bool {
	for _, w := range p.workers {
		if w.State == workspaces.WorkerEnding {
			p.note = strings.TrimSuffix(p.note, ".") + ". " + w.Name + " is already ending to free capacity"
			return true
		}
	}
	if len(p.workers) < 2 {
		return false
	}
	var target *queueWorker
	for _, w := range p.workers[:len(p.workers)-1] {
		if w.State == workspaces.WorkerWorking && !w.Stopped() && w.open > 0 && w.open < lingeringOpenLimit &&
			w.WaitsForQuota == nil && p.transitions[w.ID].ID == 0 {
			target = w
			break
		}
	}
	if target == nil {
		return false
	}
	reason := fmt.Sprintf("Capacity is needed for a new worker, and it has only %s open.", itemCount(target.open))
	if p.dry() {
		target.wouldEnd = target.State
		target.State = workspaces.WorkerEnding
		p.did("%s would be ended to free capacity. %s", target.Name, reason)
		p.note = strings.TrimSuffix(p.note, ".") + ". " + target.Name + " would be ended to free capacity"
		return true
	}
	if _, err := p.s.D.Workers.EndWorker(ctx, target.ID, reason, false); err != nil {
		p.s.D.Log.Warn("could not end lingering worker to free capacity; the next pass tries again",
			"worker", target.Name, "open", target.open, "error", err)
		return true
	}
	target.State = workspaces.WorkerEnding
	p.did("%s is ended to free capacity. %s", target.Name, reason)
	p.note = strings.TrimSuffix(p.note, ".") + ". " + target.Name + " is ending to free capacity"
	return true
}

// refill gives the newest worker that takes items more than its number, while
// there is no new one, so that the older workers can finish their items and end.
func (p *queuePass) refill(ctx context.Context) error {
	var newest *queueWorker
	older := false
	for _, w := range p.workers {
		if p.takes(w) && w.open > 0 {
			if newest != nil {
				older = true
			}
			newest = w
		}
	}
	if newest != nil {
		if err := p.giveTo(ctx, func(w *queueWorker) bool { return w == newest && w.open < refillTo }); err != nil {
			return err
		}
	}
	if len(p.next) == 0 {
		p.note = ""
	} else if older && !p.halted {
		p.note = strings.TrimSuffix(p.note, ".") + ". Only " + newest.Name + " gets more, so that the older ones can end"
	}
	return nil
}

// room is how the capacity for workers reads now; "" when it cannot be read.
func (p *queuePass) room(ctx context.Context) (reading string, grantable int) {
	if p.s.D.Capacity == nil {
		return "", -1
	}
	c, err := p.s.D.Capacity.Capacity(ctx, systemleases.WorkspaceSlot)
	if err != nil || c == nil {
		return "", -1
	}
	parts := []string{}
	for _, t := range c.Targets {
		parts = append(parts, fmt.Sprintf("%s %d %d", t.Name, t.Held, t.Grantable))
	}
	slices.Sort(parts)
	return fmt.Sprintf("%d %d; %s", c.Grantable, c.Queued, strings.Join(parts, ", ")), c.Grantable
}

const noRoom = "No node has a place for another worker: "

// newWorker asks for a worker. full: no node has a place for one, now or when
// that was last asked and nothing changed since.
func (p *queuePass) newWorker(ctx context.Context) (made *queueWorker, full bool, err error) {
	room, grantable := p.room(ctx)
	if room != "" && p.set.perWorkspace > 1 {
		// A place beside other workers comes and goes without the capacity.
		room += fmt.Sprintf("; %d workers, %d share", len(p.workers), p.set.perWorkspace)
	}
	if p.dry() {
		if grantable == 0 && p.set.perWorkspace == 1 { // else it may join another one
			p.note = noRoom + "the capacity is used up"
			return nil, true, nil
		}
		w := workspaces.Worker{Name: "the new worker", State: workspaces.WorkerStarted, CreatedAt: p.now, Harness: p.turn().next}
		p.did("A new worker is created%s: %s, and no worker has a free place.", p.madeWith(w), inWorkCount(p.busy()))
		return p.joinNew(w), false, nil
	}
	if at := p.stored.RefusedAt; at != nil && p.now.Before(at.Add(refusedFor)) && (room == "" || room == deref(p.stored.RefusedRoom)) {
		p.note = noRoom + deref(p.stored.RefusedWhy)
		return nil, true, nil
	}
	// The key is stored before it is used, so that a lost answer or a restart
	// asks for the same worker again.
	key, harness := deref(p.stored.RequestKey), p.turn().next
	for range 2 {
		if key == "" {
			key = newID()
			if err := p.write(ctx, func(q *store.Queries) error { return q.SetQueueRequestKey(ctx, &key) }); err != nil {
				return nil, false, err
			}
		}
		w, err := p.s.D.Workers.CreateWorker(ctx, p.set.Prompt, key, p.set.perWorkspace, harness, p.set.perWorker)
		var refused *workspaces.WorkerRefused
		switch {
		case ctx.Err() != nil:
			return nil, false, ctx.Err()
		case errors.As(err, &refused) && refused.ForWant():
			p.note = noRoom + refused.Message
			if p.stored.RefusedWhy == nil { // said once, until one is made
				p.s.D.Log.Warn("the queue gets no further worker; it asks again when the capacity changes", "code", refused.Code,
					"why", refused.Message)
			}
			return nil, true, p.write(ctx, func(q *store.Queries) error {
				return q.SetQueueRefusal(ctx, store.SetQueueRefusalParams{RefusedWhy: &refused.Message, RefusedAt: &p.now, RefusedRoom: blankToNil(&room)})
			})
		case err != nil:
			p.note = "No further worker was created: " + err.Error()
			return nil, false, nil
		case p.worker(&w.ID) != nil || w.State != workspaces.WorkerStarted && w.State != workspaces.WorkerWorking:
			key = "" // its worker was made before: the key is used up
			continue
		}
		if err := p.write(ctx, func(q *store.Queries) error {
			if err := q.SetQueueRequestKey(ctx, nil); err != nil {
				return err
			}
			return q.SetQueueRefusal(ctx, store.SetQueueRefusalParams{})
		}); err != nil {
			return nil, false, err
		}
		if made := harnessOf(w).String(); made != harness {
			// An older qits-workspaces knows Claude Code alone: asking on would make one after the other.
			p.memory.NeverRanBy[harness] = failedRun{At: p.now, Told: p.memory.NeverRanBy[harness].Told, Instead: made}
		}
		p.did("%s is created%s: %s, and no worker has a free place.", w.Name, p.madeWith(w), inWorkCount(p.busy()))
		return p.joinNew(w), false, nil
	}
	p.note = "No further worker was created: qits-workspaces answered a new request with an old worker"
	return nil, false, nil
}

func (p *queuePass) item(r *row) apigen.WorkQueueItem {
	return apigen.WorkQueueItem{QualifiedID: p.name(r), Archetype: r.Archetype, Title: r.Title, Status: r.Status, Priority: r.Priority,
		Returned: r.ReturnedAt != nil, Holder: r.Assignee, HolderID: r.AssigneeID, Note: nil}
}

func (p *queuePass) items(rows []*row, most int) []apigen.WorkQueueItem {
	out := []apigen.WorkQueueItem{}
	for _, r := range rows[:min(most, len(rows))] {
		out = append(out, p.item(r))
	}
	return out
}

// nextItems are those of p.next that the page names. What tells one that has begun
// from those in heldUp is its note.
func (p *queuePass) nextItems() []apigen.WorkQueueItem {
	out := p.items(p.next, queueListMost)
	for i := range out {
		if p.begun[p.next[i].ID] {
			out[i].Note = ptrTo(begunByAgent)
		}
	}
	return out
}

// noWork is why the worker gets no more items; nil when it does.
func (p *queuePass) noWork(w *queueWorker) *string {
	why := ""
	switch {
	case w.wouldEnd != "":
		why = "the queue would end it"
	case p.transitions[w.ID].ID != 0:
		why = "it is transitioning to " + agentdefaults.HarnessDisplayName(p.transitions[w.ID].TargetHarness)
	case w.State == workspaces.WorkerEnding:
		why = cmp.Or(w.HeldBecause, "it is finishing")
	case w.StartRefusal != "":
		why = "it does not start: " + w.StartRefusal
	case w.Stopped():
		why = "it is stopped"
	case w.trouble != "":
		why = w.trouble
	case w.had >= p.set.perWorker:
		why = "it has had its " + itemCount(p.set.perWorker)
	case !p.chosen(w):
		why = p.notChosen(w)
	case w.WaitsForQuota != nil:
		why = "it waits for " + quotaWait(*w.WaitsForQuota)
	default:
		why = p.heldHarness(w)
	}
	return blankToNil(&why)
}

// noteRefined says when items that no worker may schedule take the places.
func (p *queuePass) noteRefined() {
	n := 0
	for _, r := range p.inWork {
		if r.Status == lifecycle.Refined && p.worker(r.AssigneeID) != nil {
			n++
		}
	}
	if n > 0 && !p.startRefined && p.note == "" && len(p.next) > 0 {
		p.note = fmt.Sprintf("%d of the %d items in work are refined, and the workers may not schedule them: a person or an admin agent does",
			n, len(p.inWork))
	}
}

func itemCount(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

func inWorkCount(n int) string {
	if n == 1 {
		return "1 item is in work"
	}
	return itemCount(n) + " are in work"
}

// nextWorker says at how many items in work the next worker is created.
func (p *queuePass) nextWorker() string {
	switch n := p.set.newWorkerAt; n {
	case 0:
		return "The next worker comes when none is."
	case 1:
		return "The next worker comes when 1 or none is."
	default:
		return fmt.Sprintf("The next worker comes when %d or fewer are.", n)
	}
}

// report stores what the pass saw and did for the page, and logs what is new.
func (p *queuePass) report(ctx context.Context) error {
	nextWorker := p.comesNext(p.note)
	p.noteRefined()
	said := p.note != "" && !strings.Contains(deref(p.before.Note), strings.TrimSuffix(p.note, "."))
	if p.note == "" && len(p.next) > 0 && p.busy() > p.set.newWorkerAt {
		p.note = inWorkCount(p.busy()) + ". " + p.nextWorker()
	}
	notes := p.troubles
	if p.note != "" {
		notes = append([]string{p.note}, notes...)
	}
	for i := range len(notes) - 1 {
		notes[i] = strings.TrimSuffix(notes[i], ".")
	}
	note := strings.Join(notes, ". ")
	out := apigen.WorkQueue{Mode: p.mode, PassedAt: &p.now, Settings: p.set.shown(), Open: int32(len(p.inWork)), Note: blankToNil(&note),
		Items: p.items(p.inWork, len(p.inWork)), Workers: []apigen.WorkQueueWorker{}, Next: p.nextItems(),
		NextWorker: nextWorker, Quotas: p.quota.shown,
		Waiting: int32(len(p.next)), HeldUp: append([]apigen.WorkQueueItem{}, p.heldUp[:min(queueListMost, len(p.heldUp))]...),
		Actions: []apigen.WorkQueueAction{}}
	for _, w := range p.workers {
		row := apigen.WorkQueueWorker{ID: w.ID, Name: w.Name, Harness: harnessOf(w.Worker), State: cmp.Or(w.wouldEnd, w.State), Open: int32(w.open), Had: int32(w.had), Note: p.noWork(w),
			WaitsFor: nil, WaitsSince: nil, TransitionTarget: nil, TransitionStatus: nil}
		if tr, ok := p.transitions[w.ID]; ok {
			if h, err := apigen.ParseAgentHarness(tr.TargetHarness); err == nil {
				row.TransitionTarget = &h
			}
			status := tr.Status
			row.TransitionStatus = &status
		}
		if wait := p.waits[w.ID]; wait != nil {
			since := wait.CreatedAt.UTC()
			row.WaitsFor, row.WaitsSince = &wait.Label, &since
		}
		if q := w.WaitsForQuota; q != nil {
			row.WaitsFor, row.WaitsSince = ptrTo(quotaWait(*q)), &q.Since
		}
		out.Workers = append(out.Workers, row)
	}
	texts := func(actions []apigen.WorkQueueAction) string {
		var b strings.Builder
		for _, a := range actions {
			b.WriteString(a.Text + "\n")
		}
		return b.String()
	}
	if p.dry() {
		out.Actions = append([]apigen.WorkQueueAction{}, p.actions...)
		if t := texts(p.actions); t != "" && t != texts(p.before.Actions) {
			p.s.D.Log.Info("the queue is in the dry mode and only says what it would do", "actions", t)
		}
	} else {
		for _, a := range p.actions {
			p.s.D.Log.Info("the queue: " + a.Text)
		}
		slices.Reverse(p.actions)
		all := append(p.actions, p.before.Actions...)
		out.Actions = append([]apigen.WorkQueueAction{}, all[:min(queueListMost, len(all))]...)
	}
	// A refusal for want of room is said when it comes (newWorker).
	if said && !strings.HasPrefix(p.note, noRoom) {
		p.s.D.Log.Warn("the queue gives out no more although items wait", "why", p.note, "waiting", len(p.next))
	}
	return p.keep(ctx, out)
}

func (p *queuePass) keep(ctx context.Context, report apigen.WorkQueue) error {
	p.memory.Parked = p.parked()
	return p.write(ctx, func(q *store.Queries) error { return p.store(ctx, q, report) })
}
