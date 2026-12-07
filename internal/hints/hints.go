// Package hints is the per-project server-sent event stream (Java
// ProjectEventBroadcaster, ProjectEventsController): a browser watching a
// project gets a hint naming what to read again ("epics", "tickets",
// "agent-activity"), never data. Hints are debounced per project and topic:
// the first goes out at once, then at most one more per window. A browser
// that reads too slowly loses hints; its next connect reads everything again.
package hints

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

// The topics (Java ProjectChangeHint.Topic, lower case with hyphens).
const (
	Epics         = "epics"
	Tickets       = "tickets"
	AgentActivity = "agent-activity"
)

// TopicOf is the topic of an archetype's change: tickets for a TICKET,
// epics for everything else (Java Topic.of).
func TopicOf(archetype string) string {
	if archetype == "TICKET" {
		return Tickets
	}
	return Epics
}

// Hub routes hints to the browsers watching a project. The zero value works.
type Hub struct {
	// Debounce is the window (default one second); Heartbeat how often a
	// "ping" keeps a stream open (default 25 seconds).
	Debounce, Heartbeat time.Duration
	// OnEmit, when set, is told of every hint that goes out, debounced as
	// the browsers get it, whether anybody watches or not. It must not
	// block: the first hint of a window goes out on the caller's goroutine.
	OnEmit func(key, topic string)

	mu      sync.Mutex
	subs    map[string]map[chan string]struct{}
	windows map[string]*window
}

type window struct{ trailing bool }

// Hint tells the browsers watching projectID that topic changed.
func (h *Hub) Hint(projectID, topic string) {
	if h == nil || projectID == "" {
		return
	}
	key := projectID + "\x00" + topic
	h.mu.Lock()
	if h.windows == nil {
		h.windows = map[string]*window{}
	}
	if w, open := h.windows[key]; open {
		w.trailing = true
		h.mu.Unlock()
		return
	}
	h.windows[key] = &window{}
	h.mu.Unlock()
	h.emit(projectID, topic)
	time.AfterFunc(h.debounce(), func() { h.close(key, projectID, topic) })
}

func (h *Hub) close(key, projectID, topic string) {
	h.mu.Lock()
	w := h.windows[key]
	if w == nil || !w.trailing {
		delete(h.windows, key)
		h.mu.Unlock()
		return
	}
	w.trailing = false
	h.mu.Unlock()
	h.emit(projectID, topic)
	time.AfterFunc(h.debounce(), func() { h.close(key, projectID, topic) })
}

func (h *Hub) emit(projectID, topic string) {
	if h.OnEmit != nil {
		h.OnEmit(projectID, topic)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[projectID] {
		select {
		case ch <- topic:
		default: // too slow: dropped
		}
	}
}

func (h *Hub) subscribe(projectID string) chan string {
	ch := make(chan string, 32)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[string]map[chan string]struct{}{}
	}
	if h.subs[projectID] == nil {
		h.subs[projectID] = map[chan string]struct{}{}
	}
	h.subs[projectID][ch] = struct{}{}
	return ch
}

func (h *Hub) unsubscribe(projectID string, ch chan string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs[projectID], ch)
	if len(h.subs[projectID]) == 0 {
		delete(h.subs, projectID)
	}
}

func (h *Hub) debounce() time.Duration {
	if h.Debounce > 0 {
		return h.Debounce
	}
	return time.Second
}

func (h *Hub) heartbeat() time.Duration {
	if h.Heartbeat > 0 {
		return h.Heartbeat
	}
	return 25 * time.Second
}

// Stream serves projectID's hints as server-sent events until the browser
// goes. The caller has checked that the project exists.
func (h *Hub) Stream(w http.ResponseWriter, r *http.Request, projectID string) {
	// The controller reaches the real writer through the middleware's
	// wrappers; a writer that cannot flush still gets every event.
	rc := http.NewResponseController(w)
	flush := func() { _ = rc.Flush() }
	// Subscribe before the 200 goes out: a hint sent once the browser sees
	// the stream open must reach it.
	ch := h.subscribe(projectID)
	defer h.unsubscribe(projectID, ch)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flush()
	tick := time.NewTicker(h.heartbeat())
	defer tick.Stop()
	send := func(data string) bool {
		if _, err := w.Write([]byte("data:" + strings.ReplaceAll(data, "\n", "") + "\n\n")); err != nil {
			return false
		}
		flush()
		return true
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case topic := <-ch:
			if !send(topic) {
				return
			}
		case <-tick.C:
			if !send("ping") {
				return
			}
		}
	}
}
