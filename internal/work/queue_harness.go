package work

import (
	"context"
	"net/http"
	"slices"
	"strings"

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
}

// turnOf: the one after that of the worker created last, or the first when that
// one is not chosen any more. unusable says why, by harness.
func turnOf(chosen []string, workers []workspaces.Worker, unusable map[string]string) harnessTurn {
	from := 0
	if len(workers) > 0 {
		last := slices.MaxFunc(workers, func(a, b workspaces.Worker) int { return a.CreatedAt.Compare(b.CreatedAt) })
		from = slices.Index(chosen, harnessOf(last).String()) + 1
	}
	out := harnessTurn{passed: []apigen.WorkQueuePassedOver{}}
	for i := range chosen {
		h := chosen[(from+i)%len(chosen)]
		why, not := unusable[h]
		if !not {
			out.next = h
			return out
		}
		out.passed = append(out.passed, apigen.WorkQueuePassedOver{Harness: enum.Of(apigen.ParseAgentHarness, h), Reason: why})
	}
	return out
}

// unusable is why no worker can run a harness, by harness. One that no container
// has reported yet is not known to be signed out: the first worker has to start.
func (s Service) unusable(ctx context.Context) (map[string]string, error) {
	list, err := agentconfig.Service{D: s.D}.Capabilities(ctx)
	out := map[string]string{}
	for _, c := range list {
		if !c.Shipped && !c.Authenticated {
			out[c.Harness] = "it is not signed in"
		}
	}
	return out, err
}

// workersForTurn lists the workers, with the ended ones when the last one created matters.
func (s Service) workersForTurn(ctx context.Context, chosen []string) (workspaces.WorkerList, error) {
	return s.D.Workers.Workers(ctx, len(chosen) > 1)
}

// askTurn is turnOf outside of a pass.
func (s Service) askTurn(ctx context.Context, chosen []string) (harnessTurn, error) {
	unusable, err := s.unusable(ctx)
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
	return turnOf(chosen, workers, unusable), nil
}

// refusal is why no worker can be created, "" when one can.
func (t harnessTurn) refusal() string {
	if t.next != "" {
		return ""
	}
	names := make([]string, len(t.passed))
	for i, x := range t.passed {
		names[i] = agentdefaults.HarnessDisplayName(x.Harness.String())
	}
	if len(names) == 1 {
		return names[0] + ", the only harness chosen for workers, is not signed in"
	}
	return "None of the harnesses chosen for workers is signed in: " + strings.Join(names, ", ")
}

func noHarness(why string) error {
	return &app.HTTPError{Status: http.StatusConflict, Code: "NO_HARNESS_USABLE", Message: why + "."}
}

func (t harnessTurn) shown(open int, set queueSet, why string) apigen.WorkQueueNextWorker {
	out := apigen.WorkQueueNextWorker{Harness: nil, ItemsLeft: int32(max(0, open-set.newWorkerAt)), PassedOver: t.passed, Reason: blankToNil(&why)}
	if t.next == "" {
		why = t.refusal()
		out.Reason = &why
		return out
	}
	out.Harness = enum.Ptr(apigen.ParseAgentHarness, &t.next)
	return out
}

// askHarnesses reads which harnesses can be used.
func (p *queuePass) askHarnesses(ctx context.Context) (err error) {
	p.unusable, err = p.s.unusable(ctx)
	return err
}

// madeWith says what a new worker runs, once that is a choice.
func (p *queuePass) madeWith(w workspaces.Worker) string {
	if slices.Equal(p.set.harnesses, claudeAlone) {
		return ""
	}
	return " with " + agentdefaults.HarnessDisplayName(harnessOf(w).String())
}

// turn is whose turn it is as this pass knows the workers.
func (p *queuePass) turn() harnessTurn { return turnOf(p.set.harnesses, p.listed, p.unusable) }

// comesNext is the page's nextWorker: why says what held back a worker that was due.
func (p *queuePass) comesNext(why string) apigen.WorkQueueNextWorker {
	if len(p.next) == 0 || len(p.inWork) > p.set.newWorkerAt {
		why = ""
	}
	return p.turn().shown(len(p.inWork), p.set, why)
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
