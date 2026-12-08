package desk_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// A RUNNING desk whose lease reads its resolvers stale is refreshed between
// turns (Java FrontDeskSpecRoll.refreshIfStale, DeskLeases.resolversStale):
// once per generation until the cooldown ends, not while a turn runs, not
// on a reading made just after a roll, and a refusal is tried again.
func TestStaleResolversAreRefreshed(t *testing.T) {
	f := setup(t, owned)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.container("POST", "/ensure")
	id := f.lease()
	f.leases.Set(id, systemleases.Running, "")
	f.svc.Pass(bg)
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 0 {
		t.Fatal("not stale: not refreshed")
	}
	f.leases.Resolvers(id, true)
	f.svc.Pass(bg) // the listing reads it stale
	f.svc.Pass(bg) // the roll refreshes it
	if len(f.leases.Refreshed) != 1 || !strings.Contains(f.log.String(), "refreshed the desk's lease") {
		t.Fatal(f.leases.Refreshed)
	}
	f.svc.Pass(bg)
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 1 {
		t.Fatal("still stale at the generation it was refreshed to: left alone")
	}
	now = now.Add(31 * time.Minute)
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 2 {
		t.Fatal("past the cooldown: refreshed again", f.leases.Refreshed)
	}
	// A turn runs: held back.
	desk.SetRefreshCooldown(0)
	t.Cleanup(func() { desk.SetRefreshCooldown(30 * time.Minute) })
	d := f.connect(daemon.SessionsCapability, &daemontest.Routes{})
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "BUSY"})
	waitFor(t, "busy", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "BUSY" })
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 2 || !strings.Contains(f.log.String(), "a turn is running") {
		t.Fatal("busy: not refreshed")
	}
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "IDLE"})
	waitFor(t, "idle", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "IDLE" })
	// A refusal is logged and asked again.
	f.leases.RefreshErr = errors.New("LEASE_NOT_RUNNING")
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 2 || !strings.Contains(f.log.String(), "did not refresh the desk's lease") {
		t.Fatal("refused")
	}
	f.leases.RefreshErr = nil
	// A roll recreates the container: a stale reading within two minutes
	// of it is not believed.
	f.env.Deps.Config.Desk.Memory = "4g"
	f.svc.Pass(bg) // rolls; the listing reads stale at the roll's time
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 2 {
		t.Fatal("just rolled: not refreshed", f.leases.Refreshed)
	}
	now = now.Add(3 * time.Minute)
	f.svc.Pass(bg) // a reading after the settle
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != 3 {
		t.Fatal("settled: refreshed", f.leases.Refreshed)
	}
	// A desk that is not RUNNING is never stale.
	f.leases.Set(id, systemleases.Granted, "")
	f.svc.Pass(bg) // the row reads GRANTED once this pass's listing is applied
	n := len(f.leases.Refreshed)
	f.svc.Pass(bg)
	if len(f.leases.Refreshed) != n {
		t.Fatal("not running: not refreshed")
	}
}
