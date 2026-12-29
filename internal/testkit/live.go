package testkit

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/live"
)

// Told is what the live stream tells the open pages of one kind of row.
type Told struct {
	mu   sync.Mutex
	rows []map[string]any
}

// Listen follows every row of the kind on hub, until the test ends. Of rows of one id that come close
// after each other, only the last may be told.
func Listen(t testing.TB, hub *live.Hub, kind string) *Told {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = hub.Serve(w, r, live.Subscription{Sees: func(f live.Frame) bool { return f.Kind == kind }})
	}))
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close(); srv.Close() })
	told, ready := &Told{}, make(chan struct{})
	go func() {
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			var m struct {
				Kind string
				Row  map[string]any
			}
			data, ok := strings.CutPrefix(lines.Text(), "data:")
			if !ok || json.Unmarshal([]byte(data), &m) != nil {
				continue
			}
			switch m.Kind {
			case "ready":
				close(ready)
			case kind:
				told.mu.Lock()
				told.rows = append(told.rows, m.Row)
				told.mu.Unlock()
			}
		}
	}()
	<-ready
	return told
}

// Rows are the rows told so far, oldest first.
func (l *Told) Rows() []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.rows)
}
