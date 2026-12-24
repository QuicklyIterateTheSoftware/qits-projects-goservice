package desk_test

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
)

// The demand a desk is wanted for cannot be read (its rooms' table, then its
// named agents'): the desk is left as it was, and the keeper passes it by. Once
// the demand reads again, the desk no one wants is let go.
func TestADemandThatCannotBeRead(t *testing.T) {
	f := setup(t, elsewhere(&runner{}))
	f.ensure()
	f.sql("update front_desk set last_demand_at = null")
	for i, table := range []string{"refinement", "named_agent"} {
		f.sql("alter table " + table + " rename to " + table + "_gone")
		f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
		f.svc.Pass(bg)
		if f.row().Desired != desk.Running || strings.Count(f.log.String(), "could not reconcile the front desk") != i+1 {
			t.Fatal(table, f.row().Desired, f.log.String())
		}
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
	f.sql(`insert into desk_trigger_window (id, project_id, opened_at, state, attempts)
		values ('00000000-0000-4000-8000-0000000000d1', 'p-alpha', now(), 'OPEN', 0)`)
	for _, table := range []string{"desk_trigger_event", "desk_trigger_window"} {
		f.sql("alter table " + table + " rename to " + table + "_gone")
		if code, _ := f.call("GET", "/projects/p-alpha/desk-triggers", f.admin, nil); code != 500 {
			t.Fatal(table, code)
		}
		f.sql("alter table " + table + "_gone rename to " + table)
	}
	f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil)
}
