package work

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// A harness whose provider's quota runs low gets less work (qits-5720): the queue starts no worker with it and gives
// its workers no new items, so that they can finish what they have. And a worker that stopped at a limit waits for
// the reset (qits-5721). What is not known holds nobody back.

const (
	// heldFrom is the used share, in percent, from which on a limit holds back until its reset.
	heldFrom = 90
	// weeklyTransitionFrom is the weekly used share, in percent, above which a live worker
	// with open assigned work transitions to an alternative harness or decommissions cleanly (qits-5990, qits-6169).
	weeklyTransitionFrom = 97
	// weeklyTransitionMinReset is the minimum time remaining until the weekly reset for
	// automatic weekly-quota transition or decommission to trigger (qits-5990).
	weeklyTransitionMinReset = time.Hour
	// pacedFrom is the used share of the 5-hour limit from which on it has to stay below the elapsed share of its time.
	pacedFrom = 10
	fiveHours = 5 * time.Hour
	// longHold is how long a harness has to be held back for its idle workers to be ended.
	longHold = time.Hour
	// silentAfterReset is how long after the reset a worker may take to go on. It is started again after some minutes.
	silentAfterReset = time.Hour
	// silentAtLimit is that after the stop when the reset is not known.
	silentAtLimit = 12 * time.Hour

	quotaGemini     = "gemini"
	quotaThirdParty = "3p"
)

func quotaLength(window string) time.Duration {
	switch window {
	case apigen.QuotaWindowFiveHour.String():
		return fiveHours
	case apigen.QuotaWindowWeekly.String():
		return 7 * 24 * time.Hour
	}
	return 0
}

func quotaName(window string) string {
	switch window {
	case apigen.QuotaWindowFiveHour.String():
		return "5-hour limit"
	case apigen.QuotaWindowWeekly.String():
		return "weekly limit"
	}
	return "usage limit"
}

// quotaHold is until when a harness gets no new work, and why.
type quotaHold struct {
	until time.Time
	why   string
}

// quotaReset is when the use of a limit is over: at its reset, or where that is not known a whole window after the
// report, as it has reset by then.
func quotaReset(l workspaces.ProviderQuota) time.Time {
	if l.ResetsAt != nil {
		return *l.ResetsAt
	}
	return l.ReportedAt.Add(quotaLength(l.Window))
}

// shownReset is the reset to show: one that is not known is said once it is over, so that every reader takes the limit
// as unused from then on, as the queue does.
func shownReset(l workspaces.ProviderQuota, now time.Time) *time.Time {
	if end := quotaReset(l); l.ResetsAt == nil && !now.Before(end) {
		return &end
	}
	return l.ResetsAt
}

// holdOf is the rule for one limit; nil when it holds nobody back.
func holdOf(l workspaces.ProviderQuota, now time.Time) *quotaHold {
	length, reset := quotaLength(l.Window), quotaReset(l)
	if length == 0 || !now.Before(reset) {
		return nil // unknown, or not used since the reset
	}
	var until time.Time
	start := reset.Add(-length)
	switch elapsed := min(max(float64(now.Sub(start))/float64(length), 0), 1); {
	case l.UsedPercent >= heldFrom:
		until = reset
	case length == fiveHours && l.ResetsAt != nil && l.UsedPercent >= pacedFrom && l.UsedPercent/100 >= elapsed:
		until = start.Add(time.Duration(l.UsedPercent / 100 * float64(length)))
	default:
		return nil
	}
	return &quotaHold{until, fmt.Sprintf("it has used %d%% of its %s, so it gets no new work until %s", int(math.Floor(l.UsedPercent)), quotaName(l.Window), instant(until))}
}

// heldBack is the hold of a harness by its limits, of which the one that ends last is said; nil for none.
func heldBack(limits []workspaces.ProviderQuota, now time.Time) *quotaHold {
	var last *quotaHold
	for _, l := range limits {
		if h := holdOf(l, now); h != nil && (last == nil || h.until.After(last.until)) {
			last = h
		}
	}
	return last
}

// quotaState is what is known of the limits: shown for the page, the holds by harness,
// and harnesses whose active weekly quota is nearly exhausted (>97% with >1h to reset).
type quotaState struct {
	shown           []apigen.WorkQueueQuota
	held            map[string]quotaHold
	weeklyExhausted map[string]weeklyExhaustion
}

type weeklyExhaustion struct {
	usedPercent float64
	resetsAt    time.Time
}

// quotasUnread: the last reading failed, and the log says so already.
var quotasUnread atomic.Bool

// quotas reads the limits. Without an answer nobody is held back.
func (s Service) quotas(ctx context.Context, now time.Time) quotaState {
	out := quotaState{
		shown:           []apigen.WorkQueueQuota{},
		held:            map[string]quotaHold{},
		weeklyExhausted: map[string]weeklyExhaustion{},
	}
	if s.D.Workers == nil {
		return out
	}
	known, err := s.D.Workers.Quotas(ctx)
	var agy *string
	if err == nil {
		agy, err = s.agyGroup(ctx, known)
	}
	if err != nil {
		if ctx.Err() == nil && !quotasUnread.Swap(true) {
			s.D.Log.Warn("the quotas of the providers could not be read, so no harness is held back", "error", err)
		}
		return out
	}
	quotasUnread.Store(false)
	counting := map[string][]workspaces.ProviderQuota{}
	for _, l := range known.Quotas {
		harness, err := apigen.ParseAgentHarness(l.Harness)
		window, unknown := apigen.ParseQuotaWindow(l.Window)
		if err != nil || unknown != nil {
			continue
		}
		counts := harness != apigen.AgentHarnessAgy || agy != nil && l.Group == *agy
		x := apigen.WorkQueueQuota{Harness: harness, Group: blankToNil(&l.Group), Counts: counts, Window: window, UsedPercent: l.UsedPercent,
			ResetsAt: shownReset(l, now), ReportedAt: l.ReportedAt, HeldUntil: nil, HeldBecause: nil}
		if counts {
			counting[l.Harness] = append(counting[l.Harness], l)
			if h := holdOf(l, now); h != nil {
				x.HeldUntil, x.HeldBecause = &h.until, &h.why
			}
			if window == apigen.QuotaWindowWeekly && l.UsedPercent > weeklyTransitionFrom {
				reset := quotaReset(l)
				if reset.Sub(now) > weeklyTransitionMinReset {
					if prev, ok := out.weeklyExhausted[l.Harness]; !ok || reset.After(prev.resetsAt) {
						out.weeklyExhausted[l.Harness] = weeklyExhaustion{usedPercent: l.UsedPercent, resetsAt: reset}
					}
				}
			}
		}
		out.shown = append(out.shown, x)
	}
	for harness, limits := range counting {
		if h := heldBack(limits, now); h != nil {
			out.held[harness] = *h
		}
	}
	return out
}

// agyGroup is the group of limits that Antigravity's workers use: that of the model they are set to, else that of the
// model that they said they run; nil when it is not known.
func (s Service) agyGroup(ctx context.Context, known workspaces.Quotas) (*string, error) {
	agy := apigen.AgentHarnessAgy.String()
	set, err := agentconfig.Service{D: s.D}.Surface(ctx, agentdefaults.ProjectAgent)
	if err != nil {
		return nil, err
	}
	if model := strings.ToLower(strings.TrimSpace(set.Model)); set.Harness.String() == agy && model != "" {
		if strings.HasPrefix(model, quotaGemini) {
			return ptrTo(quotaGemini), nil
		}
		return ptrTo(quotaThirdParty), nil
	}
	for _, h := range known.Harnesses {
		if h.Harness == agy {
			return h.Group, nil
		}
	}
	return nil, nil
}

// longHeld: the harness of w gets no new work for a while, so a worker without an item has nothing to stay for.
func (p *queuePass) longHeld(w *queueWorker) bool {
	h, held := p.quota.held[harnessOf(w.Worker).String()]
	return held && h.until.Sub(p.now) > longHold
}

// heldHarness says why the harness of w gets no new work, "" when it does.
func (p *queuePass) heldHarness(w *queueWorker) string {
	if h, held := p.quota.held[harnessOf(w.Worker).String()]; held {
		return agentdefaults.HarnessDisplayName(harnessOf(w.Worker).String()) + " is held back: " + h.why
	}
	return ""
}

// quotaWait is what a worker waits for that stopped at a usage limit.
func quotaWait(w workspaces.WaitsForQuota) string {
	limit := "the reset of the " + quotaName(w.Window)
	if w.Until == nil {
		return limit + ", whose time is not known"
	}
	return limit + " at " + w.Until.UTC().Format("2006-01-02 15:04") + " UTC"
}

// atLimit: w waits for the reset, and that is not late.
func atLimit(w *queueWorker, now time.Time) bool {
	switch q := w.WaitsForQuota; {
	case q == nil:
		return false
	case q.Until == nil:
		return now.Before(q.Since.Add(silentAtLimit))
	default:
		return now.Before(q.Until.Add(silentAfterReset))
	}
}

// busy is how many items in work count for the next worker: those of one that waits for the reset of its limit do
// not, so that another provider goes on meanwhile.
func (p *queuePass) busy() int { return len(p.inWork) - p.parked() }

func (p *queuePass) parked() (n int) {
	for _, r := range p.inWork {
		if w := p.worker(r.AssigneeID); w != nil && w.WaitsForQuota != nil {
			n++
		}
	}
	return n
}

// weeklyTransitionTarget picks the first alternative harness in the queue's configured
// harnesses that is signed in and unthrottled; "" if none is available (qits-5990).
func (p *queuePass) weeklyTransitionTarget(current string) string {
	for _, h := range p.set.harnesses {
		if h == current {
			continue
		}
		if _, not := p.unusable[h]; not {
			continue
		}
		return h
	}
	return ""
}

// weeklyQuota transitions or cleanly decommissions live, unpinned workers that have open
// assigned work when their active weekly quota has exceeded 97% with more than 1 hour until
// reset (qits-5990, qits-6169, qits-6209).
func (p *queuePass) weeklyQuota(ctx context.Context) error {
	if len(p.quota.weeklyExhausted) == 0 {
		return nil
	}
	for _, w := range p.workers {
		if w.State != workspaces.WorkerStarted && w.State != workspaces.WorkerWorking {
			continue
		}
		if w.open == 0 || w.HarnessPinned {
			continue
		}
		if p.transitions[w.ID].ID != 0 {
			continue
		}
		src := harnessOf(w.Worker).String()
		exh, exhausted := p.quota.weeklyExhausted[src]
		if !exhausted {
			continue
		}
		if !p.dry() {
			// The worker's last open item may have closed or been unassigned during this pass.
			if n, err := p.s.q().CountOpenHeld(ctx, []string{w.ID}); err != nil {
				return err
			} else if n == 0 {
				w.open = 0
				continue
			}
		}
		reason := fmt.Sprintf("%s has used %d%% of its weekly limit (resets at %s).",
			agentdefaults.HarnessDisplayName(src), int(math.Floor(exh.usedPercent)), instant(exh.resetsAt))
		if alt := p.weeklyTransitionTarget(src); alt != "" {
			if p.dry() {
				w.wouldEnd = w.State
				w.State = workspaces.WorkerEnding
				p.did("%s would transition from %s to %s. %s", w.Name,
					agentdefaults.HarnessDisplayName(src), agentdefaults.HarnessDisplayName(alt), reason)
				continue
			}
			target, err := apigen.ParseAgentHarness(alt)
			if err != nil {
				continue
			}
			_, tr, err := p.s.startWorkerTransition(ctx, w.Worker, target, platform, "Work queue", reason)
			if err != nil {
				p.s.D.Log.Warn("could not start automatic weekly-quota worker transition; the next pass tries again",
					"worker", w.Name, "from", src, "to", alt, "error", err)
				continue
			}
			p.transitions[w.ID] = tr
			w.State = workspaces.WorkerEnding
			p.did("%s is transitioning from %s to %s. %s", w.Name,
				agentdefaults.HarnessDisplayName(src), agentdefaults.HarnessDisplayName(alt), reason)
			continue
		}
		if p.dry() {
			w.wouldEnd = w.State
			w.State = workspaces.WorkerEnding
			p.did("%s would be ended without replacement. %s", w.Name, reason)
			continue
		}
		if _, err := p.s.D.Workers.EndWorker(ctx, w.ID, reason, false); err != nil {
			p.s.D.Log.Warn("could not end worker for weekly quota exhaustion; the next pass tries again",
				"worker", w.Name, "error", err)
			continue
		}
		w.State = workspaces.WorkerEnding
		p.did("%s is ended. %s", w.Name, reason)
	}
	return nil
}
