package daemontest_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The fake daemon against a real host: it connects, says hello, takes frames, serves its API
// through the tunnel and goes.
func TestTheFakeDaemon(t *testing.T) {
	host := daemon.New("daemon-token", 13338, func(context.Context, string) string { return "" }, slog.New(slog.DiscardHandler))
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), host.Handlers(), api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	routes := &daemontest.Routes{}
	routes.Set("GET ping", 200, `{"pong":true}`)
	d := &daemontest.Daemon{Base: srv.URL, ProjectID: "p", Bearer: idp.Mint(t, "qits:system"), Capability: daemon.NamedAgentsCapability,
		API: routes}
	if code := d.Connect(t); code != 101 {
		t.Fatal(code)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if info, ok := host.Registry.Lookup("p"); ok && info.CapabilityVersion == daemon.NamedAgentsCapability {
			break
		}
	}
	a, err := host.Get(t.Context(), "p", "ping")
	if err != nil || a.Status != 200 || string(a.Body) != `{"pong":true}` {
		t.Fatal(a, err)
	}
	if got := routes.Requests(); len(got) != 1 || got[0].Auth != "Bearer daemon-token" {
		t.Fatal(got)
	}
	a, _ = host.Get(t.Context(), "p", "nothing")
	if a.Status != 404 {
		t.Fatal(a)
	}
	if err := host.Registry.Send(t.Context(), "p", map[string]any{"type": "sessions"}); err != nil {
		t.Fatal(err)
	}
	if got := d.NextOf(t, "sessions"); got["type"] != "sessions" {
		t.Fatal(got)
	}
	d.Send(t, map[string]any{"type": "heartbeat"})
	d.SendRaw(t, false, `{"type":"heartbeat"}`)
	// A refused upgrade answers its status.
	if code := (&daemontest.Daemon{Base: srv.URL, ProjectID: "p"}).Connect(t); code != 401 {
		t.Fatal(code)
	}
	d.Close()
	// After the hang-up, sending fails the test, as does waiting for a frame that never comes.
	tb := &recorder{TB: t}
	d.Send(tb, map[string]any{"type": "heartbeat"})
	d.SendRaw(tb, true, "x")
	if d.Next(tb) != nil || tb.fatals != 3 {
		t.Fatal(tb.fatals)
	}
	d.Shutdown()
}

// recorder counts the fatal failures instead of stopping the test.
type recorder struct {
	testing.TB
	fatals int
}

func (r *recorder) Helper()               {}
func (r *recorder) Fatal(...any)          { r.fatals++ }
func (r *recorder) Fatalf(string, ...any) { r.fatals++ }
