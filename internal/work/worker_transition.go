package work

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Worker harness transition statuses (qits-5988).
const (
	transitionStatusEnding    = "ENDING"
	transitionStatusSpawning  = "SPAWNING"
	transitionStatusCompleted = "COMPLETED"
	transitionStatusFailed    = "FAILED"
)

// workerTransitionMu serializes completing transitions within one replica so
// AgentRemoved and queuePass do not race to spawn the replacement worker.
var workerTransitionMu sync.Mutex

// resolveWorkerTransitionTarget resolves exactly one of target ("harness:CLAUDE" or "harness:AGY")
// or deprecated harness into an AgentHarness.
func resolveWorkerTransitionTarget(req apigen.TransitionPlatformWorker) (apigen.AgentHarness, error) {
	target := strings.TrimSpace(req.Target)
	hasTarget := target != ""
	hasHarness := req.Harness != nil && !req.Harness.IsZero()
	switch {
	case hasTarget && hasHarness:
		return apigen.AgentHarness{}, badRequest("specify either target or harness, not both")
	case !hasTarget && !hasHarness:
		return apigen.AgentHarness{}, badRequest("target or harness is required")
	case hasHarness:
		return *req.Harness, nil
	default:
		prefix, value, ok := strings.Cut(target, ":")
		if !ok || prefix != "harness" {
			return apigen.AgentHarness{}, badRequest("target must be a harness target (e.g. harness:CLAUDE or harness:AGY)")
		}
		h, err := apigen.ParseAgentHarness(value)
		if err != nil {
			return apigen.AgentHarness{}, badRequest("unknown harness target: " + target)
		}
		return h, nil
	}
}

// transitionWorkerByHand is POST /projects/api/workers/{workerId}/transition.
func (s Service) transitionWorkerByHand(ctx context.Context, c caller.Caller, id string, req apigen.TransitionPlatformWorker) (none apigen.PlatformWorker, _ error) {
	if !c.Has(caller.System) {
		if err := requireQueueKeeper(c); err != nil {
			return none, err
		}
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > reasonMost {
		return none, badRequest(fmt.Sprintf("reason must have at most %d characters", reasonMost))
	}
	targetHarness, err := resolveWorkerTransitionTarget(req)
	if err != nil {
		return none, err
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !uuidShape.MatchString(id) {
		return none, app.Errorf(http.StatusNotFound, "No such worker: %s", id)
	}
	if s.D.Workers == nil {
		return none, noWorkers()
	}
	list, err := s.D.Workers.Workers(ctx, false)
	if err != nil {
		return none, unanswered("qits-workspaces did not say which workers there are", err)
	}
	var target *workspaces.Worker
	for i := range list.Workers {
		if strings.EqualFold(list.Workers[i].ID, id) {
			target = &list.Workers[i]
			break
		}
	}
	if target == nil {
		return none, app.Errorf(http.StatusNotFound, "No such worker: %s", id)
	}
	requestedBy, requestedByName := c.Name(), displayName(c)
	if c.Has(caller.System) {
		if forwarded := strings.TrimSpace(req.RequestedBy); forwarded != "" {
			requestedBy, requestedByName = forwarded, forwarded
		}
	}
	ended, _, err := s.startWorkerTransition(ctx, *target, targetHarness, requestedBy, requestedByName, reason)
	if err != nil {
		return none, err
	}
	shown, err := s.shownWorkers(context.WithoutCancel(ctx), ended)
	if err != nil {
		return none, err
	}
	return shown[0], nil
}

// startWorkerTransition validates, persists, and starts a worker harness transition
// by calling EndWorker(..., force=false) on the source worker.
func (s Service) startWorkerTransition(ctx context.Context, w workspaces.Worker, target apigen.AgentHarness, requestedBy, requestedByName, reason string) (workspaces.Worker, store.WorkerTransition, error) {
	var noneW workspaces.Worker
	var noneT store.WorkerTransition

	id := strings.ToLower(w.ID)
	source := harnessOf(w)
	if w.State == workspaces.WorkerEnding || w.State == workspaces.WorkerEnded {
		return noneW, noneT, &app.HTTPError{
			Status:  http.StatusConflict,
			Code:    "WORKER_ALREADY_ENDING",
			Message: fmt.Sprintf("Worker %s is already %s.", w.Name, strings.ToLower(w.State)),
		}
	}
	if source == target {
		return noneW, noneT, &app.HTTPError{
			Status:  http.StatusConflict,
			Code:    "SAME_HARNESS",
			Message: fmt.Sprintf("Worker %s already runs %s.", w.Name, agentdefaults.HarnessDisplayName(target.String())),
		}
	}
	if active, err := s.q().GetActiveWorkerTransition(ctx, id); err == nil {
		return noneW, noneT, &app.HTTPError{
			Status:  http.StatusConflict,
			Code:    "WORKER_TRANSITION_ACTIVE",
			Message: fmt.Sprintf("Worker %s is already transitioning to %s.", w.Name, agentdefaults.HarnessDisplayName(active.TargetHarness)),
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return noneW, noneT, err
	}
	signedOut, err := agentconfig.Service{D: s.D}.SignedOut(ctx)
	if err != nil {
		return noneW, noneT, err
	}
	if why, out := signedOut[target.String()]; out {
		return noneW, noneT, noHarness(agentdefaults.HarnessDisplayName(target.String()) + " cannot be used: " + why)
	}

	now := s.D.Clock()
	tr, err := s.q().CreateWorkerTransition(ctx, store.CreateWorkerTransitionParams{
		SourceWorkerID:  id,
		SourceHarness:   source.String(),
		TargetHarness:   target.String(),
		RequestedBy:     requestedBy,
		RequestedByName: requestedByName,
		Reason:          reason,
		RequestKey:      "transition-" + newID(),
		CreatedAt:       now,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return noneW, noneT, &app.HTTPError{
				Status:  http.StatusConflict,
				Code:    "WORKER_TRANSITION_ACTIVE",
				Message: fmt.Sprintf("Worker %s already has an active transition.", w.Name),
			}
		}
		return noneW, noneT, err
	}

	told := fmt.Sprintf("Transitioning to %s (requested by %s).", agentdefaults.HarnessDisplayName(target.String()), requestedByName)
	if reason != "" {
		told += " " + reason
	}
	bg := context.WithoutCancel(ctx)
	ended, err := s.D.Workers.EndWorker(bg, id, told, false)
	if err != nil {
		var refused *workspaces.WorkerRefused
		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			if delErr := s.q().DeleteWorkerTransition(bg, tr.ID); delErr != nil {
				s.D.Log.Warn("failed to clean up refused worker transition", "id", tr.ID, "worker", id, "error", delErr)
			}
		}
		return noneW, noneT, unanswered("Whether the worker ends for transition is not known; send it again", err)
	}
	s.D.Log.Info("worker harness transition started", "worker", w.Name, "id", id, "from", source, "to", target, "by", requestedBy, "reason", reason)
	return ended, tr, nil
}

// hasActiveWorkerTransition reports whether sourceWorkerID has an active ENDING or SPAWNING transition.
func (s Service) hasActiveWorkerTransition(ctx context.Context, sourceWorkerID string) (bool, error) {
	id := strings.ToLower(strings.TrimSpace(sourceWorkerID))
	if !uuidShape.MatchString(id) {
		return false, nil
	}
	_, err := s.q().GetActiveWorkerTransition(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// completeWorkerTransition finishes an active transition once its source worker has ended:
// captures open items, spawns the replacement worker on target_harness, and assigns
// those open items directly to the replacement (falling back cleanly to returning them
// to the queue if spawning fails). Returns the spawned replacement worker, or nil if
// no active transition existed or spawning fell back to the queue.
func (s Service) completeWorkerTransition(ctx context.Context, sourceWorkerID string) (*workspaces.Worker, error) {
	id := strings.ToLower(strings.TrimSpace(sourceWorkerID))
	if !uuidShape.MatchString(id) {
		return nil, nil
	}
	workerTransitionMu.Lock()
	defer workerTransitionMu.Unlock()

	var tr store.WorkerTransition
	var found bool
	if err := s.inTx(ctx, func(q *store.Queries) error {
		row, err := q.LockActiveWorkerTransition(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if row.Status == transitionStatusEnding {
			items, err := q.ListEntitiesHeldByAgent(ctx, id)
			if err != nil {
				return err
			}
			captured := make([]string, 0, len(items))
			for _, item := range items {
				if !slices.Contains(keepsHolder, item.Status) {
					captured = append(captured, item.ID)
				}
			}
			row, err = q.BeginSpawningWorkerTransition(ctx, store.BeginSpawningWorkerTransitionParams{
				ID:              row.ID,
				CapturedItemIds: captured,
				UpdatedAt:       s.D.Clock(),
			})
			if err != nil {
				return err
			}
		}
		tr = row
		return nil
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}

	by := tr.RequestedBy
	if strings.TrimSpace(by) == "" {
		by = platform
	}

	fail := func(why string) (*workspaces.Worker, error) {
		s.D.Log.Warn("worker transition failed; returning open items to the queue",
			"source", id, "target", tr.TargetHarness, "reason", why)
		if err := s.unassignEnded(ctx, id, &by, true); err != nil {
			return nil, err
		}
		if err := s.q().FailWorkerTransition(ctx, store.FailWorkerTransitionParams{
			ID:            tr.ID,
			FailureReason: &why,
			UpdatedAt:     s.D.Clock(),
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}

	if s.D.Workers == nil {
		return fail("qits-workspaces is not configured")
	}
	signedOut, err := agentconfig.Service{D: s.D}.SignedOut(ctx)
	if err != nil {
		return nil, err
	}
	if why, out := signedOut[tr.TargetHarness]; out {
		return fail(agentdefaults.HarnessDisplayName(tr.TargetHarness) + " cannot be used: " + why)
	}
	set, err := s.queueSettings(ctx, s.q())
	if err != nil {
		return nil, err
	}
	repl, err := s.D.Workers.CreateWorker(ctx, set.Prompt, tr.RequestKey, set.perWorkspace, tr.TargetHarness, set.perWorker)
	if err != nil {
		return fail(err.Error())
	}

	// Collect captured items plus any open items still held by the source worker.
	itemIDs := slices.Clone(tr.CapturedItemIds)
	if stillHeld, err := s.q().ListEntitiesHeldByAgent(ctx, id); err == nil {
		for _, item := range stillHeld {
			if !slices.Contains(keepsHolder, item.Status) && !slices.Contains(itemIDs, item.ID) {
				itemIDs = append(itemIDs, item.ID)
			}
		}
	}

	replID := strings.ToLower(repl.ID)
	transferred := 0
	for _, itemID := range itemIDs {
		var before held
		done := false
		e, err := s.setColumnIf(ctx, itemID, &by, func(r *row) bool {
			before = heldBy(r.Entity)
			if done = before.isAgent(id, "") && !slices.Contains(keepsHolder, r.Status); done {
				holderChange{
					verdict: setHolder,
					to:      assignees.Holder{Type: apigen.AssigneeTypeAgent.String(), ID: replID, Name: repl.Name},
				}.apply(&r.Entity, s.D.Clock())
			}
			return done
		})
		if err != nil {
			if err = transient(err); err != nil {
				return nil, err
			}
			continue
		}
		if !done {
			continue
		}
		transferred++
		s.announceAssigned(ctx, e, before, &by, s.readableName(ctx, &by))
		s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	}

	if err := s.q().CompleteWorkerTransition(ctx, store.CompleteWorkerTransitionParams{
		ID:                    tr.ID,
		ReplacementWorkerID:   &replID,
		ReplacementWorkerName: &repl.Name,
		UpdatedAt:             s.D.Clock(),
	}); err != nil {
		return nil, err
	}
	s.D.Log.Info("worker harness transition completed", "source", id, "replacement", repl.Name, "replacementId", replID, "harness", tr.TargetHarness, "transferred", transferred)
	return &repl, nil
}

// advanceTransitions loads active worker transitions for this pass and completes
// any whose source worker has already ended (catching missed AgentRemoved events
// or interrupted spawns).
func (p *queuePass) advanceTransitions(ctx context.Context) error {
	p.transitions = map[string]store.WorkerTransition{}
	active, err := p.s.q().ListActiveWorkerTransitions(ctx)
	if err != nil {
		return err
	}
	for _, tr := range active {
		srcID := strings.ToLower(tr.SourceWorkerID)
		if p.worker(&srcID) != nil {
			p.transitions[srcID] = tr
			continue
		}
		if p.dry() {
			continue
		}
		repl, err := p.s.completeWorkerTransition(ctx, srcID)
		if err != nil {
			return err
		}
		if repl != nil {
			p.joinNew(*repl)
			p.did("%s was created%s to replace an ended worker.", repl.Name, p.madeWith(*repl))
		}
	}
	return nil
}
