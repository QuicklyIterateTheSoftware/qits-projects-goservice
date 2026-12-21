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

// A fake daemon with no API answers every stream 404, and dials back with
// DialBackBearer when it is set: the desk's own token is admitted on the
// nonce.
func TestNoAPIAndADialBackBearer(t *testing.T) {
	host := daemon.New("daemon-token", 13338, func(context.Context, string) string { return "tok-desk" }, slog.New(slog.DiscardHandler))
	idp := testkit.NewIdp(t)
	mux := http.NewServeMux()
	api.Register(mux, idp.Validator(), host.Handlers(), api.Tables...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	d := &daemontest.Daemon{Base: srv.URL, ProjectID: "p", Bearer: idp.Mint(t, "qits:system"), Capability: 1,
		DialBackBearer: idp.MintClaims(t, map[string]any{"sub": "tok-desk"}, "qits:agent")}
	if code := d.Connect(t); code != 101 {
		t.Fatal(code)
	}
	for deadline := time.Now().Add(5 * time.Second); !host.Registry.Accepts("p", 1); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no hello")
		}
	}
	a, err := host.Get(t.Context(), "p", "anything")
	if err != nil || a.Status != 404 {
		t.Fatal(a, err)
	}
	d.Shutdown()
}
