// Package desk is the projects' front desks (Java deskhost): a desk's row, the
// demand that wants it up, the agents it is made of, which qits-workspaces
// runs (qits-4854), and the APIs on all of it.
//
// Which agents a project wants, with their surfaces, rights and sessions, is
// decided here; qits-workspaces is told through Runner. Without one (unit
// tests) a wanted desk waits QUEUED and nothing starts.
package desk

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The token kinds a desk holds at qits-idp (Java FrontDeskTokens).
const (
	KindDesk       = "agent-container"
	KindDelivery   = "desk-delivery"
	KindSession    = "desk-session"
	KindNamedAgent = "named-agent"
)

// Desired states of a desk.
const (
	Running = "RUNNING"
	Stopped = "STOPPED"
)

// AlwaysOn is the lifecycle that keeps a desk up.
const AlwaysOn = "ALWAYS_ON"

// Service is the desks.
type Service struct {
	D *app.Deps
	// Runner is qits-workspaces, which runs every project's agents; nil only
	// in a test.
	Runner Runner

	named *namedStates
	// reapedAt is when the keeper last reaped tokens.
	reapedAt time.Time
	// catalogueDue is when the keeper next reads a project's harness report.
	catalogueDue map[string]time.Time
}

// Attach builds the desks on d and wires them into d (the desk seam and the
// named agents).
func Attach(d *app.Deps) *Service {
	s := &Service{D: d}
	s.named = &namedStates{s: s, announced: map[string]announced{}}
	d.Desk = s
	d.NamedAgents = resolver{s}
	return s
}

func (s *Service) q() *store.Queries { return store.New(s.D.DB) }

func (s *Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(s.q().WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// recent: t is set and within the idle window, or the idle rule is off.
func (s *Service) recent(t *time.Time, now time.Time) bool {
	return s.D.Config.Desk.Recent(t, now)
}

// deskOf is the project's desk row; ok is false for none.
func (s *Service) deskOf(ctx context.Context, projectID string) (store.GetFrontDeskRow, bool, error) {
	row, err := s.q().GetFrontDesk(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.GetFrontDeskRow{}, false, nil
	}
	return row, err == nil, err
}

// project is the project, refused when it has no slug (Java
// FrontDesks.project).
func (s *Service) project(ctx context.Context, projectID string) (store.Project, error) {
	p, err := s.q().GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, projects.NotFound(projectID)
	}
	if err != nil {
		return store.Project{}, err
	}
	if p.Slug == "" {
		return store.Project{}, app.Errorf(http.StatusConflict, "Project %s has no slug, so it has no wrapper repository and no"+
			" front desk to serve one.", p.ID)
	}
	return p, nil
}

// wants: something wants the project's desk up (Java FrontDeskDemand and
// its sources): ALWAYS_ON, delivery, recent use, a refinement room or a
// named agent within its idle window.
func (s *Service) wants(ctx context.Context, p store.Project, row *store.GetFrontDeskRow, now time.Time) (bool, error) {
	if p.FrontDeskLifecycle == AlwaysOn || p.DeliveryEnabled || (row != nil && s.recent(row.LastDemandAt, now)) {
		return true, nil
	}
	rooms, err := s.q().ListProjectRefinements(ctx, p.ID)
	if err != nil {
		return false, err
	}
	for _, r := range rooms {
		if s.recent(r.LastDemandAt, now) {
			return true, nil
		}
	}
	agents, err := s.q().ListNamedAgents(ctx, p.ID)
	if err != nil {
		return false, err
	}
	for _, a := range agents {
		if s.recent(a.LastDemandAt, now) {
			return true, nil
		}
	}
	return false, nil
}

// ensureRow creates the project's desk when it has none (Java
// FrontDesks.ensureRow).
func (s *Service) ensureRow(ctx context.Context, projectID string) error {
	n, err := s.q().InsertFrontDesk(ctx, store.InsertFrontDeskParams{ProjectID: projectID, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created the front desk", "project", projectID)
	}
	return nil
}

func (s *Service) revoke(ctx context.Context, what, projectID, tokenID string) {
	if tokenID != "" && !s.D.IdpTokensOf().Delete(ctx, tokenID) {
		s.D.Log.Warn("could not revoke a desk token; the token reconcile reaps it", "token", what, "project", projectID)
	}
}

// reconcileAndApply sets the desk's desired state from its demand (Java
// FrontDesks.reconcile), then brings the project's agents in line.
func (s *Service) reconcileAndApply(ctx context.Context, projectID string, now time.Time) {
	if err := s.reconcile(ctx, projectID, now); err != nil {
		s.D.Log.Warn("could not reconcile the front desk", "project", projectID, "error", err)
		return
	}
	s.apply(ctx, projectID)
}

func (s *Service) reconcile(ctx context.Context, projectID string, now time.Time) error {
	p, err := s.q().GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok {
		return err
	}
	want, err := s.wants(ctx, p, &row, now)
	if err != nil {
		return err
	}
	next := Stopped
	if want {
		next = Running
	}
	n, err := s.q().SetFrontDeskDesired(ctx, store.SetFrontDeskDesiredParams{ProjectID: projectID, Desired: next})
	if err == nil && n > 0 {
		s.D.Log.Info("the front desk is now desired "+next, "project", projectID)
	}
	return err
}

// The states of a desk, as a refinement room shows them.
const (
	deskAbsent       = "ABSENT"
	deskQueued       = "QUEUED"
	deskProvisioning = "PROVISIONING"
)

// Status is the desk's state and detail for a refinement room (Java
// FrontDeskRefinementDesk).
func (s *Service) Status(ctx context.Context, projectID string) (*string, *string, bool) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return nil, nil, false
	}
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil {
		return nil, nil, false
	}
	state, detail := deskAbsent, (*string)(nil)
	switch {
	case !ok:
	case s.runs(ctx, projectID):
		state, detail = s.runnerState(ctx, p, row)
	case row.Desired == Running:
		state = deskQueued
	default:
		state = Stopped
	}
	return &state, detail, true
}

// Ensure wants the project's desk up now (Java FrontDesks.ensure).
func (s *Service) Ensure(ctx context.Context, projectID string) error {
	if _, err := s.project(ctx, projectID); err != nil {
		return err
	}
	now := s.D.Clock()
	if err := s.ensureRow(ctx, projectID); err != nil {
		return err
	}
	if err := s.q().SetFrontDeskDemand(ctx, store.SetFrontDeskDemandParams{ProjectID: projectID, LastDemandAt: &now}); err != nil {
		return err
	}
	s.reconcileAndApply(ctx, projectID, now)
	return nil
}

// removeDesk deletes the row, has qits-workspaces remove the project's agents,
// and revokes the tokens the row still holds from when this service ran the
// desk itself.
func (s *Service) removeDesk(ctx context.Context, projectID string) {
	gone, err := s.q().DeleteFrontDesk(ctx, projectID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.D.Log.Warn("could not remove the front desk", "project", projectID, "error", err)
		}
		return
	}
	if gone.OnWorkspaces {
		s.letGo(ctx, projectID)
	}
	s.revoke(ctx, KindDesk, projectID, text(gone.TokenID))
	s.revoke(ctx, KindDelivery, projectID, text(gone.DeliveryTokenID))
	s.revoke(ctx, KindSession, projectID, text(gone.SessionTokenID))
	s.D.Log.Info("removed the front desk", "project", projectID)
}

// RoomsChanged: a room opened or went, or its demand moved (Java
// FrontDeskHooks.onRefinementDemandChanged).
func (s *Service) RoomsChanged(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	now := s.D.Clock()
	if p, err := s.q().GetProject(ctx, projectID); err == nil && p.Slug != "" {
		if want, err := s.wants(ctx, p, nil, now); err == nil && want {
			_ = s.ensureRow(ctx, projectID)
		}
	}
	s.reconcileAndApply(ctx, projectID, now)
}

// ProjectChanged: the project's lifecycle or delivery moved (Java
// FrontDeskHooks.onChanged and onDeliveryChanged).
func (s *Service) ProjectChanged(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return
	}
	if p.FrontDeskLifecycle == AlwaysOn || p.DeliveryEnabled {
		_ = s.ensureRow(ctx, projectID)
	}
	s.reconcileAndApply(ctx, projectID, s.D.Clock())
}

// ProjectDeleting removes the project's named agents and its desk (Java
// FrontDeskHooks.projectDeleting).
func (s *Service) ProjectDeleting(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	s.removeNamedAgents(ctx, projectID)
	s.removeDesk(ctx, projectID)
}

func itoa(n int) string { return strconv.Itoa(n) }

func optional(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// text is *s, "" for nil.
func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
