package desk

import (
	"context"
	"errors"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// blocks: a failure that keeps the desk from being leased again until it is
// cleared; a token that could not be minted is retried (Java
// DeskLeases.blocks).
func blocks(failure *string) bool {
	return failure != nil && !strings.HasPrefix(*failure, TokenUnavailable)
}

// apply starts a wanted desk without a lease, and ends the lease of a desk
// no longer wanted (Java DeskLeases.apply).
func (s *Service) apply(ctx context.Context, projectID string) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok {
		return
	}
	if s.applyOnWorkspaces(ctx, projectID, row) {
		return
	}
	wanted := row.Desired == Running
	switch {
	case wanted && row.LeaseID == nil:
		s.start(ctx, projectID)
	case !wanted && row.LeaseID != nil:
		s.endLease(ctx, projectID)
	}
}

// waitWith records why a desk without a lease waits (Java
// DeskLeases.waitWith).
func (s *Service) waitWith(ctx context.Context, projectID, detail string) {
	now := s.D.Clock()
	_, _, _ = s.mutate(ctx, projectID, func(row *store.FrontDesk) bool {
		if row.LeaseID != nil {
			return false
		}
		row.LeaseDetail = &detail
		if row.Desired == Running && row.QueuedAt == nil {
			row.QueuedAt = &now
		}
		return true
	})
}

func (s *Service) recordFailure(ctx context.Context, projectID, detail string) {
	_ = s.q().SetFrontDeskFailure(ctx, store.SetFrontDeskFailureParams{ProjectID: projectID, FailureDetail: &detail})
}

// giveBackToken clears and revokes a desk token a start could not use.
func (s *Service) giveBackToken(ctx context.Context, projectID, tokenID string) {
	_, _, _ = s.mutate(ctx, projectID, func(row *store.FrontDesk) bool {
		if text(row.TokenID) != tokenID {
			return false
		}
		row.TokenID, row.TokenValue, row.TokenSubject = nil, nil, nil
		return true
	})
	s.revoke(ctx, KindDesk, projectID, tokenID)
}

// start asks qits-system for the desk's lease (Java DeskLeases.start): a
// fresh desk token, the spec composed around it, the lease recorded on
// the row. A refusal, a wait or a failure is written to the row; nothing
// of the spec is.
func (s *Service) start(ctx context.Context, projectID string) {
	if s.Leases == nil {
		s.waitWith(ctx, projectID, noSystem)
		return
	}
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok || row.Desired != Running || row.LeaseID != nil || blocks(row.FailureDetail) {
		return
	}
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return
	}
	cfg := s.D.Config.Desk
	if _, err := image(cfg, s.D.Config.Domain); err != nil || cfg.AgentImageVersion == "" {
		return
	}
	id, tok, sub, err := s.commission(ctx, KindDesk, projectID)
	if err != nil {
		s.D.Log.Warn("could not mint the desk token", "project", projectID, "error", err)
		s.recordFailure(ctx, projectID, TokenUnavailable+": "+err.Error())
		return
	}
	var previous *string
	current, swapped, err := s.mutate(ctx, projectID, func(r *store.FrontDesk) bool {
		if r.LeaseID != nil {
			return false
		}
		previous = r.TokenID
		r.TokenID, r.TokenValue, r.TokenSubject = &id, &tok, &sub
		if r.FailureDetail != nil && strings.HasPrefix(*r.FailureDetail, TokenUnavailable) {
			r.FailureDetail = nil
		}
		return true
	})
	if err != nil || !swapped || text(current.TokenID) != id {
		s.revoke(ctx, KindDesk, projectID, id)
		return
	}
	s.revoke(ctx, KindDesk, projectID, text(previous))
	document, err := s.documentJSON(ctx)
	if err != nil {
		s.giveBackToken(ctx, projectID, id)
		s.recordFailure(ctx, projectID, "Could not compose the desk: "+err.Error())
		return
	}
	spec, err := compose(cfg, s.D.Config.Domain, p, current, document)
	if err != nil {
		s.giveBackToken(ctx, projectID, id)
		s.recordFailure(ctx, projectID, EdgePlaneUnconfigured)
		return
	}
	req := systemleases.Request{ProjectID: projectID, Spec: spec.spec}
	if current.AdoptedVolume != nil && *current.AdoptedVolume != "" {
		req.Adopt = &systemleases.Adopt{Container: *current.AdoptedVolume, Volume: *current.AdoptedVolume}
	}
	lease, err := s.Leases.Create(ctx, req)
	if err != nil {
		s.giveBackToken(ctx, projectID, id)
		var refused *systemleases.Refused
		if errors.As(err, &refused) && refused.Permanent() {
			s.recordFailure(ctx, projectID, TargetRefused+": "+err.Error())
		} else {
			s.waitWith(ctx, projectID, "qits-system has not granted a desk slot yet: "+err.Error())
		}
		return
	}
	if lease == nil || lease.ID == "" {
		s.giveBackToken(ctx, projectID, id)
		s.waitWith(ctx, projectID, "qits-system answered a lease request with no lease")
		return
	}
	now := s.D.Clock()
	// mutate's ok says only that the row is there: recorded is whether the
	// lease was written onto it (Java DeskLeases.start's recorded).
	recorded := false
	_, _, err = s.mutate(ctx, projectID, func(r *store.FrontDesk) bool {
		if r.LeaseID != nil || text(r.TokenID) != id {
			return false
		}
		recorded = true
		state := lease.State
		if state == "" || state == systemleases.Unknown {
			state = systemleases.Queued
		}
		r.LeaseID, r.TargetID = &lease.ID, optional(lease.TargetID)
		r.ReportedState, r.ReportedSpecHash, r.ReportedAt = &state, optional(lease.SpecHash), &now
		r.LeaseDetail = optional(lease.Detail)
		r.SpecJson, r.SpecHash, r.PlacedAt = spec.json, &spec.hash, &now
		r.FailureDetail, r.RollRequestedAt = nil, nil
		if r.QueuedAt == nil {
			r.QueuedAt = &now
		}
		return true
	})
	if err != nil || !recorded {
		s.D.Log.Info("the desk changed while its lease was asked for; ending it", "project", projectID, "lease", lease.ID)
		if err := s.insist(func() error { _, err := s.Leases.End(ctx, lease.ID, ""); return err }); err != nil {
			s.D.Log.Warn("could not end a desk lease no desk holds; the keeper ends it later", "project", projectID,
				"lease", lease.ID, "error", err)
		}
		s.giveBackToken(ctx, projectID, id)
		return
	}
	s.D.Log.Info("asked qits-system for the desk's lease", "project", projectID, "lease", lease.ID, "state", lease.State)
	if lease.State != systemleases.Queued {
		s.observe(ctx, *lease)
	}
}

// endLease ends the desk's lease (Java DeskLeases.endLease).
func (s *Service) endLease(ctx context.Context, projectID string) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok || row.LeaseID == nil || text(row.ReportedState) == systemleases.Ending || s.Leases == nil {
		return
	}
	answer, err := s.Leases.End(ctx, *row.LeaseID, "")
	if err != nil {
		s.D.Log.Warn("could not end the desk's lease; the reconcile asks again", "project", projectID, "error", err)
		return
	}
	if answer == nil {
		answer = &systemleases.Lease{ID: *row.LeaseID, State: systemleases.Ended}
	}
	s.observe(ctx, *answer)
}

// observe applies a lease's state to the desk that holds it (Java
// DeskLeases.observe). It answers whether anything changed.
func (s *Service) observe(ctx context.Context, lease systemleases.Lease) bool {
	if lease.ID == "" || lease.State == "" {
		return false
	}
	now := s.D.Clock()
	var token string
	var end, ended, changed bool
	row, ok, err := s.mutateBy(ctx, func(q *store.Queries) (store.FrontDesk, error) {
		return q.LockFrontDeskByLease(ctx, &lease.ID)
	}, func(r *store.FrontDesk) bool {
		was := [4]string{text(r.ReportedState), text(r.LeaseDetail), text(r.FailureDetail), text(r.TargetID)}
		clearToken := func() {
			token = text(r.TokenID)
			r.TokenID, r.TokenValue, r.TokenSubject = nil, nil, nil
		}
		state := lease.State
		switch state {
		case systemleases.Queued:
			r.ReportedState, r.LeaseDetail = &state, optional(lease.Detail)
		case systemleases.Granted, systemleases.Running:
			r.ReportedState, r.LeaseDetail, r.QueuedAt = &state, nil, nil
			if lease.TargetID != "" {
				r.TargetID = &lease.TargetID
			}
		case systemleases.Ending:
			r.ReportedState = &state
		case systemleases.Exited:
			r.ReportedState = &state
			clearToken()
			end = true
		case systemleases.Failed:
			r.ReportedState = &state
			detail := lease.Detail
			if strings.TrimSpace(detail) == "" {
				detail = "The target could not start the desk."
			}
			r.FailureDetail = &detail
			clearToken()
			end = true
		case systemleases.Ended:
			clearToken()
			r.LeaseID, r.TargetID, r.ReportedState, r.ReportedSpecHash, r.LeaseDetail = nil, nil, nil, nil, nil
			ended = true
		}
		if state != systemleases.Ended && lease.SpecHash != "" {
			r.ReportedSpecHash = &lease.SpecHash
		}
		r.ReportedAt = &now
		changed = ended || token != "" ||
			was != [4]string{text(r.ReportedState), text(r.LeaseDetail), text(r.FailureDetail), text(r.TargetID)}
		return true
	})
	if err != nil || !ok {
		return false
	}
	if token != "" {
		s.revoke(ctx, KindDesk, row.ProjectID, token)
	}
	if end && s.Leases != nil {
		if _, err := s.Leases.End(ctx, lease.ID, ""); err != nil {
			s.D.Log.Warn("could not end a finished desk lease", "project", row.ProjectID, "error", err)
		}
	}
	if ended {
		s.apply(ctx, row.ProjectID)
	}
	return changed
}

// insistTimes is how often insist asks before it gives up.
const insistTimes = 3

func (s *Service) pollEvery() time.Duration {
	if s.poll > 0 {
		return s.poll
	}
	return time.Second
}

// insist makes a call no later pass repeats at once, since no row names the
// lease any more: up to insistTimes, a poll apart, until it succeeds. The
// keeper ends a lease left over (endOrphans), never its volume.
func (s *Service) insist(call func() error) error {
	for i := 1; ; i++ {
		err := call()
		if err == nil || i == insistTimes {
			return err
		}
		time.Sleep(s.pollEvery())
	}
}

// retire ends a removed desk's lease and purges its work volume once the
// lease is gone (Java DeskLeases.retire).
func (s *Service) retire(ctx context.Context, gone store.FrontDesk) {
	if s.Leases == nil || gone.LeaseID == nil {
		return
	}
	var lease *systemleases.Lease
	err := s.insist(func() (err error) { lease, err = s.Leases.End(ctx, *gone.LeaseID, ""); return err })
	deadline := time.Now().Add(endingDeadline)
	for err == nil && lease != nil && lease.State != systemleases.Ended && time.Now().Before(deadline) {
		time.Sleep(s.pollEvery())
		err = s.insist(func() (err error) { lease, err = s.Leases.Get(ctx, *gone.LeaseID); return err })
	}
	if err != nil || (lease != nil && lease.State != systemleases.Ended) {
		s.D.Log.Warn("the removed desk's lease did not end in time; its work volume stays", "project", gone.ProjectID,
			"lease", *gone.LeaseID, "error", err)
		return
	}
	if err := s.insist(func() error {
		_, err := s.Leases.PurgeWorkVolume(ctx, systemleases.WorkKey(gone.ProjectID))
		return err
	}); err != nil {
		s.D.Log.Warn("could not purge the removed desk's work volume", "project", gone.ProjectID, "error", err)
	}
}

// roll replaces a leased desk's spec with the one its settings compose now,
// when that differs (Java FrontDeskSpecRoll.rollOne): a RUNNING desk between
// turns when its settings changed, else once it is quiet; any other at once.
func (s *Service) roll(ctx context.Context, projectID string) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok || row.LeaseID == nil || s.Leases == nil {
		return
	}
	if on, err := s.onWorkspaces(ctx, projectID); err != nil || on {
		return // its lease ends; nothing rolls it
	}
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return
	}
	document, err := s.documentJSON(ctx)
	if err != nil {
		return
	}
	spec, err := compose(s.D.Config.Desk, s.D.Config.Domain, p, row, document)
	if err != nil {
		return
	}
	now := s.D.Clock()
	if spec.hash == text(row.SpecHash) {
		if row.RollRequestedAt != nil {
			_, _, _ = s.mutate(ctx, projectID, func(r *store.FrontDesk) bool {
				r.RollRequestedAt = nil
				return true
			})
		}
		s.refreshIfStale(ctx, row, now)
		return
	}
	why, detail := "it is not running", []any{"state", text(row.ReportedState)}
	if row.SpecJson == nil {
		why, detail = "no spec is recorded for it", nil
	} else if text(row.ReportedState) == systemleases.Running {
		// A running desk rolls between turns when its settings changed,
		// else once it is quiet (Java FrontDeskSpecRoll.rollOne).
		requested := row.RollRequestedAt != nil
		if s.unheard(projectID, now) {
			s.D.Log.Info("the desk has a new spec and its daemon has not reported to this new process yet; it rolls later",
				"project", projectID)
			return
		}
		if requested && s.turnRunning(projectID) {
			s.D.Log.Info("the desk has new settings and is busy; it rolls when the current turn ends", "project", projectID)
			return
		}
		if !requested && !s.quiet(row, now) {
			s.D.Log.Info("the desk has a new spec and is in use; it rolls once it is quiet", "project", projectID,
				"lastUse", s.lastUse(row))
			return
		}
		if requested {
			why, detail = "its settings changed", []any{"requestedAt", *row.RollRequestedAt}
		} else if last := s.lastUse(row); last.IsZero() {
			why, detail = "it is quiet, no use of it is known", nil
		} else {
			why, detail = "it is quiet since "+last.UTC().Format(time.RFC3339), nil
		}
	}
	rolled, err := s.Leases.ReplaceSpec(ctx, *row.LeaseID, spec.spec)
	if err != nil {
		s.D.Log.Warn("could not roll the desk onto its new spec; the keeper asks again", "project", projectID, "error", err)
		return
	}
	s.D.Log.Info("rolled the desk onto its new spec: "+why, append([]any{"project", projectID, "lease", *row.LeaseID}, detail...)...)
	s.rolled(*row.LeaseID, s.D.Clock())
	_, _, _ = s.mutate(ctx, projectID, func(r *store.FrontDesk) bool {
		if text(r.LeaseID) != *row.LeaseID {
			return false
		}
		r.SpecJson, r.SpecHash, r.RollRequestedAt = spec.json, &spec.hash, nil
		if rolled != nil && rolled.SpecHash != "" {
			r.ReportedSpecHash = &rolled.SpecHash
		}
		return true
	})
}
