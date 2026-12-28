package work

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// What people set and do about the queue by hand (qits-5552): its mode and its
// numbers, and the workers they make and end. The page talks to this service
// alone; what is about a worker is passed on to qits-workspaces.

const (
	// The defaults: what a worker gets, and at how many items in work the next one
	// is created. So they come in batches, and at most 15 are in work.
	perWorker   = 10
	newWorkerAt = 5

	perWorkerTo    = 50
	perWorkspace   = 1
	perWorkspaceTo = 10
	keyMost        = 100
	reasonMost     = 500
)

// queueSet are the queue's settings: those set by hand, else the defaults, and
// what project.yml says of the workers.
type queueSet struct {
	config.Workers
	mode apigen.WorkQueueMode
	// perWorker is how many items the queue gives one worker in its life,
	// newWorkerAt at how many in work the next one is created.
	perWorker, newWorkerAt, perWorkspace int
	// harnesses are those of new workers, in the order of their turns.
	harnesses []string
	by        *string
	at        *time.Time
}

func (w queueSet) shown() apigen.WorkQueueSettings {
	return apigen.WorkQueueSettings{Harnesses: enum.All(apigen.ParseAgentHarness, w.harnesses), NewWorkerAt: int32(w.newWorkerAt), WorkersPerWorkspace: int32(w.perWorkspace), ChangedBy: w.by, ChangedAt: w.at,
		PerWorker: int32(w.perWorker), StartAt: w.StartAt}
}

func (s Service) queueSettings(ctx context.Context, q *store.Queries) (queueSet, error) {
	out := queueSet{Workers: config.DefaultWorkers, mode: apigen.WorkQueueModeOff, perWorker: perWorker, newWorkerAt: newWorkerAt, perWorkspace: perWorkspace, harnesses: claudeAlone}
	stored, err := q.GetWorkQueue(ctx)
	if err != nil {
		return out, err
	}
	if len(stored.Settings) > 0 && json.Unmarshal(stored.Settings, &out.Workers) != nil {
		out.Workers = config.DefaultWorkers
	}
	set, err := q.GetQueueSetting(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if out.mode, err = apigen.ParseWorkQueueMode(set.Mode); err != nil {
		return out, err
	}
	at := set.ChangedAt.UTC()
	out.perWorker, out.newWorkerAt, out.perWorkspace = int(set.PerWorker), int(set.NewWorkerAt), int(set.WorkersPerWorkspace)
	out.harnesses = set.Harnesses
	out.by, out.at = &set.ChangedByName, &at
	return out, nil
}

// requireQueueKeeper: people with the admin role, admin agents and the platform's
// desk. The desk of one project serves only that one.
func requireQueueKeeper(c caller.Caller) error {
	if c.HasAny(caller.Admin, caller.AdminAgent) || c.IsPlatformDesk() {
		return nil
	}
	return forbidden("The queue and its workers serve every project: only qits:admin, qits:admin-agent and the platform's desk change them.")
}

// setQueue is PATCH /work/queue.
func (s Service) setQueue(ctx context.Context, c caller.Caller, change apigen.WorkQueueChange) error {
	if err := requireQueueKeeper(c); err != nil {
		return err
	}
	if change.Mode == (apigen.WorkQueueMode{}) && change.PerWorker == nil && change.NewWorkerAt == nil && change.WorkersPerWorkspace == nil && change.Harnesses == nil {
		return badRequest("Nothing to set: name mode, perWorker, newWorkerAt, workersPerWorkspace or harnesses.")
	}
	for name, x := range map[string]struct {
		n           *int32
		least, most int32
	}{"perWorker": {change.PerWorker, 1, perWorkerTo}, "newWorkerAt": {change.NewWorkerAt, 0, perWorkerTo - 1},
		"workersPerWorkspace": {change.WorkersPerWorkspace, 1, perWorkspaceTo}} {
		if x.n != nil && (*x.n < x.least || *x.n > x.most) {
			return badRequest(fmt.Sprintf("%s must be from %d to %d", name, x.least, x.most))
		}
	}
	var harnesses []string
	for _, h := range change.Harnesses {
		if slices.Contains(harnesses, h.String()) {
			return badRequest("harnesses names " + h.String() + " twice")
		}
		harnesses = append(harnesses, h.String())
	}
	if change.Harnesses != nil && len(harnesses) == 0 {
		return badRequest("harnesses must name at least one harness")
	}
	err := s.inTx(ctx, func(q *store.Queries) error {
		// Changes wait for each other here; and a pass that runs now writes nothing
		// more, so that OFF is off at once.
		if _, err := q.BeginQueuePass(ctx); err != nil {
			return err
		}
		is, err := s.queueSettings(ctx, q)
		if err != nil {
			return err
		}
		to := is
		if change.Mode != (apigen.WorkQueueMode{}) {
			to.mode = change.Mode
		}
		if change.PerWorker != nil {
			to.perWorker = int(*change.PerWorker)
		}
		if change.NewWorkerAt != nil {
			to.newWorkerAt = int(*change.NewWorkerAt)
		}
		if change.WorkersPerWorkspace != nil {
			to.perWorkspace = int(*change.WorkersPerWorkspace)
		}
		if harnesses != nil {
			to.harnesses = harnesses
		}
		if to.newWorkerAt >= to.perWorker {
			return badRequest(fmt.Sprintf("newWorkerAt (%d) must be lower than perWorker (%d): the next worker comes when that many items are left in work.",
				to.newWorkerAt, to.perWorker))
		}
		if reflect.DeepEqual(to, is) {
			return nil
		}
		s.D.Log.Info("the queue was set", "by", c.Name(), "mode", to.mode.String(), "perWorker", to.perWorker, "newWorkerAt", to.newWorkerAt, "workersPerWorkspace", to.perWorkspace,
			"harnesses", to.harnesses)
		return q.AddQueueSetting(ctx, store.AddQueueSettingParams{Mode: to.mode.String(), PerWorker: int32(to.perWorker), NewWorkerAt: int32(to.newWorkerAt),
			WorkersPerWorkspace: int32(to.perWorkspace), ChangedBy: c.Name(), ChangedByName: displayName(c), ChangedAt: s.D.Clock(), Harnesses: to.harnesses})
	})
	if err == nil {
		// The texts that speak of the queue; it is set also when the caller has gone.
		agentconfig.Service{D: s.D}.FollowQueue(context.WithoutCancel(ctx))
	}
	return err
}

// The actions of worker_by_hand.
const (
	handCreate = "CREATE"
	handEnd    = "END"
	handForce  = "FORCE"
)

// unanswered is what qits-workspaces refused, handed through, or a 503.
func unanswered(what string, err error) error {
	var refused *workspaces.WorkerRefused
	if errors.As(err, &refused) {
		switch refused.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict:
			return &app.HTTPError{Status: refused.Status, Message: refused.Message, Code: refused.Code}
		case http.StatusServiceUnavailable:
			return &app.HTTPError{Status: refused.Status, Message: refused.Message, Code: refused.Code}
		}
	}
	return app.Errorf(http.StatusServiceUnavailable, "%s: %v", what, err)
}

func noWorkers() error {
	return app.Errorf(http.StatusServiceUnavailable, "This service has no qits-workspaces, so there are no workers.")
}

// workers is GET /workers.
func (s Service) workers(ctx context.Context) (apigen.PlatformWorkers, error) {
	out := apigen.PlatformWorkers{Enabled: false, Workers: []apigen.PlatformWorker{}}
	if s.D.Workers == nil {
		return out, noWorkers()
	}
	list, err := s.D.Workers.Workers(ctx, false)
	if err != nil {
		return out, unanswered("qits-workspaces did not say which workers there are", err)
	}
	slices.SortStableFunc(list.Workers, func(a, b workspaces.Worker) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Name, b.Name))
	})
	out.Enabled = list.Enabled
	out.Workers, err = s.shownWorkers(ctx, list.Workers...)
	return out, err
}

func (s Service) shownWorkers(ctx context.Context, workers ...workspaces.Worker) ([]apigen.PlatformWorker, error) {
	ids := make([]string, len(workers))
	for i, w := range workers {
		ids[i] = strings.ToLower(w.ID)
	}
	held, err := s.q().ListOpenHeld(ctx, ids)
	if err != nil {
		return nil, err
	}
	byHand, err := s.q().ListWorkersByHand(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := []apigen.PlatformWorker{}
	for i, w := range workers {
		x := apigen.PlatformWorker{ID: w.ID, Name: w.Name, Harness: harnessOf(w), State: w.State, RunState: w.RunState, Activity: blankToNil(&w.Activity), Node: blankToNil(&w.Node),
			CreatedAt: w.CreatedAt, CreatedBy: nil, EndingAt: w.EndingAt, EndingBy: nil, HeldBecause: blankToNil(&w.HeldBecause),
			LeftOver: blankToNil(&w.LeftOver), StartRefusal: blankToNil(&w.StartRefusal), LastActivityAt: w.LastActivityAt, WaitsForQuota: nil, OpenItems: []apigen.WorkQueueItem{}}
		if q := w.WaitsForQuota; q != nil {
			x.WaitsForQuota = &apigen.WorkerQuotaWait{Since: q.Since, Until: q.Until, Window: blankToNil(&q.Window)}
		}
		for _, h := range byHand {
			switch {
			case h.AgentID != ids[i]:
			case h.Action == handCreate:
				x.CreatedBy = &h.ByName
			default:
				x.EndingBy = &h.ByName
			}
		}
		for _, e := range held {
			if deref(e.AssigneeID) == ids[i] {
				x.OpenItems = append(x.OpenItems, apigen.WorkQueueItem{QualifiedID: renderQualified(e.ProjectSlug, e.Number), Archetype: e.Archetype,
					Title: e.Title, Status: e.Status, Priority: e.Priority, Returned: false, Holder: e.Assignee, HolderID: e.AssigneeID, Note: nil})
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// createWorkerByHand is POST /workers. That other workers have not run yet holds
// back the queue, not a person.
func (s Service) createWorkerByHand(ctx context.Context, c caller.Caller, key string) (none apigen.PlatformWorker, _ error) {
	if err := requireQueueKeeper(c); err != nil {
		return none, err
	}
	if len(key) > keyMost {
		return none, badRequest(fmt.Sprintf("requestKey must have at most %d characters", keyMost))
	}
	if s.D.Workers == nil {
		return none, noWorkers()
	}
	set, err := s.queueSettings(ctx, s.q())
	if err != nil {
		return none, err
	}
	handCreation.Lock()
	defer handCreation.Unlock()
	turn, err := s.askTurn(ctx, set.harnesses)
	if err != nil {
		return none, err
	}
	if why := turn.refusal(); why != "" {
		return none, noHarness(why)
	}
	// Never a key of the queue's own.
	w, err := s.D.Workers.CreateWorker(ctx, set.Prompt, "hand-"+cmp.Or(strings.TrimSpace(key), newID()), set.perWorkspace, turn.next)
	if err != nil {
		return none, unanswered("Whether a worker was created is not known; the list of workers shows it", err)
	}
	// It is there, so that is written also when the caller has gone.
	ctx = context.WithoutCancel(ctx)
	known, err := s.q().ListWorkersByHand(ctx, []string{w.ID})
	if err == nil && !slices.ContainsFunc(known, func(h store.WorkerByHand) bool { return h.Action == handCreate }) {
		_, err = s.q().AddWorkerByHand(ctx, store.AddWorkerByHandParams{AgentID: w.ID, Action: handCreate, By: c.Name(), ByName: displayName(c), At: s.D.Clock()})
	}
	if err != nil {
		return none, err
	}
	s.D.Log.Info("a worker was created by hand", "worker", w.Name, "id", w.ID, "harness", harnessOf(w), "by", c.Name())
	shown, err := s.shownWorkers(ctx, w)
	if err != nil {
		return none, err
	}
	return shown[0], nil
}

// endWorkerByHand is POST /workers/{workerId}/end.
func (s Service) endWorkerByHand(ctx context.Context, c caller.Caller, id, reason string, force bool) (none apigen.PlatformWorker, _ error) {
	if err := requireQueueKeeper(c); err != nil {
		return none, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > reasonMost {
		return none, badRequest(fmt.Sprintf("reason must have at most %d characters", reasonMost))
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !uuidShape.MatchString(id) {
		return none, app.Errorf(http.StatusNotFound, "No such worker: %s", id)
	}
	if s.D.Workers == nil {
		return none, noWorkers()
	}
	// Before the end: one by force takes them off it at once.
	before, err := s.shownWorkers(ctx, workspaces.Worker{ID: id})
	if err != nil {
		return none, err
	}
	action := handEnd
	if force {
		action = handForce
	}
	// First, so that a pass that runs now gives it nothing more, and AgentRemoved,
	// which may come before the answer, finds it.
	noted, err := s.q().AddWorkerByHand(ctx, store.AddWorkerByHandParams{AgentID: id, Action: action, By: c.Name(), ByName: displayName(c),
		Reason: reason, At: s.D.Clock()})
	if err != nil {
		return none, err
	}
	told := "Ended by hand by " + displayName(c) + "."
	if reason != "" {
		told += " " + reason
	}
	ctx = context.WithoutCancel(ctx)
	w, err := s.D.Workers.EndWorker(ctx, id, told, force)
	if err != nil {
		var refused *workspaces.WorkerRefused
		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			if err := s.q().DeleteWorkerByHand(ctx, noted); err != nil {
				s.D.Log.Warn("the refused end of a worker stays noted", "id", id, "error", err)
			}
		}
		return none, unanswered("Whether the worker ends is not known; send it again", err)
	}
	s.D.Log.Info("the end of a worker was asked for by hand", "worker", w.Name, "id", id, "by", c.Name(), "force", force, "reason", reason)
	shown, err := s.shownWorkers(ctx, w)
	if err != nil {
		return none, err
	}
	shown[0].OpenItems = before[0].OpenItems
	return shown[0], nil
}

// byHand are the workers that somebody made (action CREATE), or asked to end
// since then.
func (s Service) byHand(ctx context.Context, q *store.Queries, ids []string, since time.Time, actions ...string) (map[string]bool, error) {
	out := map[string]bool{}
	rows, err := q.ListWorkersByHand(ctx, ids)
	for _, h := range rows {
		if slices.Contains(actions, h.Action) && h.At.After(since) {
			out[h.AgentID] = true
		}
	}
	return out, err
}
