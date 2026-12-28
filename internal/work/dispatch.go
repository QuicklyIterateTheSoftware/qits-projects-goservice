package work

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The dispatch refusals Java names as constants (EntityDispatch).
const (
	issueNotDispatched  = "An issue is never dispatched: "
	refinedWaits        = "REFINED waits for a person or an admin agent to schedule it (READY_FOR_DEV) before it can be dispatched."
	deskPreApproval     = "delivery desk (start-refined, .config/qits/project.yml)"
	deskOtherProject    = "The delivery desk may dispatch only the items of its own project."
	deskNoRule          = "The delivery desk names the rule it dispatches under."
	deskLoopOff         = "The delivery loop is off for this project (front_desk.delivery.enabled in .config/qits/project.yml)."
	deskStartRefinedOff = "start_refined is off."
	deskSettingsUnread  = "The delivery settings of the platform's project could not be read, so nothing was dispatched. Try again."
	skippedRunning      = "SKIPPED_RUNNING"
)

// parseMode is Java DispatchMode.parse: a missing or unknown mode is a 400.
func parseMode(raw *string) (none apigen.DispatchMode, _ error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return none, badRequest("mode is required: FLOW (run the whole flow) or PHASE (run the next phase).")
	}
	switch strings.ToUpper(strings.TrimSpace(*raw)) {
	case apigen.DispatchModeFlow.String():
		return apigen.DispatchModeFlow, nil
	case apigen.DispatchModePhase.String():
		return apigen.DispatchModePhase, nil
	}
	return none, badRequest("Unknown mode " + *raw + ": FLOW (run the whole flow) or PHASE (run the next phase).")
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	Dispatch      = apigen.EntityDispatchDto
	DispatchState = apigen.EntityDispatchStateDto
)

// target is where an item's agent works: the wrapper and its branch (Java
// EntityWorkspaces.Target).
type target struct {
	projectSlug, repositoryID, repositoryName, branch string
}

// dispatchState is Java EntityDispatch.state.
func (s Service) dispatchState(ctx context.Context, e store.Entity) (DispatchState, error) {
	r, err := loadOne(ctx, s.q(), e.ID)
	if err != nil {
		return DispatchState{}, err
	}
	if r == nil {
		return DispatchState{}, notFound(e.ID)
	}
	next := phaseOf(r.Entity)
	phased := r.Status != "" && lifecycle.RunsPhases(r.Archetype)
	flowRuns := next != "" || (phased && r.Status == lifecycle.Refined)
	held, err := s.holding(ctx, r)
	if err != nil {
		return DispatchState{}, err
	}
	room, err := s.roomRefining(ctx, r)
	if err != nil {
		return DispatchState{}, err
	}
	b := blockOf(r.Entity, s.D.Clock())
	out := DispatchState{QualifiedID: qualify(resolve.SlugOf(ctx, s.q(), r.ProjectID), r.Number), Archetype: r.Archetype, Status: r.Status, Blocked: b.blocked,
		Dispatchable: flowRuns && !r.Blocked && !hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) && !claimed(r.Entity) &&
			!hasTag(r.Tags, apigen.WorkTagCondition.String()) && len(held) == 0 && room == nil,
		PreApprovedBy: r.PreApprovedBy, BlockSource: enum.Or(b.source), BlockReason: enum.Or(b.reason), BlockedBy: enum.Or(b.blockedBy),
		WaitingOn: enum.Or(b.waitingOn),
		NextPhase: nil, Mode: nil}
	if next != "" {
		out.NextPhase = &next
	}
	if phased {
		m := apigen.DispatchModePhase
		if r.DispatchContinues {
			m = apigen.DispatchModeFlow
		}
		out.Mode = &m
	}
	return out, nil
}

// claimed: a person holds the item (Java EntityDispatch.isClaimed).
func claimed(e store.Entity) bool {
	return e.AssigneeClaimed && e.Assignee != nil && strings.TrimSpace(*e.Assignee) != ""
}

// holding are the unmet needs that hold r back; none unless r is REFINED or
// READY_FOR_DEV (Java UnmetNeeds.holding).
func (s Service) holding(ctx context.Context, r *row) ([]need, error) {
	if r.Status != lifecycle.Refined && r.Status != lifecycle.ReadyForDev {
		return nil, nil
	}
	all, err := needsOf(ctx, s.q(), []string{r.ID})
	if err != nil {
		return nil, err
	}
	var out []need
	for _, n := range all[r.ID] {
		if !n.Met {
			out = append(out, n)
		}
	}
	return out, nil
}

// describeNeeds is Java UnmetNeeds.describe.
func describeNeeds(needs []need) string {
	parts := make([]string, len(needs))
	for i, n := range needs {
		if n.Kind != apigen.NeedKindItem {
			parts[i] = describeOutside(n.NeedRef)
			continue
		}
		id := n.id
		if n.QualifiedID != nil {
			id = *n.QualifiedID
		}
		now := "now " + n.CurrentStatus
		if n.State == apigen.NeedStateImpossible {
			now = "it can no longer be met: " + n.Reason
		}
		parts[i] = id + " at " + n.Status + " (" + now + ")"
	}
	return strings.Join(parts, ", ")
}

// nameOf is the item's qualified id, else its id.
func (s Service) nameOf(ctx context.Context, e store.Entity) string {
	if q := qualify(s.slugOf(ctx, e.ProjectID), e.Number); q != nil && e.Number >= 1 {
		return *q
	}
	return e.ID
}

// qualifiedIDOf is the item's qualified id; "" when it has none (Java
// EntityWorkspaces.qualifiedIdOf).
func (s Service) qualifiedIDOf(ctx context.Context, e store.Entity) string {
	if e.ProjectID == "" || e.Number < 1 {
		return ""
	}
	if q := qualify(s.slugOf(ctx, e.ProjectID), e.Number); q != nil {
		return *q
	}
	return ""
}

// itemOf is e as qits-workspaces is asked of it and told: by its id alone when
// its qualified id cannot be read now.
func (s Service) itemOf(ctx context.Context, e store.Entity) workspaces.Item {
	return workspaces.Item{ID: e.ID, QualifiedID: s.qualifiedIDOf(ctx, e)}
}

// branchOf is the item's wrapper branch (Java WorkBranches.of).
func branchOf(e store.Entity, qualifiedID string) string {
	return strings.ToLower(e.Archetype) + "/" + qualifiedID
}

// findTarget is Java EntityWorkspaces.find: the wrapper and the branch, or
// ok false when the project has no wrapper or the item no qualified id.
func (s Service) findTarget(ctx context.Context, e store.Entity) (target, bool, error) {
	return s.targetIn(ctx, e, s.repositoriesOf(e.ProjectID))
}

// targetIn is findTarget with the repositories of e's project.
func (s Service) targetIn(ctx context.Context, e store.Entity, repos *projectRepositories) (target, bool, error) {
	wrapper, found, err := repos.wrapper(ctx)
	if err != nil || !found {
		return target{}, false, err
	}
	q := s.qualifiedIDOf(ctx, e)
	if q == "" {
		return target{}, false, nil
	}
	return target{repos.slug, wrapper.ID, deref(wrapper.Name), branchOf(e, q)}, true, nil
}

// requireTarget is Java EntityWorkspaces.require: a project with no
// wrapper, or an item with no qualified id, is a 409.
func (s Service) requireTarget(ctx context.Context, e store.Entity) (target, error) {
	repos := s.repositoriesOf(e.ProjectID)
	wrapper, found, err := repos.wrapper(ctx)
	if err != nil {
		return target{}, err
	}
	if !found {
		return target{}, conflict("Project " + repos.slug + " has no wrapper repository (" + githost.WrapperName(repos.slug) +
			"), so there is nothing to dispatch an agent onto.")
	}
	q := s.qualifiedIDOf(ctx, e)
	if q == "" {
		return target{}, conflict(lifecycle.Noun(e.Archetype) + " " + e.ID +
			" has no qualified id, so there is no branch to dispatch an agent onto.")
	}
	return target{repos.slug, wrapper.ID, deref(wrapper.Name), branchOf(e, q)}, nil
}

// refusals of an item a press would start nothing on, in Java's order
// (EntityDispatch.phaseOrRefuse and its helpers).
func (s Service) refuseHeld(ctx context.Context, r *row) error {
	noun := lifecycle.Noun(r.Archetype)
	if hasTag(r.Tags, apigen.WorkTagReservedForHuman.String()) {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is tagged reserved for human, so no agent is dispatched onto it — a person" +
			" does this work and moves its status by hand. Clear the tag if an agent should take it after all, then dispatch.")
	}
	if claimed(r.Entity) {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is assigned to `" + *r.Assignee + "`, so no agent is dispatched onto it." +
			" Ask the holder, clear the assignee ({\"assignee\":null} with `qits work update --overwrite-assignee`), then dispatch.")
	}
	return s.refuseConditionOrNeeds(ctx, r)
}

func (s Service) refuseConditionOrNeeds(ctx context.Context, r *row) error {
	noun := lifecycle.Noun(r.Archetype)
	if hasTag(r.Tags, apigen.WorkTagCondition.String()) {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is tagged condition: other work waits for it, and it" +
			" is not work of its own. A person or an agent moves its status; no agent is dispatched onto it.")
	}
	held, err := s.holding(ctx, r)
	if err != nil {
		return err
	}
	if len(held) > 0 {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " needs " + describeNeeds(held) +
			", so its implementation does not start yet. Dispatch it once those are met, or change its needs.")
	}
	return nil
}

func (s Service) blockedRefusal(ctx context.Context, r *row) error {
	noun := lifecycle.Noun(r.Archetype)
	return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is blocked, so its " + r.Status + " phase is not started — something is in" +
		" the way and the " + strings.ToLower(noun) + "'s thread says what. Clear the block once that is resolved, then dispatch.")
}

// phaseOrRefuse is the phase a press starts on r, or the refusal (Java
// EntityDispatch.phaseOrRefuse).
func (s Service) phaseOrRefuse(ctx context.Context, r *row) (string, error) {
	noun := lifecycle.Noun(r.Archetype)
	if !lifecycle.RunsPhases(r.Archetype) {
		return "", conflict("A " + r.Archetype + " runs no phase of its own, so there is no phase to dispatch an agent" +
			" onto — dispatch its epic instead.")
	}
	if r.Status == lifecycle.Refined {
		return "", conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is REFINED. " + refinedWaits)
	}
	if r.Blocked {
		return "", s.blockedRefusal(ctx, r)
	}
	if err := s.refuseHeld(ctx, r); err != nil {
		return "", err
	}
	if err := s.refuseRoomRefining(ctx, r); err != nil {
		return "", err
	}
	if p := phaseOf(r.Entity); p != "" {
		return p, nil
	}
	return "", conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is " + r.Status + ", so there is no phase left to start — what remains is" +
		" a person's to decide, and an agent is not dispatched onto work that is over or that was decided against.")
}

// refuseRoomRefining is Java EntityDispatch.refuseRoomRefining (qits-3459):
// a refine press onto an item whose refinement room is open is a 409,
// whoever pressed — a person is refining it there.
func (s Service) refuseRoomRefining(ctx context.Context, r *row) error {
	room, err := s.roomRefining(ctx, r)
	if err != nil || room == nil {
		return err
	}
	return conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " has a refinement room open (refinement " +
		strconv.FormatInt(*room, 10) + "), so no agent is dispatched to refine it beside the room — two authors on one" +
		" draft would overwrite each other. Finish refining in the room, or discard it, then dispatch.")
}

// roomRefining is the id of r's refinement room when a press would start
// the refine phase on it — an epic or a ticket at REPORTED — and it has
// one; nil otherwise, without a read (Java EntityDispatch.roomRefining).
func (s Service) roomRefining(ctx context.Context, r *row) (*int64, error) {
	if !lifecycle.RunsPhases(r.Archetype) || r.Status != lifecycle.Reported {
		return nil, nil
	}
	room, err := s.q().GetRefinementByEntity(ctx, r.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &room.ID, nil
}

// located is Java EntityDispatch.located: no dispatch wired is a 503, then
// the wrapper.
func (s Service) located(ctx context.Context, e store.Entity) (target, error) {
	if s.D.Dispatch == nil {
		return target{}, app.Errorf(http.StatusServiceUnavailable,
			"No workspaces context is configured, so no agent can be dispatched onto %s %s.", strings.ToLower(e.Archetype), s.nameOf(ctx, e))
	}
	return s.requireTarget(ctx, e)
}

// press is Java DispatchDoors.press then EntityDispatch.dispatch. The mode
// was parsed (400) and the item resolved (404) before.
func (s Service) press(ctx context.Context, c caller.Caller, e store.Entity, mode apigen.DispatchMode, rule *string) (Dispatch, error) {
	m := s.moverOf(ctx, c, "", false)
	r, err := loadOne(ctx, s.q(), e.ID)
	if err != nil {
		return Dispatch{}, err
	}
	if r == nil {
		return Dispatch{}, notFound(e.ID)
	}
	if m.desk {
		if m, err = s.deskChecked(ctx, r, mode, m, rule); err != nil {
			return Dispatch{}, err
		}
	}
	schedules := mode == apigen.DispatchModeFlow && (m.admin() || (m.desk && m.declared != "")) &&
		lifecycle.RunsPhases(r.Archetype) && r.Status == lifecycle.Refined
	var phase string
	if r.Archetype == apigen.ArchetypeIssue.String() {
		return Dispatch{}, conflict(issueNotDispatched + s.nameOf(ctx, r.Entity))
	}
	if schedules {
		if r.Blocked {
			return Dispatch{}, s.blockedRefusal(ctx, r)
		}
		if err := s.refuseHeld(ctx, r); err != nil {
			return Dispatch{}, err
		}
		phase = lifecycle.PhaseImplement
	} else if phase, err = s.phaseOrRefuse(ctx, r); err != nil {
		return Dispatch{}, err
	}
	t, err := s.located(ctx, r.Entity)
	if err != nil {
		return Dispatch{}, err
	}
	by := m.name
	read := r.Status
	recorded := r.Entity
	if schedules {
		res, err := s.move(ctx, recorded.Archetype, recorded.ID, lifecycle.Refined, lifecycle.ReadyForDev, m, dropOutcome{})
		if err != nil {
			return Dispatch{}, err
		}
		if res == nil {
			return Dispatch{}, conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " is no longer REFINED, so this press did" +
				" not schedule it; press again to dispatch it from where it stands now.")
		}
		s.afterMove(ctx, res, by)
		recorded = res.r.Entity
	}
	if recorded, err = s.setDispatchContinues(ctx, recorded.ID, mode == apigen.DispatchModeFlow, by); err != nil {
		return Dispatch{}, err
	}
	if recorded, err = s.recordPreApproval(ctx, recorded, mode, m, schedules); err != nil {
		return Dispatch{}, err
	}
	recorded = s.startPhase(ctx, recorded, by)
	q := s.qualifiedIDOf(ctx, recorded)
	instruction := phaseTurn(s.withApprover(ctx, recorded), phase, q, guide.RenderHash(ctx, s.D, guideVariant))
	made, err := s.D.Dispatch.Dispatch(ctx, workspaces.Wrapper{ProjectSlug: t.projectSlug, Name: t.repositoryName}, t.branch, workspaces.Subject{WorkID: recorded.ID, QualifiedID: q,
		Title: recorded.Title, Status: recorded.Status, Blocked: recorded.Blocked, Archetype: recorded.Archetype}, instruction)
	var failed *workspaces.DispatchError
	if errors.As(err, &failed) {
		return Dispatch{}, app.Errorf(http.StatusBadGateway, "%s", failed.Message)
	}
	if err != nil {
		return Dispatch{}, err
	}
	moved := schedules || read != recorded.Status
	var handedOn *workspaces.Turn
	if made.AgentLaunch != nil && *made.AgentLaunch == skippedRunning && moved {
		turn := s.D.Dispatch.Turn(ctx, workspaces.Item{ID: recorded.ID, QualifiedID: q}, instruction)
		handedOn = &turn
	}
	if recorded, err = s.setAssignee(ctx, recorded.ID, made.AgentID, q, by); err != nil {
		return Dispatch{}, err
	}
	body := dispatchComment(strings.ToLower(recorded.Archetype), t.branch, q, made, phase, mode, handedOn)
	if m.desk {
		body += " Dispatched by the delivery desk under rule `" + deref(rule) + "`."
	}
	s.say(ctx, recorded, body, by)
	s.D.Log.Info("dispatched an agent", "agent", made.AgentID, "item", recorded.ID, "phase", phase, "mode", mode.String(),
		"branch", t.branch)
	return Dispatch{QualifiedID: q, Archetype: recorded.Archetype, Phase: phase, Mode: mode, AgentID: made.AgentID,
		WorkspaceRowID: made.WorkspaceRowID, RepositoryName: t.repositoryName, Branch: t.branch, Fresh: made.Fresh,
		AgentLaunch: made.AgentLaunch, Assignee: recorded.Assignee}, nil
}

// deskChecked is Java EntityDispatch.deskChecked: the delivery desk's own
// refusals, and its start_refined approval on a FLOW press.
func (s Service) deskChecked(ctx context.Context, r *row, mode apigen.DispatchMode, m mover, rule *string) (mover, error) {
	if !m.deskServes(r.ProjectID) {
		return m, forbidden(deskOtherProject)
	}
	if rule == nil || strings.TrimSpace(*rule) == "" {
		return m, badRequest(deskNoRule)
	}
	// The loop and start_refined are the desk's own project's, for the items of
	// every project it serves (personApproval).
	if m.project == "" {
		return m, app.Errorf(http.StatusServiceUnavailable, deskSettingsUnread)
	}
	p, err := s.q().GetProject(ctx, m.project)
	if err != nil {
		return m, err
	}
	if !p.DeliveryEnabled {
		return m, conflict(deskLoopOff)
	}
	if r.Archetype == apigen.ArchetypeIssue.String() {
		return m, conflict(issueNotDispatched + s.nameOf(ctx, r.Entity))
	}
	if err := s.refuseConditionOrNeeds(ctx, r); err != nil {
		return m, err
	}
	if err := s.refuseNoSlot(ctx, r); err != nil {
		return m, err
	}
	if lifecycle.RunsPhases(r.Archetype) && r.Status == lifecycle.Refined {
		if !p.DeliveryStartRefined {
			return m, conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " is REFINED. " + refinedWaits + " " + deskStartRefinedOff)
		}
		if mode == apigen.DispatchModeFlow {
			m.declared = deskPreApproval
			return m, nil
		}
	}
	if mode == apigen.DispatchModeFlow && p.DeliveryStartRefined && r.Status == lifecycle.Reported {
		m.declared = deskPreApproval
	}
	return m, nil
}

// refuseNoSlot is Java EntityDispatch.refuseNoSlot over one Slots
// reading: an item of the project waiting for a workspace refuses the
// desk's press, then no target able to grant a workspace lease. A capacity
// that cannot be read refuses nothing and warns.
func (s Service) refuseNoSlot(ctx context.Context, r *row) error {
	slots, err := s.Slots(ctx, r.ProjectID, r.ID)
	if err != nil {
		return err
	}
	if n := len(slots.Waiting); n > 0 {
		names := make([]string, n)
		for i, w := range slots.Waiting {
			names[i] = s.nameOf(ctx, w)
		}
		verb, lease := "waits", "its lease is"
		if n > 1 {
			verb, lease = "wait", "their leases are"
		}
		return conflict(fmt.Sprintf("%d of this project's items %s for a workspace: %s. Dispatch again once %s granted.",
			n, verb, strings.Join(names, ", "), lease))
	}
	if !slots.Known() {
		s.D.Log.Warn("the desk's dispatch is not checked against the targets' workspace capacity: it could not be read",
			"item", s.nameOf(ctx, r.Entity))
		return nil
	}
	if *slots.Free == 0 {
		why := slots.Refusals()
		if why == "" {
			why = "."
		} else {
			why = ": " + why + "."
		}
		return conflict("No target can grant a workspace lease now (" + slots.RunningText() + ")" + why)
	}
	return nil
}

// SlotReading is how a project's items stand against the targets' room
// for workspaces (Java DeskSlots.Reading).
type SlotReading struct {
	// Running are the items whose agent holds a workspace, blocked or not,
	// RunningAgentIDs those agents; Waiting the unblocked items whose
	// agent waits for one.
	Running         []store.Entity
	RunningAgentIDs []string
	Waiting         []store.Entity
	// Yielded is how many of the project's items have a yielded agent
	// that still holds its workspace (qits-4237 removes yield, and this
	// with it).
	Yielded int
	// Free is how many more workspace leases the targets can grant; nil
	// when it could not be read. Held is every WORKSPACE lease the
	// targets hold, whoever holds it; read with Free.
	Free    *int
	Held    int
	Targets []systemleases.TargetCapacity
}

// Known is whether the capacity was read.
func (r SlotReading) Known() bool { return r.Free != nil }

// Open is a free slot and no item waiting.
func (r SlotReading) Open() bool { return r.Free != nil && *r.Free > 0 && len(r.Waiting) == 0 }

// Other is how many of the targets' held leases are not the project's
// running or yielded agents: item-less agents, other projects,
// workspaces started by hand. Never below 0.
func (r SlotReading) Other() int { return max(0, r.Held-len(r.Running)-r.Yielded) }

// Total is running, yielded, other and free together: the targets' held
// plus grantable WORKSPACE leases, or more when the project's own agents
// outnumber a held count read a moment apart.
func (r SlotReading) Total() int {
	if r.Free == nil {
		return len(r.Running) + r.Yielded
	}
	return len(r.Running) + r.Yielded + r.Other() + *r.Free
}

// RunningText is "running R, yielded Y, other O, free F of T", a bucket
// that is 0 left out but running and free always said; "running R" when
// the capacity is unknown (qits-4235).
func (r SlotReading) RunningText() string {
	if r.Free == nil {
		return fmt.Sprintf("running %d", len(r.Running))
	}
	t := fmt.Sprintf("running %d", len(r.Running))
	if r.Yielded > 0 {
		t += fmt.Sprintf(", yielded %d", r.Yielded)
	}
	if o := r.Other(); o > 0 {
		t += fmt.Sprintf(", other %d", o)
	}
	return t + fmt.Sprintf(", free %d of %d", *r.Free, r.Total())
}

// Refusals are the reasons of the targets that can grant none.
func (r SlotReading) Refusals() string {
	var out []string
	for _, t := range r.Targets {
		if t.Grantable == 0 && t.Detail != "" {
			out = append(out, strings.TrimPrefix(t.Detail, "target "))
		}
	}
	return strings.Join(out, "; ")
}

// Slots reads the project's items besides exceptID against the targets'
// workspace capacity (Java DeskSlots.read).
func (s Service) Slots(ctx context.Context, projectID, exceptID string) (SlotReading, error) {
	r, err := s.slotsOf(ctx, projectID, exceptID)
	if err != nil {
		return r, err
	}
	if c := s.capacity(ctx); c != nil {
		free := max(0, c.Grantable)
		r.Free, r.Held, r.Targets = &free, max(0, c.Held), c.Targets
	}
	return r, nil
}

// capacity is the targets' workspace capacity; nil when there is no
// reader or it fails.
func (s Service) capacity(ctx context.Context) *systemleases.Capacity {
	if s.D.Capacity == nil {
		return nil
	}
	c, err := s.D.Capacity.Capacity(ctx, systemleases.WorkspaceSlot)
	if err != nil {
		s.D.Log.Warn("the targets' workspace capacity is unknown", "error", err.Error())
		return nil
	}
	return c
}

// slotsOf are the project's running epics and tickets whose agent holds
// or waits for a workspace lease (Java RunningItems.read). A blocked
// item's agent that holds one counts too, as running or yielded: its
// lease is the project's either way (qits-4235). Only unblocked items
// wait.
func (s Service) slotsOf(ctx context.Context, projectID, exceptID string) (SlotReading, error) {
	var r SlotReading
	if s.D.Dispatch == nil {
		return r, nil
	}
	rows, err := s.q().ListProjectEntities(ctx, projectID)
	if err != nil {
		return r, err
	}
	needs, err := projectNeeds(ctx, s.q(), projectID)
	if err != nil {
		return r, err
	}
	var candidates []store.Entity
	for _, e := range rows {
		held := (e.Status == lifecycle.Refined || e.Status == lifecycle.ReadyForDev) && unmet(needs[e.ID]) > 0
		if lifecycle.RunsPhases(e.Archetype) && e.ID != exceptID && e.Status != lifecycle.Done &&
			e.Status != lifecycle.Dropped && e.Assignee != nil && strings.TrimSpace(*e.Assignee) != "" && !held {
			candidates = append(candidates, e)
		}
	}
	if len(candidates) == 0 {
		return r, nil
	}
	p, err := s.q().GetProject(ctx, projectID)
	if err != nil {
		return r, err
	}
	items := make([]workspaces.Item, len(candidates))
	for i, e := range candidates {
		items[i] = resolve.ItemIn(p, e)
	}
	// Unreadable agents are not no agents: free slots are not known, so nothing may be dispatched.
	read, err := s.D.Agents().ReadAgents(ctx, items)
	if err != nil {
		s.D.Log.Warn("could not read the agents of the project's items, so the slots are not known", "project", projectID, "error", err)
		return r, app.Errorf(http.StatusServiceUnavailable, "The agents of this project's items could not be read from"+
			" qits-workspaces, so the free slots are not known; nothing was dispatched. Try again.")
	}
	agents := workspaces.ByItem(s.D.Log, read, items...)
	for _, e := range candidates {
		live := theLiveOne(agents[e.ID])
		if live == nil {
			continue
		}
		a := *live
		switch a.SlotOrFallback() {
		case workspaces.SlotHeld:
			if yielded(a) {
				r.Yielded++
				continue
			}
			r.Running = append(r.Running, e)
			r.RunningAgentIDs = append(r.RunningAgentIDs, a.AgentID)
		case workspaces.SlotQueued:
			if !e.Blocked {
				r.Waiting = append(r.Waiting, e)
			}
		}
	}
	return r, nil
}

// yielded is an agent whose run state is YIELDED: qits-workspaces still
// says ACTIVE and HELD for it (qits-4237 removes yield, and this with it).
func yielded(a workspaces.Agent) bool { return a.RunState != nil && *a.RunState == "YIELDED" }

// recordPreApproval is Java EntityDispatch.recordPreApproval.
func (s Service) recordPreApproval(ctx context.Context, e store.Entity, mode apigen.DispatchMode, m mover, scheduled bool) (store.Entity, error) {
	now := e.PreApprovedBy
	var wanted *string
	switch {
	case m.desk && scheduled:
		if now != nil && *now == deskPreApproval {
			return e, nil
		}
		v := deskPreApproval
		wanted = &v
	case m.desk:
		if now != nil && *now != deskPreApproval {
			return e, nil
		}
		wanted = now
		if mode == apigen.DispatchModePhase {
			wanted = nil
		} else if m.declared != "" && e.Status == lifecycle.Reported {
			v := deskPreApproval
			wanted = &v
		}
	case m.admin():
		wanted = now
		if mode == apigen.DispatchModePhase || scheduled {
			wanted = nil
		} else if e.Status == lifecycle.Reported {
			wanted = m.name
		}
	default:
		return e, nil
	}
	if deref(now) == deref(wanted) && (now == nil) == (wanted == nil) {
		return e, nil
	}
	return s.setPreApprovedBy(ctx, e.ID, wanted, m.name)
}

// startPhase moves e into the status its phase runs in, if any, as by
// (Java EntityDispatch.startPhase); e unchanged otherwise.
func (s Service) startPhase(ctx context.Context, e store.Entity, by *string) store.Entity {
	to := lifecycle.StartedStatusOf(e.Status)
	if to == "" {
		return e
	}
	res, err := s.move(ctx, e.Archetype, e.ID, e.Status, to, mover{name: by}, dropOutcome{})
	if err != nil || res == nil {
		if err != nil {
			s.D.Log.Warn("an item was handed its turn but could not be moved", "item", e.ID, "to", to, "error", err)
		}
		return e
	}
	s.afterMove(ctx, res, by)
	return res.r.Entity
}

// setColumn writes one change to e's row and audits it (Java
// EntityDispatchService's setters). The row is locked, so a change of the
// assignee knows the one before it.
func (s Service) setColumn(ctx context.Context, id string, by *string, change func(r *row)) (store.Entity, error) {
	return s.setColumnIf(ctx, id, by, func(r *row) bool { change(r); return true })
}

// setColumnIf is setColumn, and writes nothing when change answers false. also
// writes in the same transaction what goes with the change.
func (s Service) setColumnIf(ctx context.Context, id string, by *string, change func(r *row) bool,
	also ...func(q *store.Queries, e store.Entity) error) (store.Entity, error) {
	var out store.Entity
	err := s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.LockEntities(ctx, []string{id}); err != nil {
			return err
		}
		r, err := loadOne(ctx, q, id)
		if err != nil {
			return err
		}
		if r == nil {
			return notFound(id)
		}
		before := heldBy(r.Entity)
		claimed := r.AssigneeClaimed
		if !change(r) {
			out = r.Entity
			return nil
		}
		now := s.D.Clock()
		r.UpdatedAt = now
		if err := save(ctx, q, r.Entity); err != nil {
			return err
		}
		if !before.same(heldBy(r.Entity)) || claimed != r.AssigneeClaimed {
			if err := saveHolder(ctx, q, r.Entity); err != nil {
				return err
			}
		}
		out = r.Entity
		for _, write := range also {
			if err := write(q, r.Entity); err != nil {
				return err
			}
		}
		return auditRow(ctx, q, now, r, r.ID, "UPDATE", by)
	})
	return out, err
}

func (s Service) setDispatchContinues(ctx context.Context, id string, continues bool, by *string) (store.Entity, error) {
	return s.setColumn(ctx, id, by, func(r *row) { r.DispatchContinues = continues })
}

func (s Service) setPreApprovedBy(ctx context.Context, id string, who *string, by *string) (store.Entity, error) {
	return s.setColumn(ctx, id, by, func(r *row) { r.PreApprovedBy = blankToNil(who) })
}

// setAssignee is Java AssigneeWrites.dispatch: the agent holds the item,
// not a person, so the next press goes through; EntityAssigned when it
// changed. The name is the agent's display name, the item's qualified id.
func (s Service) setAssignee(ctx context.Context, id, agentID, name string, by *string) (store.Entity, error) {
	var before held
	e, err := s.setColumn(ctx, id, by, func(r *row) {
		before = heldBy(r.Entity)
		typ := apigen.AssigneeTypeAgent.String()
		r.Assignee, r.AssigneeType, r.AssigneeID, r.AssigneeClaimed, r.ReturnedAt = &name, &typ, &agentID, false, nil
	})
	if err != nil {
		return e, err
	}
	s.announceAssigned(ctx, e, before, by, s.readableName(ctx, by))
	return e, nil
}

// readableName looks up the name people read for the principal by.
func (s Service) readableName(ctx context.Context, by *string) func() *string {
	return func() *string {
		if n := s.userName(ctx, by); n != nil {
			return n
		}
		return readable(by)
	}
}

// say writes body on e's thread as by and tells the board (Java
// PhaseAdvance.say and EntityCommentService.addComment): no event, no
// agent turn.
func (s Service) say(ctx context.Context, e store.Entity, body string, by *string) {
	if _, _, err := s.writeComment(ctx, e, by, nil, body, by); err != nil {
		s.D.Log.Warn("could not say on an item's thread what became of its next phase", "item", e.ID, "error", err)
		return
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
}

// dispatchComment is Java EntityDispatch.comment.
func dispatchComment(noun, branch, holder string, made workspaces.Dispatched, phase string, mode apigen.DispatchMode, handedOn *workspaces.Turn) string {
	phaseSuffix := ""
	if mode == apigen.DispatchModePhase {
		phaseSuffix = " This run stops after that phase: the next one starts when somebody presses again."
	}
	assignee := " Assignee: `" + holder + "`."
	switch {
	case handedOn != nil && handedOn.Spoken():
		return "An agent was already working on this " + noun + " on `" + branch + "`; handed it the " + phase + " phase." +
			assignee + phaseSuffix
	case handedOn != nil:
		reason := handedOn.Detail
		if strings.TrimSpace(reason) == "" {
			reason = handedOn.Outcome
		}
		return "Started the " + phase + " phase, but its turn could not be handed to the agent already running on `" + branch +
			"`: " + reason + ". The status stands; prompt the agent by hand." + assignee + phaseSuffix
	case made.AgentLaunch != nil && *made.AgentLaunch == skippedRunning:
		stops := ""
		if mode == apigen.DispatchModePhase {
			stops = " It stops after its current phase: the next one starts when somebody presses again."
		}
		return "An agent is already working on this " + noun + " on `" + branch + "`; left it to carry on." + assignee + stops
	}
	return "Dispatched a coding agent onto `" + branch + "` for the " + phase + " phase." + assignee + phaseSuffix
}
