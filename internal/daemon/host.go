package daemon

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// ContainerPrefix is the proxy's path, /projects/container/<project>/…, and
// the address a daemon is told is its own: there the project is always its id.
const ContainerPrefix = "/projects/container/"

// controlReadLimit bounds one control frame.
const controlReadLimit = 16 << 20

// DefaultTimeout bounds one call into a daemon (Java
// qits.projects.front-desk.relay-timeout-ms).
const DefaultTimeout = 10 * time.Second

// maxAnswer bounds the body of a daemon's answer the client reads; a longer
// one is Unread, as TooLarge. The largest is a last answer: the text of one turn.
const maxAnswer = 4 << 20

// tokenSubjectPrefix starts the subject of a platform-minted token.
const tokenSubjectPrefix = "tok-"

func isTokenSubject(s string) bool { return strings.HasPrefix(s, tokenSubjectPrefix) }

func subjectOf(r *http.Request) string {
	if c := auth.ClaimsFrom(r.Context()); c != nil {
		return c.Subject
	}
	return ""
}

// Base is a project's daemon address as the daemon knows it:
// /projects/container/<id>/. A container is told it at its start, and it is in
// the hash of the desk's spec, so it stays the id's.
func Base(projectID string) string { return ContainerPrefix + projectID + "/" }

// Host is the service's end of the desk daemon's wire.
type Host struct {
	Registry *Registry
	Tunnels  *Tunnels
	// Token is the bearer every call into a daemon presents (Java
	// qits.projects.daemon-api-token).
	Token string
	// Port is the daemon API's port, presented as the Host header.
	Port int
	// Timeout bounds one call of the client; DefaultTimeout when zero.
	Timeout time.Duration

	// Elsewhere tells that qits-workspaces runs the project's agents, so no
	// daemon of the project is here; nil for never.
	Elsewhere func(ctx context.Context, projectID string) bool

	// ProjectID is the id of the project the proxy's path names, by its id or
	// its slug; empty when there is none. Nil takes only ids.
	ProjectID func(ctx context.Context, name string) (string, error)

	log *slog.Logger
}

// New builds the host. bound is the subject of the token the project's
// desk holds; "" for none.
func New(token string, port int, bound func(ctx context.Context, projectID string) string, log *slog.Logger) *Host {
	if log == nil {
		log = slog.Default()
	}
	h := &Host{Registry: NewRegistry(log), Token: token, Port: port, log: log}
	h.Tunnels = NewTunnels(h.Registry, log)
	h.Tunnels.BoundSubject = bound
	return h
}

func (h *Host) authority() string { return "localhost:" + strconv.Itoa(h.Port) }

// socketExpiry is when a control socket opened with claims closes: its
// bearer's expiry, unless the subject is a platform-minted token's, which
// keeps its socket (Java DaemonSocketBearerLifetime).
func socketExpiry(c *auth.Claims) time.Time {
	if c == nil || c.ExpiresAt == nil || isTokenSubject(c.Subject) {
		return time.Time{}
	}
	return c.ExpiresAt.Time
}

// identity is who opened a control socket.
type identity struct {
	subject string
	// system is a qits:system caller whose subject is no platform token.
	system bool
}

// admitted reports whether id may hold the project's control socket: the
// identity the project's desk holds its token for, or a qits:system caller
// that is no platform token.
func (h *Host) admitted(ctx context.Context, projectID string, id identity) bool {
	if id.system {
		return true
	}
	return id.subject != "" && h.Tunnels.BoundSubject != nil && id.subject == h.Tunnels.BoundSubject(ctx, projectID)
}

// ControlSocket serves /projects/daemon/{projectId} (Java AgentControlSocket)
// behind the route's role check (qits:system, qits:agent).
//
// The socket receives the desk's prompts and credentials, so only the
// identity the project's desk holds its token for, or a qits:system caller
// that is no platform token, may open it (Java AgentControlSocketAccess,
// qits-3454). Anyone else is 403 before the upgrade. A socket of another
// identity does not replace a live one: that is 409, unless the live
// identity is no longer admitted (Java AgentDaemonRegistry.register).
func (h *Host) ControlSocket() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		projectID := r.PathValue("projectId")
		if projectID == "stream" {
			w.WriteHeader(http.StatusNotFound) // the tunnel's prefix without a nonce
			return
		}
		c := caller.From(r.Context())
		id := identity{subject: c.Subject(), system: c.Has(caller.System) && !isTokenSubject(c.Subject())}
		if !h.admitted(r.Context(), projectID, id) {
			h.log.Info("refused a desk daemon control socket", "project", projectID, "subject", id.subject)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !h.replaceable(r.Context(), projectID, id) {
			h.log.Info("refused a second desk daemon control socket of another identity", "project", projectID,
				"subject", id.subject)
			w.WriteHeader(http.StatusConflict)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		ws.SetReadLimit(controlReadLimit)
		ctx := r.Context()
		defer ws.CloseNow()
		conn := h.Registry.register(projectID, ws, id, func(live identity) bool {
			return live.subject == id.subject || !h.admitted(context.WithoutCancel(ctx), projectID, live)
		})
		if conn == nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "another daemon holds this project's socket")
			return
		}
		defer h.Registry.unregister(conn)
		if expiry := socketExpiry(auth.ClaimsFrom(ctx)); !expiry.IsZero() {
			t := time.AfterFunc(time.Until(expiry), func() {
				_ = ws.Close(websocket.StatusPolicyViolation, "Authentication expired")
			})
			defer t.Stop()
		}
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			f, err := Decode(data)
			if err != nil {
				h.log.Debug("dropped an undecodable desk daemon frame", "project", projectID, "error", err)
				continue
			}
			h.Registry.onFrame(ctx, conn, f)
		}
	})
}

// replaceable reports whether a socket of id may take the project's place
// from the live one: there is none, it is the same identity, or the live
// identity is no longer admitted (a desk whose token was swapped).
func (h *Host) replaceable(ctx context.Context, projectID string, id identity) bool {
	live, ok := h.Registry.holder(projectID)
	return !ok || live.subject == id.subject || !h.admitted(ctx, projectID, live)
}

// The proxy's answers (Java ContainerProxyRoute).
const (
	msgNoAgent      = "No project agent here."
	msgAuthRequired = "Authentication required."
	msgNotYours     = "The project agent is not yours to reach."
	msgNotRunning   = "The project agent is not running — start it from the project's refinement panel."
	msgElsewhere    = "The project's agents run in qits-workspaces: `qits agents list` shows them, and `qits agents sessions` the sessions of one."
	msgUnreachable  = "The project agent could not be reached."
)

// projectID is the id of the project name names in the proxy's path, empty when
// there is none. A
// connected daemon's is known without a look-up, so an open page keeps its desk
// while the database is away.
func (h *Host) projectID(ctx context.Context, name string) (string, error) {
	if _, connected := h.Registry.Lookup(name); connected || h.ProjectID == nil {
		return name, nil
	}
	return h.ProjectID(ctx, name)
}

// Container serves /projects/container/<project>/… (Java
// ContainerProxyRoute), the project named by its slug or its id: qits:system,
// qits:admin and qits:admin-agent reach any project's daemon, qits:desk-admin
// one its token covers. The daemon receives the whole path and query below its
// own Base, this service's bearer, and a Host of localhost:<daemon port>; a
// WebSocket upgrade is piped as bytes.
func (h *Host) Container() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.EscapedPath(), ContainerPrefix)
		named, _, _ := strings.Cut(rest, "/")
		if named == "" {
			respond(w, http.StatusNotFound, msgNoAgent)
			return
		}
		c := caller.From(r.Context())
		if c.Anonymous() {
			respond(w, http.StatusUnauthorized, msgAuthRequired)
			return
		}
		projectID, err := h.projectID(r.Context(), named)
		if err != nil {
			app.WriteError(w, r, h.log, err)
			return
		}
		if !c.HasAny(caller.System, caller.Admin, caller.AdminAgent) && !(c.Has(caller.DeskAdmin) && c.CoversProject(projectID)) {
			h.log.Info("refused the project daemon proxy", "subject", c.Subject(), "project", projectID)
			respond(w, http.StatusForbidden, msgNotYours)
			return
		}
		if projectID == "" {
			respond(w, http.StatusNotFound, "No project has the id or slug '"+named+"'.")
			return
		}
		if h.Elsewhere != nil && h.Elsewhere(r.Context(), projectID) {
			respond(w, http.StatusConflict, msgElsewhere)
			return
		}
		transport, err := h.Tunnels.Transport(projectID)
		if err != nil {
			respond(w, http.StatusBadGateway, msgNotRunning)
			return
		}
		authority, token := h.authority(), h.Token
		proxy := &httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = authority
				pr.Out.Host = authority
				if projectID != named {
					// The daemon serves only the base path it was started with.
					pr.Out.URL.Path = ContainerPrefix + projectID + strings.TrimPrefix(r.URL.Path, ContainerPrefix+named)
					pr.Out.URL.RawPath = ContainerPrefix + projectID + strings.TrimPrefix(rest, named)
				}
				pr.Out.Header.Set("Authorization", "Bearer "+token)
			},
			// Set-Cookie is dropped, so a daemon cannot set a cookie on the
			// platform's host (Java ContainerProxyRoute.dropCookies, qits-3454).
			ModifyResponse: func(res *http.Response) error {
				res.Header.Del("Set-Cookie")
				return nil
			},
			FlushInterval: -1,
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				if errors.Is(err, context.Canceled) {
					return
				}
				h.log.Debug("the project daemon proxy failed", "project", projectID, "error", err)
				respond(w, http.StatusBadGateway, msgUnreachable)
			},
		}
		// Without full duplex the server closes the request body when the
		// answer starts. The transport may still be reading that body's end;
		// the failed read makes it close the tunnel under the answer
		// (qits-4371). Only HTTP/1 does this, so a writer that cannot switch
		// does not need to.
		_ = http.NewResponseController(w).EnableFullDuplex()
		proxy.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, status int, msg string) {
	app.JSON(w, status, apigen.Refusal{Message: msg})
}

// Answer is a daemon's answer to one call.
type Answer struct {
	Status int
	Body   []byte
}

// Unreachable is a call that got no answer. NoTunnel means no daemon was
// connected to carry it.
type Unreachable struct {
	NoTunnel bool
	Err      error
}

func (u *Unreachable) Error() string {
	if u.NoTunnel {
		return "no tunnel to the desk daemon"
	}
	return "the desk daemon did not answer: " + u.Err.Error()
}

func (u *Unreachable) Unwrap() error { return u.Err }

// Unread is an answer whose status arrived and whose body could not be read
// whole. None of the body is passed on; the status is what the daemon did.
type Unread struct {
	Status int
	Err    error
}

func (e *Unread) Error() string {
	return "the desk daemon's answer " + strconv.Itoa(e.Status) + " could not be read: " + e.Err.Error()
}

func (e *Unread) Unwrap() error { return e.Err }

// Done tells whether the daemon said it did what was asked.
func (e *Unread) Done() bool { return e.Status >= 200 && e.Status < 300 }

// TooLarge is why an answer longer than the client reads is Unread.
type TooLarge struct {
	Method, Route string
	Limit         int
}

func (e *TooLarge) Error() string {
	return "the desk daemon's answer to " + e.Method + " " + e.Route + " is over the limit of " + strconv.Itoa(e.Limit) + " bytes"
}

// Get calls GET <route> of the project's daemon (Java DaemonApiClient).
func (h *Host) Get(ctx context.Context, projectID, route string) (Answer, error) {
	return h.call(ctx, projectID, http.MethodGet, route, nil)
}

// Post calls POST <route> with a JSON body.
func (h *Host) Post(ctx context.Context, projectID, route string, body []byte) (Answer, error) {
	return h.call(ctx, projectID, http.MethodPost, route, body)
}

func (h *Host) call(ctx context.Context, projectID, method, route string, body []byte) (Answer, error) {
	transport, err := h.Tunnels.Transport(projectID)
	if err != nil {
		return Answer{}, &Unreachable{NoTunnel: true, Err: err}
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+h.authority()+Base(projectID)+route, reader)
	if err != nil {
		return Answer{}, &Unreachable{Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return Answer{}, &Unreachable{NoTunnel: errors.Is(err, ErrNoTunnel), Err: err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return Answer{}, &Unread{Status: res.StatusCode, Err: err}
	}
	if len(raw) > maxAnswer {
		err := &TooLarge{Method: method, Route: route, Limit: maxAnswer}
		h.log.Warn("a desk daemon's answer was dropped", "project", projectID, "status", res.StatusCode, "error", err)
		return Answer{}, &Unread{Status: res.StatusCode, Err: err}
	}
	return Answer{Status: res.StatusCode, Body: raw}, nil
}

// Register registers the desk daemon's sockets and proxy, raw routes in Java,
// outside /projects/api.
//   - AgentControlSocket: the daemon's WebSocket, @RolesAllowed system and
//     agent (an agent only for its own project, checked later).
//   - DaemonStreamRoute: the daemon's dial-back. Any caller with a valid
//     bearer; the nonce and the desk's bound token subject are checked by
//     the route.
//   - ContainerProxyRoute: any project's daemon for system, admin and
//     admin-agent; desk-admin only its own project's. Never an agent.
func (h *Host) Register(mux app.Mux, guard app.Guard) {
	mux.Handle("/projects/daemon/{projectId}", guard.Middleware(caller.System, caller.Agent)(h.ControlSocket()))
	mux.Handle(StreamPathPrefix, guard.Middleware()(h.Tunnels.StreamHandler()))
	mux.Handle(ContainerPrefix, guard.Middleware(caller.System, caller.Admin, caller.AdminAgent, caller.DeskAdmin)(h.Container()))
}
