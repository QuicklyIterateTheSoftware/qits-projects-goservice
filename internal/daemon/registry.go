package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ErrNotConnected means no daemon is connected for the project.
var ErrNotConnected = errors.New("daemon: no desk daemon connected")

// ErrGone means the daemon went away before it answered.
var ErrGone = errors.New("daemon: the desk daemon disconnected")

// The ages after which a session's activity no longer counts (Java
// qits.projects.agent.ended-activity-ttl-ms and stale-activity-ttl-ms).
const (
	EndedActivityTTL = 30 * time.Minute
	StaleActivityTTL = 4 * time.Hour
)

// Info is what a connected daemon said about itself.
type Info struct {
	ProjectID         string
	ConnectedAt       time.Time
	RepoName          string
	DaemonVersion     string
	CapabilityVersion int
}

// Listener hears the control sockets. Its methods run on the connection's
// read goroutine, in frame order: they must return quickly.
type Listener interface {
	// Hello runs after a daemon's hello was acknowledged.
	Hello(projectID string)
	// Frame runs for every frame, after the registry handled its own.
	Frame(projectID string, f Frame)
	// Gone runs when the project's current connection closed.
	Gone(projectID string)
}

// Registry is the connected desk daemons, one per project (Java
// AgentDaemonRegistry).
type Registry struct {
	log *slog.Logger
	now func() time.Time

	mu         sync.Mutex
	conns      map[string]*conn
	failures   map[string]string
	activity   map[string]map[string]activity
	listeners  []Listener
	lastActive map[string]time.Time
	lastUse    map[string]time.Time

	// gone is told a project's current connection closed (the tunnel's
	// pending nonces).
	gone func(projectID string)
}

type activity struct {
	state string
	at    time.Time
}

// NewRegistry returns an empty registry.
func NewRegistry(log *slog.Logger) *Registry {
	if log == nil {
		log = slog.Default()
	}
	return &Registry{log: log, now: time.Now, conns: map[string]*conn{}, failures: map[string]string{},
		activity: map[string]map[string]activity{}, lastActive: map[string]time.Time{},
		lastUse: map[string]time.Time{}}
}

// Listen adds a listener. Add listeners before the server starts.
func (r *Registry) Listen(l Listener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners = append(r.listeners, l)
}

// conn is one daemon's control socket.
type conn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	info    Info
	who     identity
}

// holder is the identity of the project's live connection.
func (r *Registry) holder(projectID string) (identity, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.conns[projectID]
	if c == nil {
		return identity{}, false
	}
	return c.who, true
}

// register makes ws the project's connection. A live connection of another
// identity is replaced only when replaces says so; else register answers
// nil.
func (r *Registry) register(projectID string, ws *websocket.Conn, who identity, replaces func(live identity) bool) *conn {
	c := &conn{ws: ws, info: Info{ProjectID: projectID, ConnectedAt: r.now()}, who: who}
	r.mu.Lock()
	if live := r.conns[projectID]; live != nil && !replaces(live.who) {
		r.mu.Unlock()
		return nil
	}
	r.conns[projectID] = c
	delete(r.failures, projectID)
	r.lastActive[projectID] = c.info.ConnectedAt
	r.mu.Unlock()
	r.log.Debug("desk daemon connected", "project", projectID)
	return c
}

// unregister forgets c if it is still the project's connection.
func (r *Registry) unregister(c *conn) {
	r.mu.Lock()
	current := r.conns[c.info.ProjectID] == c
	if current {
		delete(r.conns, c.info.ProjectID)
	}
	listeners := append([]Listener(nil), r.listeners...)
	r.mu.Unlock()
	r.log.Debug("desk daemon disconnected", "project", c.info.ProjectID, "current", current)
	if !current {
		return
	}
	if r.gone != nil {
		r.gone(c.info.ProjectID)
	}
	for _, l := range listeners {
		l.Gone(c.info.ProjectID)
	}
}

// Lookup is the project's connected daemon.
func (r *Registry) Lookup(projectID string) (Info, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.conns[projectID]
	if c == nil {
		return Info{}, false
	}
	return c.info, true
}

// Accepts reports whether the project's daemon is connected and announced
// capability at least.
func (r *Registry) Accepts(projectID string, capability int) bool {
	info, ok := r.Lookup(projectID)
	return ok && info.CapabilityVersion >= capability
}

// Accepting is the projects whose daemon announced capability at least,
// sorted.
func (r *Registry) Accepting(capability int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for id, c := range r.conns {
		if c.info.CapabilityVersion >= capability {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// ProvisionFailure is why the project's daemon could not provision the
// checkout, as it last said; "" for none.
func (r *Registry) ProvisionFailure(projectID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failures[projectID]
}

// LastActivity is when the project's daemon last sent anything.
func (r *Registry) LastActivity(projectID string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.lastActive[projectID]
	return t, ok
}

// LastUse is when a frame last showed somebody using the project's desk
// (EvidencesUse, UsedAt; Java AgentDaemonRegistry.lastAgentActivityAt). None
// means only that this process has heard of no use: a desk's daemon tells a
// new process its sessions' activity when it reconnects.
func (r *Registry) LastUse(projectID string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.lastUse[projectID]
	return t, ok
}

// Forget drops what the registry remembers of a project whose desk is gone.
func (r *Registry) Forget(projectID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.failures, projectID)
	delete(r.activity, projectID)
	delete(r.lastActive, projectID)
	delete(r.lastUse, projectID)
}

// sessions are the project's live session activities: an ENDED one goes
// after EndedActivityTTL, any after StaleActivityTTL. Call with r.mu held.
func (r *Registry) sessions(projectID string) map[string]activity {
	sessions := r.activity[projectID]
	now := r.now()
	for key, a := range sessions {
		age := now.Sub(a.at)
		if (a.state == ActivityEnded && age > EndedActivityTTL) || age > StaleActivityTTL {
			delete(sessions, key)
		}
	}
	return sessions
}

// activityRank orders the states the rollup folds: an unknown one ranks
// below every known one.
var activityRank = map[string]int{ActivityBusy: 4, ActivityWaiting: 3, ActivityIdle: 2, ActivityEnded: 1}

// Activity is the busiest state of the project's live sessions, "" when
// none reported one (Java AgentDaemonRegistry.agentActivity).
func (r *Registry) Activity(projectID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, rank := "", -1
	for _, a := range r.sessions(projectID) {
		if n := activityRank[a.state]; n > rank {
			out, rank = a.state, n
		}
	}
	return out
}

// SessionActivity is the activity the daemon last reported for a session,
// by its session id or else its command id; "" for none.
func (r *Registry) SessionActivity(projectID, sessionID, commandID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.sessions(projectID)
	for _, key := range []string{sessionID, commandID} {
		if a, ok := sessions[key]; key != "" && ok {
			return a.state
		}
	}
	return ""
}

// ActivityAt is when the session last said the state SessionActivity answers;
// nil for none.
func (r *Registry) ActivityAt(projectID, sessionID, commandID string) *time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.sessions(projectID)
	for _, key := range []string{sessionID, commandID} {
		if a, ok := sessions[key]; key != "" && ok {
			return &a.at
		}
	}
	return nil
}

// Send writes one frame to the project's daemon.
func (r *Registry) Send(ctx context.Context, projectID string, frame any) error {
	r.mu.Lock()
	c := r.conns[projectID]
	r.mu.Unlock()
	if c == nil {
		return ErrNotConnected
	}
	return c.send(ctx, frame)
}

func (c *conn) send(ctx context.Context, frame any) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.ws.Write(ctx, websocket.MessageText, raw)
}

// onFrame handles one frame of c's daemon.
func (r *Registry) onFrame(ctx context.Context, c *conn, f Frame) {
	id := c.info.ProjectID
	r.mu.Lock()
	now := r.now()
	r.lastActive[id] = now
	if at := UsedAt(f, now); EvidencesUse(f) && at.After(r.lastUse[id]) {
		r.lastUse[id] = at
	}
	listeners := append([]Listener(nil), r.listeners...)
	r.mu.Unlock()
	switch f.Type {
	case TypeHello:
		r.log.Info("desk daemon hello", "project", id, "repo", f.RepoName, "capability", f.CapabilityVersion,
			"daemonVersion", f.DaemonVersion)
		r.mu.Lock()
		c.info.RepoName, c.info.DaemonVersion, c.info.CapabilityVersion = f.RepoName, f.DaemonVersion, f.CapabilityVersion
		r.mu.Unlock()
		if err := c.send(ctx, Ack{Type: TypeAck}); err != nil {
			r.log.Debug("could not acknowledge a desk daemon hello", "project", id, "error", err)
			return
		}
		for _, l := range listeners {
			l.Hello(id)
		}
	case TypeClientLog:
		r.log.Info("desk daemon log", "project", id, "level", f.Level, "message", f.Message)
	case TypeAgentActivity:
		key := f.SessionID
		if key == "" {
			key = f.CommandID
		}
		if key != "" && f.State != "" {
			at := r.now()
			if f.At > 0 {
				at = time.UnixMilli(f.At)
			}
			r.mu.Lock()
			if r.activity[id] == nil {
				r.activity[id] = map[string]activity{}
			}
			r.activity[id][key] = activity{state: f.State, at: at}
			r.mu.Unlock()
		}
	case TypeProvisioned:
		r.log.Info("desk daemon provisioned its checkout", "project", id, "head", f.Head)
		r.mu.Lock()
		delete(r.failures, id)
		r.mu.Unlock()
	case TypeProvisionFailed:
		msg := f.Message
		if msg == "" {
			msg = "The daemon reported a failed provision with no reason."
		}
		r.log.Warn("desk daemon could not provision its checkout", "project", id, "message", msg)
		r.mu.Lock()
		r.failures[id] = msg
		r.mu.Unlock()
	}
	for _, l := range listeners {
		l.Frame(id, f)
	}
}

// EvidencesUse reports whether a frame counts as somebody using the desk:
// an agent's activity, a command's output or exit, or a change.
func EvidencesUse(f Frame) bool {
	switch f.Type {
	case TypeAgentActivity, TypeCommandChunk, TypeCommandExit, TypeProjectChanged:
		return true
	}
	return false
}

// UsedAt is when the use a frame evidences happened: an activity frame's own
// time, since a daemon sends its sessions' last activity again whenever it
// reconnects; now for any other frame, and never later than now.
func UsedAt(f Frame, now time.Time) time.Time {
	if f.Type == TypeAgentActivity && f.At > 0 {
		if at := time.UnixMilli(f.At); at.Before(now) {
			return at
		}
	}
	return now
}
