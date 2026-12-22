package work

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The platform's own name on what the phase advance writes (Java
// PhaseAdvance.PLATFORM and TicketWrapperDone.MOVER).
const platform = "qits-projects"

// platformRequester asks for a release when the move names nobody (Java
// PhaseAdvance.PLATFORM_REQUESTER).
const platformRequester = "ticket-lifecycle"

// waitingForSchedule is Java PhaseAdvance.WAITING_FOR_SCHEDULE.
const waitingForSchedule = "Refined; waiting for a person to schedule it (READY_FOR_DEV)."

// afterTransition is Java PhaseAdvance.afterTransition: after a move the
// status door recorded, it starts the phase the new status starts, tells
// a dropped item's agent to stop, asks for the release of a VERIFIED
// item's branches, and closes a ticket whose release ended. It never
// fails: what goes wrong is logged or said on the thread.
func (s Service) afterTransition(ctx context.Context, moved store.Entity, before, by string) {
	r, err := loadOne(ctx, s.q(), moved.ID)
	if err != nil || r == nil {
		return
	}
	e := r.Entity
	if lifecycle.RunsNoPhase(e.Archetype) {
		return
	}
	if e.Status == lifecycle.Verified {
		nothing := s.releaseAgentBranches(ctx, e, by)
		s.closeIfDelivered(ctx, e, nothing)
		return
	}
	if e.Blocked || hasTag(r.Tags, lifecycle.ReservedForHuman) || hasTag(r.Tags, lifecycle.Condition) {
		return
	}
	held, err := s.holding(ctx, r)
	if err != nil || len(held) > 0 {
		return
	}
	switch {
	case lifecycle.StartedStatusOf(before) == e.Status && before != "":
		return // the phase is already under way
	case before == lifecycle.Refined && e.Status == lifecycle.ReadyForDev:
		return // scheduling starts nothing
	case before == lifecycle.Dropped && e.Status == lifecycle.Reported:
		return // a reopen starts nothing
	}
	phase := phaseOf(e)
	if phase == "" {
		if e.Status == lifecycle.Dropped {
			s.tellTheAgentToStop(ctx, e, by)
			return
		}
		if e.Status == lifecycle.Refined && before == lifecycle.Reported && e.DispatchContinues &&
			!s.scheduleOnItsPreApproval(ctx, e, by) {
			s.noteTheFlowWaitsForAPerson(ctx, e, by)
		}
		return
	}
	t, ok := s.addressOf(ctx, e)
	if !ok {
		return
	}
	if e.DispatchContinues {
		s.handOff(ctx, e, phase, t, by)
	} else {
		s.D.Log.Info("an item's run was dispatched for one phase, so the next is not started until somebody presses again",
			"item", e.ID, "status", e.Status, "phase", phase)
	}
	if e.Status == lifecycle.Implemented || e.Status == lifecycle.Verifying {
		s.noteTheReleaseThatStandsOpen(ctx, e, t, by)
	}
}

// addressOf is the item's wrapper branch, when this service dispatches
// agents and the project has a wrapper (Java PhaseAdvance.addressOf).
func (s Service) addressOf(ctx context.Context, e store.Entity) (target, bool) {
	if s.D.Dispatch == nil {
		return target{}, false
	}
	t, ok, err := s.findTarget(ctx, e)
	if err != nil || !ok {
		s.D.Log.Warn("an item moved but its project has no wrapper repository, so there is no branch to start its phase on",
			"item", e.ID, "status", e.Status, "project", e.ProjectID, "error", err)
	}
	return t, ok && err == nil
}

// handOff tells the item's agent its phase and, once spoken, moves the
// item into the status the phase runs in (Java PhaseAdvance.handOff).
func (s Service) handOff(ctx context.Context, e store.Entity, phase string, t target, by string) {
	text := phaseTurn(e, phase, s.qualifiedIDOf(ctx, e), guide.RenderHash(ctx, s.D, guideVariant))
	turn := s.D.Dispatch.Turn(ctx, e.ID, text)
	if turn.Outcome == workspaces.NoAgent {
		s.D.Log.Debug("an item has no agent, so it starts its phase when somebody dispatches one", "item", e.ID, "phase", phase)
		return
	}
	s.say(ctx, e, turnComment(e, phase, t.branch, turn), &by)
	if turn.Spoken() {
		s.startPhase(ctx, e, &by)
	}
}

// turnComment is Java PhaseAdvance.comment.
func turnComment(e store.Entity, phase, branch string, turn workspaces.Turn) string {
	switch turn.Outcome {
	case workspaces.Delivered:
		return "Started the " + phase + " phase: the agent working in the workspace on `" + branch + "` was told."
	case workspaces.Launched:
		return "Started the " + phase + " phase: no agent was running in the workspace on `" + branch +
			"`, so one was launched to take it."
	case workspaces.Resumed:
		return "Started the " + phase + " phase: the agent on `" + branch + "` had stopped, so it was resumed to take it."
	}
	detail := ""
	if strings.TrimSpace(turn.Detail) != "" {
		detail = ": " + turn.Detail
	}
	return "Could not start the " + phase + " phase" + detail + ". The " + strings.ToLower(e.Archetype) + " is " + e.Status +
		" and nothing is running on it."
}

// tellTheAgentToStop is Java PhaseAdvance.tellTheAgentToStop.
func (s Service) tellTheAgentToStop(ctx context.Context, e store.Entity, by string) {
	t, ok := s.addressOf(ctx, e)
	if !ok {
		return
	}
	named := s.nameOf(ctx, e)
	turn := s.D.Dispatch.Turn(ctx, e.ID, stopTurn(named, by, e, s.supersededByOf(ctx, e)))
	switch {
	case turn.Outcome == workspaces.NoAgent:
		return
	case turn.Spoken():
		s.say(ctx, e, "Told the agent working on `"+t.branch+"` that `"+named+"` was dropped, and to stop work on it.", &by)
	default:
		detail := ""
		if strings.TrimSpace(turn.Detail) != "" {
			detail = ": " + turn.Detail
		}
		s.say(ctx, e, "Could not tell an agent on `"+t.branch+"` that `"+named+"` was dropped"+detail+". The "+
			strings.ToLower(e.Archetype)+" is DROPPED and nothing was told to stop.", &by)
	}
}

// stopTurn is Java PhaseAdvance.stopTurn.
func stopTurn(named, by string, e store.Entity, supersededBy string) string {
	who := by
	if strings.TrimSpace(by) == "" {
		who = "an unnamed caller"
	}
	outcome := ", with no outcome recorded"
	if e.Outcome != nil {
		outcome = ", outcome " + *e.Outcome
	}
	successor := ""
	if supersededBy != "" {
		successor = ", superseded by `" + supersededBy + "`"
	}
	return "`" + named + "` was moved to DROPPED by " + who + outcome + successor + ". Stop work on it now. Do not" +
		" transition it, and do not comment on it as if a phase ran. Leave the workspace standing."
}

func (s Service) supersededByOf(ctx context.Context, e store.Entity) string {
	if e.SupersededByEntityID == nil {
		return ""
	}
	successor, err := s.q().GetEntity(ctx, *e.SupersededByEntityID)
	if err != nil {
		return *e.SupersededByEntityID
	}
	if q := s.qualifiedIDOf(ctx, successor); q != "" {
		return q
	}
	return successor.ID
}

// scheduleOnItsPreApproval schedules a REFINED item on the pre-approval it
// carries; false when it carries none (Java
// PhaseAdvance.scheduleOnItsPreApproval).
func (s Service) scheduleOnItsPreApproval(ctx context.Context, e store.Entity, by string) bool {
	switch {
	case e.PreApprovedBy == nil:
		return false
	case *e.PreApprovedBy == deskPreApproval:
		s.scheduleOnTheDeskPreApproval(ctx, e, by)
	default:
		person := *e.PreApprovedBy
		s.scheduleAs(ctx, e, mover{name: &person, person: true}, person,
			func(refusal string) string {
				return person + " pre-approved scheduling this " + strings.ToLower(e.Archetype) +
					", but the platform could not schedule it: " + refusal + ". It stays REFINED. Once that is fixed, a" +
					" person can schedule it (READY_FOR_DEV), or press Dispatch."
			}, by)
	}
	return true
}

func (s Service) scheduleOnTheDeskPreApproval(ctx context.Context, e store.Entity, by string) {
	p, err := s.q().GetProject(ctx, e.ProjectID)
	if err != nil {
		s.D.Log.Warn("an item carries the desk's pre-approval, but its project's delivery settings could not be read",
			"item", e.ID, "error", err)
		s.noteTheFlowWaitsForAPerson(ctx, e, by)
		return
	}
	if !p.DeliveryEnabled || !p.DeliveryStartRefined {
		if _, err := s.setPreApprovedBy(ctx, e.ID, nil, &by); err != nil {
			s.D.Log.Warn("the withdrawn desk pre-approval could not be cleared", "item", e.ID, "error", err)
		}
		s.noteTheFlowWaitsForAPerson(ctx, e, by)
		return
	}
	name := deskPreApproval
	s.scheduleAs(ctx, e, mover{name: &name, desk: true, project: e.ProjectID, declared: deskPreApproval},
		"the delivery desk (start_refined)", func(refusal string) string {
			return "The delivery desk (start_refined) pre-approved scheduling this " + strings.ToLower(e.Archetype) +
				", but the platform could not schedule it: " + refusal + ". It stays REFINED. Once that is fixed, a person" +
				" can schedule it (READY_FOR_DEV), or the delivery desk can dispatch it with its start-refined rule."
		}, by)
}

// scheduleAs is Java PhaseAdvance.scheduleAs: REFINED → READY_FOR_DEV as
// m, the pre-approval cleared, then the implement phase handed on.
func (s Service) scheduleAs(ctx context.Context, e store.Entity, m mover, approver string, refused func(string) string, by string) {
	res, err := s.move(ctx, e.Archetype, e.ID, lifecycle.Refined, lifecycle.ReadyForDev, m, dropOutcome{})
	var he *app.HTTPError
	switch {
	case errors.As(err, &he) && he.Status == 409:
		s.say(ctx, e, refused(he.Message), &by)
		return
	case err != nil:
		s.D.Log.Warn("a pre-approved item's scheduling failed unexpectedly", "item", e.ID, "approver", approver, "error", err)
		return
	case res == nil:
		return // it left REFINED first
	}
	s.afterMove(ctx, res, m.name)
	row, err := s.setPreApprovedBy(ctx, res.r.ID, nil, &by)
	if err != nil {
		row = res.r.Entity
	}
	if t, ok := s.addressOf(ctx, row); ok {
		s.handOff(ctx, row, lifecycle.PhaseImplement, t, by)
	}
}

// noteTheFlowWaitsForAPerson says a REFINED item's flow waits, when an
// agent works on it (Java PhaseAdvance.noteTheFlowWaitsForAPerson).
func (s Service) noteTheFlowWaitsForAPerson(ctx context.Context, e store.Entity, by string) {
	if s.D.Dispatch == nil || theLiveOne(s.agentsOf(ctx, e)) == nil {
		return
	}
	s.say(ctx, e, waitingForSchedule, &by)
}

// agentsOf are the agents of e, when this service dispatches agents.
func (s Service) agentsOf(ctx context.Context, e store.Entity) []workspaces.Agent {
	if s.D.Dispatch == nil {
		return nil
	}
	var out []workspaces.Agent
	for _, a := range s.D.Agents().AgentsFor(ctx, []string{e.ID}) {
		if a.WorkID != nil && *a.WorkID == e.ID {
			out = append(out, a)
		}
	}
	return out
}

func theLiveOne(agents []workspaces.Agent) *workspaces.Agent {
	for i := range agents {
		if agents[i].Active() {
			return &agents[i]
		}
	}
	return nil
}

// inScope: the branch is the item's wrapper branch, or one of its agent
// branches (<wrapper branch>-<at least one character>), in a repository
// of the item's project (Java PhaseAdvance.inScope over
// WorkBranches.isAgentBranch). An error is a repository row the githost could
// not read, asked for again a few times: whose it is is not known then.
func (s Service) inScope(ctx context.Context, e store.Entity, wrapperBranch string, b workspaces.Branch) (bool, error) {
	prefix := wrapperBranch + "-"
	if wrapperBranch == "" || (b.Branch != wrapperBranch && (!strings.HasPrefix(b.Branch, prefix) || len(b.Branch) == len(prefix))) {
		return false, nil
	}
	var repo githost.Repository
	err := githost.Insist(ctx, func() (err error) { repo, err = s.D.Githost.Repository(ctx, b.RepositoryID); return err })
	if errors.Is(err, githost.ErrNotFound) {
		return false, nil
	}
	return err == nil && repo.ProjectID == e.ProjectID, err
}

// noteTheReleaseThatStandsOpen says which release request still names the
// item's branch, after a move back (Java
// PhaseAdvance.noteTheReleaseThatStandsOpen). The release requests are
// qits-release's; an unknown answer says nothing.
func (s Service) noteTheReleaseThatStandsOpen(ctx context.Context, e store.Entity, t target, by string) {
	agent := theLiveOne(s.agentsOf(ctx, e))
	if agent == nil {
		return
	}
	for _, b := range agent.Branches {
		if ok, err := s.inScope(ctx, e, t.branch, b); err != nil {
			s.D.Log.Warn("a branch's repository could not be read, so no release request is looked for", "item", e.ID,
				"branch", b.Branch, "repository", b.RepositoryID, "error", err)
			continue
		} else if !ok {
			continue
		}
		open, err := s.D.ReleasesOf().OpenCarrying(ctx, b.RepositoryID, b.Branch)
		if err != nil {
			s.D.Log.Info("the release requests were not asked which one carries an item's branch", "item", e.ID,
				"branch", b.Branch, "error", err)
			return
		}
		if open != "" {
			s.say(ctx, e, "Release request "+open+" still names `"+b.Branch+"` as a source: the release was not withdrawn,"+
				" and withdrawing or declining it is a person's decision.", &by)
		}
	}
}

// releaseAgentBranches is the item's side of Java
// PhaseAdvance.releaseAgentBranches: the agents and their branches are read
// here, the releases are asked of the release requests. It answers whether
// nothing is left to release.
//
// With no dispatch or no release requests wired, it says nothing, as Java
// says nothing when it has no agent lookup (PhaseAdvance.java line 1125):
// there is nobody to ask.
func (s Service) releaseAgentBranches(ctx context.Context, e store.Entity, by string) bool {
	if s.D.Dispatch == nil || s.D.Releases == nil {
		return false
	}
	agents := s.agentsOf(ctx, e)
	if len(agents) == 0 {
		text := "No agent is working on this " + strings.ToLower(e.Archetype) + ", so no release was asked for."
		if e.Archetype == lifecycle.Ticket {
			text = "No agent is working on this ticket, so no release was asked for. With no wrapper branch, the platform" +
				" moves it to DONE about 15 minutes from now."
		}
		s.say(ctx, e, text, &by)
		return false
	}
	t, ok, err := s.findTarget(ctx, e)
	if err != nil || !ok {
		s.say(ctx, e, "The "+strings.ToLower(e.Archetype)+"'s branch cannot be named, so no release was asked for.", &by)
		return false
	}
	newest := agents[0]
	if live := theLiveOne(agents); live != nil {
		newest = *live
	}
	wrapper := t.repositoryID
	if strings.TrimSpace(newest.RepositoryID) != "" {
		wrapper = newest.RepositoryID
	}
	var branches []workspaces.Branch
	var outOfScope []string
	for _, a := range agents {
		for _, b := range a.Branches {
			ok, err := s.inScope(ctx, e, t.branch, b)
			if err != nil {
				// Not out of scope: with every branch left out, the ticket would be DONE unreleased (qits-4626).
				s.D.Log.Warn("a branch's repository could not be read, so no release is asked for", "item", e.ID,
					"branch", b.Branch, "repository", b.RepositoryID, "error", err)
				s.say(ctx, e, "The repository of `"+b.Branch+"` could not be read from the git host, so no release was asked for."+
					" Ask for it with a release request.", &by)
				return false
			}
			switch {
			case !ok:
				s.D.Log.Warn("an agent reported a branch outside its scope; not released", "item", e.ID, "agent", a.AgentID,
					"branch", b.Branch, "repository", b.RepositoryID)
				if !slices.Contains(outOfScope, b.Branch) {
					outOfScope = append(outOfScope, b.Branch)
				}
			case !slices.Contains(branches, b):
				branches = append(branches, b)
			}
		}
	}
	requester := by
	if strings.TrimSpace(requester) == "" {
		requester = platformRequester
	}
	answer, err := s.D.ReleasesOf().ReleaseVerified(ctx, app.VerifiedItem{ItemID: e.ID, QualifiedID: s.qualifiedIDOf(ctx, e),
		Archetype: e.Archetype, ProjectID: e.ProjectID, WrapperRepositoryID: wrapper, WrapperBranch: t.branch,
		Branches: branches, OutOfScope: outOfScope, Requester: requester})
	if err != nil {
		s.D.Log.Info("an item is VERIFIED, but the release requests could not be asked for its release", "item", e.ID,
			"error", err)
		return false
	}
	if answer.Sentence != "" {
		s.say(ctx, e, answer.Sentence, &by)
	}
	return answer.NothingToRelease
}

// closeIfDelivered moves a VERIFIED ticket to DONE when nothing is left to
// release, or when the wrapper release request carrying its branch ended
// (Java TicketWrapperDone.verified).
func (s Service) closeIfDelivered(ctx context.Context, e store.Entity, nothingToRelease bool) {
	if e.Archetype != lifecycle.Ticket {
		return
	}
	if nothingToRelease {
		s.done(ctx, e, "Nothing was left to release for this ticket, so no wrapper release request will end for it:"+
			" the platform moves it to **DONE**.")
		return
	}
	t, ok, err := s.findTarget(ctx, e)
	if err != nil || !ok {
		return
	}
	ended, err := s.D.ReleasesOf().WrapperEnded(ctx, e.ProjectID, t.repositoryID, t.branch)
	if err != nil {
		s.D.Log.Warn("could not read whether a ticket's wrapper release ended; the reconcile asks again", "ticket", e.ID, "error", err)
		return
	}
	if ended.Ending == "" {
		return
	}
	s.done(ctx, e, endedSentence(t.branch, ended))
}

// done moves a VERIFIED ticket to DONE as the platform and says why (Java
// TicketWrapperDone.done); a ticket elsewhere is left alone.
func (s Service) done(ctx context.Context, e store.Entity, sentence string) {
	name := platform
	res, err := s.move(ctx, lifecycle.Ticket, e.ID, lifecycle.Verified, lifecycle.Done, mover{name: &name}, dropOutcome{})
	if err != nil || res == nil {
		if err != nil {
			s.D.Log.Warn("a ticket's release ended but it could not be moved to DONE", "ticket", e.ID, "error", err)
		}
		return
	}
	s.afterMove(ctx, res, &name)
	s.say(ctx, res.r.Entity, sentence, &name)
}

// endedSentence is Java TicketWrapperDone.sentence.
func endedSentence(branch string, ended app.WrapperEnding) string {
	request := "`" + ended.QualifiedID + "`"
	switch ended.Ending {
	case "EMPTY":
		return "The wrapper release request " + request + " carrying `" + branch + "` was withdrawn because its fold adds" +
			" nothing to main: there is nothing left to release. The platform moves this ticket to **DONE**."
	case "DELETED_MERGED":
		if ended.DeletedSha != "" {
			sha := ended.DeletedSha
			if len(sha) > 12 {
				sha = sha[:12]
			}
			return "The wrapper branch `" + branch + "` was deleted at `" + sha + "`, which main already contains (wrapper" +
				" release request " + request + "): nothing of it is left to add. The platform moves this ticket to **DONE**."
		}
		return "The wrapper branch `" + branch + "` was deleted, and the last fold of it, in the wrapper release request " +
			request + ", is already contained in main: nothing of it is left to add. The platform moves this ticket to **DONE**."
	case "NO_BRANCH":
		return "No wrapper branch `" + branch + "` exists on the git host and no release request ever carried one, so" +
			" nothing will be released for this ticket. The platform moves it to **DONE**."
	}
	version := ""
	if ended.Version != "" {
		version = ": `" + ended.Version + "` reached main"
	}
	return "The wrapper release request " + request + " carrying `" + branch + "` is **FINALIZED**" + version +
		". The platform moves this ticket to **DONE**."
}

// resumeHeld resumes a pre-approved FLOW run its needs held at REFINED,
// once every need is met: it schedules it on its pre-approval and hands
// the implement phase on (Java PhaseAdvance.resumeHeld). True when it
// resumed it.
func (s Service) resumeHeld(ctx context.Context, id, by string) bool {
	r, err := loadOne(ctx, s.q(), id)
	if err != nil || r == nil {
		return false
	}
	e := r.Entity
	if lifecycle.RunsNoPhase(e.Archetype) || e.Status != lifecycle.Refined || !e.DispatchContinues || e.PreApprovedBy == nil ||
		e.Blocked || hasTag(r.Tags, lifecycle.ReservedForHuman) || hasTag(r.Tags, lifecycle.Condition) {
		return false
	}
	if held, err := s.holding(ctx, r); err != nil || len(held) > 0 {
		return false
	}
	s.D.Log.Info("a REFINED item has every need met and a pre-approval standing; resuming its run", "item", e.ID)
	return s.scheduleOnItsPreApproval(ctx, e, by)
}

// ResumeHeld is Java HeldPreApprovalSweep.sweep, run once at boot: every
// pre-approved FLOW run held at REFINED whose needs are all met now is
// resumed. It answers how many were.
func (s Service) ResumeHeld(ctx context.Context) int {
	ids, err := s.q().ListPreApprovedAtRefinedWithNeeds(ctx)
	if err != nil {
		s.D.Log.Warn("the held pre-approval sweep could not run; retried on the next boot", "error", err)
		return 0
	}
	resumed := 0
	for _, id := range ids {
		if s.resumeHeld(ctx, id, platform) {
			resumed++
		}
	}
	return resumed
}

// WrapperDoneInterval is how often the wrapper-done reconcile runs (Java
// qits.projects.wrapper-done.reconcile-every).
const WrapperDoneInterval = 10 * time.Minute

// ReconcileVerified is Java TicketWrapperDone.reconcile: every VERIFIED
// ticket whose wrapper release ended, by qits-release's account, is moved
// to DONE. It answers how many were.
func (s Service) ReconcileVerified(ctx context.Context) int {
	rows, err := s.q().ListVerifiedTickets(ctx)
	if err != nil {
		s.D.Log.Warn("could not list the VERIFIED tickets to reconcile; retried on the next interval", "error", err)
		return 0
	}
	closed := 0
	for _, e := range rows {
		t, ok, err := s.findTarget(ctx, e)
		if err != nil || !ok {
			continue
		}
		ended, err := s.D.ReleasesOf().WrapperEnded(ctx, e.ProjectID, t.repositoryID, t.branch)
		if err != nil {
			s.D.Log.Warn("could not read whether a ticket's wrapper release ended; the next interval asks again", "ticket", e.ID, "error", err)
			continue
		}
		if ended.Ending == "" {
			continue
		}
		s.done(ctx, e, endedSentence(t.branch, ended))
		closed++
	}
	return closed
}

// KeepReconcilingVerified runs ReconcileVerified every interval until ctx
// ends.
func (s Service) KeepReconcilingVerified(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.ReconcileVerified(ctx)
		}
	}
}
