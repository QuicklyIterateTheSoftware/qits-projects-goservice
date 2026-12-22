package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
)

// Ported from the Java agenthost tests: DaemonApiClientBodyTest,
// AgentTunnelProxyTest, ContainerProxyAuthorizationTest, AgentControlSocketAccessTest
// and DaemonStreamRouteTest.

// Every answer keeps its status and body, call after call over one tunnel,
// on a host built with the defaults (no logger, no timeout, no nonce TTL);
// an answer whose body breaks off keeps its status and is Unread, not no
// answer as in Java (DaemonApiClientBodyTest; qits-4770).
func TestEveryAnswerKeepsItsStatusAndBody(t *testing.T) {
	e := start(t)
	host := daemon.New("daemon-token", 13338, func(context.Context, string) string { return "" }, nil)
	mux := http.NewServeMux()
	api.Register(mux, e.idp.Validator(), host.Handlers(), api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	body := func(status int) string { return fmt.Sprintf(`{"answered":%d}`, status) }
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if cut, ok := strings.CutPrefix(last, "cut-"); ok {
			status, _ := strconv.Atoi(cut)
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"half`)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		status, _ := strconv.Atoi(last)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body(status))
	})
	d := &daemontest.Daemon{Base: srv.URL, ProjectID: project, Bearer: e.system(t), Capability: 1, API: echo}
	d.Connect(t)
	d.Next(t)
	ctx := context.Background()
	for i, status := range []int{200, 409, 429, 200, 429} {
		var a daemon.Answer
		var err error
		if i%2 == 0 {
			a, err = host.Post(ctx, project, "echo/"+strconv.Itoa(status), []byte(fmt.Sprintf(`{"n":%d}`, i)))
		} else {
			a, err = host.Get(ctx, project, "echo/"+strconv.Itoa(status))
		}
		if err != nil || a.Status != status || string(a.Body) != body(status) {
			t.Fatalf("call %d: %v %s %v", i, a.Status, a.Body, err)
		}
	}
	for _, status := range []int{200, 503} {
		a, err := host.Post(ctx, project, "echo/cut-"+strconv.Itoa(status), []byte(`{}`))
		var cut *daemon.Unread
		var u *daemon.Unreachable
		if !errors.As(err, &cut) || cut.Status != status || cut.Done() != (status == 200) || errors.As(err, &u) ||
			!errors.Is(err, io.ErrUnexpectedEOF) || a.Body != nil {
			t.Fatal("a broken body", status, a, err)
		}
	}
}

// A nonce is single use: a dial-back that is no WebSocket spends it and
// fails the call waiting for it, and a replay of it is a bare 404 (Java
// AgentTunnelProxyTest.aNonceIsSingleUse, anUnknownNonceIs404).
func TestANonceIsSingleUse(t *testing.T) {
	e := start(t)
	e.host.Tunnels.NonceTTL = 5 * time.Second
	d := e.daemon(t, e.system(t), 1, nil)
	d.NoDialBack = true
	d.Connect(t)
	d.Next(t)
	errs := make(chan error, 1)
	go func() { _, err := e.host.Get(context.Background(), project, "commands"); errs <- err }()
	path := d.NextOf(t, "openStream")["path"].(string)
	req, _ := http.NewRequest("GET", e.url+path, nil)
	req.Header.Set("Authorization", "Bearer "+e.system(t))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusSwitchingProtocols || res.StatusCode < 400 {
		t.Fatal("a plain GET took the stream", res.StatusCode)
	}
	select {
	case err := <-errs:
		var u *daemon.Unreachable
		if !errors.As(err, &u) || u.NoTunnel {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the call still waits on a spent nonce")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, res, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+path,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + e.system(t)}}})
	if err == nil || res == nil || res.StatusCode != 404 {
		t.Fatal("a replayed nonce", err)
	}
	if e.host.Tunnels.Pending() != 0 {
		t.Fatal("a nonce left behind")
	}
}

// A transport kept past its daemon's hang-up dials nowhere: the project is
// unreachable rather than dialled somewhere (Java
// AgentTunnelProxyTest.aProjectWithNoDaemonIsUnreachableRatherThanDialledSomewhere).
func TestATransportOutlivingItsDaemonDialsNowhere(t *testing.T) {
	e := start(t)
	d := e.daemon(t, e.system(t), 1, nil)
	d.Connect(t)
	d.Next(t)
	eventually(t, "hello", func() bool { return e.host.Registry.Accepts(project, 1) })
	transport, err := e.host.Tunnels.Transport(project)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := e.host.Tunnels.Transport(project); again != transport {
		t.Fatal("a second transport for the same connection")
	}
	d.Shutdown()
	eventually(t, "gone", func() bool { _, ok := e.host.Registry.Lookup(project); return !ok })
	req, _ := http.NewRequest("GET", "http://localhost:13338"+daemon.Base(project)+"commands", nil)
	if _, err := transport.RoundTrip(req); !errors.Is(err, daemon.ErrNoTunnel) {
		t.Fatal(err)
	}
}

// A dial the caller gives up on returns the caller's error and leaves no
// nonce behind.
func TestADialTheCallerGivesUpOn(t *testing.T) {
	e := start(t)
	e.host.Tunnels.NonceTTL = 5 * time.Second
	d := e.daemon(t, e.system(t), 1, nil)
	d.NoDialBack = true
	d.Connect(t)
	d.Next(t)
	eventually(t, "hello", func() bool { return e.host.Registry.Accepts(project, 1) })
	transport, err := e.host.Tunnels.Transport(project)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := transport.(*http.Transport).DialContext(ctx, "tcp", "localhost:13338"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if e.host.Tunnels.Pending() != 0 {
		t.Fatal("a nonce left behind")
	}
}

// The proxy's answers when the daemon is connected but its stream never
// comes: 502 "could not be reached", and a caller that left gets nothing
// logged as a failure (Java ContainerProxyRoute).
func TestTheProxyWhenTheDaemonNeverDialsBack(t *testing.T) {
	e := start(t)
	d := e.daemon(t, e.system(t), 1, nil)
	d.NoDialBack = true
	d.Connect(t)
	d.Next(t)
	admin := e.idp.Person(t, "qits:admin")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.url+"/projects/container/p1/commands", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	if _, err := http.DefaultClient.Do(req); err == nil {
		t.Fatal("answered")
	}
	time.Sleep(100 * time.Millisecond)
	e.mu.Lock()
	logged := e.logs.String()
	e.mu.Unlock()
	if strings.Contains(logged, "the project daemon proxy failed") {
		t.Fatal("a caller that left was logged as a failure")
	}
	req, _ = http.NewRequest("GET", e.url+"/projects/container/p1/commands", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]string
	_ = json.NewDecoder(res.Body).Decode(&m)
	if res.StatusCode != 502 || m["message"] != "The project agent could not be reached." {
		t.Fatal(res.StatusCode, m)
	}
}

// Without a caller the proxy answers 401 "Authentication required." itself,
// whatever sits in front of it (Java
// ContainerProxyAuthorizationTest.anAnonymousCallerIsA401).
func TestAnAnonymousCallerOfTheProxyIsA401(t *testing.T) {
	e := start(t)
	rec := httptest.NewRecorder()
	e.host.Container().ServeHTTP(rec, httptest.NewRequest("GET", "/projects/container/p1/commands", nil))
	if rec.Code != 401 || rec.Body.String() != `{"message":"Authentication required."}`+"\n" {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

// An admitted caller whose request is no WebSocket upgrade registers no
// daemon.
func TestAControlSocketRequestThatIsNoUpgrade(t *testing.T) {
	e := start(t)
	req, _ := http.NewRequest("GET", e.url+"/projects/daemon/"+project, nil)
	req.Header.Set("Authorization", "Bearer "+e.system(t))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode < 400 {
		t.Fatal(res.StatusCode)
	}
	if _, ok := e.host.Registry.Lookup(project); ok {
		t.Fatal("registered without a socket")
	}
}
