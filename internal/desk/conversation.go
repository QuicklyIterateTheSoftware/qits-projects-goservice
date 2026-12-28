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
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The desk's conversation is replaced by an empty one, once a day or when a
// person asks (qits-5513). That it is wanted is kept here, on the desk's row,
// and stated with the agents; qits-workspaces waits until nothing is
// interrupted and does it. The session it then reports ends the request
// (onReport).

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
	if row.EndSessionID == nil || row.EndSessionAskedAt == nil || *row.EndSessionID != text(row.SessionID) {
		return nil
	}
	return &workspaces.EndSession{SessionID: *row.EndSessionID, AskedAt: row.EndSessionAskedAt.UTC()}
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

// theSchedule is who asked when nobody did.
const theSchedule = "the schedule"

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

const (
	notSaidYet    = "qits-workspaces has not said yet what it waits for"
	itBegins      = "nothing: the old conversation has ended, and the new one begins"
	cannotBeAsked = "not known: qits-workspaces could not be asked"
)

// conversation is the desk's conversation as the doors answer it. What
// cannot be read of qits-workspaces is said so, and never fails it.
func (s *Service) conversation(ctx context.Context) (out apigen.FrontDeskConversation, err error) {
	home, ok, err := s.home(ctx)
	if err != nil || !ok {
		return out, err
	}
	row, _, err := s.deskOf(ctx, home.ID)
	if err != nil {
		return out, err
	}
	out = apigen.FrontDeskConversation{SessionID: optional(text(row.SessionID)), Since: micros(row.SessionSince),
		NewConversationEvery: optional(every(home)), NextDueAt: nextDue(home, row, s.D.Clock()), Request: nil}
	asked := toEnd(row)
	if asked == nil {
		return out, nil
	}
	by := theSchedule
	if row.EndSessionAskedBy != nil {
		by = cmp.Or(work.Service{D: s.D}.Who(ctx, home.ID, *row.EndSessionAskedBy, "").String(), "somebody")
	}
	code, why := s.waitsFor(ctx, home, asked.SessionID)
	out.Request = &apigen.FrontDeskConversationRequest{AskedAt: *micros(&asked.AskedAt), AskedBy: by, WaitsFor: code, WaitsForText: why}
	return out, nil
}

// waitsFor is what the end of session waits for, as qits-workspaces says it,
// and in words.
func (s *Service) waitsFor(ctx context.Context, home store.Project, session string) (*string, string) {
	if s.Runner == nil {
		return nil, cannotBeAsked
	}
	running, err := s.running(ctx, home)
	if err != nil {
		s.D.Log.Warn("could not read what the replacement of the desk's conversation waits for", "error", err)
		return nil, cannotBeAsked
	}
	a, there := running[DeskAgent.Name]
	code := optional(text(a.EndSessionWaitsFor))
	switch {
	case code == nil && there && text(a.SessionID) != session:
		return nil, itBegins
	case code == nil:
		return nil, notSaidYet
	}
	return code, cmp.Or(waitsForText[*code], *code)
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
	home, ok, err := s.home(ctx)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, noHome()
	}
	now, by := s.D.Clock(), caller.From(ctx).Author()
	n, err := s.q().AskNewConversation(ctx, store.AskNewConversationParams{ProjectID: home.ID, At: &now, AskedBy: &by})
	if err != nil {
		return none, err
	}
	if n > 0 {
		s.D.Log.Info("the desk's conversation is to be replaced by an empty one", "project", home.ID, "by", by)
		s.reconcileAndApply(ctx)
	} else if row, _, err := s.deskOf(ctx, home.ID); err != nil {
		return none, err
	} else if text(row.SessionID) == "" {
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
		n, err := s.q().WithdrawNewConversation(ctx, store.WithdrawNewConversationParams{ProjectID: home.ID, At: &now})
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
