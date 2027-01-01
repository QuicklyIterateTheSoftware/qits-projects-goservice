package testkit

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Workers is a fake qits-workspaces that has workers (qits-5421). Holders knows
// each of them as an agent.
type Workers struct {
	mu      sync.Mutex
	Holders *Holders
	Now     func() time.Time
	list    []workspaces.Worker
	byKey   map[string]string
	nextWS  int64
	off     bool
	// readErr fails the lists, createErr the creation; lost creates and then
	// fails with it.
	readErr, createErr error
	lost               bool
	asked              int
	prompts, ended     []string
	keys               []string
	// PerWorkspace is what each creation said of sharing; PerWorker is its open-item count (qits-5866).
	PerWorkspace []int
	PerWorker    []int
	// OnlyClaude is a qits-workspaces from before qits-5618: it ignores the harness.
	OnlyClaude bool
	// OnCreate, OnList and OnEnd run before the answer.
	OnCreate, OnList func()
	OnEnd            func(id, reason string)
	// Tokens are what the workers used, by name; TokensErr fails the read, and
	// TokensRead counts it.
	Tokens     map[string]int64
	TokensErr  error
	TokensRead int
	// EndErr fails EndWorker.
	EndErr error
	// Reasons are those of the ends asked for.
	Reasons []string
	// Forced says of each whether it was by force.
	Forced []bool
	// Quota is what Quotas answers; QuotasErr fails it.
	Quota     workspaces.Quotas
	QuotasErr error
}

// Set changes the fake under its lock.
func (w *Workers) Set(off bool, readErr, createErr error, lost bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.off, w.readErr, w.createErr, w.lost = off, readErr, createErr, lost
}

// Asked is how often a worker was asked for, with the prompts, and which were
// asked to end.
func (w *Workers) Asked() (creations int, prompts, ended []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.asked, slices.Clone(w.prompts), slices.Clone(w.ended)
}

// Keys are the request keys of the creations asked for.
func (w *Workers) Keys() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.keys)
}

// Change edits the worker with that name.
func (w *Workers) Change(name string, edit func(x *workspaces.Worker)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.list {
		if w.list[i].Name == name {
			edit(&w.list[i])
		}
	}
}

// Workers lists them.
func (w *Workers) Workers(_ context.Context, ended bool) (workspaces.WorkerList, error) {
	if w.OnList != nil {
		w.OnList()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.readErr != nil {
		return workspaces.WorkerList{}, w.readErr
	}
	out := workspaces.WorkerList{Enabled: !w.off, Workers: []workspaces.Worker{}}
	for _, x := range slices.Backward(w.list) {
		if ended || x.State != workspaces.WorkerEnded {
			out.Workers = append(out.Workers, x)
		}
	}
	return out, nil
}

// CreateWorker makes the next one, or answers that of the key.
func (w *Workers) CreateWorker(_ context.Context, prompt, key string, perWorkspace int, harness string, perWorker int) (workspaces.Worker, error) {
	if w.OnCreate != nil {
		w.OnCreate()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked++
	w.keys = append(w.keys, key)
	w.PerWorkspace = append(w.PerWorkspace, perWorkspace)
	w.PerWorker = append(w.PerWorker, perWorker)
	if id := w.byKey[key]; id != "" {
		return w.list[slices.IndexFunc(w.list, func(x workspaces.Worker) bool { return x.ID == id })], nil
	}
	if w.createErr != nil && !w.lost {
		return workspaces.Worker{}, w.createErr
	}
	if w.OnlyClaude {
		harness = ""
	}
	w.prompts = append(w.prompts, prompt)
	var wsID int64
	if perWorkspace > 1 {
		type wsInfo struct {
			workers  int
			joinable bool
		}
		byWS := map[int64]*wsInfo{}
		var order []int64
		for _, existing := range w.list {
			if existing.State == workspaces.WorkerEnded || existing.WorkspaceID == nil {
				continue
			}
			id := *existing.WorkspaceID
			info := byWS[id]
			if info == nil {
				info = &wsInfo{}
				byWS[id] = info
				order = append(order, id)
			}
			info.workers++
			if existing.State != workspaces.WorkerEnding && existing.StartRefusal == "" {
				info.joinable = true
			}
		}
		for _, id := range order {
			if info := byWS[id]; info.workers < perWorkspace && info.joinable {
				wsID = id
				break
			}
		}
	}
	if wsID == 0 {
		w.nextWS++
		wsID = w.nextWS
	}
	name := fmt.Sprintf("worker-%d", len(w.list)+1)
	x := workspaces.Worker{ID: HolderID(name), Name: name, State: workspaces.WorkerStarted, RunState: "QUEUED", CreatedAt: w.Now(), WorkspaceID: &wsID, Harness: harness}
	w.list = append(w.list, x)
	if w.byKey == nil {
		w.byKey = map[string]string{}
	}
	w.byKey[key] = x.ID
	w.Holders.AddAgent(workspaces.LiveAgent{AgentID: x.ID, Name: name, Kind: workspaces.KindWorker})
	if w.lost {
		return workspaces.Worker{}, w.createErr
	}
	return x, nil
}

// EndWorker makes the worker ENDING; qits-workspaces says ENDED a moment later,
// also after an end by force.
func (w *Workers) EndWorker(_ context.Context, id, reason string, force bool) (workspaces.Worker, error) {
	if w.OnEnd != nil {
		w.OnEnd(id, reason)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.EndErr != nil {
		return workspaces.Worker{}, w.EndErr
	}
	for i := range w.list {
		if x := &w.list[i]; x.ID == id {
			now := w.Now()
			x.State, x.EndingAt = workspaces.WorkerEnding, &now
			w.ended = append(w.ended, x.Name)
			w.Reasons = append(w.Reasons, reason)
			w.Forced = append(w.Forced, force)
			return *x, nil
		}
	}
	return workspaces.Worker{}, &workspaces.WorkerRefused{Status: 404, Message: "Worker not found: " + id}
}

// Quotas is Quota.
func (w *Workers) Quotas(context.Context) (workspaces.Quotas, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Quota, w.QuotasErr
}

// UsedTokens is of Tokens.
func (w *Workers) UsedTokens(_ context.Context, id string) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.TokensRead++
	if w.TokensErr != nil {
		return 0, w.TokensErr
	}
	for _, x := range w.list {
		if x.ID == id {
			return w.Tokens[x.Name], nil
		}
	}
	return 0, fmt.Errorf("no worker %s", id)
}
