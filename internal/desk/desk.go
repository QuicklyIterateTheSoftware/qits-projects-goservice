// Package desk is the platform's front desk (Java deskhost): its row, the
// demand that wants it up, the agents beside it, which qits-workspaces runs
// (qits-4854), and the APIs on all of it.
//
// There is one desk and one UI builder for all projects, and they and the
// refinement rooms of every project run in the workspace of the platform's own
// project, the home (qits-5404). Which agents are wanted, with their surfaces,
// rights and sessions, is decided here; qits-workspaces is told through Runner.
// Without one (unit tests) nothing starts.
package desk

import (
	"context"
	"errors"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The kinds of the tokens qits-workspaces mints for these agents (Java FrontDeskTokens).
const (
	KindDelivery   = caller.DeskContextKind
	KindSession    = "desk-session"
	KindNamedAgent = "named-agent"
)

// Desired states of a desk.
const (
	Running = "RUNNING"
	Stopped = "STOPPED"
)

// Service is the desk and the agents beside it.
type Service struct {
	D *app.Deps
	// Runner is qits-workspaces, which runs the agents; nil only in a test.
	Runner Runner
	// Triggers composes the desk's opening message and is woken when one is
	// owed. Attach sets one that no sweep keeps; main sets the kept one.
	Triggers *desktriggers.Service

	named  *namedStates
	passes passes
	// nameless is since when the desk reports no conversation.
	nameless nameless
	// catalogueDue is when the keeper next reads the harness report.
	catalogueDue time.Time
}

// Attach builds the desk on d and wires it into d (the desk seam and the
// named agents).
func Attach(d *app.Deps) *Service {
	s := &Service{D: d, Triggers: desktriggers.New(d)}
	s.named = &namedStates{s: s}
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
func (s *Service) deskOf(ctx context.Context, projectID string) (store.FrontDesk, bool, error) {
	row, err := s.q().GetFrontDesk(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.FrontDesk{}, false, nil
	}
	return row, err == nil, err
}

// home is the platform's own project, whose workspace runs the desk, the UI
// builder and the rooms of all projects (qits-5404); ok is false when there is
// none.
func (s *Service) home(ctx context.Context) (store.Project, bool, error) {
	p, err := s.q().GetProjectBySlug(ctx, caller.PlatformProject)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, false, nil
	}
	return p, err == nil, err
}

// noHome refuses what needs the home while there is none.
func noHome() error {
	return app.Errorf(http.StatusConflict, "There is no project %s, whose workspace runs the front desk and the UI builder"+
		" of all projects.", caller.PlatformProject)
}

// wants: something wants the desk up (Java FrontDeskDemand and its sources):
// ALWAYS_ON, delivery, recent use, a refinement room of any project that wants
// its agent, but for the done ones, or a named agent within its idle window.
func (s *Service) wants(ctx context.Context, home store.Project, row *store.FrontDesk, done doneRooms, now time.Time) (bool, error) {
	if home.FrontDeskLifecycle == apigen.FrontDeskLifecycleAlwaysOn.String() || home.DeliveryEnabled || (row != nil && s.recent(row.LastDemandAt, now)) {
		return true, nil
	}
	rooms, err := s.rooms(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range rooms {
		if s.roomWants(r.Refinement, done, now) {
			return true, nil
		}
	}
	agents, err := s.q().ListNamedAgents(ctx, home.ID)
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

// ensureRow creates the desk when there is none (Java FrontDesks.ensureRow).
func (s *Service) ensureRow(ctx context.Context, home string) error {
	n, err := s.q().InsertFrontDesk(ctx, store.InsertFrontDeskParams{ProjectID: home, CreatedAt: s.D.Clock()})
	if err != nil {
		return err
	}
	if n > 0 {
		s.D.Log.Info("created the front desk", "project", home)
	}
	return nil
}

// reconcileAndApply sets the desk's desired state from its demand (Java
// FrontDesks.reconcile), then brings the agents in line. One pass at a time for
// the whole platform: a statement made before an agent was asked for must not
// reach qits-workspaces after the one that wants it. It returns when a pass that
// began after the call is over, or when ctx ends; the pass goes on then.
func (s *Service) reconcileAndApply(ctx context.Context) {
	s.passes.do(ctx, func() {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), passTimeout)
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				s.D.Log.Error("a pass over the agents panicked; the keeper asks again", "panic", r, "stack", string(debug.Stack()))
			}
		}()
		s.pass(detached)
	})
}

// passTimeout ends a pass that hangs: the later ones wait for it.
const passTimeout = 3 * time.Minute

func (s *Service) pass(ctx context.Context) {
	home, ok, err := s.home(ctx)
	if err != nil {
		s.D.Log.Warn("could not read the platform's project, so nothing is stated; the keeper asks again", "error", err)
		return
	}
	if !ok {
		return
	}
	now := s.D.Clock()
	live := sync.OnceValues(func() (map[string]projectAgent, error) { return s.liveAgents(ctx, home) })
	done, unread := s.settleRooms(ctx, home.ID, now, live)
	if err := s.reconcile(ctx, home, done, now); err != nil {
		s.D.Log.Warn("could not reconcile the front desk", "project", home.ID, "error", err)
		return
	}
	if unread != nil {
		// An agent that is left out is removed, so nothing is stated on a guess.
		s.D.Log.Warn("could not tell which refinement rooms are done with their agent; the keeper asks again", "project", home.ID, "error", unread)
		return
	}
	s.checkBriefChange(ctx, home, now, live)
	s.apply(ctx, home, done, live)
}

func (s *Service) reconcile(ctx context.Context, home store.Project, done doneRooms, now time.Time) error {
	row, ok, err := s.deskOf(ctx, home.ID)
	if err != nil || !ok {
		return err
	}
	want, err := s.wants(ctx, home, &row, done, now)
	if err != nil {
		return err
	}
	next := Stopped
	if want {
		next = Running
	}
	n, err := s.q().SetFrontDeskDesired(ctx, store.SetFrontDeskDesiredParams{ProjectID: home.ID, Desired: next})
	if err == nil && n > 0 {
		s.D.Log.Info("the front desk is now desired "+next, "project", home.ID)
	}
	return err
}

// Ensure wants the desk up now (Java FrontDesks.ensure).
func (s *Service) Ensure(ctx context.Context) error {
	home, ok, err := s.home(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return noHome()
	}
	now := s.D.Clock()
	if err := s.ensureRow(ctx, home.ID); err != nil {
		return err
	}
	if err := s.q().SetFrontDeskDemand(ctx, store.SetFrontDeskDemandParams{ProjectID: home.ID, LastDemandAt: &now}); err != nil {
		return err
	}
	s.reconcileAndApply(ctx)
	return nil
}

// removeDesk deletes the row and has qits-workspaces remove the agents.
func (s *Service) removeDesk(ctx context.Context, home store.Project) {
	onWorkspaces, err := s.q().DeleteFrontDesk(ctx, home.ID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.D.Log.Warn("could not remove the front desk", "project", home.ID, "error", err)
		}
		return
	}
	if onWorkspaces && s.letGo(ctx, home.ID, home.Slug) {
		s.remember(ctx, home.ID, nil)
	}
	s.D.Log.Info("removed the front desk", "project", home.ID)
}

// changed makes the desk when something wants it, then has a pass.
func (s *Service) changed(ctx context.Context) {
	detached := context.WithoutCancel(ctx)
	if home, ok, err := s.home(detached); err == nil && ok {
		if want, err := s.wants(detached, home, nil, nil, s.D.Clock()); err == nil && want {
			_ = s.ensureRow(detached, home.ID)
		}
	}
	s.reconcileAndApply(ctx)
}

// RoomsChanged: a room opened or went, or its demand moved (Java
// FrontDeskHooks.onRefinementDemandChanged). Whichever project it is of, its
// agent is the home's.
func (s *Service) RoomsChanged(ctx context.Context, _ string) { s.changed(ctx) }

// ProjectChanged: a project's lifecycle or delivery moved (Java
// FrontDeskHooks.onChanged and onDeliveryChanged). Only the home's count.
func (s *Service) ProjectChanged(ctx context.Context, _ string) { s.changed(ctx) }

// ProjectDeleting removes the named agents and the desk with the home (Java
// FrontDeskHooks.projectDeleting). With any other project go its rooms and
// what is left of its own agents; the desk stays.
func (s *Service) ProjectDeleting(ctx context.Context, projectID string) {
	ctx = context.WithoutCancel(ctx)
	home, ok, err := s.home(ctx)
	if err != nil {
		s.D.Log.Warn("could not read the platform's project, so the agents of a project that is deleted stay", "project", projectID, "error", err)
		return
	}
	if ok && home.ID == projectID {
		s.removeNamedAgents(ctx, projectID)
		s.removeDesk(ctx, home)
		return
	}
	if ok {
		s.letOthersGo(ctx, home, projectID)
	}
	n, err := s.q().DeleteProjectRefinements(ctx, projectID)
	if err != nil {
		s.D.Log.Warn("could not discard the refinement rooms of a project that is deleted", "project", projectID, "error", err)
		return
	}
	s.D.Log.Info("discarded the refinement rooms of a project that is deleted", "project", projectID, "rooms", n)
	s.reconcileAndApply(ctx)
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
