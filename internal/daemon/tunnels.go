package daemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// StreamPathPrefix is where a daemon dials back for a stream (Java
// AgentTunnels.STREAM_PATH_PREFIX).
const StreamPathPrefix = "/projects/daemon/stream/"

// DefaultNonceTTL is how long a minted nonce may be claimed.
const DefaultNonceTTL = 10 * time.Second

// maxTunnelWrite bounds one WebSocket message on a stream: the daemon's
// Vert.x client refuses a frame over 64 KiB.
const maxTunnelWrite = 32 * 1024

// ErrNoTunnel means the project's daemon cannot be reached: none is
// connected, or it is too old to serve a stream.
var ErrNoTunnel = errors.New("daemon: no tunnel to the desk daemon")

// Tunnels is the service's end of the reverse tunnel (Java AgentTunnels).
// A dial is the whole exchange: mint a nonce, send openStream, and return
// the daemon's dial-back as the connection.
type Tunnels struct {
	registry *Registry
	log      *slog.Logger
	// BoundSubject is the subject of the token the project's desk holds; ""
	// for none. A dial-back by a token subject must carry it.
	BoundSubject func(ctx context.Context, projectID string) string
	// NonceTTL is how long a nonce may be claimed; DefaultNonceTTL when zero.
	NonceTTL time.Duration

	mu         sync.Mutex
	pending    map[string]*parked
	transports map[string]*tunnel
}

type parked struct {
	projectID string
	conn      chan net.Conn // receives the dial-back; closed when the daemon went
}

type tunnel struct {
	connectedAt time.Time
	transport   *http.Transport
}

// NewTunnels returns the tunnels of the registry's daemons.
func NewTunnels(registry *Registry, log *slog.Logger) *Tunnels {
	if log == nil {
		log = slog.Default()
	}
	t := &Tunnels{registry: registry, log: log, pending: map[string]*parked{}, transports: map[string]*tunnel{}}
	registry.gone = t.daemonGone
	return t
}

func (t *Tunnels) capable(projectID string) (Info, bool) {
	info, ok := t.registry.Lookup(projectID)
	return info, ok && info.CapabilityVersion >= TunnelCapability
}

// Transport is the round tripper that reaches the project's daemon through
// its tunnel, or ErrNoTunnel. It is closed with the daemon's connection.
func (t *Tunnels) Transport(projectID string) (http.RoundTripper, error) {
	info, ok := t.capable(projectID)
	t.mu.Lock()
	defer t.mu.Unlock()
	existing := t.transports[projectID]
	if existing != nil && (!ok || !existing.connectedAt.Equal(info.ConnectedAt)) {
		existing.transport.CloseIdleConnections()
		delete(t.transports, projectID)
		existing = nil
	}
	if !ok {
		return nil, ErrNoTunnel
	}
	if existing != nil {
		return existing.transport, nil
	}
	fresh := &tunnel{connectedAt: info.ConnectedAt}
	fresh.transport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return t.dial(ctx, projectID)
		},
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	t.transports[projectID] = fresh
	return fresh.transport, nil
}

// dial asks the daemon for a stream and waits for it to dial back.
func (t *Tunnels) dial(ctx context.Context, projectID string) (net.Conn, error) {
	if _, ok := t.capable(projectID); !ok {
		return nil, ErrNoTunnel
	}
	nonce := mintNonce()
	p := &parked{projectID: projectID, conn: make(chan net.Conn, 1)}
	t.mu.Lock()
	t.pending[nonce] = p
	t.mu.Unlock()
	if err := t.registry.Send(ctx, projectID, OpenStream{Type: TypeOpenStream, Nonce: nonce, Path: StreamPathPrefix + nonce}); err != nil {
		t.unpark(nonce)
		return nil, err
	}
	ttl := t.NonceTTL
	if ttl <= 0 {
		ttl = DefaultNonceTTL
	}
	timer := time.NewTimer(ttl)
	defer timer.Stop()
	select {
	case c, ok := <-p.conn:
		if !ok {
			return nil, ErrGone
		}
		return c, nil
	case <-timer.C:
		if t.unpark(nonce) {
			return nil, errors.New("daemon: the desk daemon did not dial back")
		}
	case <-ctx.Done():
		if t.unpark(nonce) {
			return nil, ctx.Err()
		}
	}
	// Claimed in the instant the wait ended: take the stream rather than strand it.
	if c, ok := <-p.conn; ok {
		return c, nil
	}
	return nil, ErrGone
}

func (t *Tunnels) unpark(nonce string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.pending[nonce]; !ok {
		return false
	}
	delete(t.pending, nonce)
	return true
}

func (t *Tunnels) claim(nonce string) *parked {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.pending[nonce]
	delete(t.pending, nonce)
	return p
}

// daemonGone drops the project's pending nonces; live streams survive.
func (t *Tunnels) daemonGone(projectID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for nonce, p := range t.pending {
		if p.projectID == projectID {
			delete(t.pending, nonce)
			close(p.conn)
		}
	}
}

// Pending is the number of nonces waiting for their daemon.
func (t *Tunnels) Pending() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pending)
}

// StreamHandler serves the dial-back, /projects/daemon/stream/<nonce> (Java
// DaemonStreamRoute), behind a bearer check that admits any role. The nonce
// is the authentication. A token subject must also be the desk's own; a
// refusal is a bare 404, as an unknown nonce is.
func (t *Tunnels) StreamHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := strings.TrimPrefix(r.URL.Path, StreamPathPrefix)
		p := t.claim(nonce)
		if nonce == "" || p == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if subject := subjectOf(r); isTokenSubject(subject) && (t.BoundSubject == nil ||
			subject != t.BoundSubject(r.Context(), p.projectID)) {
			t.log.Debug("refused a dial-back: not its desk's bearer", "project", p.projectID)
			close(p.conn)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			close(p.conn)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		p.conn <- &streamConn{Conn: websocket.NetConn(ctx, ws, websocket.MessageBinary), done: done, cancel: cancel}
		close(p.conn)
		<-done
	})
}

// streamConn is a dial-back as a net.Conn. Writes are split so no message
// exceeds what the daemon reads; Close ends the handler holding it.
type streamConn struct {
	net.Conn
	once   sync.Once
	done   chan struct{}
	cancel context.CancelFunc
}

func (s *streamConn) Write(b []byte) (int, error) {
	written := 0
	for len(b) > 0 {
		n := min(len(b), maxTunnelWrite)
		m, err := s.Conn.Write(b[:n])
		written += m
		if err != nil {
			s.end()
			return written, err
		}
		b = b[n:]
	}
	return written, nil
}

func (s *streamConn) Read(b []byte) (int, error) {
	n, err := s.Conn.Read(b)
	if err != nil {
		s.end()
	}
	return n, err
}

func (s *streamConn) Close() error {
	s.end()
	return nil
}

func (s *streamConn) end() {
	s.once.Do(func() {
		_ = s.Conn.Close()
		s.cancel()
		close(s.done)
	})
}

// mintNonce is 32 random bytes, base64url: a bearer credential.
func mintNonce() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
