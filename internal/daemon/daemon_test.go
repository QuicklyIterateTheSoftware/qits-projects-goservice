package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

const project = "p1"

// env is the host served behind the service's route tables.
type env struct {
	host *daemon.Host
	idp  *testkit.Idp
	url  string
	mux  http.Handler
	logs *bytes.Buffer
	mu   *sync.Mutex
	// bound is the subject the desk of project holds.
	bound string
}

func start(t *testing.T) *env {
	t.Helper()
	e := &env{idp: testkit.NewIdp(t), logs: &bytes.Buffer{}, mu: &sync.Mutex{}, bound: "tok-desk"}
	log := slog.New(slog.NewTextHandler(syncWriter{e}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.host = daemon.New("daemon-token", 13338, func(_ context.Context, id string) string {
		if id == project {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.bound
		}
		return ""
	}, log)
	e.host.Timeout = 2 * time.Second
	e.host.Tunnels.NonceTTL = time.Second
	mux := http.NewServeMux()
	e.host.Register(mux, e.idp.Validator())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e.url, e.mux = srv.URL, mux
	return e
}

type syncWriter struct{ e *env }

func (w syncWriter) Write(b []byte) (int, error) {
	w.e.mu.Lock()
	defer w.e.mu.Unlock()
	return w.e.logs.Write(b)
}

func (e *env) system(t *testing.T) string { return e.idp.Mint(t, "qits:system") }

func (e *env) daemon(t *testing.T, bearer string, capability int, api http.Handler) *daemontest.Daemon {
	return &daemontest.Daemon{Base: e.url, ProjectID: project, Bearer: bearer, Capability: capability, API: api}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, s)
}
func (r *recorder) Hello(id string)                 { r.add("hello " + id) }
func (r *recorder) Frame(id string, f daemon.Frame) { r.add("frame " + id + " " + f.Type) }
func (r *recorder) Gone(id string)                  { r.add("gone " + id) }
func (r *recorder) has(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e == s {
			return true
		}
	}
	return false
}

func TestAHelloRegistersAndIsAcknowledged(t *testing.T) {
	e := start(t)
	rec := &recorder{}
	e.host.Registry.Listen(rec)
	d := e.daemon(t, e.system(t), 4, nil)
	if d.Connect(t) != 101 {
		t.Fatal("refused")
	}
	if f := d.Next(t); f["type"] != "ack" {
		t.Fatal(f)
	}
	eventually(t, "hello heard", func() bool { return rec.has("hello p1") })
	info, ok := e.host.Registry.Lookup(project)
	if !ok || info.RepoName != "p-p" || info.DaemonVersion != "00000001" || info.CapabilityVersion != 4 || info.ConnectedAt.IsZero() {
		t.Fatal(info)
	}
	if !e.host.Registry.Accepts(project, daemon.NamedAgentsCapability) || e.host.Registry.Accepts("other", 1) {
		t.Fatal("accepts")
	}
	if got := e.host.Registry.Accepting(daemon.SessionsCapability); len(got) != 1 || got[0] != project {
		t.Fatal(got)
	}
	if got := e.host.Registry.Accepting(5); len(got) != 0 {
		t.Fatal(got)
	}
	if _, ok := e.host.Registry.LastActivity(project); !ok {
		t.Fatal("no activity")
	}
	d.Close()
	eventually(t, "gone", func() bool { return rec.has("gone p1") })
	if _, ok := e.host.Registry.Lookup(project); ok {
		t.Fatal("still registered")
	}
}

func TestFramesUpdateTheRegistry(t *testing.T) {
	e := start(t)
	rec := &recorder{}
	e.host.Registry.Listen(rec)
	d := e.daemon(t, e.system(t), 3, nil)
	d.Connect(t)
	d.Next(t)
	reg := e.host.Registry
	d.Send(t, map[string]any{"type": "provisionFailed", "projectId": project})
	eventually(t, "failure", func() bool {
		return reg.ProvisionFailure(project) == "The daemon reported a failed provision with no reason."
	})
	d.Send(t, map[string]any{"type": "provisionFailed", "message": "no clone"})
	eventually(t, "failure", func() bool { return reg.ProvisionFailure(project) == "no clone" })
	d.Send(t, map[string]any{"type": "provisioned", "head": "abc"})
	eventually(t, "cleared", func() bool { return reg.ProvisionFailure(project) == "" })
	at := time.Now().UnixMilli()
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "commandId": "c1", "state": "BUSY", "at": at})
	d.Send(t, map[string]any{"type": "agentActivity", "commandId": "c2", "state": "IDLE"})
	d.Send(t, map[string]any{"type": "agentActivity", "state": "IDLE"})
	d.Send(t, map[string]any{"type": "clientLog", "level": "INFO", "message": "hi"})
	d.SendRaw(t, false, `not json`)
	d.SendRaw(t, false, `{"no":"type"}`)
	d.SendRaw(t, true, `{"type":"heartbeat"}`)
	d.Send(t, map[string]any{"type": "heartbeat"})
	eventually(t, "heartbeat", func() bool { return rec.has("frame p1 heartbeat") })
	if reg.SessionActivity(project, "s1", "") != "BUSY" || reg.SessionActivity(project, "", "c2") != "IDLE" ||
		reg.SessionActivity(project, "x", "c1") != "" || reg.SessionActivity("other", "s1", "") != "" {
		t.Fatal("activity")
	}
	// The rollup is the busiest live session; the use stamp is the last
	// frame that showed somebody at the desk.
	if reg.Activity(project) != "BUSY" || reg.Activity("other") != "" {
		t.Fatal("rollup", reg.Activity(project))
	}
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "SOMETHING-NEW"})
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s3", "state": "WAITING"})
	eventually(t, "waiting", func() bool { return reg.Activity(project) == "WAITING" })
	if used, ok := reg.LastUse(project); !ok || used.IsZero() {
		t.Fatal("no use stamp")
	}
	if _, ok := reg.LastUse("other"); ok {
		t.Fatal("use of a project with no frames")
	}
	reg.Forget(project)
	if reg.SessionActivity(project, "s1", "") != "" || reg.Activity(project) != "" {
		t.Fatal("not forgotten")
	}
	if _, ok := reg.LastUse(project); ok {
		t.Fatal("use not forgotten")
	}
	if err := reg.Send(context.Background(), "other", daemon.Ack{Type: "ack"}); !errors.Is(err, daemon.ErrNotConnected) {
		t.Fatal(err)
	}
	if err := reg.Send(context.Background(), project, func() {}); err == nil {
		t.Fatal("a frame that is no JSON")
	}
}

func TestOldActivityAgesOut(t *testing.T) {
	e := start(t)
	d := e.daemon(t, e.system(t), 3, nil)
	d.Connect(t)
	d.Next(t)
	old := time.Now().Add(-daemon.EndedActivityTTL - time.Minute).UnixMilli()
	stale := time.Now().Add(-daemon.StaleActivityTTL - time.Minute).UnixMilli()
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "ended", "state": "ENDED", "at": old})
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "stale", "state": "BUSY", "at": stale})
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "young", "state": "ENDED", "at": time.Now().UnixMilli()})
	eventually(t, "young", func() bool { return e.host.Registry.SessionActivity(project, "young", "") == "ENDED" })
	if e.host.Registry.SessionActivity(project, "ended", "") != "" || e.host.Registry.SessionActivity(project, "stale", "") != "" {
		t.Fatal("old activity counts")
	}
}

func TestEvidencesUse(t *testing.T) {
	for typ, want := range map[string]bool{"agentActivity": true, "commandChunk": true, "commandExit": true,
		"projectChanged": true, "heartbeat": false, "hello": false} {
		if daemon.EvidencesUse(daemon.Frame{Type: typ}) != want {
			t.Fatal(typ)
		}
	}
}

func TestTheControlSocketsAccess(t *testing.T) {
	e := start(t)
	for _, c := range []struct {
		name, bearer string
		want         int
	}{
		{"no bearer", "", 401},
		{"a person", e.idp.Person(t, "qits:admin"), 403},
		{"an agent of another project", e.idp.MintClaims(t, map[string]any{"project": "p2"}, "qits:agent"), 403},
		{"an agent without a project", e.idp.Mint(t, "qits:agent"), 403},
		// Java refuses these two too since qits-3454 (AgentControlSocketAccess).
		{"an agent of the project", e.idp.MintClaims(t, map[string]any{"project": project}, "qits:agent"), 403},
		{"an agent of every project", e.idp.MintClaims(t, map[string]any{"project": "*"}, "qits:agent"), 403},
		{"the desk's token as an agent", e.idp.MintClaims(t, map[string]any{"sub": "tok-desk", "project": project}, "qits:agent"), 101},
		{"a system agent of another project", e.idp.MintClaims(t, map[string]any{"project": "p2"}, "qits:agent", "qits:system"), 101},
		{"another token subject", e.idp.MintClaims(t, map[string]any{"sub": "tok-other"}, "qits:system"), 403},
		{"the desk's token", e.idp.MintClaims(t, map[string]any{"sub": "tok-desk"}, "qits:system"), 101},
	} {
		d := e.daemon(t, c.bearer, 1, nil)
		got := d.Connect(t)
		if got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
		d.Shutdown()
		if got == 101 {
			// The next case connects to the same project: wait until this
			// connection is gone, or it is refused as a second one.
			eventually(t, "released", func() bool { _, ok := e.host.Registry.Lookup(project); return !ok })
		}
	}
	// The desk token of p1 opens no other project's socket.
	other := &daemontest.Daemon{Base: e.url, ProjectID: "p2", Bearer: e.idp.MintClaims(t, map[string]any{"sub": "tok-desk"}, "qits:agent")}
	if got := other.Connect(t); got != 403 {
		t.Fatal("another project", got)
	}
	// The tunnel's prefix without a nonce is no project.
	d := &daemontest.Daemon{Base: e.url, ProjectID: "stream", Bearer: e.system(t)}
	if got := d.Connect(t); got != 404 {
		t.Fatal(got)
	}
}

func TestABearerThatExpiresClosesTheSocket(t *testing.T) {
	e := start(t)
	bearer := e.idp.MintClaims(t, map[string]any{"exp": time.Now().Add(1500 * time.Millisecond).Unix()}, "qits:system")
	d := e.daemon(t, bearer, 1, nil)
	d.Connect(t)
	d.Next(t)
	eventually(t, "closed", func() bool { _, ok := e.host.Registry.Lookup(project); return !ok })
}

func TestTheClientCallsThroughTheTunnel(t *testing.T) {
	e := start(t)
	api := &daemontest.Routes{}
	api.Set("GET front-desk/last-answer", 200, `{"state":"IDLE"}`)
	api.Set("POST front-desk/prompt", 409, `{"reason":"busy"}`)
	d := e.daemon(t, e.system(t), 1, api)
	d.Connect(t)
	d.Next(t)
	ctx := context.Background()
	a, err := e.host.Get(ctx, project, "front-desk/last-answer")
	if err != nil || a.Status != 200 || string(a.Body) != `{"state":"IDLE"}` {
		t.Fatal(a, err)
	}
	a, err = e.host.Post(ctx, project, "front-desk/prompt", []byte(`{"text":"hi"}`))
	if err != nil || a.Status != 409 {
		t.Fatal(a, err)
	}
	took := api.Requests()
	if len(took) != 2 || took[1].Path != "/projects/container/p1/front-desk/prompt" || took[1].Auth != "Bearer daemon-token" ||
		took[1].Host != "localhost:13338" || took[1].Body != `{"text":"hi"}` {
		t.Fatal(took)
	}
	_, err = e.host.Get(ctx, "other", "x")
	var u *daemon.Unreachable
	if !errors.As(err, &u) || !u.NoTunnel || !errors.Is(err, daemon.ErrNoTunnel) || u.Error() != "no tunnel to the desk daemon" {
		t.Fatal(err)
	}
	if _, err := e.host.Get(ctx, project, "bad\x7f"); !errors.As(err, &u) || u.NoTunnel {
		t.Fatal(err)
	}
}

// An answer of exactly the limit is read whole; one byte more is an error that
// names the limit, never a cut answer (qits-4372).
func TestAnAnswerOverTheLimitIsAnError(t *testing.T) {
	const limit = 4 << 20
	e := start(t)
	e.host.Timeout = 20 * time.Second
	api := &daemontest.Routes{}
	at := `"` + strings.Repeat("x", limit-2) + `"`
	api.Set("GET at", 200, at)
	api.Set("GET over", 200, at+"\n")
	d := e.daemon(t, e.system(t), 1, api)
	d.Connect(t)
	d.Next(t)
	ctx := context.Background()
	if a, err := e.host.Get(ctx, project, "at"); err != nil || a.Status != 200 || string(a.Body) != at {
		t.Fatal("at the limit", a.Status, len(a.Body), err)
	}
	a, err := e.host.Get(ctx, project, "over")
	var cut *daemon.Unread
	var big *daemon.TooLarge
	if !errors.As(err, &cut) || cut.Status != 200 || a.Body != nil || !errors.As(err, &big) ||
		big.Error() != "the desk daemon's answer to GET over is over the limit of 4194304 bytes" {
		t.Fatal("over the limit", a.Status, len(a.Body), err)
	}
	e.mu.Lock()
	logs := e.logs.String()
	e.mu.Unlock()
	if !strings.Contains(logs, "over the limit of 4194304 bytes") {
		t.Fatal("not logged")
	}
	if a, err := e.host.Get(ctx, project, "at"); err != nil || len(a.Body) != limit {
		t.Fatal("the call after it", a.Status, len(a.Body), err)
	}
}

func TestADaemonTooOldForATunnelIsUnreachable(t *testing.T) {
	e := start(t)
	d := e.daemon(t, e.system(t), 0, nil)
	d.Connect(t)
	d.Next(t)
	var u *daemon.Unreachable
	if _, err := e.host.Get(context.Background(), project, "x"); !errors.As(err, &u) || !u.NoTunnel {
		t.Fatal(err)
	}
}

func TestADaemonThatNeverDialsBack(t *testing.T) {
	e := start(t)
	d := e.daemon(t, e.system(t), 1, nil)
	d.NoDialBack = true
	d.Connect(t)
	d.Next(t)
	_, err := e.host.Get(context.Background(), project, "x")
	var u *daemon.Unreachable
	if !errors.As(err, &u) || u.NoTunnel || !strings.Contains(u.Error(), "did not dial back") {
		t.Fatal(err)
	}
	if f := d.NextOf(t, "openStream"); !strings.HasPrefix(f["path"].(string), daemon.StreamPathPrefix) {
		t.Fatal(f)
	}
	// A wait the caller gives up on leaves no nonce behind.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := e.host.Get(ctx, project, "x"); err == nil {
		t.Fatal("answered")
	}
	eventually(t, "no nonce", func() bool { return e.host.Tunnels.Pending() == 0 })
}

func TestADisconnectFailsWhatWaits(t *testing.T) {
	e := start(t)
	e.host.Tunnels.NonceTTL = 5 * time.Second
	d := e.daemon(t, e.system(t), 1, nil)
	d.NoDialBack = true
	d.Connect(t)
	d.Next(t)
	errs := make(chan error, 1)
	go func() { _, err := e.host.Get(context.Background(), project, "x"); errs <- err }()
	eventually(t, "a nonce", func() bool { return e.host.Tunnels.Pending() == 1 })
	d.Close()
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("answered")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still waiting")
	}
}

func TestTheStreamRoute(t *testing.T) {
	e := start(t)
	call := func(bearer, path string) int {
		req, _ := http.NewRequest("GET", e.url+path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := call("", daemon.StreamPathPrefix+"x"); got != 401 {
		t.Fatal("no bearer", got)
	}
	if got := call(e.system(t), daemon.StreamPathPrefix+"unknown"); got != 404 {
		t.Fatal("an unknown nonce", got)
	}
	if got := call(e.system(t), daemon.StreamPathPrefix); got != 404 {
		t.Fatal("no nonce", got)
	}
	// A token subject other than the desk's is refused, and the waiting call fails.
	api := &daemontest.Routes{}
	api.Set("GET x", 200, `{}`)
	d := e.daemon(t, e.system(t), 1, api)
	d.DialBackBearer = e.idp.MintClaims(t, map[string]any{"sub": "tok-other"}, "qits:agent")
	d.Connect(t)
	d.Next(t)
	if _, err := e.host.Get(context.Background(), project, "x"); err == nil {
		t.Fatal("a stranger's dial-back carried the call")
	}
	d.Shutdown()
	d = e.daemon(t, e.system(t), 1, api)
	d.DialBackBearer = e.idp.MintClaims(t, map[string]any{"sub": "tok-desk"}, "qits:agent")
	d.Connect(t)
	d.Next(t)
	if a, err := e.host.Get(context.Background(), project, "x"); err != nil || a.Status != 200 {
		t.Fatal("the desk's own dial-back", a, err)
	}
}

func TestTheContainerProxy(t *testing.T) {
	e := start(t)
	api := &daemontest.Routes{}
	api.Set("GET state", 200, `{"ok":true}`)
	big := strings.Repeat("x", 200_000)
	api.Set("POST echo", 200, `"`+big+`"`)
	call := func(bearer, method, path string) (int, string) {
		req, _ := http.NewRequest(method, e.url+path, strings.NewReader("body"))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(method, path, res.StatusCode, len(raw), err)
		}
		return res.StatusCode, string(raw)
	}
	admin := e.idp.Person(t, "qits:admin")
	if s, b := call(admin, "GET", "/projects/container/p1/state"); s != 502 ||
		b != `{"message":"The project agent is not running — start it from the project's refinement panel."}`+"\n" {
		t.Fatal(s, b)
	}
	d := e.daemon(t, e.system(t), 1, api)
	d.Connect(t)
	d.Next(t)
	for _, c := range []struct {
		name, bearer, path string
		want               int
	}{
		{"no bearer", "", "/projects/container/p1/state", 401},
		{"an agent", e.idp.MintClaims(t, map[string]any{"project": project}, "qits:agent"), "/projects/container/p1/state", 403},
		{"a desk admin of another project", e.idp.MintClaims(t, map[string]any{"project": "p2"}, "qits:desk-admin"), "/projects/container/p1/state", 403},
		{"a desk admin of the project", e.idp.MintClaims(t, map[string]any{"project": project}, "qits:desk-admin"), "/projects/container/p1/state", 200},
		{"an admin", admin, "/projects/container/p1/state", 200},
		{"system", e.system(t), "/projects/container/p1/state", 200},
		{"admin agent", e.idp.Mint(t, "qits:admin-agent"), "/projects/container/p1/state", 200},
		{"no project", admin, "/projects/container/", 404},
		{"an unknown route", admin, "/projects/container/p1/none", 404},
	} {
		if got, body := call(c.bearer, "GET", c.path); got != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, got, body, c.want)
		}
	}
	if s, b := call(admin, "POST", "/projects/container/p1/echo?x=1"); s != 200 || len(b) != len(big)+2 {
		t.Fatal(s, len(b))
	}
	took := api.Requests()
	last := took[len(took)-1]
	if last.Auth != "Bearer daemon-token" || last.Host != "localhost:13338" || last.Body != "body" {
		t.Fatal(last)
	}
	// A daemon that goes away mid-flight answers 502.
	d.Shutdown()
	if s, _ := call(admin, "GET", "/projects/container/p1/state"); s != 502 {
		t.Fatal(s)
	}
	e.mu.Lock()
	logged := e.logs.String()
	e.mu.Unlock()
	if !strings.Contains(logged, "refused the project daemon proxy") || strings.Contains(logged, "daemon-token") {
		t.Fatal(logged)
	}
}

// lateEnd is a request body whose end is read late: every read after the
// first waits for release. The transport asks for the end once it has sent
// the declared length, so the daemon can answer before that read.
type lateEnd struct {
	io.ReadCloser
	first   bool
	release chan struct{} // closed once the caller has the answer's head
	ended   chan struct{} // closed once the end was read
	once    *sync.Once
}

func (b *lateEnd) Read(p []byte) (int, error) {
	if !b.first {
		b.first = true
		return b.ReadCloser.Read(p)
	}
	select {
	case <-b.release:
	case <-time.After(5 * time.Second):
	}
	n, err := b.ReadCloser.Read(p)
	b.once.Do(func() { close(b.ended) })
	return n, err
}

// The server must not close the request body when the answer starts: the
// transport may still be reading its end, and a failed read closes the
// tunnel under the answer (qits-4371).
func TestAnAnswerOutlivesTheRequestBody(t *testing.T) {
	e := start(t)
	half := strings.Repeat("x", 100_000)
	release, ended := make(chan struct{}), make(chan struct{})
	d := e.daemon(t, e.system(t), 1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, half)
		_ = http.NewResponseController(w).Flush()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
		}
		time.Sleep(50 * time.Millisecond) // time for a failed read to close the tunnel
		_, _ = io.WriteString(w, half)
	}))
	d.Connect(t)
	d.Next(t)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &lateEnd{ReadCloser: r.Body, release: release, ended: ended, once: &sync.Once{}}
		e.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	req, _ := http.NewRequest("POST", front.URL+"/projects/container/p1/echo", strings.NewReader("body"))
	req.Header.Set("Authorization", "Bearer "+e.system(t))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	close(release)
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || len(raw) != 2*len(half) {
		t.Fatal(res.StatusCode, len(raw), err)
	}
}

// A large answer arrives whole every time, also when the daemon hangs up
// right after its last byte and the caller reads slowly.
func TestALargeAnswerManyTimes(t *testing.T) {
	e := start(t)
	big := strings.Repeat("0123456789", 30_000)
	d := e.daemon(t, e.system(t), 1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Query().Has("close") {
			w.Header().Set("Connection", "close")
		}
		if r.URL.Query().Has("length") {
			w.Header().Set("Content-Length", fmt.Sprint(len(big)))
		}
		_, _ = io.WriteString(w, big)
	}))
	d.Connect(t)
	d.Next(t)
	bearer := e.system(t)
	for i := range 200 {
		query := []string{"", "?close", "?length", "?close&length"}[i%4]
		req, _ := http.NewRequest("POST", e.url+"/projects/container/p1/echo"+query, strings.NewReader("body"))
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(i, query, err)
		}
		if i%20 < 4 {
			time.Sleep(20 * time.Millisecond) // the daemon is done, or stands on a full buffer
		}
		raw, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || string(raw) != big {
			t.Fatal(i, query, res.StatusCode, len(raw), err)
		}
	}
}

// A daemon that dies inside its answer gives the caller an error, never a
// clean end.
func TestACutAnswerIsAnError(t *testing.T) {
	e := start(t)
	part := strings.Repeat("x", 100_000)
	d := e.daemon(t, e.system(t), 1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("length") {
			w.Header().Set("Content-Length", fmt.Sprint(2*len(part)))
		}
		_, _ = io.WriteString(w, part)
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}))
	d.Connect(t)
	d.Next(t)
	for _, query := range []string{"", "?length"} {
		req, _ := http.NewRequest("GET", e.url+"/projects/container/p1/x"+query, nil)
		req.Header.Set("Authorization", "Bearer "+e.system(t))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(query, err)
		}
		raw, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err == nil || len(raw) != len(part) {
			t.Error("the proxy: ", query, res.StatusCode, len(raw), err)
		}
		if a, err := e.host.Get(t.Context(), project, "x"+query); err == nil {
			t.Error("the client: ", query, a.Status, len(a.Body))
		}
	}
}

func TestTheProxyPipesAWebSocket(t *testing.T) {
	e := start(t)
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		typ, msg, err := ws.Read(r.Context())
		if err == nil {
			_ = ws.Write(r.Context(), typ, append([]byte("echo "), msg...))
		}
	})
	d := e.daemon(t, e.system(t), 1, echo)
	d.Connect(t)
	d.Next(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+"/projects/container/p1/terminal",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + e.system(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := ws.Read(ctx); err != nil || string(msg) != "echo hi" {
		t.Fatal(string(msg), err)
	}
}

// The address names the project by its slug as well (qits-4866). The daemon
// knows its base path by the project's id, told at the container's start, so
// it is asked at that path whichever name the caller wrote.
func TestTheProxyTakesTheProjectsSlug(t *testing.T) {
	e := start(t)
	broken := errors.New("no database")
	e.host.ProjectID = func(_ context.Context, name string) (string, error) {
		switch name {
		case "alpha":
			return project, nil
		case "broken":
			return "", broken
		case "nobody":
			return "", nil
		}
		return name, nil
	}
	var elsewhere []string
	e.host.Elsewhere = func(_ context.Context, id string) bool {
		elsewhere = append(elsewhere, id)
		return id == "p3"
	}
	type took struct{ method, uri string }
	seen := make(chan took, 20)
	d := e.daemon(t, e.system(t), 1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- took{r.Method, r.RequestURI}
		if r.Header.Get("Upgrade") == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		if typ, msg, err := ws.Read(r.Context()); err == nil {
			_ = ws.Write(r.Context(), typ, append([]byte("echo "), msg...))
		}
	}))
	d.Connect(t)
	d.Next(t)
	call := func(bearer, method, path string) int {
		req, _ := http.NewRequest(method, e.url+path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	admin := e.idp.Person(t, "qits:admin")
	for _, name := range []string{"p1", "alpha"} {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if got := call(admin, method, "/projects/container/"+name+"/a%2Fb/c?x=1%2F2"); got != 204 {
				t.Fatal(name, method, got)
			}
			if got := <-seen; got != (took{method, "/projects/container/p1/a%2Fb/c?x=1%2F2"}) {
				t.Fatal(name, got)
			}
		}
	}
	deskAdmin := func(of string) string {
		return e.idp.MintClaims(t, map[string]any{"project": of}, "qits:desk-admin")
	}
	for _, c := range []struct {
		what, bearer, name string
		want               int
	}{
		{"no bearer", "", "alpha", 401},
		{"an agent", e.idp.MintClaims(t, map[string]any{"project": project}, "qits:agent"), "alpha", 403},
		{"a desk admin of the project", deskAdmin(project), "alpha", 204},
		{"a desk admin of another project", deskAdmin("p2"), "alpha", 403},
		{"a desk admin and a slug of no project", deskAdmin(project), "nobody", 403},
		{"a slug of no project", admin, "nobody", 404},
		{"a slug that cannot be looked up", admin, "broken", 500},
	} {
		if got := call(c.bearer, "GET", "/projects/container/"+c.name+"/x"); got != c.want {
			t.Errorf("%s: %d, want %d", c.what, got, c.want)
		}
	}
	// A connected daemon is reached by the id with no look-up at all.
	e.host.ProjectID = func(context.Context, string) (string, error) { return "", broken }
	if got := call(admin, "GET", "/projects/container/p1/x"); got != 204 {
		t.Fatal(got)
	}
	e.host.ProjectID = func(context.Context, string) (string, error) { return "p3", nil }
	if got := call(admin, "GET", "/projects/container/gamma/x"); got != 409 || elsewhere[len(elsewhere)-1] != "p3" {
		t.Fatal(got, elsewhere)
	}
	e.host.ProjectID = func(context.Context, string) (string, error) { return project, nil }
	for len(seen) > 0 {
		<-seen
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+"/projects/container/alpha/terminal/commands/c1",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + admin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := ws.Read(ctx); err != nil || string(msg) != "echo hi" {
		t.Fatal(string(msg), err)
	}
	if got := <-seen; got.uri != "/projects/container/p1/terminal/commands/c1" {
		t.Fatal(got)
	}
}

func TestProtocolHelpers(t *testing.T) {
	if daemon.AgentKey("ui-builder") != "agent:ui-builder" || !daemon.ValidName("ui-builder") || daemon.ValidName("UI") ||
		daemon.ValidName(strings.Repeat("a", 33)) {
		t.Fatal("names")
	}
	for key, want := range map[string]string{"agent:ui-builder": "ui-builder", "agent:Bad": "", "front-desk": ""} {
		if got, ok := daemon.AgentName(key); got != want || ok != (want != "") {
			t.Fatal(key, got)
		}
	}
	sessions := []daemon.ReportedState{{Key: "a"}, {Key: "b", State: "RUNNING"}}
	if s, ok := daemon.Find(sessions, "b"); !ok || s.State != "RUNNING" {
		t.Fatal(s)
	}
	if _, ok := daemon.Find(sessions, "c"); ok {
		t.Fatal("found")
	}
	if _, err := daemon.Decode([]byte(`{}`)); err == nil {
		t.Fatal("no type")
	}
	if f, err := daemon.Decode([]byte(`{"type":"later","x":1}`)); err != nil || f.Type != "later" {
		t.Fatal(f, err)
	}
	if daemon.Base("p") != "/projects/container/p/" {
		t.Fatal()
	}
	c := daemon.Credential{Key: "front-desk", Token: "secret", Subject: "tok-1"}
	for _, s := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s", c, c, c, c), fmt.Sprint([]daemon.Credential{c})} {
		if strings.Contains(s, "secret") || !strings.Contains(s, "tok-1") {
			t.Fatal(s)
		}
	}
}

func TestAnotherIdentityDoesNotReplaceALiveSocket(t *testing.T) {
	e := start(t)
	desk := e.idp.MintClaims(t, map[string]any{"sub": "tok-desk"}, "qits:agent")
	d := e.daemon(t, desk, 1, nil)
	d.Connect(t)
	d.Next(t)
	if got := e.daemon(t, e.system(t), 1, nil).Connect(t); got != 409 {
		t.Fatal("a system caller took the desk's socket", got)
	}
	// The same identity reconnecting replaces its own socket.
	again := e.daemon(t, desk, 2, nil)
	if got := again.Connect(t); got != 101 {
		t.Fatal(got)
	}
	again.Next(t)
	eventually(t, "replaced", func() bool {
		info, _ := e.host.Registry.Lookup(project)
		return info.CapabilityVersion == 2
	})
	// Once the desk's token is swapped, the old identity no longer holds the socket.
	e.mu.Lock()
	e.bound = "tok-new"
	e.mu.Unlock()
	fresh := e.daemon(t, e.idp.MintClaims(t, map[string]any{"sub": "tok-new"}, "qits:agent"), 3, nil)
	if got := fresh.Connect(t); got != 101 {
		t.Fatal(got)
	}
	fresh.Next(t)
	eventually(t, "taken over", func() bool { info, _ := e.host.Registry.Lookup(project); return info.CapabilityVersion == 3 })
}

func TestTheProxySendsItsOwnBearerAndDropsCookies(t *testing.T) {
	e := start(t)
	var got http.Header
	var mu sync.Mutex
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "x"})
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.WriteHeader(200)
	})
	d := e.daemon(t, e.system(t), 1, api)
	d.Connect(t)
	d.Next(t)
	admin := e.idp.Person(t, "qits:admin")
	req, _ := http.NewRequest("GET", e.url+"/projects/container/p1/x", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if got.Get("Authorization") != "Bearer daemon-token" || len(got.Values("Authorization")) != 1 {
		t.Fatal("the daemon saw", got.Values("Authorization"))
	}
	if res.Header.Get("Set-Cookie") != "" || res.Header.Get("Content-Security-Policy") == "" {
		t.Fatal(res.Header)
	}
	e.mu.Lock()
	logged := e.logs.String()
	e.mu.Unlock()
	if strings.Contains(logged, admin) {
		t.Fatal("the caller's bearer was logged")
	}
}

// A daemon tells its sessions' activity again when it reconnects: the use is
// as old as the frame says, never later than now.
func TestUsedAt(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	for name, c := range map[string]struct {
		frame daemon.Frame
		want  time.Time
	}{
		"told again":         {daemon.Frame{Type: "agentActivity", At: now.Add(-time.Hour).UnixMilli()}, now.Add(-time.Hour)},
		"a clock ahead":      {daemon.Frame{Type: "agentActivity", At: now.Add(time.Hour).UnixMilli()}, now},
		"no time":            {daemon.Frame{Type: "agentActivity"}, now},
		"another's own time": {daemon.Frame{Type: "commandChunk", At: 1}, now},
	} {
		if got := daemon.UsedAt(c.frame, now); !got.Equal(c.want) {
			t.Fatal(name, got, c.want)
		}
	}
}
