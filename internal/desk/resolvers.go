package desk

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// rollSettle is how long after a roll a listing's resolversStale is not
// believed: the roll recreated the container, and the runner's report of
// the new one may lag the listing (Java DeskLeases.ROLL_SETTLE).
const rollSettle = 2 * time.Minute

// refreshCooldown is how long a lease still reading stale at the generation
// its refresh answered is left alone before it may be refreshed again
// (Java qits.projects.target-leases.refresh-cooldown).
var refreshCooldown = 30 * time.Minute

// resolversRead is what a listing said of a lease's resolvers, and when.
type resolversRead struct {
	stale      bool
	generation int64
	at         time.Time
}

// refreshed is a refresh this process made: the generation it answered,
// and when.
type refreshed struct {
	generation int64
	at         time.Time
}

// resolvers is what this process knows of the desk leases' resolvers
// (Java DeskLeases, qits-2091). Call its methods with Service.mu held.
type resolvers struct {
	read        map[string]resolversRead
	refreshedTo map[string]refreshed
	rolledAt    map[string]time.Time
}

func (s *Service) leaseState() *resolvers {
	if s.res == nil {
		s.res = &resolvers{read: map[string]resolversRead{}, refreshedTo: map[string]refreshed{}, rolledAt: map[string]time.Time{}}
	}
	return s.res
}

// noteResolvers keeps what a listing says of l's resolvers; a lease that
// says nothing is not kept.
func (s *Service) noteResolvers(l systemleases.Lease, at time.Time) {
	if l.ID == "" || l.ResolversStale == nil {
		return
	}
	var gen int64
	if l.Generation != nil {
		gen = *l.Generation
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaseState().read[l.ID] = resolversRead{stale: *l.ResolversStale, generation: gen, at: at}
}

// keepResolvers forgets every lease no desk names.
func (s *Service) keepResolvers(desked map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.leaseState()
	for id := range r.read {
		if !desked[id] {
			delete(r.read, id)
		}
	}
	for id := range r.refreshedTo {
		if !desked[id] {
			delete(r.refreshedTo, id)
		}
	}
	for id := range r.rolledAt {
		if !desked[id] {
			delete(r.rolledAt, id)
		}
	}
}

// rolled stamps that the lease's container was recreated now, and forgets
// what the listing said of the old one.
func (s *Service) rolled(leaseID string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.leaseState()
	delete(r.read, leaseID)
	r.rolledAt[leaseID] = at
}

// resolversStale is true when the desk's lease is RUNNING and the last
// listing read its resolvers stale (Java DeskLeases.resolversStale): not
// again at the generation a refresh answered until refreshCooldown after
// it, and not on a reading within rollSettle of a roll.
func (s *Service) resolversStale(row store.FrontDesk, now time.Time) bool {
	if row.LeaseID == nil || text(row.ReportedState) != systemleases.Running {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.leaseState()
	read, ok := r.read[*row.LeaseID]
	if !ok || !read.stale {
		return false
	}
	if done, ok := r.refreshedTo[*row.LeaseID]; ok && done.generation == read.generation && now.Before(done.at.Add(refreshCooldown)) {
		s.D.Log.Debug("a desk lease still reads its resolvers stale at the generation it was refreshed to; not refreshed"+
			" again before the cooldown ends", "project", row.ProjectID, "lease", *row.LeaseID, "generation", read.generation)
		return false
	}
	at, ok := r.rolledAt[*row.LeaseID]
	return !ok || read.at.After(at.Add(rollSettle))
}

// turnRunning is true while a turn runs on the desk: the rollup reads BUSY,
// never WAITING (Java FrontDeskSpecRoll.turnRunning).
func (s *Service) turnRunning(projectID string) bool {
	return s.Host.Registry.Activity(projectID) == daemon.ActivityBusy
}

// daemonSettle is how long after its start this process waits to hear from a
// RUNNING desk's daemon. A daemon reconnects within 30 seconds of losing the
// process before this one, and then tells its sessions' activity.
const daemonSettle = 2 * time.Minute

// unheard is true while this process is new and does not know yet whether
// the desk is in use: that is not a desk between turns, nor a quiet one. It
// ends with daemonSettle, so a desk whose daemon never connects still rolls.
func (s *Service) unheard(projectID string, now time.Time) bool {
	_, heard := s.Host.Registry.LastUse(projectID)
	return !heard && now.Before(s.started.Add(daemonSettle))
}

// lastUse is when the desk was last used: what this process heard, or the
// row's stamp when that is later. The stamp, at most evidenceInterval behind,
// is what is left of the uses a process before this one heard. Zero for none.
func (s *Service) lastUse(row store.FrontDesk) time.Time {
	last, _ := s.Host.Registry.LastUse(row.ProjectID)
	if row.LastDemandAt != nil && row.LastDemandAt.After(last) {
		last = *row.LastDemandAt
	}
	return last
}

// quiet: the desk was not used within the quiet window and no agent is busy
// or waiting (Java FrontDeskSpecRoll.quiet). A quiet window of zero or less
// is never quiet.
func (s *Service) quiet(row store.FrontDesk, now time.Time) bool {
	window := s.D.Config.Desk.Quiet()
	if window == 0 || s.lastUse(row).After(now.Add(-window)) {
		return false
	}
	a := s.Host.Registry.Activity(row.ProjectID)
	return a != daemon.ActivityBusy && a != daemon.ActivityWaiting
}

// refreshIfStale refreshes the desk's RUNNING lease when its resolvers read
// stale, between turns (Java FrontDeskSpecRoll.refreshIfStale): qits-system
// recreates its container on the same work volume.
func (s *Service) refreshIfStale(ctx context.Context, row store.FrontDesk, now time.Time) bool {
	if !s.resolversStale(row, now) {
		return false
	}
	if s.unheard(row.ProjectID, now) {
		s.D.Log.Info("the desk has stale resolvers and its daemon has not reported to this new process yet; its lease is"+
			" refreshed later", "project", row.ProjectID)
		return false
	}
	if s.turnRunning(row.ProjectID) {
		s.D.Log.Info("the desk has stale resolvers and a turn is running; its lease is refreshed when the turn ends",
			"project", row.ProjectID)
		return false
	}
	l, err := s.Leases.Refresh(ctx, *row.LeaseID)
	if err != nil {
		s.D.Log.Info("qits-system did not refresh the desk's lease (resolvers stale); the next pass asks again if it"+
			" still reads stale", "project", row.ProjectID, "lease", *row.LeaseID, "error", err)
		return false
	}
	gen := int64(-1)
	if l != nil && l.Generation != nil {
		gen = *l.Generation
	}
	s.mu.Lock()
	s.leaseState().refreshedTo[*row.LeaseID] = refreshed{generation: gen, at: now}
	s.mu.Unlock()
	s.D.Log.Info("refreshed the desk's lease (resolvers stale); its container is recreated on the same work volume",
		"project", row.ProjectID, "lease", *row.LeaseID, "generation", gen)
	return true
}
