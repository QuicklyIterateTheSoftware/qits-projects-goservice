package server_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// lines is a log the service writes while the test reads it.
type lines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// take answers what was written since the last take.
func (l *lines) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.buf.Reset()
	return l.buf.String()
}

func startLogged(t *testing.T) (*testkit.Env, *lines) {
	t.Helper()
	log := &lines{}
	return testkit.StartWith(t, func(d *app.Deps) {
		d.Log = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}), log
}

var pathParameter = regexp.MustCompile(`\{[^}]*\}`)

// No door logs a request its caller cancelled as an ERROR; the same door over
// a failing database does (qits-4773).
func TestNoDoorLogsACancelledRequestAsAnError(t *testing.T) {
	env, log := startLogged(t)
	bearer := env.Idp.Person(t, api.Admin)
	// The first call reads the idp's keys, which a cancelled one could not.
	if code, body := env.Call(t, "GET", "/projects/api/projects", bearer, nil); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	mux := http.NewServeMux()
	env.Register(mux)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	// pass asks every door and answers those that logged a failed request at level.
	pass := func(ctx context.Context, level string) map[string]bool {
		out := map[string]bool{}
		for _, table := range api.Tables {
			for _, route := range table.Routes {
				if route.Method == "" || strings.HasSuffix(route.Path, "/events") {
					continue // a socket, or a stream that never ends
				}
				log.take()
				r := httptest.NewRequest(route.Method, pathParameter.ReplaceAllString(route.Path, "1"), strings.NewReader("{}"))
				r.Header.Set("Authorization", "Bearer "+bearer)
				mux.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))
				got := log.take()
				if ctx.Err() != nil && strings.Contains(got, "level=ERROR") {
					t.Errorf("%s: %s", route.Key(), got)
				}
				if strings.Contains(got, "level="+level+` msg="a request failed"`) {
					out[route.Key()] = true
				}
			}
		}
		return out
	}
	cancelled := pass(gone, "DEBUG")
	env.Deps.DB.Close()
	failed := pass(context.Background(), "ERROR")
	if len(cancelled) < 40 {
		t.Errorf("only %d doors reached a query", len(cancelled))
	}
	for door := range cancelled {
		if !failed[door] {
			t.Errorf("%s logs no ERROR when its query fails", door)
		}
	}
	t.Logf("%d doors cancelled, %d failed", len(cancelled), len(failed))
}

// The caller hangs up over a real connection while the query runs.
func TestACallerThatHangsUpDuringAQueryIsNoError(t *testing.T) {
	env, log := startLogged(t)
	bearer := env.Idp.Person(t, api.Admin)
	deadline, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	lock, err := env.Deps.DB.Begin(deadline)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(context.Background()) }()
	if _, err := lock.Exec(deadline, "LOCK TABLE project IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	ctx, hangUp := context.WithCancel(deadline)
	defer hangUp()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, env.URL+"/projects/api/projects", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	answered := make(chan error, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		answered <- err
	}()
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		if err := env.Deps.DB.QueryRow(deadline, `SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted
			AND relation = 'project'::regclass)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	hangUp()
	if err := <-answered; !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller was answered: %v", err)
	}
	got := ""
	for !strings.Contains(got, "a request failed") {
		if deadline.Err() != nil {
			t.Fatalf("the failed request is not logged: %q", got)
		}
		time.Sleep(5 * time.Millisecond)
		got += log.take()
	}
	if !strings.Contains(got, `level=DEBUG msg="a request failed" method=GET path=/projects/api/projects`) || strings.Contains(got, "level=ERROR") {
		t.Fatal(got)
	}
}
