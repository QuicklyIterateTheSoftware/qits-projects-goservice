// Package daemontest is a fake desk daemon for tests: it dials the control
// socket as qits-projects-daemon does, says hello, and serves openStream by
// dialling back and handing the stream to an http.Handler, its API.
package daemontest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Daemon is a fake daemon. Set its fields, then Connect.
type Daemon struct {
	// Base is the service's URL, http://host:port.
	Base string
	// ProjectID is the project the daemon dials for.
	ProjectID string
	// Bearer is sent on the control socket and on every dial-back.
	Bearer string
	// DialBackBearer replaces Bearer on dial-backs when set.
	DialBackBearer string
	// Capability is the hello's capability version.
	Capability int
	// NoDialBack makes the daemon ignore openStream.
	NoDialBack bool
	// API serves the streams the service opens.
	API http.Handler

	ws       *websocket.Conn
	frames   chan map[string]any
	listener *streamListener
	server   *http.Server
}

// Connect dials the control socket and sends hello. It answers the HTTP
// status of a refused upgrade, or 101.
func (d *Daemon) Connect(t testing.TB) int {
	t.Helper()
	opts := &websocket.DialOptions{HTTPHeader: http.Header{}}
	if d.Bearer != "" {
		opts.HTTPHeader.Set("Authorization", "Bearer "+d.Bearer)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(d.Base, "http")+"/projects/daemon/"+d.ProjectID, opts)
	if err != nil {
		if res != nil {
			return res.StatusCode
		}
		t.Fatalf("dial the control socket: %v", err)
	}
	ws.SetReadLimit(16 << 20)
	d.ws = ws
	d.frames = make(chan map[string]any, 64)
	d.listener = &streamListener{conns: make(chan net.Conn), done: make(chan struct{})}
	api := d.API
	if api == nil {
		api = http.NotFoundHandler()
	}
	d.server = &http.Server{Handler: api}
	go func() { _ = d.server.Serve(d.listener) }()
	t.Cleanup(d.Shutdown)
	go d.read()
	d.Send(t, map[string]any{"type": "hello", "projectId": d.ProjectID, "repoName": "p-p",
		"capabilityVersion": d.Capability, "daemonVersion": "00000001", "daemonBuildTime": "2026-12-07T05:46:43Z"})
	return http.StatusSwitchingProtocols
}

// Send sends a frame to the service.
func (d *Daemon) Send(t testing.TB, frame map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(frame)
	if err := d.ws.Write(context.Background(), websocket.MessageText, raw); err != nil {
		t.Fatalf("send %v: %v", frame["type"], err)
	}
}

// SendRaw sends a frame as is, as text or binary.
func (d *Daemon) SendRaw(t testing.TB, binary bool, frame string) {
	t.Helper()
	typ := websocket.MessageText
	if binary {
		typ = websocket.MessageBinary
	}
	if err := d.ws.Write(context.Background(), typ, []byte(frame)); err != nil {
		t.Fatal(err)
	}
}

// Next is the next frame the service sent, or fails. An openStream is in
// it only with NoDialBack.
func (d *Daemon) Next(t testing.TB) map[string]any {
	t.Helper()
	select {
	case m := <-d.frames:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no frame from the service")
		return nil
	}
}

// NextOf is the next frame of type typ, skipping others, or fails.
func (d *Daemon) NextOf(t testing.TB, typ string) map[string]any {
	t.Helper()
	for {
		if m := d.Next(t); m["type"] == typ {
			return m
		}
	}
}

// Close hangs up the control socket. Open streams stay open.
func (d *Daemon) Close() {
	if d.ws != nil {
		_ = d.ws.Close(websocket.StatusNormalClosure, "")
	}
}

// Shutdown hangs up the control socket and every stream.
func (d *Daemon) Shutdown() {
	d.Close()
	if d.server != nil {
		_ = d.server.Close()
	}
}

func (d *Daemon) read() {
	for {
		_, data, err := d.ws.Read(context.Background())
		if err != nil {
			return
		}
		m := map[string]any{}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m["type"] == "openStream" && !d.NoDialBack {
			path, _ := m["path"].(string)
			go d.dialBack(path)
			continue
		}
		select {
		case d.frames <- m:
		default:
		}
	}
}

func (d *Daemon) dialBack(path string) {
	opts := &websocket.DialOptions{HTTPHeader: http.Header{}}
	bearer := d.Bearer
	if d.DialBackBearer != "" {
		bearer = d.DialBackBearer
	}
	if bearer != "" {
		opts.HTTPHeader.Set("Authorization", "Bearer "+bearer)
	}
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(d.Base, "http")+path, opts)
	if err != nil {
		return
	}
	stream := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	// A pipe in between keeps the API server's deadlines off the WebSocket.
	conn, inner := net.Pipe()
	go func() { _, _ = io.Copy(inner, stream); _ = inner.Close() }()
	// Hang up on ws, not on stream: stream.Close cancels the copy's read above,
	// which may drop the connection before the close frame is sent. The desk
	// daemon sends that frame when its API hangs up (qits-4821).
	go func() { _, _ = io.Copy(stream, inner); _ = ws.Close(websocket.StatusNormalClosure, "") }()
	select {
	case d.listener.conns <- conn:
	case <-d.listener.done:
		_ = conn.Close()
	}
}

type streamListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *streamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, errors.New("closed")
	}
}

func (l *streamListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *streamListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// Routes is an API that answers each "METHOD path" (path below the
// project's base) with a status and a JSON body, and keeps what it took.
type Routes struct {
	mu      sync.Mutex
	Answers map[string]Reply
	Took    []Took
}

// Reply is one canned answer.
type Reply struct {
	Status int
	Body   string
	// Cut breaks the answer off after its status and Body.
	Cut bool
}

// Took is one request the API took.
type Took struct {
	Method, Path, Auth, Host, Body string
}

// ServeHTTP answers from Answers; 404 with no body for anything else.
func (r *Routes) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	raw, _ := io.ReadAll(req.Body)
	_, rest, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/projects/container/"), "/")
	r.mu.Lock()
	r.Took = append(r.Took, Took{Method: req.Method, Path: req.URL.Path, Auth: req.Header.Get("Authorization"),
		Host: req.Host, Body: string(raw)})
	a, ok := r.Answers[req.Method+" "+rest]
	r.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if a.Cut {
		w.Header().Set("Content-Length", strconv.Itoa(len(a.Body)+1))
	}
	w.WriteHeader(a.Status)
	_, _ = io.WriteString(w, a.Body)
	if a.Cut {
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
}

// Set answers "METHOD route" with status and body.
func (r *Routes) Set(key string, status int, body string) {
	r.set(key, Reply{Status: status, Body: body})
}

// SetCut answers "METHOD route" with status and a body that breaks off after
// body.
func (r *Routes) SetCut(key string, status int, body string) {
	r.set(key, Reply{Status: status, Body: body, Cut: true})
}

func (r *Routes) set(key string, a Reply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Answers == nil {
		r.Answers = map[string]Reply{}
	}
	r.Answers[key] = a
}

// Requests is a copy of what the API took.
func (r *Routes) Requests() []Took {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Took(nil), r.Took...)
}
