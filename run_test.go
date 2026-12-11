package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

// schema makes a fresh schema on the package's Postgres and returns a
// database URL that uses it. Each statement in setup runs in it first.
func schema(t *testing.T, setup ...string) string {
	t.Helper()
	dsn := pgtest.DSN(t)
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "t_" + hex.EncodeToString(b)
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "drop schema "+name+" cascade")
		admin.Close()
	})
	if _, err := admin.Exec(ctx, "create schema "+name); err != nil {
		t.Fatal(err)
	}
	for _, s := range setup {
		if _, err := admin.Exec(ctx, "set search_path = "+name+"; "+s); err != nil {
			t.Fatal(err)
		}
	}
	return dsn + "&currentSchema=" + name
}

// otlp is a telemetry endpoint that counts what it receives per path.
type otlp struct {
	mu    sync.Mutex
	paths map[string]int
}

func (o *otlp) ServeHTTP(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	o.mu.Lock()
	o.paths[r.URL.Path]++
	o.mu.Unlock()
}

func (o *otlp) got(path string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.paths[path]
}

// environment sets everything run reads for a working service.
func environment(t *testing.T) (*testkit.Idp, *otlp) {
	t.Helper()
	mainDB, esDB := schema(t), schema(t) // before QITS_DOMAIN goes: pgtest may read it
	idp := testkit.NewIdp(t)
	sink := &otlp{paths: map[string]int{}}
	telemetry := httptest.NewServer(sink)
	t.Cleanup(telemetry.Close)
	for k, v := range map[string]string{
		"QITS_DOMAIN":                     "",
		"QITS_TELEMETRY_ENDPOINT":         telemetry.URL,
		"QITS_RESOURCE_IDP_URL":           idp.URL,
		"QITS_RESOURCE_IDP_CLIENT_ID":     "dev-qits-projects-goservice",
		"QITS_RESOURCE_IDP_CLIENT_SECRET": "secret",
		"QITS_RESOURCE_DB_URL":            mainDB,
		"QITS_RESOURCE_EVENTSTREAM_URL":   esDB,
		"QITS_HTTP_ADDR":                  "127.0.0.1:0",
		"QITS_EVENTSTREAM_ENABLED":        "false",
		"QITS_PROJECTS_GITHOST_URL":       "http://127.0.0.1:1",
		"QITS_PROJECTS_WORKSPACES_URL":    "http://127.0.0.1:1",
		"QITS_PROJECTS_RELEASE_URL":       "http://127.0.0.1:1",
	} {
		t.Setenv(k, v)
	}
	return idp, sink
}

// serve runs the service until the test ends and returns its address.
func serve(t *testing.T) (string, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, func(a, _ net.Addr) { addr <- a }) }()
	stop := func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(time.Minute):
			t.Fatal("run did not stop")
			return nil
		}
	}
	select {
	case a := <-addr:
		return "http://" + a.String(), stop
	case err := <-done:
		cancel()
		t.Fatalf("run stopped at start: %v", err)
	case <-time.After(time.Minute):
		cancel()
		t.Fatal("run did not start")
	}
	return "", nil
}

func call(t *testing.T, method, url, bearer string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

// The whole service starts from its environment, migrates both databases,
// checks callers, serves and stops cleanly, flushing its telemetry on the
// way out.
func TestRunServesAndStops(t *testing.T) {
	idp, sink := environment(t)
	url, stop := serve(t)
	for _, probe := range []string{"live", "ready", "started"} {
		if code, body := call(t, "GET", url+"/projects/q/health/"+probe, ""); code != http.StatusOK {
			t.Fatalf("%s: %d %s", probe, code, body)
		}
	}
	if code, body := call(t, "GET", url+"/projects/q/openapi", ""); code != http.StatusOK || !strings.Contains(body, "listProjects") {
		t.Fatalf("openapi: %d", code)
	}
	if code, _ := call(t, "GET", url+"/projects/api/projects", ""); code != http.StatusUnauthorized {
		t.Fatalf("an anonymous list: %d", code)
	}
	if code, _ := call(t, "GET", url+"/projects/api/projects", idp.Mint(t, "qits:ci-run")); code != http.StatusForbidden {
		t.Fatalf("a list with the wrong role: %d", code)
	}
	code, body := call(t, "GET", url+"/projects/api/projects", idp.Mint(t, auth.RoleSystem))
	if code != http.StatusOK || strings.TrimSpace(body) != `{"entries":[]}` {
		t.Fatalf("a list: %d %s", code, body)
	}
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if sink.got("/v1/logs") == 0 {
		t.Fatalf("no logs exported: %v", sink.paths)
	}
	if _, err := http.Get(url + "/projects/q/health/live"); err == nil {
		t.Fatal("still serving after the stop")
	}
}

// Without a telemetry endpoint the service runs, exporting nothing.
func TestRunWithoutTelemetry(t *testing.T) {
	environment(t)
	t.Setenv("QITS_TELEMETRY_ENDPOINT", "")
	url, stop := serve(t)
	if code, _ := call(t, "GET", url+"/projects/q/health/live", ""); code != http.StatusOK {
		t.Fatalf("live: %d", code)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// With the desks and the dispatch owned the service starts and stops; it
// reads qits-system (here unreachable) for the leases and the capacity.
func TestRunOwningTheDesksAndTheDispatch(t *testing.T) {
	for _, owned := range []string{"QITS_PROJECTS_DESKS_OWNED", "QITS_PROJECTS_DISPATCH_OWNED"} {
		t.Run(owned, func(t *testing.T) {
			environment(t)
			t.Setenv(owned, "true")
			t.Setenv("QITS_PROJECTS_SYSTEM_URL", "http://127.0.0.1:1")
			url, stop := serve(t)
			if code, _ := call(t, "GET", url+"/projects/q/health/live", ""); code != http.StatusOK {
				t.Fatalf("live: %d", code)
			}
			if err := stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A SIGHUP is a log line, not a stop (Java HangupImmunity).
func TestAHangupIsIgnored(t *testing.T) {
	var b strings.Builder
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return b.Write(p)
	}), nil))
	undo := ignoreHangups(log)
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		got := b.String()
		mu.Unlock()
		if strings.Contains(got, "ignored a SIGHUP") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no log line")
		}
	}
	undo()
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// Each thing run needs and cannot have stops it at start with an error
// that names it. There is no setting that lets it start without them.
func TestRunRefusesToStart(t *testing.T) {
	cases := []struct {
		name  string
		unset string
		set   func(t *testing.T) map[string]string
		want  string
	}{
		{name: "no database", unset: "QITS_RESOURCE_DB_URL", want: "QITS_RESOURCE_DB_URL"},
		{name: "no eventstream database", unset: "QITS_RESOURCE_EVENTSTREAM_URL", want: "QITS_RESOURCE_EVENTSTREAM_URL"},
		{name: "no idp client", unset: "QITS_RESOURCE_IDP_CLIENT_ID", want: "QITS_RESOURCE_IDP_CLIENT_ID"},
		{name: "no idp secret", unset: "QITS_RESOURCE_IDP_CLIENT_SECRET", want: "QITS_RESOURCE_IDP_CLIENT_SECRET"},
		{name: "no idp address", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_IDP_URL": "", "QITS_DOMAIN": ""}
		}, want: auth.ErrNotConfigured.Error()},
		{name: "no githost address", unset: "QITS_PROJECTS_GITHOST_URL", want: "QITS_PROJECTS_GITHOST_URL"},
		{name: "no workspaces address", unset: "QITS_PROJECTS_WORKSPACES_URL", want: "QITS_PROJECTS_WORKSPACES_URL"},
		{name: "no release address", unset: "QITS_PROJECTS_RELEASE_URL", want: "QITS_PROJECTS_RELEASE_URL"},
		{name: "a bad event prefix", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_EVENTSTREAM_NAME_PREFIX": "9 bad"}
		}, want: "QITS_EVENTSTREAM_NAME_PREFIX"},
		{name: "a bad retry deadline", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_PROJECTS_DB_RETRY_DEADLINE": "soon"}
		}, want: "QITS_PROJECTS_DB_RETRY_DEADLINE"},
		{name: "a database that will not migrate", set: func(t *testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_DB_URL": schema(t, "create table schema_migrations (x int)")}
		}, want: "read history"},
		{name: "no qits-events address", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_EVENTSTREAM_ENABLED": "", "QITS_EVENTS_URL": ""}
		}, want: "no qits-events address"},
		{name: "an eventstream database that is not there", set: func(t *testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_EVENTSTREAM_URL": strings.Replace(pgtest.DSN(t), "/postgres?", "/no_such_db?", 1)}
		}, want: "no_such_db"},
		{name: "an eventstream database that will not migrate", set: func(t *testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_EVENTSTREAM_URL": schema(t, "create table outbox_event (x int)")}
		}, want: "outbox_event"},
		{name: "a database URL that is not postgres", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_DB_URL": "mysql://localhost/qits"}
		}, want: "jdbc:postgresql://"},
		{name: "an eventstream database URL that is not postgres", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_RESOURCE_EVENTSTREAM_URL": "mysql://localhost/events"}
		}, want: "jdbc:postgresql://"},
		{name: "an address that cannot be listened on", set: func(*testing.T) map[string]string {
			return map[string]string{"QITS_HTTP_ADDR": "127.0.0.1:not-a-port"}
		}, want: "not-a-port"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			environment(t)
			if c.unset != "" {
				t.Setenv(c.unset, "")
			}
			if c.set != nil {
				for k, v := range c.set(t) {
					t.Setenv(k, v)
				}
			}
			var called atomic.Bool
			err := run(context.Background(), func(_, _ net.Addr) { called.Store(true) })
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if called.Load() {
				t.Fatal("it listened")
			}
		})
	}
}

// A start failure is exit code 1; a clean stop on SIGTERM is 0.
func TestStartExitCodes(t *testing.T) {
	environment(t)
	t.Setenv("QITS_RESOURCE_DB_URL", "")
	if code := start(); code != 1 {
		t.Fatalf("a refused start: %d", code)
	}
	environment(t)
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	t.Setenv("QITS_HTTP_ADDR", addr)
	listening := func() bool {
		res, err := http.Get("http://" + addr + "/projects/q/health/live")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	}
	done := make(chan int, 1)
	go func() { done <- start() }()
	for deadline := time.Now().Add(time.Minute); !listening(); time.Sleep(50 * time.Millisecond) {
		select {
		case code := <-done:
			t.Fatalf("stopped early: %d", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("never served")
		}
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("stop: %d", code)
		}
	case <-time.After(time.Minute):
		t.Fatal("SIGTERM did not stop it")
	}
}

// An event a request causes carries the request's causation id and the
// subject it acts for, so the chain can be followed across services. The
// on-behalf-of header is honoured only from a plain service client; a
// person's request acts for the person, whatever the header claims. Here
// qits-events cannot be reached (the fake idp gives no service token), so
// the event waits in the outbox, where its envelope can be read.
func TestEventsCarryTheCallersCause(t *testing.T) {
	for _, c := range []struct {
		name, want string
		bearer     func(*testkit.Idp) string
	}{
		{"service client", "someone", func(idp *testkit.Idp) string { return idp.ServiceClient(t, "qits-ci") }},
		{"person", "test-subject", func(idp *testkit.Idp) string { return idp.Person(t, auth.RoleAdmin) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent, onBehalfOf, publisher := createTraced(t, c.bearer)
			if parent != tracedCause || onBehalfOf != c.want || publisher != Publisher {
				t.Fatalf("parent %q, on behalf of %q (want %q), publisher %q", parent, onBehalfOf, c.want, publisher)
			}
		})
	}
}

const tracedCause = "0b6f3c1e-9d1a-4f6e-8a51-2c7d5e9b4a10"

// createTraced creates a project as bearer with a causation id and an
// on-behalf-of of "someone", and returns the ProjectCreated envelope's
// parent, on-behalf-of and publisher from the outbox.
func createTraced(t *testing.T, bearer func(*testkit.Idp) string) (parent, onBehalfOf, publisher string) {
	t.Helper()
	idp, _ := environment(t)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"repository":{"id":"00000000-0000-4000-8000-000000000099","name":"traced-traced"}}`)
	}))
	t.Cleanup(gh.Close)
	t.Setenv("QITS_PROJECTS_GITHOST_URL", gh.URL)
	t.Setenv("QITS_EVENTSTREAM_ENABLED", "")
	t.Setenv("QITS_EVENTS_URL", "http://127.0.0.1:1")
	url, stop := serve(t)
	defer func() { _ = stop() }()
	body := `{"name":"Traced","dns":{"domain":"example.test.eu","type":"A","value":"203.0.113.9"}}`
	req, _ := http.NewRequest("POST", url+"/projects/api/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer(idp))
	req.Header.Set(httpx.HeaderCausation, tracedCause)
	req.Header.Set(httpx.HeaderOnBehalfOf, "someone")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", res.StatusCode, raw)
	}

	cfg, err := db.ConfigFromPrefix("QITS_RESOURCE_EVENTSTREAM")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err = pool.QueryRow(context.Background(),
			"select parent_id, on_behalf_of, publisher from outbox_event where name like '%ProjectCreated'").
			Scan(&parent, &onBehalfOf, &publisher)
		if err == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatalf("no ProjectCreated in the outbox: %v", err)
	}
	return parent, onBehalfOf, publisher
}

// The service's events name it, so they can be told from the Java
// service's while both run.
func TestPublisherIsThisService(t *testing.T) {
	if Publisher != "qits-projects-goservice" {
		t.Fatalf("Publisher %q", Publisher)
	}
}
