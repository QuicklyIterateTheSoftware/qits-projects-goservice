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
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// ContainerPrefix is the proxy's path, and the address a daemon is told is
// its own: /projects/container/<project id>/….
const ContainerPrefix = "/projects/container/"

// controlReadLimit bounds one control frame.
const controlReadLimit = 16 << 20

// DefaultTimeout bounds one call into a daemon (Java
// qits.projects.front-desk.relay-timeout-ms).
const DefaultTimeout = 10 * time.Second

// maxAnswer bounds the body of a daemon's answer the client reads.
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

// Base is a project's daemon address: /projects/container/<id>/.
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

// ControlSocket serves /projects/daemon/{projectId} (Java AgentControlSocket
// and AgentControlSocketAccess) behind the route's role check (qits:system,
// qits:agent). An agent without qits:system opens only the socket of a
// project its token covers; a platform token's subject must be the one the
// desk holds. Either refusal is 403 before the upgrade.
func (h *Host) ControlSocket() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		projectID := r.PathValue("projectId")
		if projectID == "stream" {
			w.WriteHeader(http.StatusNotFound) // the tunnel's prefix without a nonce
			return
		}
		c := caller.From(r.Context())
		if c.IsBoundAgent(caller.System) && !c.CoversProject(projectID) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if s := c.Subject(); isTokenSubject(s) && (h.Tunnels.BoundSubject == nil || s != h.Tunnels.BoundSubject(r.Context(), projectID)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		ws.SetReadLimit(controlReadLimit)
		ctx := r.Context()
		conn := h.Registry.register(projectID, ws)
		defer h.Registry.unregister(conn)
		defer ws.CloseNow()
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

// The proxy's answers (Java ContainerProxyRoute).
const (
	msgNoAgent      = "No project agent here."
	msgAuthRequired = "Authentication required."
	msgNotYours     = "The project agent is not yours to reach."
	msgNotRunning   = "The project agent is not running — start it from the project's refinement panel."
	msgUnreachable  = "The project agent could not be reached."
)

// Container serves /projects/container/<project id>/… (Java
// ContainerProxyRoute): qits:system, qits:admin and qits:admin-agent reach
// any project's daemon, qits:desk-admin one its token covers. The daemon
// receives the whole path and query, this service's bearer, and a Host of
// localhost:<daemon port>; a WebSocket upgrade is piped as bytes.
func (h *Host) Container() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.EscapedPath(), ContainerPrefix)
		projectID, _, _ := strings.Cut(rest, "/")
		if projectID == "" {
			respond(w, http.StatusNotFound, msgNoAgent)
			return
		}
		c := caller.From(r.Context())
		if c.Anonymous() {
			respond(w, http.StatusUnauthorized, msgAuthRequired)
			return
		}
		if !c.HasAny(caller.System, caller.Admin, caller.AdminAgent) && !(c.Has(caller.DeskAdmin) && c.CoversProject(projectID)) {
			h.log.Info("refused the project daemon proxy", "subject", c.Subject(), "project", projectID)
			respond(w, http.StatusForbidden, msgNotYours)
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
				pr.Out.Header.Set("Authorization", "Bearer "+token)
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
		proxy.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, status int, msg string) {
	app.JSON(w, status, app.Message{Message: msg})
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
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return Answer{}, &Unreachable{Err: err}
	}
	return Answer{Status: res.StatusCode, Body: raw}, nil
}

// Handlers are the raw routes, keyed as internal/api keys them.
func (h *Host) Handlers() map[string]http.Handler {
	return map[string]http.Handler{
		" /projects/daemon/{projectId}": h.ControlSocket(),
		" " + StreamPathPrefix:          h.Tunnels.StreamHandler(),
		" " + ContainerPrefix:           h.Container(),
	}
}
