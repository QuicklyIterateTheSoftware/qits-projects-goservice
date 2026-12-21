package desk_test

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
)

// The demand a desk is wanted for cannot be read (its rooms' table, then its
// named agents'): the desk is left as it was, the keeper passes it by, and
// a daemon saying hello is sent nothing it cannot be told whole. Once the
// demand reads again, the desk no one wants is let go.
func TestADemandThatCannotBeRead(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	f.sql("update front_desk set last_demand_at = null")
	for i, table := range []string{"refinement", "named_agent"} {
		f.sql("alter table " + table + " rename to " + table + "_gone")
		f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
		f.svc.Pass(bg)
		if f.row().Desired != desk.Running || strings.Count(f.log.String(), "could not reconcile the front desk") != i+1 {
			t.Fatal(table, f.row().Desired, f.log.String())
		}
		d := f.connect(daemon.NamedAgentsCapability, &daemontest.Routes{})
		waitFor(t, "the pushes give up", func() bool {
			return strings.Count(f.log.String(), "could not send the desk daemon its session credentials") == i+1 &&
				strings.Count(f.log.String(), "could not send the desk daemon its sessions") == i+1
		})
		d.Close()
		waitFor(t, "the daemon is gone", func() bool { _, ok := f.svc.Host.Registry.Lookup("p-alpha"); return !ok })
		f.sql("alter table " + table + "_gone rename to " + table)
	}
	f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
	if f.row().Desired != desk.Stopped {
		t.Fatal("nothing wants the desk once its demand reads")
	}
}

// The desk's trigger windows or their lines cannot be read: the listing is
// a 500, and answers again once they can.
func TestDeskTriggersThatCannotBeRead(t *testing.T) {
	f := setup(t)
	f.sql(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts)
		values ('00000000-0000-4000-8000-0000000000d1', 'p-alpha', now(), now(), 'OPEN', 0)`)
	for _, table := range []string{"desk_trigger_event", "desk_trigger_window"} {
		f.sql("alter table " + table + " rename to " + table + "_gone")
		if code, _ := f.call("GET", "/projects/p-alpha/desk-triggers", f.admin, nil); code != 500 {
			t.Fatal(table, code)
		}
		f.sql("alter table " + table + "_gone rename to " + table)
	}
	f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil)
}
