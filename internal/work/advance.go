package work

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The platform's own name on what the phase advance writes (Java
// PhaseAdvance.PLATFORM and TicketWrapperDone.MOVER).
const platform = "qits-projects"

// platformRequester asks for a release when the move names nobody (Java
// PhaseAdvance.PLATFORM_REQUESTER).
const platformRequester = "ticket-lifecycle"

// asksAgain ends a note on a failure to ask for a release. It is also how the
// reconcile finds the epics it asks again for, so a new wording leaves the
// epics out that wait on the old one.
const asksAgain = "The platform asks again every 10 minutes."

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
		s.deliver(ctx, e, by, false)
		return
	}
	if e.Blocked || hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) || hasTag(r.Tags, apigen.WorkTagCondition.String()) {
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
			s.noteTheFlowWaitsForAPerson(ctx, e)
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
		s.noteTheReleaseThatStandsOpen(ctx, e, t)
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
// item into the status the phase runs in (Java PhaseAdvance.handOff). When
// somebody else holds the item by now, its agent is told nothing, as if the
// item had none: the holder moves it on (qits-5035).
func (s Service) handOff(ctx context.Context, e store.Entity, phase string, t target, by string) {
	taken, err := s.takenFromItsAgent(ctx, e)
	if err != nil {
		s.D.Log.Warn("could not read whether an item's agent still holds it, so it is not told the next phase", "item", e.ID,
			"phase", phase, "error", err)
		s.say(ctx, e, turnComment(e, phase, t.branch, workspaces.Turn{Outcome: workspaces.CouldNot,
			Detail: "qits-workspaces did not say whether the item's agent still holds it"}), new(platform))
		return
	}
	if taken {
		s.D.Log.Info("somebody else holds an item, so its agent is not told the next phase", "item", e.ID, "phase", phase)
		return
	}
	text := phaseTurn(s.withApprover(ctx, e), phase, s.qualifiedIDOf(ctx, e), guide.RenderHash(ctx, s.D, guideVariant))
	turn := s.D.Dispatch.Turn(ctx, s.itemOf(ctx, e), text)
	if turn.Outcome == workspaces.NoAgent {
		s.D.Log.Debug("an item has no agent, so it starts its phase when somebody dispatches one", "item", e.ID, "phase", phase)
		return
	}
	s.say(ctx, e, turnComment(e, phase, t.branch, turn), new(platform))
	if turn.Spoken() {
		s.startPhase(ctx, e, &by)
	}
}

// takenFromItsAgent: the holder of e is known by its id and is not the agent
// dispatched for e. A holder that the dispatch wrote is that agent.
func (s Service) takenFromItsAgent(ctx context.Context, e store.Entity) (bool, error) {
	switch {
	case e.AssigneeID == nil || !e.AssigneeClaimed:
		return false, nil
	case deref(e.AssigneeType) != apigen.AssigneeTypeAgent.String():
		return true, nil
	}
	agents, err := s.D.Agents().ReadAgents(ctx, []workspaces.Item{s.itemOf(ctx, e)})
	if err != nil {
		return false, err
	}
	if agents, err = s.agentsOn(ctx, e, agents); err != nil {
		return false, err
	}
	return !slices.ContainsFunc(agents, func(a workspaces.Agent) bool { return strings.EqualFold(a.AgentID, *e.AssigneeID) }), nil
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
	turn := s.D.Dispatch.Turn(ctx, s.itemOf(ctx, e), stopTurn(named, by, e, s.supersededByOf(ctx, e)))
	switch {
	case turn.Outcome == workspaces.NoAgent:
		return
	case turn.Spoken():
		s.say(ctx, e, "Told the agent working on `"+t.branch+"` that `"+named+"` was dropped, and to stop work on it.", new(platform))
	default:
		detail := ""
		if strings.TrimSpace(turn.Detail) != "" {
			detail = ": " + turn.Detail
		}
		s.say(ctx, e, "Could not tell an agent on `"+t.branch+"` that `"+named+"` was dropped"+detail+". The "+
			strings.ToLower(e.Archetype)+" is DROPPED and nothing was told to stop.", new(platform))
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
		approver := *e.PreApprovedBy
		agent := isAgentToken(approver)
		s.scheduleAs(ctx, e, mover{name: &approver, person: !agent, adminAgent: agent}, approver,
			func(refusal string) string {
				return s.approverShown(ctx, approver) + " pre-approved scheduling this " + strings.ToLower(e.Archetype) +
					", but the platform could not schedule it: " + refusal + ". It stays REFINED. Once that is fixed, a" +
					" person can schedule it (READY_FOR_DEV), or press Dispatch."
			}, by)
	}
	return true
}

// scheduleOnTheDeskPreApproval schedules e as the platform's desk, while the
// platform's project still has the delivery loop and start_refined on; else the
// pre-approval is withdrawn. The project is read by its slug: the caller here is mostly the
// item's agent or the boot sweep, and only a desk's request carries its id.
func (s Service) scheduleOnTheDeskPreApproval(ctx context.Context, e store.Entity, by string) {
	p, err := s.q().GetProjectBySlug(ctx, caller.PlatformProject)
	if err != nil {
		s.D.Log.Warn("an item carries the desk's pre-approval, but the delivery settings of the platform's project could not be read",
			"item", e.ID, "error", err)
		s.noteTheFlowWaitsForAPerson(ctx, e)
		return
	}
	if !p.DeliveryEnabled || !p.DeliveryStartRefined {
		if _, err := s.setPreApprovedBy(ctx, e.ID, nil, &by); err != nil {
			s.D.Log.Warn("the withdrawn desk pre-approval could not be cleared", "item", e.ID, "error", err)
		}
		s.noteTheFlowWaitsForAPerson(ctx, e)
		return
	}
	name := deskPreApproval
	s.scheduleAs(ctx, e, mover{name: &name, desk: true, project: p.ID, everywhere: true, declared: deskPreApproval},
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
		s.say(ctx, e, refused(he.Message), new(platform))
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
func (s Service) noteTheFlowWaitsForAPerson(ctx context.Context, e store.Entity) {
	if s.D.Dispatch == nil || theLiveOne(s.agentsOf(ctx, e)) == nil {
		return
	}
	s.say(ctx, e, waitingForSchedule, new(platform))
}

// agentsOf are the agents of e, when this service dispatches agents.
func (s Service) agentsOf(ctx context.Context, e store.Entity) []workspaces.Agent {
	if s.D.Dispatch == nil {
		return nil
	}
	return s.agentsFor(ctx, e)
}

// agentsFor are the agents of e as far as they are known; what is not is a warning.
func (s Service) agentsFor(ctx context.Context, e store.Entity) []workspaces.Agent {
	out, err := s.agentsOn(ctx, e, s.D.Agents().AgentsFor(ctx, []workspaces.Item{s.itemOf(ctx, e)}))
	if err != nil {
		s.D.Log.Warn("could not tell all the agents that work on an item; the others are not counted", "item", e.ID, "error", err)
	}
	return out
}

// agentsOn are those of agents, asked for e, that work on it; an error when it
// is not known of each of them.
func (s Service) agentsOn(ctx context.Context, e store.Entity, agents []workspaces.Agent) ([]workspaces.Agent, error) {
	if len(agents) == 0 {
		return nil, nil
	}
	item, err := resolve.Item(ctx, s.q(), e)
	if err != nil {
		return nil, err
	}
	return workspaces.OnItem(s.D.Log, agents, item)
}

func theLiveOne(agents []workspaces.Agent) *workspaces.Agent {
	for i := range agents {
		if agents[i].Active() {
			return &agents[i]
		}
	}
	return nil
}

// noteTheReleaseThatStandsOpen says which release request still names the
// item's branch, after a move back (Java
// PhaseAdvance.noteTheReleaseThatStandsOpen). The release requests are
// qits-release's; an unknown answer says nothing.
func (s Service) noteTheReleaseThatStandsOpen(ctx context.Context, e store.Entity, t target) {
	agent := theLiveOne(s.agentsOf(ctx, e))
	if agent == nil {
		return
	}
	projects := s.projectsOf(e)
	for _, b := range agent.Branches {
		if !app.BranchOfItem(t.branch, b.Branch) {
			continue
		}
		repos, repo, err := projects.find(ctx, b.Repository)
		if errors.Is(err, githost.ErrNotFound) {
			continue
		}
		if err != nil {
			s.D.Log.Warn("a branch's repository could not be read, so no release request is looked for", "item", e.ID,
				"branch", b.Branch, "repository", shown(b.Repository), "error", err)
			continue
		}
		open, err := s.D.ReleasesOf().OpenCarrying(ctx, repo.ID, b.Branch)
		if err != nil {
			s.D.Log.Info("the release requests were not asked which one carries an item's branch", "item", e.ID,
				"branch", b.Branch, "error", err)
			return
		}
		if open != "" {
			where := ""
			if repos.projectID != e.ProjectID {
				where = " in project `" + repos.slug + "`"
			}
			s.say(ctx, e, "Release request "+open+" still names `"+b.Branch+"`"+where+" as a source: the release was not withdrawn,"+
				" and withdrawing or declining it is a person's decision.", new(platform))
		}
	}
}

// deliver asks for the release of a VERIFIED item's branches (Java
// PhaseAdvance.releaseAgentBranches) and moves a ticket to DONE once nothing
// of it is left to release (qits-4666). It needs no agent of the item
// (qits-5420). again is the periodic pass: it asks for what no request carries
// yet, and says only what the thread does not say. It answers whether the item
// was closed, or elsewhere: another one looks at it now, so nothing was done here.
//
// One replica at a time does it for an item. qits-release puts a branch that is
// asked for twice on the one open request; the hold is for the rest: a request
// that ends between the read and the asking, and what the thread is told. It is
// a row with an end, so that no connection waits for the other services.
func (s Service) deliver(ctx context.Context, listed store.Entity, by string, again bool) (closed, elsewhere bool) {
	if s.D.Releases == nil {
		return false, false
	}
	failed := func(err error) (closed, elsewhere bool) {
		s.D.Log.Warn("the release of a VERIFIED item could not be looked at; the next interval asks again", "item", listed.ID, "error", err)
		return false, false
	}
	holder := newID()
	held, err := s.q().HoldItemRelease(ctx, store.HoldItemReleaseParams{EntityID: listed.ID, Holder: holder, Seconds: int32(releaseHeldFor / time.Second)})
	if err != nil {
		return failed(err)
	}
	if held == 0 {
		s.D.Log.Info("the release of an item is asked for by another one now", "item", listed.ID)
		return false, true
	}
	defer func() {
		if err := s.q().LetGoOfItemRelease(context.WithoutCancel(ctx), store.LetGoOfItemReleaseParams{EntityID: listed.ID, Holder: holder}); err != nil {
			s.D.Log.Warn("the hold on an item's release could not be let go; it ends by itself", "item", listed.ID, "error", err)
		}
	}()
	ctx, stop := context.WithTimeout(ctx, releaseTime)
	defer stop()
	e, err := s.q().GetEntity(ctx, listed.ID)
	if err != nil {
		return failed(err)
	}
	// Else it was moved on, or closed by the one before.
	return e.Status == lifecycle.Verified && s.askForRelease(ctx, e, by, again), false
}

// How long one replica asks for an item's release at most, and when its hold
// ends by itself: later, so that never two do.
const releaseTime, releaseHeldFor = 4 * time.Minute, 5 * time.Minute

// askForRelease is deliver under the hold on the item.
func (s Service) askForRelease(ctx context.Context, e store.Entity, by string, again bool) bool {
	epic, due := e.Archetype == apigen.ArchetypeEpic.String(), e.ReleaseDueAt != nil
	early := due && s.D.Clock().Before(e.ReleaseDueAt.Add(closeAfter)) // told before the branches are read
	requester := cmp.Or(strings.TrimSpace(by), platformRequester)
	hold := ""
	// The pass asks the ledger, and every repository of the git host only when
	// the move could not, and before it closes a ticket.
	everywhere := !again
	if due && again {
		stored, err := s.q().GetItemRelease(ctx, e.ID)
		if err != nil {
			s.D.Log.Warn("could not read what is known of an item's release; the next interval asks again", "item", e.ID, "error", err)
			return false
		}
		everywhere = stored.SweptFor == nil || !stored.SweptFor.Equal(*e.ReleaseDueAt)
	}
	var item verifiedItems
	var answer app.Released
	for {
		var ok bool
		item, answer, ok = s.verifiedItem(ctx, e, again, everywhere)
		if ok {
			var err error
			if hold, err = s.releaseHeldBy(ctx, e, &item); err != nil {
				s.D.Log.Warn("could not read whether an item's release is held; the next interval asks again", "item", e.ID, "error", err)
				return false
			}
			item.each(func(i *app.VerifiedItem) { i.Again, i.Requester, i.Wait = again, requester, hold != "" })
			if answer, err = s.release(ctx, item); err != nil {
				s.D.Log.Info("an item is VERIFIED, but the release requests could not be asked for its release", "item", e.ID,
					"error", err)
				return false
			}
		}
		if item.swept {
			s.stored(ctx, e, s.q().SweptForItemRelease(ctx, store.SweptForItemReleaseParams{DueAt: e.ReleaseDueAt, EntityID: e.ID}))
		}
		if !answer.NothingToRelease || everywhere || !due || epic {
			break
		}
		everywhere = true
	}
	for b, commit := range answer.Heads {
		if due && !again { // the pass sees what may have been pushed since
			s.stored(ctx, e, s.q().CommitOfItemReleaseBranch(ctx, store.CommitOfItemReleaseBranchParams{CommitSha: commit, EntityID: e.ID,
				DueAt: *e.ReleaseDueAt, RepositoryID: b.RepositoryID, Branch: b.Branch}))
		}
	}
	for b, request := range answer.Reopened {
		if due {
			s.stored(ctx, e, s.q().ReopenItemReleaseBranch(ctx, store.ReopenItemReleaseBranchParams{Reopens: request, EntityID: e.ID,
				DueAt: *e.ReleaseDueAt, RepositoryID: b.RepositoryID, Branch: b.Branch}))
		}
	}
	for _, b := range answer.Taken {
		if due {
			s.stored(ctx, e, s.q().TakeItemReleaseBranch(ctx, store.TakeItemReleaseBranchParams{EntityID: e.ID, DueAt: *e.ReleaseDueAt,
				RepositoryID: b.RepositoryID, Branch: b.Branch}))
		}
	}
	if answer.Waiting {
		answer.Sentence = strings.TrimSpace(answer.Sentence + " The release of this " + strings.ToLower(e.Archetype) + " waits: " + hold +
			". The platform asks for it within 10 minutes once that is over.")
	}
	if answer.NothingToRelease && item.agents != nil && again && !epic {
		answer = app.Released{Failed: true, Cause: item.agents, Held: []string{"Nothing is left to release, but the agents of this ticket could" +
			" not be read from qits-workspaces, so it is not moved to DONE."}}
	}
	if answer.Failed {
		s.D.Log.Warn("the release of a VERIFIED item could not be asked for; the next interval asks again", "item", e.ID,
			"held", answer.Held, "error", answer.Cause)
	}
	// Whoever moved the ticket to VERIFIED may still be at it, and a commit on
	// its way: a check closeAfter that move reads the branches anew (closesoon.go).
	wait := early && answer.NothingToRelease && !epic
	if wait && item.alone && !again {
		answer.Sentence = strings.TrimSpace(answer.Sentence + " The platform moves this ticket to DONE shortly.")
	}
	s.sayReleased(ctx, e, answer, again, item.alone && due)
	if wait {
		s.checkSoon(e)
	}
	if epic {
		if due && !answer.Failed && !answer.Waiting {
			if err := s.q().ReleaseAsked(ctx, store.ReleaseAskedParams{ID: e.ID, ReleaseDueAt: e.ReleaseDueAt}); err != nil {
				s.D.Log.Warn("could not store that an epic's release was asked for; the next interval asks again", "epic", e.ID, "error", err)
			}
		}
		return false
	}
	return answer.NothingToRelease && !wait && s.closeDelivered(ctx, e, item.others)
}

// stored logs a note on e's release that could not be written.
func (s Service) stored(ctx context.Context, e store.Entity, err error) {
	if err != nil {
		s.D.Log.WarnContext(ctx, "could not store how far an item's release is", "item", e.ID, "error", err)
	}
}

// sayReleased says on e's thread what became of its release. The pass says a
// sentence only when the thread does not hold it since the item was moved to
// VERIFIED: the thread is what remembers a failure that was named, across
// restarts too. What holds the release of an item that is alone, without an
// agent, goes to its holder and the desk; a withdrawn request always to the holder.
func (s Service) sayReleased(ctx context.Context, e store.Entity, answer app.Released, again, alone bool) {
	held := answer.Held
	parts := []string{}
	if answer.Sentence != "" {
		parts = append(parts, answer.Sentence)
	}
	if again && len(held)+len(parts) > 0 {
		thread, err := s.q().ListCommentsOf(ctx, []string{e.ID})
		if err != nil {
			s.D.Log.Warn("a thread could not be read, so nothing is said of the release", "item", e.ID, "error", err)
			return
		}
		said := func(line string) bool {
			return slices.ContainsFunc(thread, func(c store.EntityComment) bool {
				return (e.ReleaseDueAt == nil || !c.CreatedAt.Before(*e.ReleaseDueAt)) && strings.Contains(c.Body, line)
			})
		}
		parts = slices.DeleteFunc(parts, said)
		held = slices.DeleteFunc(slices.Clone(held), said)
	}
	parts = append(parts, held...)
	if len(parts) == 0 {
		return
	}
	if answer.Failed && len(held) > 0 {
		parts = append(parts, asksAgain)
	}
	withdrawn := slices.ContainsFunc(held, func(line string) bool { return slices.Contains(answer.Withdrawn, line) })
	if !withdrawn && (!alone || len(held) == 0) {
		s.say(ctx, e, strings.Join(parts, " "), new(platform))
		return
	}
	var said *toldComment
	err := s.inTx(ctx, func(q *store.Queries) (err error) {
		said, err = s.writeToHolder(ctx, q, e, alone, strings.Join(parts, " "))
		return err
	})
	if err != nil {
		s.D.Log.Warn("could not say on an item's thread what holds its release", "item", e.ID, "error", err)
		return
	}
	s.announce(ctx, said)
}

// closeDelivered moves a VERIFIED ticket that has nothing left to release to
// DONE, and says how its wrapper release request ended when one did (Java
// TicketWrapperDone.verified). It answers whether it moved: an unread ending
// leaves the ticket to the next interval. With branches in others too, no one
// wrapper's ending is the ticket's.
func (s Service) closeDelivered(ctx context.Context, e store.Entity, others []app.VerifiedItem) bool {
	if e.Archetype != apigen.ArchetypeTicket.String() {
		return false
	}
	if len(others) > 0 {
		return s.done(ctx, e, s.releasedEverywhere(ctx, e, others))
	}
	t, ok, err := s.findTarget(ctx, e)
	if err != nil || !ok {
		return false
	}
	ended, err := s.D.ReleasesOf().WrapperEnded(ctx, e.ProjectID, t.projectSlug, t.repositoryID, t.branch)
	if err != nil {
		s.D.Log.Warn("could not read how a ticket's wrapper release ended; the next interval asks again", "ticket", e.ID, "error", err)
		return false
	}
	if ended.Ending == "" {
		return s.done(ctx, e, "Nothing was left to release for this ticket, so no wrapper release request will end for it:"+
			" the platform moves it to **DONE**.")
	}
	return s.done(ctx, e, endedSentence(t.branch, ended))
}

// done moves a VERIFIED ticket to DONE as the platform and says why (Java
// TicketWrapperDone.done), and answers whether it did; a ticket elsewhere is
// left alone. A ticket whose agent is not finished waits until it is
// (qits-4802, finishedAgentsListener): the agent that has just set VERIFIED always is busy still. The
// agents are read here, as the last thing, since reading the releases takes
// its time.
func (s Service) done(ctx context.Context, e store.Entity, sentence string) bool {
	agents, err := s.D.Agents().ReadAgents(ctx, []workspaces.Item{s.itemOf(ctx, e)})
	if err == nil {
		agents, err = s.agentsOn(ctx, e, agents)
	}
	if err != nil {
		s.D.Log.Warn("a ticket's agents could not be read before its DONE; the next interval asks again", "ticket", e.ID, "error", err)
		return false
	}
	for _, a := range agents {
		if why := a.Unfinished(); why != "" {
			s.D.Log.Info("a ticket has nothing left to release, but its agent is not finished",
				"ticket", e.ID, "agent", a.AgentID, "why", why)
			return false
		}
	}
	name := platform
	res, err := s.move(ctx, apigen.ArchetypeTicket.String(), e.ID, lifecycle.Verified, lifecycle.Done, mover{name: &name, verified: e.ReleaseDueAt}, dropOutcome{})
	if err != nil {
		s.D.Log.Warn("a ticket's release ended but it could not be moved to DONE", "ticket", e.ID, "error", err)
		return false
	}
	if res == nil { // moved back meanwhile, and maybe to VERIFIED again
		if e, err = s.q().GetEntity(ctx, e.ID); err == nil {
			s.checkSoon(e)
		}
		return false
	}
	s.afterMove(ctx, res, &name)
	s.say(ctx, res.r.Entity, sentence, &name)
	s.D.RoomsOf().DiscardOf(ctx, e.ID) // last: it asks qits-workspaces, which takes its time
	return true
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
		id := strings.TrimPrefix(branch, "ticket/")
		return "The platform looked for branches named `" + branch + "` and `" + app.ExternalBranch(id) + "`, also with a suffix, in all projects:" +
			" none is left to release. The wrapper repository has no `" + branch + "`, and none of its release requests carried one. The platform" +
			" moves this ticket to **DONE**."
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
		e.Blocked || hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) || hasTag(r.Tags, apigen.WorkTagCondition.String()) {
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

// WrapperDoneAfterStart is how long after a start the first one runs, so that
// many deployments in a row do not put it off (qits-5549). Not at once: the
// services it asks may start at the same time.
const WrapperDoneAfterStart = 30 * time.Second

// ReconcileVerified is Java TicketWrapperDone.reconcile: every VERIFIED
// ticket is asked for the release of what no request carries yet, and moved
// to DONE when nothing of it is left to release. An epic is asked for only
// when its thread says so, and never moved. It answers how many were closed.
func (s Service) ReconcileVerified(ctx context.Context) int {
	rows, err := s.q().ListVerifiedToReconcile(ctx, asksAgain)
	if err != nil {
		s.D.Log.Warn("could not list the VERIFIED items to reconcile; retried on the next interval", "error", err)
		return 0
	}
	closed := 0
	for _, listed := range rows {
		// Read again: the ones before took their time, and nothing is asked
		// for an item somebody has moved back since.
		e, err := s.q().GetEntity(ctx, listed.ID)
		if err != nil || e.Status != lifecycle.Verified {
			continue
		}
		if done, _ := s.deliver(ctx, e, "", true); done {
			closed++
		}
	}
	return closed
}

// KeepReconcilingVerified runs ReconcileVerified first after the time first,
// then every interval, until ctx ends.
func (s Service) KeepReconcilingVerified(ctx context.Context, first, interval time.Duration) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(first):
		s.ReconcileVerified(ctx)
	}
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
