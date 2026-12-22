package desk_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
)

func fastRelay(t *testing.T) {
	desk.SetRelayPace(3, time.Millisecond, 2*time.Millisecond)
	t.Cleanup(func() { desk.SetRelayPace(12, 2*time.Second, 30*time.Second) })
}

const claudeReport = `{"agents":["CLAUDE"],"capabilities":[{"harness":"CLAUDE","harnessVersion":"2.0","models":["opus"],"authenticated":true}]}`

func (f *fixture) reportedBy() string {
	f.t.Helper()
	caps, err := agentconfig.Service{D: f.env.Deps}.Capabilities(bg)
	if err != nil {
		f.t.Fatal(err)
	}
	return caps[0].ReportedBy + " " + caps[0].ImageVersion
}

func (f *fixture) asked(routes *daemontest.Routes, path string) int {
	n := 0
	for _, r := range routes.Requests() {
		if strings.HasSuffix(r.Path, path) {
			n++
		}
	}
	return n
}

// The switch: with the desks owned a daemon's hello relays its harness
// capability report into the catalogue, the blanks filled from what this
// service knows; not owned, nothing reads it.
func TestTheCapabilityRelayRunsOnHelloWhenOwned(t *testing.T) {
	fastRelay(t)
	off := setup(t)
	offRoutes := &daemontest.Routes{}
	offRoutes.Set("GET agents/available", 200, claudeReport)
	off.connect(daemon.SessionsCapability, offRoutes)
	time.Sleep(50 * time.Millisecond)
	if off.asked(offRoutes, "/agents/available") != 0 || off.reportedBy() != " " {
		t.Fatal("not owned: no relay")
	}

	f := setup(t, owned)
	routes := &daemontest.Routes{}
	routes.Set("GET agents/available", 200, claudeReport)
	f.connect(daemon.SessionsCapability, routes)
	waitFor(t, "the report is recorded", func() bool { return f.reportedBy() == "project-agent/p-alpha 2026.1207.1" })
	if !strings.Contains(f.log.String(), "recorded the harness capability reports") {
		t.Fatal(f.log.String())
	}
}

// Each answer, classified (Java AgentCapabilityRelay): a daemon not ready is
// asked again and given up on loudly; absent and broken answers end the
// window at once.
func TestTheCapabilityRelayAnswers(t *testing.T) {
	fastRelay(t)
	f := setup(t, owned)
	f.svc.Relay(bg, "p-alpha")
	if !strings.Contains(f.log.String(), "gave up reading the harness capability report") ||
		!strings.Contains(f.log.String(), "could not reach the daemon") {
		t.Fatal("no daemon: not ready, given up", f.log.String())
	}
	routes := &daemontest.Routes{}
	f.connect(daemon.SessionsCapability, routes)
	time.Sleep(20 * time.Millisecond) // the hello's own window, against a 404
	for _, c := range []struct {
		status        int
		body, want    string
		attempts      int
		reportedAfter string
	}{
		{404, ``, "", 1, " "},
		{503, `{}`, "answered 503", 3, " "},
		{200, ``, "an empty body", 3, " "},
		{200, `nope`, "not a capability report", 1, " "},
		{200, strings.Repeat(" ", 4<<20) + claudeReport, "", 1, " "}, // over the client's limit
		{200, `{"agents":["CLAUDE"]}`, "", 1, " "},
		{200, `{"capabilities":[{"harness":"OTHER"}]}`, "was refused", 1, " "},
		{200, `{"reportedBy":"d-1","imageVersion":"v9","capabilities":[{"harness":"CLAUDE"}]}`, "", 1, "d-1 v9"},
	} {
		routes.Set("GET agents/available", c.status, c.body)
		before := f.asked(routes, "/agents/available")
		f.svc.Relay(bg, "p-alpha")
		if got := f.asked(routes, "/agents/available") - before; got != c.attempts || !strings.Contains(f.log.String(), c.want) ||
			f.reportedBy() != c.reportedAfter {
			t.Errorf("%d %.60s: %d attempts, %q", c.status, c.body, got, f.reportedBy())
		}
	}
	// A database that does not answer is broken, and said so.
	routes.Set("GET agents/available", 200, claudeReport)
	f.sql("drop table agent_harness_capability cascade")
	f.svc.Relay(bg, "p-alpha")
	if !strings.Contains(f.log.String(), "could not record a desk's capability report") {
		t.Fatal(f.log.String())
	}
}

// One window per project at a time, and a window whose context ends stops
// between reads.
func TestTheCapabilityRelayWindow(t *testing.T) {
	desk.SetRelayPace(3, time.Hour, time.Hour)
	t.Cleanup(func() { desk.SetRelayPace(12, 2*time.Second, 30*time.Second) })
	f := setup(t, owned)
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { f.svc.Relay(ctx, "p-alpha"); close(done) }()
	time.Sleep(50 * time.Millisecond)
	f.svc.Relay(bg, "p-alpha") // returns at once: a window is open
	cancel()
	<-done
	if strings.Contains(f.log.String(), "gave up") {
		t.Fatal("a cancelled window does not warn")
	}
}
