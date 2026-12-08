package desk_test

import (
	"encoding/json"
	"testing"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// qits-system's TargetLeaseChanged reaches the desk that holds the lease,
// only when the desks are owned (Java TargetLeaseEvents.onEvent); another
// slot type, an unreadable or unknown lease, and an unattached service
// change nothing.
func TestTheLeaseListener(t *testing.T) {
	for _, owned := range []bool{true, false} {
		f := setup(t, ownedIf(owned))
		if owned {
			f.container("POST", "/ensure")
		} else {
			f.sql("insert into front_desk (project_id, lease_id, reported_state) values ('p-alpha', '1ea5e000-0000-4000-8000-000000000001', 'QUEUED')")
		}
		id := f.lease()
		l := desk.LeaseListener(func() *desk.Service { return f.svc })
		if l.ConsumerID != desk.LeaseConsumerID || len(l.Names) != 1 || l.Names[0] != "TargetLeaseChanged" {
			t.Fatal(l)
		}
		on := func(payload map[string]any) {
			raw, _ := json.Marshal(payload)
			if err := l.Handle(bg, nil, eventstream.Frame{Name: "TargetLeaseChanged", Payload: string(raw)}); err != nil {
				t.Fatal(err)
			}
		}
		target := "00000000-0000-4000-8000-0000000000aa"
		on(map[string]any{"leaseId": id, "slotType": "WORKSPACE", "state": "RUNNING"})
		on(map[string]any{"leaseId": "not-a-uuid", "slotType": "DESK", "state": "RUNNING"})
		on(map[string]any{"leaseId": "00000000-0000-4000-8000-0000000000ff", "slotType": "DESK", "state": "RUNNING"})
		raw := eventstream.Frame{Payload: "{"}
		if err := l.Handle(bg, nil, raw); err != nil {
			t.Fatal(err)
		}
		if got := text(f.row().ReportedState); got == systemleases.Running {
			t.Fatal("changed by another lease's event")
		}
		on(map[string]any{"leaseId": " " + id + " ", "slotType": "DESK", "state": "running", "targetId": target})
		row := f.row()
		if owned != (text(row.ReportedState) == systemleases.Running && text(row.TargetID) == target) {
			t.Fatalf("owned %v: %v %v", owned, text(row.ReportedState), text(row.TargetID))
		}
		none := desk.LeaseListener(func() *desk.Service { return nil })
		if err := none.Handle(bg, nil, eventstream.Frame{Payload: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
}

func ownedIf(on bool) func(f *fixture) func(*app.Deps) {
	if on {
		return owned
	}
	return func(*fixture) func(*app.Deps) { return func(*app.Deps) {} }
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
