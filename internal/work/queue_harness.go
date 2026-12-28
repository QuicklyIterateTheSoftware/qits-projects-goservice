package work

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Which harness the next worker runs (qits-5618): the chosen ones take turns, and
// the worker that was created last tells whose turn it is. Nothing else is stored.

// claudeAlone is the default, and what a qits-workspaces from before qits-5618 makes.
var claudeAlone = []string{apigen.AgentHarnessClaude.String()}

func harnessOf(w workspaces.Worker) apigen.AgentHarness {
	if h, err := apigen.ParseAgentHarness(w.Harness); err == nil {
		return h
	}
	return apigen.AgentHarnessClaude
}

// harnessTurn is the harness whose turn it is, "" when none can be used, and those
// that were passed over for it.
type harnessTurn struct {
	next   string
	passed []apigen.WorkQueuePassedOver
	// failed: every one that is signed in failed; next is the one that is tried first again.
	failed *failure
}

// failure is why a harness gets no worker for a while: its last one did not run.
// note says it when that holds back every worker.
type failure struct {
	why, note string
	until     time.Time
}

// turnOf: the one after that of the worker created last, or the first when that
// one is not chosen any more. unusable says why, by harness; failures too, but
// they pass a harness over only for another one.
func turnOf(chosen []string, workers []workspaces.Worker, unusable map[string]string, failures map[string]failure) harnessTurn {
	from := 0
	if len(workers) > 0 {
		last := slices.MaxFunc(workers, func(a, b workspaces.Worker) int { return a.CreatedAt.Compare(b.CreatedAt) })
		from = slices.Index(chosen, harnessOf(last).String()) + 1
	}
	out := harnessTurn{passed: []apigen.WorkQueuePassedOver{}}
	again := ""
	for _, h := range chosen {
		x, failed := failures[h]
		if _, not := unusable[h]; not {
			continue
		}
		if !failed {
			again = ""
			break
		}
		if again == "" || x.until.Before(failures[again].until) {
			again = h
		}
	}
	if again != "" {
		first := failures[again]
		out.failed = &first
	}
	for i := range chosen {
		h := chosen[(from+i)%len(chosen)]
		why, not := unusable[h]
		if x, failed := failures[h]; failed && !not && h != again {
			why, not = x.why, true
		}
		if !not {
			out.next = h
			return out
		}
		out.passed = append(out.passed, apigen.WorkQueuePassedOver{Harness: enum.Of(apigen.ParseAgentHarness, h), Reason: why})
	}
	return out
}

const notSignedIn = "it is not signed in"

// unusable is why no worker can run a harness, by harness. One that no container
// has reported yet is not known to be signed out: the first worker has to start.
func (s Service) unusable(ctx context.Context, quota quotaState) (map[string]string, error) {
	list, err := agentconfig.Service{D: s.D}.Capabilities(ctx)
	out := map[string]string{}
	for h, held := range quota.held {
		out[h] = held.why
	}
	for _, c := range list {
		if !c.Shipped && !c.Authenticated {
			out[c.Harness] = notSignedIn
		}
	}
	return out, err
}

// failures are the harnesses whose last worker did not run within the last hour.
func (m queueMemory) failures(now time.Time) map[string]failure {
	out := map[string]failure{}
	for h, last := range m.NeverRanBy {
		if until := last.At.Add(refusedFor); now.Before(until) {
			x := failure{"its last worker did not run, so it is tried again at " + instant(until),
				"The last worker that did not run is gone, so the next one is created at " + instant(until) + ", or once another one runs", until}
			if last.Instead != "" {
				made := "qits-workspaces created a worker with " + agentdefaults.HarnessDisplayName(last.Instead) + " instead"
				x.why = made + ", so it is tried again at " + instant(until)
				x.note = made + " of " + agentdefaults.HarnessDisplayName(h) + ", so the next one is created at " + instant(until)
			}
			out[h] = x
		}
	}
	return out
}

// workersForTurn lists the workers, with the ended ones when the last one created matters.
func (s Service) workersForTurn(ctx context.Context, chosen []string) (workspaces.WorkerList, error) {
	return s.D.Workers.Workers(ctx, len(chosen) > 1)
}

// askTurn is turnOf outside of a pass.
func (s Service) askTurn(ctx context.Context, chosen []string) (harnessTurn, error) {
	now := s.D.Clock().UTC()
	unusable, err := s.unusable(ctx, s.quotas(ctx, now))
	if err != nil {
		return harnessTurn{}, err
	}
	var workers []workspaces.Worker
	if len(chosen) > 1 {
		list, err := s.workersForTurn(ctx, chosen)
		if err != nil {
			return harnessTurn{}, unanswered("qits-workspaces did not say which worker was created last", err)
		}
		workers = list.Workers
	}
	stored, err := s.q().GetWorkQueue(ctx)
	if err != nil {
		return harnessTurn{}, err
	}
	return turnOf(chosen, workers, unusable, memoryOf(stored.Report, now).failures(now)), nil
}

// refusal is why no worker can be created, "" when one can.
func (t harnessTurn) refusal() string {
	if t.next != "" {
		return ""
	}
	names, reasons, signedIn := make([]string, len(t.passed)), make([]string, len(t.passed)), false
	for i, x := range t.passed {
		names[i] = agentdefaults.HarnessDisplayName(x.Harness.String())
		reasons[i] = names[i] + ": " + x.Reason
		signedIn = signedIn || x.Reason != notSignedIn
	}
	switch {
	case len(names) == 1 && signedIn:
		return names[0] + ", the only harness chosen for workers, cannot be used: " + t.passed[0].Reason
	case len(names) == 1:
		return names[0] + ", the only harness chosen for workers, is not signed in"
	case signedIn:
		return "None of the harnesses chosen for workers can be used. " + strings.Join(reasons, "; ")
	}
	return "None of the harnesses chosen for workers is signed in: " + strings.Join(names, ", ")
}

// handCreation: two creations by hand at once take two turns, not the same one.
var handCreation sync.Mutex

func noHarness(why string) error {
	return &app.HTTPError{Status: http.StatusConflict, Code: "NO_HARNESS_USABLE", Message: why + "."}
}

func (t harnessTurn) shown(open int, set queueSet, why string) apigen.WorkQueueNextWorker {
	left := max(0, open-set.newWorkerAt)
	switch {
	case t.next == "":
		why = t.refusal()
	case why == "" && t.failed != nil && left == 0:
		why = t.failed.note
	}
	return apigen.WorkQueueNextWorker{Harness: enum.Ptr(apigen.ParseAgentHarness, blankToNil(&t.next)), ItemsLeft: int32(left),
		PassedOver: t.passed, Reason: blankToNil(&why)}
}

// askHarnesses reads which harnesses can be used.
func (p *queuePass) askHarnesses(ctx context.Context) (err error) {
	p.quota = p.s.quotas(ctx, p.now)
	p.unusable, err = p.s.unusable(ctx, p.quota)
	return err
}

// madeWith says what a new worker runs, once that is a choice.
func (p *queuePass) madeWith(w workspaces.Worker) string {
	if slices.Equal(p.set.harnesses, claudeAlone) {
		return ""
	}
	return " with " + agentdefaults.HarnessDisplayName(harnessOf(w).String())
}

func (p *queuePass) notChosen(w *queueWorker) string {
	return agentdefaults.HarnessDisplayName(harnessOf(w.Worker).String()) + " is not among the harnesses chosen for workers"
}

// turn is whose turn it is as this pass knows the workers.
func (p *queuePass) turn() harnessTurn {
	failures := p.memory.failures(p.now)
	for _, w := range p.workers {
		if (w.State == workspaces.WorkerStarted || w.State == workspaces.WorkerWorking) && w.StartRefusal != "" {
			failures[harnessOf(w.Worker).String()] = failure{w.Name + " does not start: " + w.StartRefusal, doesNotStart(w), p.now.Add(refusedFor)}
		}
	}
	return turnOf(p.set.harnesses, p.listed, p.unusable, failures)
}

func doesNotStart(w *queueWorker) string {
	return w.Name + " does not start, so no further worker is created: " + w.StartRefusal
}

// comesNext is the page's nextWorker: why says what held back a worker that was due.
func (p *queuePass) comesNext(why string) apigen.WorkQueueNextWorker {
	if len(p.next) == 0 || p.busy() > p.set.newWorkerAt {
		why = ""
	}
	if why == "" && p.busy() <= p.set.newWorkerAt {
		for _, w := range p.workers {
			if free := p.set.perWorker - w.had; free > 0 && p.takes(w) {
				why = fmt.Sprintf("%s has %d of its %d items to come, so it takes the next ones first.", w.Name, free, p.set.perWorker)
				break
			}
		}
	}
	return p.turn().shown(p.busy(), p.set, why)
}

// nextSince is what the page says after the settings changed, until the next pass.
func (s Service) nextSince(ctx context.Context, set queueSet, open int) apigen.WorkQueueNextWorker {
	if s.D.Workers == nil {
		return unknownNext(set, open, noWorkers())
	}
	turn, err := s.askTurn(ctx, set.harnesses)
	if err != nil {
		return unknownNext(set, open, err)
	}
	return turn.shown(open, set, "")
}

func unknownNext(set queueSet, open int, err error) apigen.WorkQueueNextWorker {
	why := err.Error()
	return apigen.WorkQueueNextWorker{Harness: nil, ItemsLeft: int32(max(0, open-set.newWorkerAt)), PassedOver: []apigen.WorkQueuePassedOver{}, Reason: &why}
}
