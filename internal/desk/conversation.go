package desk

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/notify"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The desk's conversation is replaced by an empty one, once a day or when a
// person asks (qits-5513). That it is wanted is kept here, on the desk's row,
// and stated with the agents; qits-workspaces waits until nothing is
// interrupted and does it. The session it then reports ends the request
// (onReport).
//
// A forced one (qits-5859) ends at once whatever the desk has, so it names no
// session. That qits-workspaces has done it is what its answer to a statement
// says (settleForced). The new conversation runs the chosen harness (harness.go).

// askWhenDue asks for a new conversation when the project's setting says so.
// The statement of the same pass tells qits-workspaces.
func (s *Service) askWhenDue(ctx context.Context, home store.Project) {
	if home.NewConversationSeconds == nil {
		return
	}
	now := s.D.Clock()
	n, err := s.q().AskDueConversation(ctx, store.AskDueConversationParams{ProjectID: home.ID, At: &now})
	if err != nil {
		s.D.Log.Warn("could not tell whether the desk's conversation is to be replaced; the next pass asks again", "error", err)
		return
	}
	if n > 0 {
		s.D.Log.Info("the desk's conversation is to be replaced by an empty one: it is older than front_desk.new_conversation_every",
			"project", home.ID, "every", every(home))
	}
}

// toEnd is the request that is open for the conversation the desk is in; nil
// for none.
func toEnd(row store.FrontDesk) *workspaces.EndSession {
	at := row.EndSessionAskedAt
	if at == nil || row.EndSessionID != nil && *row.EndSessionID != text(row.SessionID) {
		return nil
	}
	forced := row.EndSessionForcedAt != nil && row.EndSessionForcedAt.Equal(*at)
	if row.EndSessionID == nil && !forced {
		return nil
	}
	return &workspaces.EndSession{SessionID: text(row.EndSessionID), AskedAt: at.UTC(), Force: forced}
}

// settleForced ends the forced request that want stated, or has it name the
// conversation that ended, once qits-workspaces answers that the desk waits for
// nothing more. The next statement asks again when this fails, and as each
// time is done once, nothing ends twice.
func (s *Service) settleForced(ctx context.Context, home string, want workspaces.ProjectAgents, running []workspaces.RunningAgent) {
	var asked *workspaces.EndSession
	for _, a := range want.Agents {
		if a.Name == DeskAgent.Name {
			asked = a.EndSession
		}
	}
	if asked == nil || !asked.Force || asked.SessionID != "" {
		return
	}
	for _, a := range running {
		// One that names no harness does not know a forced end.
		if a.Name != DeskAgent.Name || a.Harness == nil || a.EndSessionWaitsFor != nil {
			continue
		}
		if _, err := s.q().SettleForcedConversation(ctx, store.SettleForcedConversationParams{ProjectID: home,
			Named: text(a.SessionID) != "", AskedAt: asked.AskedAt}); err != nil {
			s.D.Log.Warn("could not record that the desk's conversation has ended; the next pass does", "error", err)
		}
	}
}

// every is the setting as a person writes it, 24h; "" when it is off.
func every(home store.Project) string {
	if home.NewConversationSeconds == nil {
		return ""
	}
	out := (time.Duration(*home.NewConversationSeconds) * time.Second).String()
	if short, ok := strings.CutSuffix(out, "m0s"); ok {
		out = short + "m"
	}
	if short, ok := strings.CutSuffix(out, "h0m"); ok {
		out = short + "h"
	}
	return out
}

// nextDue is when the keeper asks by itself: at once for a conversation of an
// unknown age. nil when it will not.
func nextDue(home store.Project, row store.FrontDesk, now time.Time) *time.Time {
	if home.NewConversationSeconds == nil || text(row.SessionID) == "" || toEnd(row) != nil {
		return nil
	}
	from := row.SessionSince
	if c := row.ConversationCountedFrom; c != nil && (from == nil || c.After(*from)) {
		from = c
	}
	if from == nil {
		return micros(&now)
	}
	due := from.Add(time.Duration(*home.NewConversationSeconds) * time.Second)
	return micros(&due)
}

func micros(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	at := t.UTC().Truncate(time.Microsecond)
	return &at
}

// theSchedule is who asked when nobody did; aBriefChange is when the desk brief changed.
const (
	theSchedule   = "the schedule"
	aBriefChange  = "a brief change"
	wrapUpTimeout = 15 * time.Minute
)

// wrapUpPrompt tells the desk its brief changed and this is its wrap-up turn
// before the platform starts a new empty conversation on the updated brief.
func wrapUpPrompt(hash string) string {
	return notify.WrapNotification(guide.Mark(hash) + "\n\n" +
		"Your desk brief has changed. This is your wrap-up turn: finish any in-flight work and record any state " +
		"that must survive on entities, waits, or memory. Once you end this turn and are idle, the platform will " +
		"start a new empty conversation on the updated brief.")
}

// checkBriefChange watches the desk guide hash and, when it changes, runs a
// two-phase reset (qits-5894): first claiming wrap-up and sending one wrap-up
// prompt, then once the wrap-up turn ends idle (or after wrapUpTimeout) asking
// for a non-forced new conversation so s.apply states EndSession in the same pass.
func (s *Service) checkBriefChange(ctx context.Context, home store.Project, now time.Time, live readAgents) {
	if s.Runner == nil {
		return
	}
	row, ok, err := s.deskOf(ctx, home.ID)
	if err != nil || !ok || row.Desired != Running || text(row.SessionID) == "" || toEnd(row) != nil {
		return
	}
	currentHash := guide.RenderHash(ctx, s.D, "desk")
	if currentHash == "" {
		return
	}
	sid := text(row.SessionID)
	if text(row.SessionBriefHash) == "" && text(row.WrapUpSessionID) != sid {
		if err := s.q().InitFrontDeskBriefHash(ctx, store.InitFrontDeskBriefHashParams{
			ProjectID: home.ID,
			SessionID: &sid,
			BriefHash: &currentHash,
		}); err != nil {
			s.D.Log.Warn("could not record the desk's initial brief hash; the next pass tries again", "project", home.ID, "error", err)
		}
		return
	}
	// Phase 2: wrap-up prompt already sent for this session.
	if text(row.WrapUpSessionID) == sid && row.WrapUpSentAt != nil {
		timedOut := now.Sub(*row.WrapUpSentAt) >= wrapUpTimeout
		completed := false
		if !timedOut {
			agents, err := live()
			if err != nil {
				s.D.Log.Warn("could not read the desk's agent while waiting for brief-change wrap-up; the next pass checks again", "project", home.ID, "error", err)
				return
			}
			if a, ok := agents[DeskAgent.Name]; ok &&
				a.RunState == Running && a.CommandID != nil &&
				text(a.SessionID) == sid &&
				!a.MessageUnheard && !works(a.RunningAgent) &&
				a.WaitingSince != nil && a.WaitingSince.After(*row.WrapUpSentAt) {
				completed = true
			}
		}
		if !completed && !timedOut {
			return
		}
		n, err := s.q().AskBriefChangeConversation(ctx, store.AskBriefChangeConversationParams{
			ProjectID: home.ID,
			SessionID: &sid,
			At:        &now,
		})
		if err != nil {
			s.D.Log.Warn("could not ask for a new desk conversation after brief-change wrap-up; the next pass tries again", "project", home.ID, "error", err)
			return
		}
		if n > 0 {
			s.D.Log.Info("the desk's conversation is to be replaced by an empty one: its brief changed",
				"project", home.ID, "session", sid, "timedOut", timedOut)
		}
		return
	}
	// Phase 1: brief changed and wrap-up not sent yet.
	if text(row.SessionBriefHash) == currentHash {
		return
	}
	agents, err := live()
	if err != nil {
		s.D.Log.Warn("could not read the desk's agent to start brief-change wrap-up; the next pass checks again", "project", home.ID, "error", err)
		return
	}
	a, ok := agents[DeskAgent.Name]
	if !ok || a.RunState != Running || a.CommandID == nil || text(a.SessionID) != sid {
		return
	}
	n, err := s.q().ClaimBriefWrapUp(ctx, store.ClaimBriefWrapUpParams{
		ProjectID: home.ID,
		SessionID: &sid,
		At:        &now,
	})
	if err != nil {
		s.D.Log.Warn("could not claim brief-change wrap-up; the next pass tries again", "project", home.ID, "error", err)
		return
	}
	if n == 0 {
		return
	}
	if err := s.tell(ctx, DeskAgent.Name, wrapUpPrompt(currentHash)); err != nil {
		s.D.Log.Warn("could not send brief-change wrap-up prompt to the desk; the next pass retries", "project", home.ID, "error", err)
		if clearErr := s.q().ClearBriefWrapUp(ctx, store.ClearBriefWrapUpParams{
			ProjectID: home.ID,
			SessionID: &sid,
			At:        &now,
		}); clearErr != nil {
			s.D.Log.Warn("could not clear brief-change wrap-up claim after prompt failure", "project", home.ID, "error", clearErr)
		}
		return
	}
	s.D.Log.Info("sent brief-change wrap-up prompt to the desk", "project", home.ID, "session", sid, "briefHash", currentHash)
}

// waitsForText says a reason of qits-workspaces in words.
var waitsForText = map[string]string{
	"WORKING":            "the desk works: its turn must end first",
	"BACKGROUND_WORK":    "background work of the desk still runs",
	"DIALOG":             "a dialog is open in the desk's session",
	"DRAFT":              "a half-typed prompt stands in the desk's session",
	"UNHEARD_MESSAGE":    "the desk has a message that it has not heard yet",
	"NOT_QUIET_YET":      "the desk has not been quiet for long enough yet",
	"STARTING":           "the desk's session is starting",
	"NOT_RUNNING":        "the desk does not run now",
	"OTHER_SESSION":      "the desk runs another conversation than the one that is to end",
	"LINE_BUSY":          "something is being typed into the desk's session",
	"DAEMON_UNREACHABLE": "the daemon of the desk's workspace cannot be reached",
	"DAEMON_TOO_OLD":     "the daemon of the desk's workspace is too old for this",
}

// harnessNotUsable is this service's own reason, beside those of qits-workspaces.
const harnessNotUsable = "HARNESS_NOT_USABLE"

const (
	notSaidYet    = "qits-workspaces has not said yet what it waits for"
	itBegins      = "nothing: the old conversation has ended, and the new one begins"
	cannotBeAsked = "not known: qits-workspaces could not be asked"
)

// conversation is the desk's conversation as the doors answer it. What
// cannot be read of qits-workspaces is said so, and never fails it.
func (s *Service) conversation(ctx context.Context) (out apigen.FrontDeskConversation, err error) {
	signedOut, err := s.signedOut(ctx)
	if err != nil {
		return out, err
	}
	home, ok, err := s.home(ctx)
	if err != nil {
		return out, err
	}
	var configs map[string]store.ListFrontDeskHarnessConfigsRow
	if ok {
		configs, err = s.harnessConfigs(ctx, home.ID)
		if err != nil {
			return out, err
		}
	}
	out.Harnesses = harnessOptions(signedOut, s.quotas(ctx), configs, s.D.Clock())
	if !ok {
		return out, nil
	}
	row, _, err := s.deskOf(ctx, home.ID)
	if err != nil {
		return out, err
	}
	out.SessionID, out.Since = optional(text(row.SessionID)), micros(row.SessionSince)
	out.NewConversationEvery, out.NextDueAt = optional(every(home)), nextDue(home, row, s.D.Clock())
	agent, readable := s.deskNow(ctx, home)
	if agent != nil {
		state := stateOf(*agent)
		out.State, out.StartRefusal, out.Harness = &state, optional(text(agent.StartRefusal)), known(agent.Harness)
		out.Model, out.Effort = optional(text(agent.Model)), optional(text(agent.Effort))
	}
	out.NextHarness = out.Harness
	if row.NextHarness != nil {
		out.NextHarness, out.NextHarnessChosen = known(row.NextHarness), true
		out.NextHarnessRefusal = optional(refusalIn(signedOut, *row.NextHarness))
	}
	if out.NextHarness != nil {
		cfg := configs[out.NextHarness.String()]
		out.NextModel, out.NextEffort = cfg.Model, cfg.Effort
	}
	asked := toEnd(row)
	if asked == nil {
		return out, nil
	}
	by := theSchedule
	if row.EndSessionAskedBy != nil {
		by = cmp.Or(work.Service{D: s.D}.Who(ctx, home.ID, *row.EndSessionAskedBy, "").String(), "somebody")
	} else if row.WrapUpSessionID != nil && *row.WrapUpSessionID == text(row.SessionID) {
		by = aBriefChange
	}
	ended, waits, inWords := waitsFor(asked, text(row.SessionID), agent, readable, text(out.NextHarnessRefusal))
	out.Request = &apigen.FrontDeskConversationRequest{AskedAt: *micros(&asked.AskedAt), AskedBy: by, Forced: asked.Force,
		Ended: ended, WaitsFor: waits, WaitsForText: inWords}
	return out, nil
}

// deskNow is the desk's agent as qits-workspaces has it now, nil for none;
// readable is false when it could not be asked.
func (s *Service) deskNow(ctx context.Context, home store.Project) (agent *workspaces.RunningAgent, readable bool) {
	if s.Runner == nil {
		return nil, false
	}
	running, err := s.running(ctx, home)
	if err != nil {
		s.D.Log.Warn("could not read the desk's agent", "error", err)
		return nil, false
	}
	if a, there := running[DeskAgent.Name]; there {
		agent = &a
	}
	return agent, true
}

// waitsFor says whether the desk's conversation session has ended, and if not
// what its end waits for: the code as qits-workspaces says it of agent, nil
// when it did not say, and inWords, which is never empty. refusal is why the
// chosen harness cannot be used: then qits-workspaces is not asked.
func waitsFor(asked *workspaces.EndSession, session string, agent *workspaces.RunningAgent, readable bool,
	refusal string) (ended bool, code *string, inWords string) {
	if agent != nil {
		code = optional(text(agent.EndSessionWaitsFor))
	}
	switch {
	case asked.Force && asked.SessionID != "", // settleForced
		code == nil && agent != nil && session != "" && text(agent.SessionID) != session:
		return true, nil, itBegins
	case refusal != "":
		why := harnessNotUsable
		return false, &why, refusal
	case !readable:
		return false, nil, cannotBeAsked
	case code == nil:
		return false, nil, notSaidYet
	default:
		return false, code, cmp.Or(waitsForText[*code], *code)
	}
}

// mayReplace is nil for a caller that may act in the project the path names,
// which must exist. The conversation is the one desk's, whichever that is.
func (s *Service) mayReplace(ctx context.Context, id string) error {
	if err := s.exists(ctx, id); err != nil {
		return err
	}
	return access.RequireCallerProject(caller.From(ctx), id)
}

func (s *Service) getConversation(ctx context.Context, call apigen.GetFrontDeskConversationCall) (none apigen.GetFrontDeskConversationAnswer, _ error) {
	if err := s.reaches(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	out, err := s.conversation(ctx)
	if err != nil {
		return none, err
	}
	return apigen.GetFrontDeskConversation200(out), nil
}

func (s *Service) requestNewConversation(ctx context.Context, call apigen.RequestNewFrontDeskConversationCall) (none apigen.RequestNewFrontDeskConversationAnswer, _ error) {
	if err := s.mayReplace(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	body, err := app.BodyOr(call.Body, "a request for a new conversation must be a JSON object")
	if err != nil {
		return none, err
	}
	home, ok, err := s.home(ctx)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, noHome()
	}
	row, _, err := s.deskOf(ctx, home.ID)
	if err != nil {
		return none, err
	}
	force := body != nil && enum.Or(body.Force)
	if err := s.mayUse(ctx, home, text(row.NextHarness)); err != nil {
		return none, err
	}
	if force {
		if err := s.knowsHarnesses(ctx, home); err != nil {
			return none, err
		}
	}
	now, by := s.D.Clock(), caller.From(ctx).Author()
	var n int64
	if force {
		n, err = s.q().ForceNewConversation(ctx, store.ForceNewConversationParams{ProjectID: home.ID, At: now, AskedBy: &by})
	} else {
		n, err = s.q().AskNewConversation(ctx, store.AskNewConversationParams{ProjectID: home.ID, At: &now, AskedBy: &by})
	}
	switch {
	case err != nil:
		return none, err
	case n > 0:
		s.D.Log.Info("the desk's conversation is to be replaced by an empty one", "project", home.ID, "by", by, "forced", force)
		s.reconcileAndApply(ctx)
	case force:
		return none, noDesk()
	case text(row.SessionID) == "" && toEnd(row) == nil:
		return none, app.Errorf(http.StatusConflict, "The desk has no conversation yet, so there is none to replace.")
	}
	out, err := s.conversation(ctx)
	if err != nil {
		return none, err
	}
	return apigen.RequestNewFrontDeskConversation200(out), nil
}

func (s *Service) cancelNewConversation(ctx context.Context, call apigen.CancelNewFrontDeskConversationCall) (none apigen.CancelNewFrontDeskConversationAnswer, _ error) {
	if err := s.mayReplace(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	home, ok, err := s.home(ctx)
	if err != nil {
		return none, err
	}
	if ok {
		now := s.D.Clock()
		n, err := s.q().WithdrawNewConversation(ctx, store.WithdrawNewConversationParams{
			ProjectID: home.ID,
			At:        &now,
			BriefHash: guide.RenderHash(ctx, s.D, "desk"),
		})
		if err != nil {
			return none, err
		}
		if n > 0 {
			s.D.Log.Info("the desk keeps its conversation: the request for a new one is withdrawn", "project", home.ID,
				"by", caller.From(ctx).Author())
			s.reconcileAndApply(ctx) // a statement without the request withdraws it
		}
	}
	out, err := s.conversation(ctx)
	if err != nil {
		return none, err
	}
	return apigen.CancelNewFrontDeskConversation200(out), nil
}

// namelessFor is how long a desk that had a conversation and reports none is
// taken to be between two.
const namelessFor = 10 * time.Minute

// nameless is since when the desk has been seen up and without a conversation.
// Each replica keeps its own.
type nameless struct {
	mu    sync.Mutex
	since time.Time
}

// saw keeps what a reading of the agents says of it.
func (n *nameless) saw(running []workspaces.RunningAgent, now time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, a := range running {
		up := a.RunState == Running && a.CommandID != nil
		if a.Name == DeskAgent.Name && up && text(a.SessionID) == "" {
			if n.since.IsZero() {
				n.since = now
			}
			return
		}
	}
	n.since = time.Time{}
}

// between: it is not up without one for long. A harness that never says its
// conversation must not keep the triggers back for good.
func (n *nameless) between(now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.since.IsZero() || now.Sub(n.since) < namelessFor
}
