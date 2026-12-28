package workspaces_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

type token struct{}

func (token) Token(context.Context) (string, error) { return "t0k", nil }

// fake is a qits-workspaces whose routes answer as given; it records each
// request's path, query and body.
type fake struct {
	mu   sync.Mutex
	seen []string
}

func (f *fake) client(t *testing.T, routes map[string]func(http.ResponseWriter, *http.Request)) *workspaces.Client {
	t.Helper()
	mux := http.NewServeMux()
	for p, h := range routes {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer t0k" {
				w.WriteHeader(401)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.seen = append(f.seen, r.URL.RequestURI()+" "+string(raw))
			f.mu.Unlock()
			h(w, r)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return workspaces.New(srv.URL+"/", token{}, nil)
}

// byID are items without a qualified id.
func byID(ids ...string) []workspaces.Item {
	var out []workspaces.Item
	for _, id := range ids {
		out = append(out, workspaces.Item{ID: id})
	}
	return out
}

func answer(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestAgentsFor(t *testing.T) {
	f := &fake{}
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": func(w http.ResponseWriter, r *http.Request) {
			ids := r.URL.Query()["workId"]
			switch ids[0] {
			case "bad":
				answer(500, "no")(w, r)
				return
			case "junk":
				answer(200, "nope")(w, r)
				return
			}
			var entries []map[string]any
			for _, id := range ids {
				entries = append(entries, map[string]any{"agent": map[string]any{
					"agentId": "a-" + id, "repositoryName": "x-x", "entityId": "x-1",
					"wrapperBranch": "ticket/x-1", "state": "ACTIVE", "workspaceRowId": 7}})
			}
			entries = append(entries,
				map[string]any{"agent": map[string]any{"agentId": "", "repositoryName": "r"}},
				map[string]any{"other": 1})
			raw, _ := json.Marshal(map[string]any{"entries": entries})
			_, _ = w.Write(raw)
		},
	})
	ctx := context.Background()
	if got := c.AgentsFor(ctx, nil); len(got) != 0 {
		t.Fatalf("none asked: %v", got)
	}
	got := c.AgentsFor(ctx, byID("w1", "w1", " ", "w2"))
	if len(got) != 2 || got[0].AgentID != "a-w1" || got[0].Item != "x-1" || got[0].Repository.Name != "x-x" || *got[0].WorkspaceRowID != 7 ||
		*got[0].State != "ACTIVE" || *got[0].EntityID != "x-1" || *got[0].WrapperBranch != "ticket/x-1" {
		t.Fatalf("agents: %+v", got)
	}
	// 120 ids are three calls of at most 50.
	f.seen = nil
	var many []workspaces.Item
	for i := range 120 {
		many = append(many, workspaces.Item{ID: fmt.Sprintf("m%d", i)})
	}
	if got := c.AgentsFor(ctx, many); len(got) != 120 || len(f.seen) != 3 {
		t.Fatalf("chunks: %d agents, %d calls", len(got), len(f.seen))
	}
	// A chunk that fails adds nothing; the others still count.
	if got := c.AgentsFor(ctx, byID("bad")); len(got) != 0 {
		t.Fatalf("refused: %v", got)
	}
	if got := c.AgentsFor(ctx, byID("junk")); len(got) != 0 {
		t.Fatalf("junk: %v", got)
	}
}

func TestWorkOf(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents/a1":   answer(200, `{"agentId":"a1","workId":"w1","entityId":"x-1"}`),
		"GET /workspaces/api/agents/a2":   answer(200, `{"agentId":"a2","workId":"","entityId":null}`),
		"GET /workspaces/api/agents/a5":   answer(200, `{"agentId":"a5","workId":"w5","entityId":null}`),
		"GET /workspaces/api/agents/a3":   answer(200, `nope`),
		"GET /workspaces/api/agents/a4":   answer(503, `down`),
		"GET /workspaces/api/agents/gone": answer(404, ``),
		"GET /workspaces/api/agents/fox":  answer(200, `{"agentId":"fox","kind":"ADHOC","workId":"","entityId":null}`),
		"GET /workspaces/api/agents/w1":   answer(200, `{"agentId":"w1","kind":"WORKER","workId":null,"entityId":null}`),
		"GET /workspaces/api/agents/work": answer(200, `{"agentId":"work","kind":"WORK","workId":null,"entityId":null}`),
	})
	ctx := context.Background()
	for id, want := range map[string]string{"a1": "x-1", "a5": "", "a2": "", "a3": "", "a4": "", "gone": "", "": "", "fox": "", "w1": "", "work": ""} {
		log := logged(c)
		if got := c.WorkOf(ctx, id); got != want {
			t.Fatalf("%s: %q", id, got)
		}
		if warned := strings.Contains(log.String(), "could not find"); warned != (id == "a2" || id == "a5" || id == "a3" || id == "a4" || id == "work") {
			t.Errorf("%s: %s", id, log)
		}
	}
}

func TestAdhocAgent(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents/fox":      answer(200, `{"agentId":"fox","state":"ACTIVE","kind":"ADHOC","name":"red-fox","projectId":"p","projectSlug":"alpha"}`),
		"GET /workspaces/api/agents/removed":  answer(200, `{"agentId":"removed","state":"REMOVED","kind":"ADHOC","name":"red-fox","projectId":"p","projectSlug":"alpha"}`),
		"GET /workspaces/api/agents/work":     answer(200, `{"agentId":"work","state":"ACTIVE","kind":"WORK","projectId":"p","projectSlug":"alpha"}`),
		"GET /workspaces/api/agents/old":      answer(200, `{"agentId":"old","state":"ACTIVE"}`),
		"GET /workspaces/api/agents/gone":     answer(404, ``),
		"GET /workspaces/api/agents/nameless": answer(200, `{"agentId":"nameless","state":"ACTIVE","kind":"ADHOC","projectId":"p","projectSlug":"alpha"}`),
		"GET /workspaces/api/agents/homeless": answer(200, `{"agentId":"homeless","state":"ACTIVE","kind":"ADHOC","name":"red-fox","projectId":"p"}`),
		"GET /workspaces/api/agents/other":    answer(200, `{"agentId":"fox","state":"ACTIVE","kind":"ADHOC","name":"red-fox","projectId":"p","projectSlug":"alpha"}`),
		"GET /workspaces/api/agents/junk":     answer(200, `nope`),
		"GET /workspaces/api/agents/down":     answer(503, `down`),
	})
	ctx := context.Background()
	if got, err := c.AdhocAgent(ctx, "fox"); err != nil || got == nil || *got != (workspaces.AdhocAgent{Name: "red-fox", ProjectSlug: "alpha"}) {
		t.Fatalf("fox: %+v %v", got, err)
	}
	for _, id := range []string{"removed", "work", "old", "gone"} {
		if got, err := c.AdhocAgent(ctx, id); err != nil || got != nil {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
	for _, id := range []string{"nameless", "homeless", "other", "junk", "down"} {
		if got, err := c.AdhocAgent(ctx, id); err == nil || got != nil {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
}

func TestDeliver(t *testing.T) {
	f := &fake{}
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /workspaces/api/agent-dispatches/delivery": func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			last := f.seen[len(f.seen)-1]
			f.mu.Unlock()
			switch {
			case strings.Contains(last, `"w-ok"`):
				answer(200, `{"agentId":"a","delivered":true}`)(w, r)
			case strings.Contains(last, `"w-none"`):
				answer(200, `{"detail":"no agent"}`)(w, r)
			case strings.Contains(last, `"w-idle"`):
				answer(200, `{"agentId":"a"}`)(w, r)
			case strings.Contains(last, `"w-junk"`):
				answer(200, `nope`)(w, r)
			default:
				answer(500, `broken`)(w, r)
			}
		},
	})
	for _, id := range []string{"w-ok", "w-none", "w-idle", "w-junk", "w-err"} {
		c.Deliver(context.Background(), workspaces.Item{ID: id}, "(dev just commented on x-1)")
	}
	if len(f.seen) != 5 || !strings.HasSuffix(f.seen[0], `{"workId":"w-ok","text":"(dev just commented on x-1)","compactFirst":false}`) {
		t.Fatalf("sent: %v", f.seen)
	}
}

func TestEntityChanged(t *testing.T) {
	f := &fake{}
	status := 200
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /workspaces/api/agent-dispatches/entity": func(w http.ResponseWriter, r *http.Request) { answer(status, `{}`)(w, r) },
	})
	explicit, waiting, by := "EXPLICIT", "AGENT_WAITING", "dev"
	ctx := context.Background()
	c.EntityChanged(ctx, workspaces.Signal{WorkID: "w", Title: "T", Status: "IMPLEMENTING", Blocked: true, BlockSource: &explicit, BlockedBy: &by})
	c.EntityChanged(ctx, workspaces.Signal{WorkID: "w", Title: "T", Status: "IMPLEMENTING", Blocked: true, BlockSource: &waiting, BlockedBy: &by})
	status = 500
	c.EntityChanged(ctx, workspaces.Signal{WorkID: "w", QualifiedID: "x-1", Title: "T", Status: "IMPLEMENTING"})
	want := []string{
		`{"blockSource":"EXPLICIT","blocked":true,"blockedBy":"dev","status":"IMPLEMENTING","title":"T","workId":"w"}`,
		`{"blockSource":"AGENT_WAITING","blocked":true,"status":"IMPLEMENTING","title":"T","workId":"w"}`,
		`{"blocked":false,"status":"IMPLEMENTING","title":"T","workId":"x-1"}`,
	}
	for i, w := range want {
		if !strings.HasSuffix(f.seen[i], w) {
			t.Fatalf("%d: %s", i, f.seen[i])
		}
	}
}

// A qits-workspaces that is not there costs nothing but log lines.
func TestUnreachable(t *testing.T) {
	c := workspaces.New("http://127.0.0.1:1", token{}, slog.New(slog.DiscardHandler))
	ctx := context.Background()
	if len(c.AgentsFor(ctx, byID("w"))) != 0 || c.WorkOf(ctx, "a") != "" {
		t.Fatal("answered from nowhere")
	}
	c.Deliver(ctx, workspaces.Item{ID: "w"}, "x")
	c.EntityChanged(ctx, workspaces.Signal{WorkID: "w"})
	bad := &workspaces.Client{BaseURL: "http://bad host", HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
	if bad.WorkOf(ctx, "a") != "" {
		t.Fatal("a bad address answered")
	}
}

// ReadAgents tells a lookup that failed from an item without agents.
func TestReadAgents(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("workId") {
			case "bad":
				answer(404, "<html>")(w, r)
			case "refused":
				answer(400, `{"message":"too many"}`)(w, r)
			case "down":
				answer(503, `{"message":"later"}`)(w, r)
			case "empty":
				answer(200, `{}`)(w, r)
			case "null":
				answer(200, `{"entries":null}`)(w, r)
			case "junk":
				answer(200, "nope")(w, r)
			case "none":
				answer(200, `{"entries":[]}`)(w, r)
			default:
				answer(200, `{"entries":[{"agent":{"agentId":"a","repositoryId":"r"}}]}`)(w, r)
			}
		},
	})
	for id, want := range map[string]int{"bad": -1, "refused": -1, "down": -1, "junk": -1, "empty": -1, "null": -1, "none": 0, "w": 1} {
		if got, err := c.ReadAgents(context.Background(), byID(id)); (err != nil) != (want < 0) || len(got) != max(want, 0) {
			t.Errorf("%s: %v %v", id, got, err)
		}
	}
}

// Only an agent known to work, or to have a message to hear, is unfinished: a
// ticket waits for it, and must not wait for one that is gone (qits-4802).
func TestUnfinished(t *testing.T) {
	for name, tc := range map[string]struct {
		agent string
		want  bool
	}{
		"busy":                           {`"state":"ACTIVE","runState":"RUNNING","activity":"BUSY","phase":"READY","slot":"HELD"`, true},
		"busy and obsolete":              {`"state":"OBSOLETE","runState":"RUNNING","activity":"BUSY","phase":"READY","slot":"HELD"`, true},
		"a message not heard":            {`"state":"ACTIVE","runState":"RUNNING","activity":"IDLE","waitingOn":"the platform's message of 18:37, not heard yet","phase":"READY","slot":"HELD"`, true},
		"a message not said, and a wait": {`"state":"ACTIVE","runState":"RUNNING","activity":"WAITING","waitingOn":"x-rr-1; the platform's message, not said yet"`, true},
		"queued with its turn":           {`"state":"ACTIVE","runState":"QUEUED","phase":"QUEUED","slot":"QUEUED"`, true},
		"its workspace starts":           {`"state":"ACTIVE","runState":"RUNNING","phase":"PROVISIONING","slot":"HELD"`, true},
		"idle":                           {`"state":"ACTIVE","runState":"RUNNING","activity":"IDLE","phase":"READY","slot":"HELD"`, false},
		"idle for a minute":              {`"state":"ACTIVE","runState":"RUNNING","activity":"WAITING","phase":"READY","slot":"HELD"`, false},
		"idle in a wait":                 {`"state":"ACTIVE","runState":"RUNNING","activity":"IDLE","waitingOn":"x-rr-1 is live","phase":"READY","slot":"HELD"`, false},
		"its state unknown":              {`"state":"OBSOLETE","runState":"RUNNING","activity":null,"phase":"READY","slot":"HELD"`, false},
		"its workspace stopped":          {`"state":"OBSOLETE","runState":"RUNNING","activity":null,"phase":null,"slot":"NONE"`, false},
		"its workspace failed":           {`"state":"OBSOLETE","runState":"RUNNING","activity":null,"phase":"PROVISIONING","slot":"NONE"`, false},
		"its start refused":              {`"state":"ACTIVE","runState":"RUNNING","phase":"STARTING","slot":"HELD","startRefusal":"no"`, false},
		"stopped":                        {`"state":"ACTIVE","runState":"STOPPED","activity":"BUSY","slot":"HELD"`, false},
		"removed":                        {`"state":"REMOVED","runState":"RUNNING","slot":"NONE"`, false},
		"nothing said":                   {`"harness":"CLAUDE"`, false},
	} {
		c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
			"GET /workspaces/api/agent-dispatches/references": answer(200, `{"entries":[{"agent":{"agentId":"a","repositoryId":"r","workId":"w",`+tc.agent+`}}]}`),
		})
		got, err := c.ReadAgents(context.Background(), byID("w"))
		if err != nil || len(got) != 1 || (got[0].Unfinished() != "") != tc.want {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}
