package workspaces_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestTheWorkers(t *testing.T) {
	var reply func(http.ResponseWriter, *http.Request)
	f := &fake{}
	last := func() (path, body string) { path, body, _ = strings.Cut(f.seen[len(f.seen)-1], " "); return path, body }
	all := func(w http.ResponseWriter, r *http.Request) { reply(w, r) }
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/workers": all, "POST /workspaces/api/workers": all, "POST /workspaces/api/workers/{id}/end": all})
	ctx := context.Background()

	reply = answer(200, `{"enabled":true,"workers":[{"id":"a","name":"worker-1","state":"ENDED","workspaceId":42,"harnessPinned":true,"leftOver":"x","startRefusal":null,"runState":"STOPPED","memoryMb":8192,"memoryTargetMb":6144,"initialMemoryMb":10240,"oomKills":2,"lastOomMemoryMb":4096,"lastOomAt":"2026-01-01T00:00:00Z","memoryGrantMb":8192,"memoryGrantItem":"qits-5869"},{"id":"b","name":"worker-2","state":"WORKING","harnessPinned":false}]}`)
	got, err := c.Workers(ctx, true)
	asked, _ := last()
	if err != nil || !got.Enabled || len(got.Workers) != 2 || got.Workers[0].LeftOver != "x" || !got.Workers[0].Stopped() || asked != "/workspaces/api/workers?ended=true" ||
		got.Workers[0].WorkspaceID == nil || *got.Workers[0].WorkspaceID != 42 ||
		!got.Workers[0].HarnessPinned || got.Workers[1].HarnessPinned ||
		got.Workers[0].MemoryMb == nil || *got.Workers[0].MemoryMb != 8192 ||
		got.Workers[0].MemoryTargetMb == nil || *got.Workers[0].MemoryTargetMb != 6144 ||
		got.Workers[0].InitialMemoryMb == nil || *got.Workers[0].InitialMemoryMb != 10240 ||
		got.Workers[0].OomKills == nil || *got.Workers[0].OomKills != 2 ||
		got.Workers[0].LastOomMemoryMb == nil || *got.Workers[0].LastOomMemoryMb != 4096 ||
		got.Workers[0].LastOomAt == nil ||
		got.Workers[0].MemoryGrantMb == nil || *got.Workers[0].MemoryGrantMb != 8192 ||
		got.Workers[0].MemoryGrantItem == nil || *got.Workers[0].MemoryGrantItem != "qits-5869" {
		t.Fatal(got, err, asked)
	}
	// A list that cannot be read is an error and never an empty one.
	for _, r := range []func(http.ResponseWriter, *http.Request){answer(200, `{}`), answer(200, `nope`), answer(200, `{"workers":[{"id":"a"}]}`), answer(500, `down`)} {
		reply = r
		if _, err := c.Workers(ctx, false); err == nil {
			t.Fatal("no error")
		}
	}
	reply = answer(404, `404 page not found`) // from before the workers
	if got, err := c.Workers(ctx, false); err != nil || got.Enabled || len(got.Workers) != 0 {
		t.Fatal(got, err)
	}

	reply = answer(200, `{"id":"b","name":"worker-2","state":"STARTED"}`)
	made, err := c.CreateWorker(ctx, "Work.", "key", 2, "AGY", 15)
	_, sent := last()
	var body map[string]any
	_ = json.Unmarshal([]byte(sent), &body)
	if err != nil || made.Name != "worker-2" || body["prompt"] != "Work." || body["requestKey"] != "key" || body["workersPerWorkspace"] != 2.0 || body["harness"] != "AGY" || body["perWorker"] != 15.0 {
		t.Fatal(made, err, sent)
	}
	for code, want := range map[string]bool{workspaces.NoSpace: true, workspaces.WorkerNotFilled: true, workspaces.WorkersOff: false} {
		reply = answer(409, `{"message":"m","code":"`+code+`"}`)
		_, err := c.CreateWorker(ctx, "Work.", "key", 2, "AGY", 15)
		var refused *workspaces.WorkerRefused
		if !errors.As(err, &refused) || refused.ForWant() != want || refused.Message != "m" {
			t.Fatal(code, err)
		}
	}
	reply = answer(200, `{}`)
	if _, err := c.CreateWorker(ctx, "Work.", "key", 2, "AGY", 15); err == nil {
		t.Fatal("a worker without an id")
	}

	for _, force := range []bool{false, true} {
		reply = answer(200, `{"id":"b","name":"worker-2","state":"ENDING","heldBecause":"It is at work."}`)
		w, err := c.EndWorker(ctx, "b", "Done.", force)
		if asked, sent = last(); err != nil || w.HeldBecause != "It is at work." || asked != "/workspaces/api/workers/b/end" ||
			!strings.Contains(sent, fmt.Sprintf(`"force":%v`, force)) {
			t.Fatal(w, err, asked, sent)
		}
	}
	reply = answer(404, `{"message":"No such worker"}`)
	if _, err := c.EndWorker(ctx, "b", "Done.", false); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatal(err)
	}
}

func TestTheUsedTokens(t *testing.T) {
	var reply func(http.ResponseWriter, *http.Request)
	f := &fake{}
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents/{id}/usage": func(w http.ResponseWriter, r *http.Request) { reply(w, r) }})
	reply = answer(200, `{"countedSince":null,"models":[{"model":null,"messages":9,"inputTokens":1,"outputTokens":2,"cacheCreationTokens":3,"cacheReadTokens":4},{"model":"m","messages":9,"inputTokens":10,"outputTokens":20,"cacheCreationTokens":30,"cacheReadTokens":40}]}`)
	if got, err := c.UsedTokens(t.Context(), "a"); err != nil || got != 110 || !strings.HasPrefix(f.seen[0], "/workspaces/api/agents/a/usage") {
		t.Fatal(got, err, f.seen)
	}
	reply = answer(200, `{"countedSince":null,"models":[]}`) // none yet
	if got, err := c.UsedTokens(t.Context(), "a"); err != nil || got != 0 {
		t.Fatal(got, err)
	}
	for _, r := range []func(http.ResponseWriter, *http.Request){answer(200, `{}`), answer(200, `nope`), answer(403, `no`), answer(404, `404 page not found`)} {
		reply = r
		if _, err := c.UsedTokens(t.Context(), "a"); err == nil {
			t.Fatal("no error")
		}
	}
}

type within func(time.Duration)

func (w within) RoundTrip(r *http.Request) (*http.Response, error) {
	at, _ := r.Context().Deadline()
	w(time.Until(at))
	return nil, errors.New("not sent")
}

// An end by force takes qits-workspaces up to 40 seconds (qits-5553).
func TestAnEndByForceIsWaitedFor(t *testing.T) {
	var got time.Duration
	c := workspaces.New("http://workspaces.test", nil, nil)
	if c.HTTP.Timeout < 45*time.Second {
		t.Error(c.HTTP.Timeout)
	}
	c.HTTP.Transport = within(func(d time.Duration) { got = d })
	_, _ = c.EndWorker(t.Context(), "a", "", true)
	if got < 44*time.Second || got > 45*time.Second {
		t.Error(got)
	}
}
