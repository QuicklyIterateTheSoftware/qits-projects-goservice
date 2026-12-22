package desk_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

const orphanID = "1ea5e000-0000-4000-8000-0000000000aa"

// orphaned is the fake qits-system as the leases without a desk need it: one
// live lease per project, ends and listings that fail on demand, and a say
// between a listing and its answer.
type orphaned struct {
	*hooked
	listErr error
	listed  func()
}

func (o *orphaned) List(ctx context.Context) ([]systemleases.Lease, error) {
	l, err := o.hooked.List(ctx)
	if o.listErr != nil {
		return l, o.listErr
	}
	if o.listed != nil {
		o.listed()
	}
	return l, err
}

// orphans puts it in front of the fixture's leases; the clock is at's.
func (f *fixture) orphans(at *time.Time) *orphaned {
	o := &orphaned{hooked: f.hook()}
	o.create = func(r systemleases.Request) (*systemleases.Lease, error) {
		held, _ := f.leases.List(bg)
		for _, l := range held {
			if l.OwnerRef == r.ProjectID && l.State != systemleases.Ended {
				return nil, &systemleases.Refused{Status: 409, Code: "LEASE_EXISTS", Message: "holds a live lease already"}
			}
		}
		return f.leases.Create(bg, r)
	}
	f.svc.Leases = o
	*at = time.Now()
	f.env.Deps.Now = func() time.Time { return *at }
	return o
}

// orphan is a live lease of p-alpha's desk, asked for at.
func (f *fixture) orphan(at time.Time) *systemleases.Lease {
	l := &systemleases.Lease{ID: orphanID, OwnerApp: systemleases.OwnerApp, OwnerRef: "p-alpha",
		WorkKey: systemleases.WorkKey("p-alpha"), SlotType: systemleases.SlotType, State: systemleases.Running, RequestedAt: at}
	if f.leases.Leases == nil {
		f.leases.Leases = map[string]*systemleases.Lease{}
		f.leases.Specs = map[string]systemleases.Spec{}
	}
	f.leases.Leases[l.ID] = l
	return l
}

// A desk removed while qits-system could not end its lease leaves the lease
// behind, and the project's next desk is refused. The keeper ends it once it
// is older than the grace and two passes found it, asks again when that end
// fails, and the next desk starts (qits-4627).
func TestALeaseARemovalLeftIsEndedAndTheNextDeskStarts(t *testing.T) {
	f := setup(t, owned)
	var now time.Time
	o := f.orphans(&now)
	f.leases.State = systemleases.Running
	f.container("POST", "/ensure")
	left := f.lease()
	o.endErr = errors.New("qits-system restarts")
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || f.row().LeaseID != nil {
		t.Fatal("the lease left over refuses the next desk", got)
	}
	o.endErr = nil

	now = now.Add(desk.LeaseGrace - time.Minute)
	f.svc.Pass(bg)
	f.svc.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal("a lease within the grace is left alone")
	}
	now = now.Add(2 * time.Minute)
	f.svc.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal("one pass is not enough")
	}
	o.endErr = errors.New("still down")
	f.svc.Pass(bg)
	if !strings.Contains(f.log.String(), "could not end a desk lease no desk holds; the next pass asks again") {
		t.Fatal(f.log.String())
	}
	o.endErr = nil
	f.svc.Pass(bg)
	if !slices.Equal(f.leases.Ended, []string{left}) || !strings.Contains(f.leases.Reasons[left], "no front desk") {
		t.Fatal(f.leases.Ended, f.leases.Reasons)
	}
	if line := f.logged("ended a desk lease no desk holds"); !strings.Contains(line, "project=p-alpha") ||
		!strings.Contains(line, "lease="+left) || !strings.Contains(line, "age=11m") {
		t.Fatal(line)
	}
	f.svc.Pass(bg)
	if got := f.container("GET", ""); got["runtimeStatus"] != "RUNNING" || f.lease() == left || f.leases.Created != 2 {
		t.Fatal("the next desk starts", got)
	}
	f.svc.Pass(bg)
	if len(f.leases.Ended) != 1 || len(f.leases.Purged) != 0 {
		t.Fatal("the new desk and the work volume stay", f.leases.Ended, f.leases.Purged)
	}
}

// logged is the log's first line that says what.
func (f *fixture) logged(what string) string {
	for _, line := range strings.Split(f.log.String(), "\n") {
		if strings.Contains(line, "\""+what+"\"") {
			return line
		}
	}
	return ""
}

// A restart: the process that asked for the lease died before it recorded
// it. The next process knows the lease only by qits-system's listing: it
// takes the age from there, and two passes of its own.
func TestALeaseAStartNeverRecordedIsEndedAfterARestart(t *testing.T) {
	f := setup(t, owned)
	var now time.Time
	o := f.orphans(&now)
	f.container("POST", "/ensure")
	f.container("POST", "/stop")
	f.leases.Ended = nil
	l := f.orphan(now)
	f.sql("update front_desk set token_id = 'tok-lost'")
	f.svc.Pass(bg)

	restarted := desk.Attach(f.env.Deps, o)
	restarted.Pass(bg)
	restarted.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal("another process may be recording it")
	}
	now = now.Add(desk.LeaseGrace + time.Second)
	again := desk.Attach(f.env.Deps, o)
	again.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal("a new process counts its own passes")
	}
	again.Pass(bg)
	if !slices.Equal(f.leases.Ended, []string{l.ID}) {
		t.Fatal(f.leases.Ended)
	}
}

// A lease a desk row holds is never ended by the pass, whatever the row and
// the lease say; nor is one a start is recording now.
func TestALeaseOfADeskIsNeverEndedAsLeftOver(t *testing.T) {
	for name, row := range map[string]string{
		"queued":   "lease_id = '" + orphanID + "', desired = 'RUNNING', reported_state = 'QUEUED'",
		"running":  "lease_id = '" + orphanID + "', desired = 'RUNNING', reported_state = 'RUNNING'",
		"stopping": "lease_id = '" + orphanID + "', desired = 'STOPPED', last_demand_at = null, reported_state = 'ENDING'",
		"rolling":  "lease_id = '" + orphanID + "', desired = 'RUNNING', roll_requested_at = now(), spec_hash = 'old'",
		"failed":   "lease_id = '" + orphanID + "', desired = 'RUNNING', failure_detail = 'x'",
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, owned)
			var now time.Time
			f.orphans(&now)
			f.sql("insert into front_desk (project_id, last_demand_at) values ('p-alpha', now())")
			f.sql("update front_desk set " + row)
			f.orphan(now.Add(-time.Hour))
			for range 3 {
				f.svc.Pass(bg)
			}
			// A desk no longer wanted ends its lease itself, without a reason.
			if f.leases.Reasons[orphanID] != "" || strings.Contains(f.log.String(), "a desk lease no desk holds") {
				t.Fatal(f.leases.Reasons, f.log.String())
			}
			if name != "stopping" && (len(f.leases.Ended) != 0 || f.lease() != orphanID) {
				t.Fatal(f.leases.Ended)
			}
		})
	}
	t.Run("being recorded", func(t *testing.T) {
		f := setup(t, owned)
		var now time.Time
		o := f.orphans(&now)
		f.orphan(now.Add(-time.Hour))
		// The other process stored its token and waits to record the lease.
		o.listed = func() { f.sql("update front_desk set token_id = 'tok-start'") }
		f.sql("insert into front_desk (project_id, desired, last_demand_at) values ('p-alpha', 'RUNNING', now())")
		for range 3 {
			f.svc.Pass(bg)
		}
		if len(f.leases.Ended) != 0 {
			t.Fatal(f.leases.Ended)
		}
	})
}

// The leases are read before the desks: a desk that records its lease in
// between holds it.
func TestADeskLeasedDuringThePassHoldsItsLease(t *testing.T) {
	f := setup(t, owned)
	var now time.Time
	o := f.orphans(&now)
	f.orphan(now.Add(-time.Hour))
	f.svc.Pass(bg)
	o.listed = func() {
		f.sql("insert into front_desk (project_id, desired, lease_id) values ('p-alpha', 'STOPPED', '" + orphanID + "')")
	}
	f.svc.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal(f.leases.Ended)
	}
}

// Only a lease that is surely a desk lease of this service, live and of a
// known age, is ended.
func TestTheLeasesOfOthersAreLeftAlone(t *testing.T) {
	for name, change := range map[string]func(l *systemleases.Lease){
		"another service":   func(l *systemleases.Lease) { l.OwnerApp = "qits-workspaces-goservice" },
		"the Java service":  func(l *systemleases.Lease) { l.OwnerApp = "qits-projects" },
		"no owner":          func(l *systemleases.Lease) { l.OwnerApp = "" },
		"another slot":      func(l *systemleases.Lease) { l.SlotType = systemleases.WorkspaceSlot },
		"no slot":           func(l *systemleases.Lease) { l.SlotType = "" },
		"another volume":    func(l *systemleases.Lease) { l.WorkKey = "agent-p-alpha" },
		"another's volume":  func(l *systemleases.Lease) { l.WorkKey = systemleases.WorkKey("p-beta") },
		"no owner ref":      func(l *systemleases.Lease) { l.OwnerRef, l.WorkKey = "", systemleases.WorkKey("") },
		"no age":            func(l *systemleases.Lease) { l.RequestedAt = time.Time{} },
		"younger":           func(l *systemleases.Lease) { l.RequestedAt = l.RequestedAt.Add(time.Hour) },
		"in the future":     func(l *systemleases.Lease) { l.RequestedAt = l.RequestedAt.Add(24 * time.Hour) },
		"ending":            func(l *systemleases.Lease) { l.State = systemleases.Ending },
		"ended":             func(l *systemleases.Lease) { l.State = systemleases.Ended },
		"an unknown state":  func(l *systemleases.Lease) { l.State = systemleases.Unknown },
		"no readable lease": func(l *systemleases.Lease) { l.ID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, owned)
			var now time.Time
			f.orphans(&now)
			change(f.orphan(now.Add(-time.Hour)))
			for range 3 {
				f.svc.Pass(bg)
			}
			if len(f.leases.Ended) != 0 {
				t.Fatal(f.leases.Ended)
			}
		})
	}
}

// A pass that could not read the leases or the desks ends nothing, and the
// two passes start again after it.
func TestAFailedReadEndsNoLease(t *testing.T) {
	f := setup(t, owned)
	var now time.Time
	o := f.orphans(&now)
	f.orphan(now.Add(-time.Hour))
	for _, c := range []struct {
		name        string
		fail, clear func()
	}{
		{"the leases", func() { o.listErr = errors.New("cut short") }, func() { o.listErr = nil }},
		{"the desks", func() { f.sql("alter table front_desk rename to front_desk_gone") },
			func() { f.sql("alter table front_desk_gone rename to front_desk") }},
		{"the desks, after the leases", func() { o.listed = func() { f.sql("alter table front_desk rename to front_desk_gone") } },
			func() { o.listed = nil; f.sql("alter table front_desk_gone rename to front_desk") }},
		{"a database without its data", func() { f.sql("alter table project rename to project_gone; create table project (like project_gone)") },
			func() { f.sql("drop table project; alter table project_gone rename to project") }},
	} {
		f.svc.Pass(bg)
		c.fail()
		f.svc.Pass(bg)
		if len(f.leases.Ended) != 0 {
			t.Fatal(c.name, f.leases.Ended)
		}
		c.clear()
	}
	f.svc.Pass(bg)
	if len(f.leases.Ended) != 0 {
		t.Fatal("the count starts again", f.leases.Ended)
	}
	f.svc.Pass(bg)
	if !slices.Equal(f.leases.Ended, []string{orphanID}) {
		t.Fatal(f.leases.Ended)
	}
}
