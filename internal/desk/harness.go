package desk

import (
	"context"
	"net/http"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The harness of the desk's next new conversation (qits-5859). Somebody
// chooses it, it stands on the desk's row, and it is stated with the desk; it
// ends nothing by itself. While nobody has chosen, none is stated, and the desk
// keeps the one it runs. The harness of the desk's surface is another setting:
// whose model and effort that page holds.

// choices are the harnesses that the desk can run, in the order they are shown.
var choices = []apigen.FrontDeskHarness{apigen.FrontDeskHarnessClaude, apigen.FrontDeskHarnessAgy}

// signedOut is why a harness cannot be used, by harness.
func (s *Service) signedOut(ctx context.Context) (map[string]string, error) {
	return agentconfig.Service{D: s.D}.SignedOut(ctx)
}

// refusalIn is why harness cannot be used, in a sentence without its end; ""
// when it can.
func refusalIn(signedOut map[string]string, harness string) string {
	if signedOut[harness] == "" {
		return ""
	}
	return agentdefaults.HarnessDisplayName(harness) + " is not signed in"
}

// refusalOf is refusalIn as it is recorded now; "" too when none was chosen.
func (s *Service) refusalOf(ctx context.Context, harness string) (string, error) {
	if harness == "" {
		return "", nil
	}
	signedOut, err := s.signedOut(ctx)
	return refusalIn(signedOut, harness), err
}

// mayUse is the 409 of a chosen harness that is not signed in. The report it
// goes by is up to an hour old, so the desk's workspace is asked again first.
func (s *Service) mayUse(ctx context.Context, home store.Project, harness string) error {
	why, err := s.refusalOf(ctx, harness)
	if err == nil && why != "" && s.Runner != nil && s.readHarnesses(ctx, home) {
		why, err = s.refusalOf(ctx, harness)
	}
	if err != nil || why == "" {
		return err
	}
	return &app.HTTPError{Status: http.StatusConflict, Code: "NO_HARNESS_USABLE",
		Message: why + ", so the desk's next conversation cannot run on it."}
}

// knowsHarnesses is the 409 of a qits-workspaces from before qits-5859, which
// says no harness of its agents: it would ignore the choice, and refuse a forced
// end. One that cannot be asked now is told later.
func (s *Service) knowsHarnesses(ctx context.Context, home store.Project) error {
	if a, _ := s.deskNow(ctx, home); a != nil && a.Harness == nil {
		return app.Errorf(http.StatusConflict, "qits-workspaces is too old for this: it can neither run the desk on another harness"+
			" nor force a new conversation.")
	}
	return nil
}

func noDesk() error { return app.Errorf(http.StatusConflict, "The platform has no desk yet.") }

// known is a harness as the document has it; nil for none, and for one that it
// does not have.
func known(harness *string) *apigen.AgentHarness {
	h, err := apigen.ParseAgentHarness(text(harness))
	if err != nil {
		return nil
	}
	return &h
}

// quotaUsedUpFrom is the used share, in percent, from which on a limit is
// treated as used up (matching qits-workspaces-goservice's usedUp = 99).
const quotaUsedUpFrom = 99

func quotaLength(window string) time.Duration {
	switch window {
	case apigen.QuotaWindowFiveHour.String():
		return 5 * time.Hour
	case apigen.QuotaWindowWeekly.String():
		return 7 * 24 * time.Hour
	}
	return 0
}

// quotas reads provider quotas from qits-workspaces. On error or when no
// workers client is configured, it logs a warning (on error) and returns empty
// quota info so front-desk endpoints never fail when qits-workspaces is away.
func (s *Service) quotas(ctx context.Context) workspaces.Quotas {
	if s.D.Workers == nil {
		return workspaces.Quotas{}
	}
	known, err := s.D.Workers.Quotas(ctx)
	if err != nil {
		s.D.Log.Warn("could not read provider quotas for the desk's harnesses", "error", err)
		return workspaces.Quotas{}
	}
	return known
}

// quotaUsedUpFor returns the active used-up limit of harness that resets
// latest (preferring a known resetsAt over nil), or nil when none is used up.
func quotaUsedUpFor(known workspaces.Quotas, harness string, now time.Time) *apigen.FrontDeskHarnessQuotaUsedUp {
	var agyGroup *string
	if harness == apigen.FrontDeskHarnessAgy.String() {
		for _, h := range known.Harnesses {
			if h.Harness == harness {
				agyGroup = h.Group
				break
			}
		}
		if agyGroup == nil {
			return nil
		}
	}
	var best *apigen.FrontDeskHarnessQuotaUsedUp
	var bestEnd time.Time
	var bestHasReset bool
	for _, l := range known.Quotas {
		if l.Harness != harness {
			continue
		}
		if harness == apigen.FrontDeskHarnessAgy.String() {
			if l.Group != *agyGroup {
				continue
			}
		} else if l.Group != "" {
			continue
		}
		if l.UsedPercent < quotaUsedUpFrom {
			continue
		}
		var end time.Time
		hasReset := l.ResetsAt != nil
		if hasReset {
			end = *l.ResetsAt
		} else {
			length := quotaLength(l.Window)
			if length == 0 {
				continue
			}
			end = l.ReportedAt.Add(length)
		}
		if !now.Before(end) {
			continue
		}
		if best != nil {
			if hasReset && !bestHasReset {
				// known resetsAt is preferred over nil
			} else if !hasReset && bestHasReset {
				continue
			} else if !end.After(bestEnd) {
				continue
			}
		}
		var window *apigen.QuotaWindow
		if w, err := apigen.ParseQuotaWindow(l.Window); err == nil {
			window = &w
		}
		best = &apigen.FrontDeskHarnessQuotaUsedUp{
			ResetsAt: micros(l.ResetsAt),
			Window:   window,
		}
		bestEnd = end
		bestHasReset = hasReset
	}
	return best
}

func (s *Service) harnessConfigs(ctx context.Context, projectID string) (map[string]store.ListFrontDeskHarnessConfigsRow, error) {
	rows, err := s.q().ListFrontDeskHarnessConfigs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]store.ListFrontDeskHarnessConfigsRow, len(rows))
	for _, r := range rows {
		out[r.Harness] = r
	}
	return out, nil
}

func harnessOptions(signedOut map[string]string, known workspaces.Quotas, configs map[string]store.ListFrontDeskHarnessConfigsRow, now time.Time) []apigen.FrontDeskHarnessOption {
	out := make([]apigen.FrontDeskHarnessOption, len(choices))
	for i, h := range choices {
		refusal := optional(refusalIn(signedOut, h.String()))
		cfg := configs[h.String()]
		out[i] = apigen.FrontDeskHarnessOption{
			Harness:     h,
			DisplayName: agentdefaults.HarnessDisplayName(h.String()),
			Usable:      refusal == nil,
			Refusal:     refusal,
			QuotaUsedUp: quotaUsedUpFor(known, h.String(), now),
			Model:       cfg.Model,
			Effort:      cfg.Effort,
		}
	}
	return out
}

func (s *Service) chooseHarness(ctx context.Context, call apigen.ChooseFrontDeskHarnessCall) (none apigen.ChooseFrontDeskHarnessAnswer, _ error) {
	if err := s.mayReplace(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	body, err := app.BodyOr(call.Body, "a choice of the desk's harness must be a JSON object")
	if err != nil {
		return none, err
	}
	if body != nil {
		setModel := len(body.Model) > 0
		model, err := app.Member[string](body.Model, "ChooseFrontDeskHarness", "model")
		if err != nil {
			return none, err
		}
		setEffort := len(body.Effort) > 0
		effort, err := app.Member[string](body.Effort, "ChooseFrontDeskHarness", "effort")
		if err != nil {
			return none, err
		}
		if (setModel || setEffort) && body.Harness.IsZero() {
			return none, app.Errorf(http.StatusBadRequest, "harness is required when model or effort is provided")
		}
		keepHarness := enum.Or(body.KeepHarness)
		if !body.Harness.IsZero() {
			if err := s.choose(ctx, body.Harness, keepHarness, setModel, model, setEffort, effort); err != nil {
				return none, err
			}
		}
	}
	out, err := s.conversation(ctx)
	if err != nil {
		return none, err
	}
	return apigen.ChooseFrontDeskHarness200(out), nil
}

func (s *Service) choose(ctx context.Context, harness apigen.FrontDeskHarness, keepHarness, setModel bool, model *string, setEffort bool, effort *string) error {
	if keepHarness && !setModel && !setEffort {
		return nil
	}
	home, ok, err := s.home(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return noHome()
	}
	if !keepHarness {
		if err := s.mayUse(ctx, home, harness.String()); err != nil {
			return err
		}
		if harness != apigen.FrontDeskHarnessClaude { // the way back stays open
			if err := s.knowsHarnesses(ctx, home); err != nil {
				return err
			}
		}
	}
	if _, ok, err := s.deskOf(ctx, home.ID); err != nil {
		return err
	} else if !ok {
		return noDesk()
	}
	changed := false
	if setModel || setEffort {
		if err := s.q().UpsertFrontDeskHarnessConfig(ctx, store.UpsertFrontDeskHarnessConfigParams{
			ProjectID: home.ID,
			Harness:   harness.String(),
			SetModel:  setModel,
			Model:     model,
			SetEffort: setEffort,
			Effort:    effort,
		}); err != nil {
			return err
		}
		changed = true
	}
	if !keepHarness {
		n, err := s.q().SetFrontDeskNextHarness(ctx, store.SetFrontDeskNextHarnessParams{ProjectID: home.ID, Harness: harness.String()})
		if err != nil {
			return err
		}
		if n > 0 {
			s.D.Log.Info("the desk's next conversation runs another harness than was chosen before", "project", home.ID, "harness", harness.String(),
				"by", caller.From(ctx).Author())
			changed = true
		}
	}
	if changed {
		s.reconcileAndApply(ctx)
	}
	return nil
}
