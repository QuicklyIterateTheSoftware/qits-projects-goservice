// Package desk is the projects' front desks (Java deskhost and targethost
// DeskLeases): a desk's row and its tokens, the demand that wants it up, the
// lease that runs it on a qits-system target, the daemon's sessions and
// credentials, the named agents it hosts, and the APIs on all of it.
//
// Every effect outside this service goes through a seam: qits-idp through
// app.IdpTokens, qits-system through systemleases.Leases, the daemon through
// the daemon.Host it dialled. With no lease client (unit tests) a wanted desk
// waits QUEUED and nothing starts, ends or reads a lease.
package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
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

// evidenceInterval spaces the demand stamps daemon frames write.
const evidenceInterval = 60 * time.Second

// endingDeadline is how long a removed desk's lease is waited on before its
// work volume is purged (Java target-leases.ending-deadline).
var endingDeadline = 60 * time.Second

// noSystem is the wait of a desk this service asks no lease for.
const noSystem = "no qits-system is configured to grant a desk slot"

// Service is the desks.
type Service struct {
	D    *app.Deps
	Host *daemon.Host
	// Leases is qits-system's leases API; nil unless the desks are owned.
	Leases systemleases.Leases

	// Runner is qits-workspaces, which runs every project's agents; nil, as in
	// a test, leaves them to a desk this service leases.
	Runner Runner

	// OnIdle, when set, hears that a session of a desk this service leases
	// ended its turn. It must return at once.
	OnIdle func()

	// started is when this process took up the desks (unheard).
	started time.Time

	mu       sync.Mutex
	evidence map[string]time.Time
	named    *namedStates
	// delivering holds this process to one delivery of held prompts per
	// project, so waiting ones do not take the pool's connections.
	delivering turns
	// poll is how often a removed desk's ending lease is read; a second
	// when zero.
	poll time.Duration
	// relaying holds the projects whose capability relay runs.
	relaying map[string]bool
	// reapedAt is when the keeper last reaped tokens.
	reapedAt time.Time
	// res is what this process knows of the leases' resolvers.
	res *resolvers
	// orphans are the leases the keeper's last pass found without a desk.
	orphans map[string]bool
}

// Attach builds the desks and the daemon's host on d, and wires them into
// d (the desk seam and the named agents). leases is nil unless the desks
// are owned.
func Attach(d *app.Deps, leases systemleases.Leases) *Service {
	s := &Service{D: d, Leases: leases, started: d.Clock(), evidence: map[string]time.Time{}}
	cfg := d.Config.Desk
	if cfg.DaemonAPIToken == "" {
		cfg.DaemonAPIToken = "qits-projects-daemon"
	}
	if cfg.DaemonAPIPort == 0 {
		cfg.DaemonAPIPort = 13338
	}
	s.Host = daemon.New(cfg.DaemonAPIToken, cfg.DaemonAPIPort, s.boundSubject, d.Log)
	s.Host.Elsewhere = s.runs
	s.Host.ProjectID = func(ctx context.Context, name string) (string, error) { return resolve.ProjectID(ctx, s.q(), name) }
	s.named = &namedStates{s: s, announced: map[string]announced{}}
	d.Desk = s
	d.NamedAgents = resolver{s}
	s.Host.Registry.Listen(wire{s})
	if q := d.Config.Desk.Quiet(); q >= daemon.StaleActivityTTL {
		// Java AgentActivityHorizonAudit: the activity rollup can veto a roll
		// only while its entries outlive the quiet window.
		d.Log.Warn("QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW is not shorter than the activity rollup's horizon: a busy agent"+
			" no longer holds back a roll the quiet stamp missed", "quietWindow", q, "horizon", daemon.StaleActivityTTL)
	}
	return s
}

// boundSubject is the subject of the token the project's desk holds; ""
// for none.
func (s *Service) boundSubject(ctx context.Context, projectID string) string {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok {
		return ""
	}
	return text(row.TokenSubject)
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
func (s *Service) deskOf(ctx context.Context, projectID string) (store.FrontDesk, bool, error) {
	row, err := s.q().GetFrontDesk(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.FrontDesk{}, false, nil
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
func (s *Service) wants(ctx context.Context, p store.Project, row *store.FrontDesk, now time.Time) (bool, error) {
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

// mutate runs change on the project's locked row and writes it back when
// change says so. ok is false when there is no row.
func (s *Service) mutate(ctx context.Context, projectID string, change func(row *store.FrontDesk) bool) (store.FrontDesk, bool, error) {
	return s.mutateBy(ctx, func(q *store.Queries) (store.FrontDesk, error) { return q.LockFrontDesk(ctx, projectID) }, change)
}

func (s *Service) mutateBy(ctx context.Context, lock func(q *store.Queries) (store.FrontDesk, error),
	change func(row *store.FrontDesk) bool) (store.FrontDesk, bool, error) {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return store.FrontDesk{}, false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := s.q().WithTx(tx)
	row, err := lock(q)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.FrontDesk{}, false, nil
	}
	if err != nil {
		return store.FrontDesk{}, false, err
	}
	if change(&row) {
		if err := q.SaveFrontDesk(ctx, saveParams(row)); err != nil {
			return store.FrontDesk{}, false, err
		}
	}
	return row, true, tx.Commit(ctx)
}

func saveParams(r store.FrontDesk) store.SaveFrontDeskParams {
	return store.SaveFrontDeskParams{ProjectID: r.ProjectID, Desired: r.Desired, LastDemandAt: r.LastDemandAt,
		QueuedAt: r.QueuedAt, PlacedAt: r.PlacedAt, TokenID: r.TokenID, TokenValue: r.TokenValue, TokenSubject: r.TokenSubject,
		SpecJson: r.SpecJson, SpecHash: r.SpecHash, ReportedState: r.ReportedState, ReportedSpecHash: r.ReportedSpecHash,
		ReportedAt: r.ReportedAt, FailureDetail: r.FailureDetail, RollRequestedAt: r.RollRequestedAt, LeaseID: r.LeaseID,
		TargetID: r.TargetID, AdoptedVolume: r.AdoptedVolume, LeaseDetail: r.LeaseDetail}
}

// ensureRow creates the project's desk when it has none, then mints its
// session token and brings its delivery token in line (Java
// FrontDesks.ensureRow).
func (s *Service) ensureRow(ctx context.Context, projectID string) error {
	n, err := s.q().InsertFrontDesk(ctx, store.InsertFrontDeskParams{ProjectID: projectID, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created the front desk", "project", projectID)
	}
	s.mintSession(ctx, projectID)
	s.syncDelivery(ctx, projectID)
	return nil
}

// commission mints a desk token of kind for the project.
func (s *Service) commission(ctx context.Context, kind, projectID string) (string, string, string, error) {
	issued, err := s.D.IdpTokensOf().Commission(ctx, kind, projectID, map[string]string{"project": projectID}, []string{})
	return issued.TokenID, issued.Token, issued.Subject, err
}

func (s *Service) revoke(ctx context.Context, what, projectID, tokenID string) {
	if tokenID != "" && !s.D.IdpTokensOf().Delete(ctx, tokenID) {
		s.D.Log.Warn("could not revoke a desk token; the token reconcile reaps it", "token", what, "project", projectID)
	}
}

// mintSession mints the desk's session token when it holds none.
func (s *Service) mintSession(ctx context.Context, projectID string) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok || row.SessionTokenID != nil {
		return
	}
	id, tok, sub, err := s.commission(ctx, KindSession, projectID)
	if err != nil {
		s.D.Log.Warn("could not mint the desk's session token", "project", projectID, "error", err)
		return
	}
	n, err := s.q().StoreFrontDeskSessionToken(ctx, store.StoreFrontDeskSessionTokenParams{ProjectID: projectID,
		SessionTokenID: &id, SessionTokenValue: &tok, SessionTokenSubject: &sub})
	if err != nil || n == 0 {
		s.revoke(ctx, KindSession, projectID, id)
		return
	}
	s.pushCredentials(ctx, projectID)
}

// syncDelivery mints the delivery token while delivery is on, and revokes
// it once it is off (Java FrontDesks.syncDeliveryToken).
func (s *Service) syncDelivery(ctx context.Context, projectID string) {
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok {
		return
	}
	p, err := s.q().GetProject(ctx, projectID)
	enabled := err == nil && p.DeliveryEnabled
	switch {
	case enabled && row.DeliveryTokenID == nil:
		id, tok, sub, err := s.commission(ctx, KindDelivery, projectID)
		if err != nil {
			s.D.Log.Warn("could not mint the desk's delivery token", "project", projectID, "error", err)
			return
		}
		n, err := s.q().StoreFrontDeskDeliveryToken(ctx, store.StoreFrontDeskDeliveryTokenParams{ProjectID: projectID,
			DeliveryTokenID: &id, DeliveryTokenValue: &tok, DeliveryTokenSubject: &sub})
		if err != nil || n == 0 {
			s.revoke(ctx, KindDelivery, projectID, id)
			return
		}
		s.pushCredentials(ctx, projectID)
	case !enabled && row.DeliveryTokenID != nil:
		n, err := s.q().ClearFrontDeskDeliveryToken(ctx, store.ClearFrontDeskDeliveryTokenParams{ProjectID: projectID,
			DeliveryTokenID: row.DeliveryTokenID})
		if err != nil || n == 0 {
			return
		}
		// The desk session goes back to its session token before the old one stops working.
		s.pushCredentials(ctx, projectID)
		s.revoke(ctx, KindDelivery, projectID, *row.DeliveryTokenID)
	}
}

// reconcile sets the desk's desired state from its demand (Java
// FrontDesks.reconcile). A desk without a lease that is wanted is queued
// from now; one not wanted forgets its wait.
func (s *Service) reconcile(ctx context.Context, projectID string, now time.Time) error {
	p, err := s.q().GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	current, ok, err := s.deskOf(ctx, projectID)
	if err != nil || !ok {
		return err
	}
	want, err := s.wants(ctx, p, &current, now)
	if err != nil {
		return err
	}
	next := Stopped
	if want {
		next = Running
	}
	_, _, err = s.mutate(ctx, projectID, func(row *store.FrontDesk) bool {
		moved := row.Desired != next
		row.Desired = next
		if row.LeaseID == nil {
			if next == Running {
				if row.QueuedAt == nil {
					row.QueuedAt = &now
				}
			} else {
				row.QueuedAt, row.LeaseDetail = nil, nil
			}
		}
		if moved {
			s.D.Log.Info("the front desk is now desired "+next, "project", projectID)
		}
		return true
	})
	return err
}

// reconcileAndApply is reconcile, then the lease brought in line.
func (s *Service) reconcileAndApply(ctx context.Context, projectID string, now time.Time) {
	if err := s.reconcile(ctx, projectID, now); err != nil {
		s.D.Log.Warn("could not reconcile the front desk", "project", projectID, "error", err)
		return
	}
	s.apply(ctx, projectID)
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	State = apigen.ContainerView
)

func absent(p store.Project) State {
	return State{RuntimeStatus: apigen.AgentRuntimeStatusAbsent, Lifecycle: enum.Of(apigen.ParseFrontDeskLifecycle,
		p.FrontDeskLifecycle), DaemonConnected: false, DaemonVersion: nil, PinnedDaemonVersion: nil, DaemonVersionStale: false,
		FailureDetail: nil, TargetID: nil, TargetName: nil, QueuedAt: nil}
}

// state is the desk's state (Java FrontDesks.state).
func (s *Service) state(p store.Project, row *store.FrontDesk) State {
	if row == nil {
		return absent(p)
	}
	info, connected := s.Host.Registry.Lookup(p.ID)
	out := State{DaemonConnected: connected, Lifecycle: enum.Of(apigen.ParseFrontDeskLifecycle, p.FrontDeskLifecycle),
		TargetID: row.TargetID, TargetName: nil, RuntimeStatus: apigen.AgentRuntimeStatus{}, DaemonVersion: nil, PinnedDaemonVersion: nil,
		DaemonVersionStale: false, FailureDetail: nil, QueuedAt: nil}
	if connected {
		out.DaemonVersion = &info.DaemonVersion
	}
	if v := s.D.Config.Desk.AgentImageVersion; v != "" {
		out.PinnedDaemonVersion = &v
	}
	out.DaemonVersionStale = connected && (info.DaemonVersion == "" || info.DaemonVersion != s.D.Config.Desk.AgentImageVersion)
	out.QueuedAt = events.RawPtr(row.QueuedAt)
	wanted := row.Desired == Running
	reported := text(row.ReportedState)
	failure := s.Host.Registry.ProvisionFailure(p.ID)
	switch {
	case row.FailureDetail != nil:
		out.RuntimeStatus, out.FailureDetail = apigen.AgentRuntimeStatusFailed, row.FailureDetail
	case failure != "":
		out.RuntimeStatus, out.FailureDetail = apigen.AgentRuntimeStatusFailed, &failure
	case row.LeaseID == nil && wanted:
		out.RuntimeStatus, out.FailureDetail = apigen.AgentRuntimeStatusQueued, row.LeaseDetail
	case row.LeaseID == nil:
		out.RuntimeStatus = apigen.AgentRuntimeStatusStopped
	case reported == systemleases.Queued:
		out.RuntimeStatus, out.FailureDetail = apigen.AgentRuntimeStatusQueued, row.LeaseDetail
	case reported == systemleases.Granted || (reported != systemleases.Running && wanted):
		out.RuntimeStatus = apigen.AgentRuntimeStatusProvisioning
	case reported == systemleases.Running:
		out.RuntimeStatus = apigen.AgentRuntimeStatusRunning
	default:
		out.RuntimeStatus = apigen.AgentRuntimeStatusStopped
	}
	return out
}

// Get is the project's desk state (Java FrontDesks.status).
func (s *Service) Get(ctx context.Context, projectID string) (State, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return State{}, err
	}
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil {
		return State{}, err
	}
	if !ok {
		return absent(p), nil
	}
	if s.runs(ctx, projectID) {
		return s.runnerState(ctx, p, row), nil
	}
	return s.state(p, &row), nil
}

// targetNameWait is how long an answer waits for its target's name.
const targetNameWait = 2 * time.Second

// container is st as the API answers it: with the name of its target, which
// qits-system knows. A name that cannot be read stays null.
func (s *Service) container(ctx context.Context, st State) apigen.AgentContainerResponse {
	if st.TargetID != nil && s.Leases != nil {
		limited, stop := context.WithTimeout(ctx, targetNameWait)
		defer stop()
		targets, err := s.Leases.Targets(limited)
		if err != nil {
			s.D.Log.Warn("could not read the name of a desk's target", "target", *st.TargetID, "error", err)
		}
		for _, t := range targets {
			if t.ID == *st.TargetID && t.Name != "" {
				st.TargetName = &t.Name
			}
		}
	}
	return apigen.AgentContainerResponse{Container: st}
}

// Ensure wants the project's desk up now (Java FrontDesks.ensure).
func (s *Service) Ensure(ctx context.Context, projectID string) (State, error) {
	if _, err := s.project(ctx, projectID); err != nil {
		return State{}, err
	}
	now := s.D.Clock()
	if err := s.ensureRow(ctx, projectID); err != nil {
		return State{}, err
	}
	if err := s.q().SetFrontDeskDemand(ctx, store.SetFrontDeskDemandParams{ProjectID: projectID, LastDemandAt: &now}); err != nil {
		return State{}, err
	}
	if err := s.checkEdge(ctx, projectID); err != nil {
		return State{}, err
	}
	if err := s.q().ClearFrontDeskLeaseFailure(ctx, projectID); err != nil {
		return State{}, err
	}
	s.reconcileAndApply(ctx, projectID, now)
	return s.Get(ctx, projectID)
}

// checkEdge records that the desk has no edge to dial, or clears it.
func (s *Service) checkEdge(ctx context.Context, projectID string) error {
	if _, err := image(s.D.Config.Desk, s.D.Config.Domain); err != nil {
		return s.q().SetFrontDeskFailure(ctx, store.SetFrontDeskFailureParams{ProjectID: projectID, FailureDetail: ptr(EdgePlaneUnconfigured)})
	}
	return s.q().ClearFrontDeskFailure(ctx, store.ClearFrontDeskFailureParams{ProjectID: projectID, Prefix: EdgePlaneUnconfigured})
}

// Stop lets the desk go, unless its project keeps it up (Java
// FrontDesks.stop).
func (s *Service) Stop(ctx context.Context, projectID string) (State, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return State{}, err
	}
	if p.FrontDeskLifecycle == AlwaysOn {
		return State{}, &app.HTTPError{Status: http.StatusConflict, Code: "FRONT_DESK_ALWAYS_ON",
			Message: "FRONT_DESK_ALWAYS_ON: project " + projectID + " declares front_desk.lifecycle ALWAYS_ON in its" +
				" project.yml, so its desk is kept up; change the declaration to stop it"}
	}
	if _, ok, err := s.deskOf(ctx, projectID); err != nil || !ok {
		return absent(p), err
	}
	if err := s.q().SetFrontDeskDemand(ctx, store.SetFrontDeskDemandParams{ProjectID: projectID}); err != nil {
		return State{}, err
	}
	s.reconcileAndApply(ctx, projectID, s.D.Clock())
	return s.Get(ctx, projectID)
}

// Remove deletes the project's desk (Java FrontDesks.remove).
func (s *Service) Remove(ctx context.Context, projectID string) error {
	if _, err := s.project(ctx, projectID); err != nil {
		return err
	}
	s.removeDesk(ctx, projectID)
	return nil
}

// removeDesk deletes the row, retires its lease, revokes its tokens, tells
// the daemon its credentials are gone, and forgets the daemon.
func (s *Service) removeDesk(ctx context.Context, projectID string) {
	gone, err := s.q().DeleteFrontDesk(ctx, projectID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.D.Log.Warn("could not remove the front desk", "project", projectID, "error", err)
		}
		return
	}
	s.retire(ctx, gone)
	if gone.OnWorkspaces {
		s.letGo(ctx, projectID)
	}
	s.revoke(ctx, KindDesk, projectID, text(gone.TokenID))
	s.revoke(ctx, KindDelivery, projectID, text(gone.DeliveryTokenID))
	s.revoke(ctx, KindSession, projectID, text(gone.SessionTokenID))
	s.pushCredentials(ctx, projectID)
	s.Host.Registry.Forget(projectID)
	s.D.Log.Info("removed the front desk", "project", projectID)
}

// Status is the desk's state and detail for a refinement room (Java
// FrontDeskRefinementDesk).
func (s *Service) Status(ctx context.Context, projectID string) (*string, *string, bool) {
	st, err := s.Get(ctx, projectID)
	if err != nil {
		return nil, nil, false
	}
	return enum.Text(&st.RuntimeStatus), st.FailureDetail, true
}

// RoomsChanged: a room's demand or token moved (Java
// FrontDeskHooks.onRefinementDemandChanged and RefinementSessions.push).
func (s *Service) RoomsChanged(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	now := s.D.Clock()
	if p, err := s.q().GetProject(ctx, projectID); err == nil && p.Slug != "" {
		if want, err := s.wants(ctx, p, nil, now); err == nil && want {
			_ = s.ensureRow(ctx, projectID)
		}
	}
	s.reconcileAndApply(ctx, projectID, now)
	s.pushCredentials(ctx, projectID)
	s.pushSessions(ctx, projectID)
}

// EntityChanged: the entity of a refinement room moved, was blocked or
// unblocked, or was retitled; its daemon is sent the sessions list again,
// which carries the entity's facts as they are now (Java
// RefinementSessions.entityChanged). An entity without a room tells
// nobody.
func (s *Service) EntityChanged(ctx context.Context, projectID, entityID string) {
	ctx = context.WithoutCancel(ctx)
	room, err := s.q().GetRefinementByEntity(ctx, entityID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.D.Log.Warn("could not tell the refinement session its entity changed", "entity", entityID, "error", err)
		}
		return
	}
	if room.ProjectID == projectID {
		s.pushSessions(ctx, projectID)
	}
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
	} else {
		s.syncDelivery(ctx, projectID)
	}
	s.pushCredentials(ctx, projectID)
	now := s.D.Clock()
	s.reconcileAndApply(ctx, projectID, now)
	// The desk's settings changed: it rolls between turns rather than
	// waiting for a quiet moment (Java FrontDeskHooks.rollBetweenTurns).
	if _, ok, err := s.mutate(ctx, projectID, func(r *store.FrontDesk) bool { r.RollRequestedAt = &now; return true }); err != nil {
		s.D.Log.Warn("could not ask the desk to roll onto its new settings; the keeper rolls it once quiet",
			"project", projectID, "error", err)
	} else if ok {
		s.roll(ctx, projectID)
	}
	s.pushSessions(ctx, projectID)
}

// ProjectDeleting removes the project's named agents and its desk (Java
// FrontDeskHooks.projectDeleting).
func (s *Service) ProjectDeleting(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	s.removeNamedAgents(ctx, projectID)
	s.removeDesk(ctx, projectID)
}

// documentJSON is the agent configuration document a desk is created with;
// nil when no path is configured.
func (s *Service) documentJSON(ctx context.Context) ([]byte, error) {
	if s.D.Config.Desk.ConfigurationPath == "" {
		return nil, nil
	}
	doc, err := agentconfig.Service{D: s.D}.DocumentForSpec(ctx)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func ptr[T any](v T) *T { return &v }
