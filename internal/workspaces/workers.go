package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// The platform's workers (qits-5421): agents that are bound to no project and
// no item, and work on what is assigned to their id until they are ended.

// The kinds of a LiveAgent that the queue tells apart.
const (
	KindWork     = "WORK"
	KindStanding = "STANDING"
	KindWorker   = "WORKER"
)

// The states of a worker. A STARTED one has never run yet; an ENDING one is
// finishing up, and gets nothing more.
const (
	WorkerStarted = "STARTED"
	WorkerWorking = "WORKING"
	WorkerEnding  = "ENDING"
	WorkerEnded   = "ENDED"
)

// EndedWorkersMost is how many ended workers one list has at most, the newest.
const EndedWorkersMost = 200

// workerTimeout bounds the creation of a worker, for which qits-workspaces
// looks for a node.
const workerTimeout = 30 * time.Second

// forceTimeout bounds an end by force, which may take 40 seconds (qits-5553).
const forceTimeout = 45 * time.Second

// Worker is a worker as qits-workspaces lists it.
type Worker struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"createdAt"`
	// WorkspaceID is the worker's workspace row id; nil while not yet placed on a workspace (qits-6150).
	WorkspaceID *int64 `json:"workspaceId"`
	// Harness is CLAUDE or AGY; "" from a qits-workspaces from before
	// qits-5618, where every worker is CLAUDE.
	Harness string `json:"harness"`
	// HarnessPinned opts the worker out of automatic weekly-quota transitions (qits-6209).
	HarnessPinned bool `json:"harnessPinned"`
	// HeldBecause is why an ENDING one has not ended yet, LeftOver what an end
	// by force left behind, StartRefusal why it does not start.
	HeldBecause  string `json:"heldBecause"`
	LeftOver     string `json:"leftOver"`
	StartRefusal string `json:"startRefusal"`
	// RunState is QUEUED, RUNNING or STOPPED.
	RunState string `json:"runState"`
	// Its signs of life: LastActivityAt is when its harness last reported the
	// begin or the end of a turn. Activity is what the harness does, BUSY also
	// while only background work runs; "" when it is not known.
	WorkingAt      *time.Time `json:"workingAt"`
	EndingAt       *time.Time `json:"endingAt"`
	LastActivityAt *time.Time `json:"lastActivityAt"`
	Activity       string     `json:"activity"`
	Node           string     `json:"node"`
	// MemoryMb, MemoryTargetMb, InitialMemoryMb, OomKills, LastOomMemoryMb and LastOomAt are the worker
	// workspace's memory limit and OOM kill observations (qits-5866); nil when not yet reported or from
	// a qits-workspaces from before qits-5866.
	MemoryMb        *int32     `json:"memoryMb"`
	MemoryTargetMb  *int32     `json:"memoryTargetMb"`
	InitialMemoryMb *int32     `json:"initialMemoryMb"`
	OomKills        *int64     `json:"oomKills"`
	LastOomMemoryMb *int32     `json:"lastOomMemoryMb"`
	LastOomAt       *time.Time `json:"lastOomAt"`
	// MemoryGrantMb and MemoryGrantItem are the worker's highest active memory grant and the item
	// holding it (qits-5869); nil when no grant is active or from a qits-workspaces from before qits-5869.
	MemoryGrantMb   *int32  `json:"memoryGrantMb"`
	MemoryGrantItem *string `json:"memoryGrantItem"`
	// WaitsForQuota is nil for one that is not at a usage limit, and from a qits-workspaces from before qits-5716.
	WaitsForQuota *WaitsForQuota `json:"waitsForQuota"`
}

// Stopped: somebody stopped it, so it does nothing until it is started again.
func (w Worker) Stopped() bool { return w.RunState == "STOPPED" }

// WorkerList are the workers, and whether new ones may be created.
type WorkerList struct {
	Enabled bool     `json:"enabled"`
	Workers []Worker `json:"workers"`
}

// The codes with which qits-workspaces refuses a new worker.
const (
	WorkersOff      = "WORKERS_OFF"
	NoSpace         = "NO_SPACE_AVAILABLE"
	WorkerNotFilled = "WORKER_NOT_FILLED"
)

// WorkerRefused is a worker that qits-workspaces did not create, or not say so.
type WorkerRefused struct {
	Status        int
	Code, Message string
}

func (r *WorkerRefused) Error() string {
	return fmt.Sprintf("qits-workspaces answered %d %s: %s", r.Status, r.Code, r.Message)
}

// ForWant: no node has a place for the worker now, so asking again helps only
// once that has changed.
func (r *WorkerRefused) ForWant() bool { return r.Code == NoSpace || r.Code == WorkerNotFilled }

// Workers are the platform's workers, with the last EndedWorkersMost ended ones
// when ended. A qits-workspaces from before the workers has none.
func (c *Client) Workers(ctx context.Context, ended bool) (WorkerList, error) {
	path := "/workspaces/api/workers"
	if ended {
		path += "?ended=true"
	}
	var out WorkerList
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, path, nil)
	switch {
	case err != nil:
		return out, err
	case status == http.StatusNotFound:
		return out, nil
	case status != http.StatusOK:
		return out, fmt.Errorf("qits-workspaces refused the list of workers with %d: %s", status, clip(body))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("qits-workspaces answered a list of workers that is unreadable: %w", err)
	}
	if out.Workers == nil {
		return out, errors.New("qits-workspaces answered no list of workers: " + clip(body))
	}
	for _, w := range out.Workers {
		if w.ID == "" || w.State == "" {
			return out, errors.New("qits-workspaces listed a worker without an id or a state")
		}
	}
	return out, nil
}

// CreateWorker makes a worker that is told prompt. The same requestKey answers
// the worker it made, also an ended one. It may join a workspace with fewer than
// perWorkspace workers. It runs harness, but the worker that the key made before
// keeps its own. perWorker is how many open items it starts with at full memory (qits-5866).
func (c *Client) CreateWorker(ctx context.Context, prompt, requestKey string, perWorkspace int, harness string, perWorker int) (Worker, error) {
	var out Worker
	ask := map[string]any{"prompt": prompt, "requestKey": requestKey, "workersPerWorkspace": perWorkspace}
	if harness != "CLAUDE" { // the default, also of a qits-workspaces that knows no other
		ask["harness"] = harness
	}
	if perWorker > 0 {
		ask["perWorker"] = perWorker
	}
	raw, err := json.Marshal(ask)
	if err != nil {
		return out, err
	}
	status, body, err := c.do(ctx, workerTimeout, http.MethodPost, "/workspaces/api/workers", raw)
	if err != nil {
		return out, err
	}
	if status != http.StatusOK {
		return out, refusedWorker(status, body)
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" || out.State == "" {
		return out, fmt.Errorf("qits-workspaces answered a new worker that is unreadable: %s", clip(body))
	}
	return out, nil
}

// EndWorker asks the worker to finish: it pushes, writes on its items where they
// stand, and is discarded then. With force it is discarded at once, for which
// its workspace is asked first what it leaves.
func (c *Client) EndWorker(ctx context.Context, id, reason string, force bool) (Worker, error) {
	var out Worker
	raw, err := json.Marshal(map[string]any{"reason": reason, "force": force})
	if err != nil {
		return out, err
	}
	timeout := agentTimeout
	if force {
		timeout = forceTimeout
	}
	status, body, err := c.do(ctx, timeout, http.MethodPost, "/workspaces/api/workers/"+url.PathEscape(id)+"/end", raw)
	if err != nil {
		return out, err
	}
	if status != http.StatusOK {
		return out, refusedWorker(status, body)
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" || out.State == "" {
		return out, fmt.Errorf("qits-workspaces answered the end of a worker that is unreadable: %s", clip(body))
	}
	return out, nil
}

func refusedWorker(status int, body []byte) error {
	var e struct{ Code, Message string }
	if json.Unmarshal(body, &e) != nil || e.Message == "" {
		e.Message = clip(body)
	}
	return &WorkerRefused{Status: status, Code: e.Code, Message: e.Message}
}

// UsedTokens is the sum of all tokens that the agent used so far (qits-5566).
func (c *Client) UsedTokens(ctx context.Context, id string) (int64, error) {
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/agents/"+url.PathEscape(id)+"/usage", nil)
	switch {
	case err != nil:
		return 0, err
	case status != http.StatusOK:
		return 0, fmt.Errorf("qits-workspaces refused the usage of an agent with %d: %s", status, clip(body))
	}
	var answer struct {
		Models *[]struct {
			Input         int64 `json:"inputTokens"`
			Output        int64 `json:"outputTokens"`
			CacheCreation int64 `json:"cacheCreationTokens"`
			CacheRead     int64 `json:"cacheReadTokens"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return 0, fmt.Errorf("qits-workspaces answered a usage that is unreadable: %w", err)
	}
	if answer.Models == nil {
		return 0, errors.New("qits-workspaces answered no usage: " + clip(body))
	}
	sum := int64(0)
	for _, m := range *answer.Models {
		sum += m.Input + m.Output + m.CacheCreation + m.CacheRead
	}
	return sum, nil
}
