package desk_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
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
	f.svc.ProjectChanged(bg, "p-alpha") // asked for, it rolls between turns
	if f.leases.Specs[id].Limits.Memory != "4g" {
		t.Fatal("not rolled")
	}
	f.svc.Pass(bg) // the listing reads stale at the roll's time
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

// A changed spec rolls a RUNNING desk only once it is quiet: nothing used
// within the quiet window and no agent busy or waiting; a settings change
// rolls it between turns instead, and a request with nothing to roll is
// dropped (Java FrontDeskSpecRoll.rollOne and quiet).
func TestASpecRollWaitsForAQuietMoment(t *testing.T) {
	f := setup(t, owned)
	f.env.Deps.Now = time.Now
	f.container("POST", "/ensure")
	id := f.lease()
	f.leases.Set(id, systemleases.Running, "")
	f.svc.Pass(bg)
	memory := func() string { f.t.Helper(); return f.leases.Specs[id].Limits.Memory }
	before := memory()
	d := f.connect(daemon.SessionsCapability, &daemontest.Routes{})
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "WAITING"})
	waitFor(t, "waiting", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "WAITING" })

	f.env.Deps.Config.Desk.Memory = "4g"
	f.svc.Pass(bg)
	if memory() != before || !strings.Contains(f.log.String(), "it rolls once it is quiet") {
		t.Fatal("used just now: not rolled")
	}
	f.env.Deps.Config.Desk.QuietWindow = time.Millisecond
	time.Sleep(5 * time.Millisecond)
	f.svc.Pass(bg)
	if memory() != before {
		t.Fatal("an agent waits: not quiet")
	}
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "IDLE"})
	waitFor(t, "idle", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "IDLE" })
	f.env.Deps.Config.Desk.QuietWindow = config.Never
	time.Sleep(5 * time.Millisecond)
	f.svc.Pass(bg)
	if memory() != before {
		t.Fatal("a quiet window of zero: never quiet")
	}
	f.env.Deps.Config.Desk.QuietWindow = time.Millisecond
	f.svc.Pass(bg)
	if memory() != "4g" || f.row().RollRequestedAt != nil {
		t.Fatal("quiet: rolled", memory())
	}

	// A settings change during a turn waits for its end, not for quiet.
	f.env.Deps.Config.Desk.QuietWindow = 0
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "BUSY"})
	waitFor(t, "busy", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "BUSY" })
	f.env.Deps.Config.Desk.Memory = "5g"
	f.svc.ProjectChanged(bg, "p-alpha")
	if memory() != "4g" || f.row().RollRequestedAt == nil || !strings.Contains(f.log.String(), "it rolls when the current turn ends") {
		t.Fatal("busy: not rolled")
	}
	d.Send(t, map[string]any{"type": "agentActivity", "sessionId": "s1", "state": "IDLE"})
	waitFor(t, "idle", func() bool { return f.svc.Host.Registry.Activity("p-alpha") == "IDLE" })
	f.svc.Pass(bg)
	if memory() != "5g" || f.row().RollRequestedAt != nil {
		t.Fatal("between turns: rolled although used just now", memory())
	}
	// Nothing to roll: the request is dropped.
	f.svc.ProjectChanged(bg, "p-alpha")
	if memory() != "5g" || f.row().RollRequestedAt != nil {
		t.Fatal("nothing to roll")
	}
}
