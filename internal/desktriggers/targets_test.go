package desktriggers_test

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const proof = "0b5e0000-0000-4000-8000-000000000001"

func connection(state, version, upgradingTo, at string) map[string]any {
	return map[string]any{"targetId": proof, "targetName": "ws-proof", "connected": state == "CONNECTED",
		"connectionState": state, "runnerVersion": version, "upgradingTo": upgradingTo, "occurredAt": at}
}

func maintenanceStarted(reason, until, at string) map[string]any {
	m := map[string]any{"targetId": proof, "targetName": "ws-proof", "kind": "AD_HOC", "reason": reason,
		"startedAt": at, "startedBy": "alice", "leases": "DRAIN", "occurredAt": at}
	if until != "" {
		m["until"] = until
	}
	return m
}

func maintenanceEnded(by, at string) map[string]any {
	m := map[string]any{"targetId": proof, "targetName": "ws-proof", "startedAt": "2026-12-08T09:00:00Z",
		"endedAt": at, "occurredAt": at}
	if by != "" {
		m["endedBy"] = by
	}
	return m
}

// told is what the project's desk is told about targets, in the order
// admitted: "<label> | <cause>".
func (f *fixture) told(projectID string) []string {
	f.t.Helper()
	var out []string
	for _, w := range f.windows(projectID) {
		for _, l := range f.lines(w.ID) {
			if l.Source != "target-connectivity" {
				continue
			}
			if l.ItemRef != "ws-proof" || text(l.ItemID) != proof {
				f.t.Fatalf("%s %s", l.ItemRef, text(l.ItemID))
			}
			out = append(out, text(l.Label)+" | "+text(l.Cause))
		}
	}
	return out
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A flip of whether a target is reachable is a line for each delivery
// project; an upgrade is no offline/online pair.
func TestTargetConnectivity(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	if err := f.q().InsertProject(bg, store.InsertProjectParams{ID: "p2", Name: "beta", Slug: "beta"}); err != nil {
		t.Fatal(err)
	}
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:58:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T10:01:00Z"))
	f.on("TargetConnectionChanged", connection("UPGRADING", "v1", "v2", "2026-12-08T10:02:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v2", "", "2026-12-08T10:03:00Z"))
	f.on("TargetConnectionChanged", map[string]any{"targetId": proof, "targetName": "ws-proof", "connected": false,
		"occurredAt": "2026-12-08T10:04:00Z"})
	f.on("TargetConnectionChanged", connection("UPGRADING", "v2", "v3", "2026-12-08T10:05:00Z"))
	f.now = f.now.Add(49 * time.Hour) // read two days on: dated
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v2", "", "2026-12-08T10:06:00Z"))
	f.on("TargetConnectionChanged", map[string]any{"targetName": "nobody", "connectionState": "CONNECTED"})
	same(t, f.told("p1"),
		"offline since 09:58Z | connection DISCONNECTED",
		"online since 10:01Z (runner v1) | connection CONNECTED",
		"offline since 10:04Z (it went or came back 3 times within an hour) | connection DISCONNECTED",
		"online (upgrading from v2 to v3) since 10:05Z (it went or came back 4 times within an hour) | connection UPGRADING",
		"offline since 2026-12-08T10:06Z (it went or came back 5 times within an hour) | connection DISCONNECTED")
	if len(f.windows("p2")) != 0 {
		t.Fatal("delivery off: told")
	}
}

// A disconnect in maintenance is said to be no outage; the start and the
// end are lines of their own.
func TestTargetOfflineInMaintenance(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:00:00Z"))
	f.on("TargetMaintenanceStarted", maintenanceStarted("kernel upgrade", "2026-12-08T18:00:00Z", "2026-12-08T10:00:00Z"))
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T10:05:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v2", "", "2026-12-08T10:20:00Z"))
	f.on("TargetMaintenanceEnded", maintenanceEnded("alice", "2026-12-08T10:30:00Z"))
	same(t, f.told("p1"),
		"online since 09:00Z (runner v1) | connection CONNECTED",
		"entered maintenance until 18:00Z (\"kernel upgrade\"; ad hoc by alice; running leases drain): being offline until then"+
			" is not an outage | maintenance until 2026-12-08T18:00:00Z: kernel upgrade",
		"offline since 10:05Z: in maintenance (\"kernel upgrade\", until 18:00Z), not an outage | connection DISCONNECTED",
		"online since 10:20Z (runner v2): in maintenance (\"kernel upgrade\", until 18:00Z), taking no new leases | connection CONNECTED",
		"left maintenance (ended by alice) | maintenance ended (ended by alice)")
}

// A target still offline when its window ends, or offline after it, is an
// outage.
func TestTargetOfflineAfterItsWindowIsAnOutage(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("TargetMaintenanceStarted", maintenanceStarted("", "", "2026-12-08T09:00:00Z"))
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:05:00Z"))
	f.on("TargetMaintenanceEnded", maintenanceEnded("", "2026-12-08T09:30:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:40:00Z"))
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:45:00Z"))
	// A window whose until passed is over, its end not yet heard.
	f.on("TargetMaintenanceStarted", maintenanceStarted("disk swap", "2026-12-08T09:55:00Z", "2026-12-08T09:50:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:52:00Z"))
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:56:00Z"))
	same(t, f.told("p1"),
		"entered maintenance until cleared by hand (ad hoc by alice; running leases drain): being offline until then is not"+
			" an outage | maintenance until cleared",
		"offline since 09:05Z: in maintenance (until cleared by hand), not an outage | connection DISCONNECTED",
		"left maintenance (time ran out) and is still offline since 09:05Z: an outage | maintenance ended (time ran out)",
		"online since 09:40Z (runner v1) | connection CONNECTED",
		"offline since 09:45Z (it went or came back 3 times within an hour) | connection DISCONNECTED",
		"entered maintenance until 09:55Z (\"disk swap\"; ad hoc by alice; running leases drain): being offline until then is"+
			" not an outage | maintenance until 2026-12-08T09:55:00Z: disk swap",
		"online since 09:52Z (runner v1): in maintenance (\"disk swap\", until 09:55Z), taking no new leases (it went or came back 4 times within an hour) | connection CONNECTED",
		"offline since 09:56Z (it went or came back 5 times within an hour) | connection DISCONNECTED")
}

// After a restart, what the source remembered is read off its own lines:
// a maintenance holds, an upgrade's end is no line, an end while offline is
// an outage.
func TestTargetConnectivityAfterARestart(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:00:00Z"))
	f.on("TargetMaintenanceStarted", maintenanceStarted("kernel upgrade", "2026-12-08T18:00:00Z", "2026-12-08T09:10:00Z"))

	f.s = desktriggers.New(f.env.Deps)
	f.on("TargetConnectionChanged", connection("UPGRADING", "v1", "v2", "2026-12-08T09:20:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v2", "", "2026-12-08T09:21:00Z"))
	f.s = desktriggers.New(f.env.Deps)
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v2", "", "2026-12-08T09:30:00Z"))
	f.s = desktriggers.New(f.env.Deps)
	f.on("TargetMaintenanceEnded", maintenanceEnded("", "2026-12-08T18:00:00Z"))
	got := f.told("p1")
	same(t, got[2:],
		"offline since 09:30Z: in maintenance (\"kernel upgrade\", until 18:00Z), not an outage | connection DISCONNECTED",
		"left maintenance (time ran out) and is still offline since 09:30Z: an outage | maintenance ended (time ran out)")
}

// An event offered again reads as it did the first time, so a line lost to
// a failed admission comes back.
func TestTargetEventOfferedAgain(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:00:00Z"))
	ev := f.frame("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:05:00Z"))
	if err := f.s.OnFrame(bg, ev); err != nil {
		t.Fatal(err)
	}
	f.exec("delete from desk_trigger_event where cause = 'connection DISCONNECTED'")
	if err := f.s.OnFrame(bg, ev); err != nil {
		t.Fatal(err)
	}
	same(t, f.told("p1"), "online since 09:00Z (runner v1) | connection CONNECTED",
		"offline since 09:05Z | connection DISCONNECTED")
}

// Only the newest line about a target holds in a window.
func TestTargetNewestLineHolds(t *testing.T) {
	f := setup(t)
	var src desktriggers.Source
	for _, s := range f.s.Sources {
		if s.ID() == "target-connectivity" {
			src = s
		}
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	line := func(id, target string, minute int) store.DeskTriggerEvent {
		return store.DeskTriggerEvent{ID: id, ItemRef: target, ItemID: &target, OccurredAt: at.Add(time.Duration(minute) * time.Minute)}
	}
	got := src.Resolved(bg, "p1", []store.DeskTriggerEvent{line("a", "t1", 1), line("b", "t1", 3), line("c", "t2", 2),
		line("d", "t1", 2), line("e", "t2", 2)})
	if len(got) != 3 || !got["a"] || !got["d"] || !got["c"] {
		t.Fatal(got)
	}
}

const node = "0b5e0000-0000-4000-8000-000000000001"

func ofNode(more map[string]any) map[string]any {
	m := map[string]any{"nodeId": node, "nodeName": "ws-proof", "maintenance": nil}
	for k, v := range more {
		m[k] = v
	}
	return m
}

func nodeLost(at string) map[string]any { return ofNode(map[string]any{"lastContactAt": at}) }

func nodeBack(since, at string) map[string]any {
	return ofNode(map[string]any{"lostSince": since, "backAt": at})
}

func nodeMaintenance(until, by string) map[string]any {
	return ofNode(map[string]any{"startedAt": "2026-12-08T09:59:00Z", "until": until, "reason": "kernel upgrade", "containers": "stop", "startedBy": by})
}

func nodeMaintenanceOver(by any) map[string]any {
	return ofNode(map[string]any{"endedAt": "2026-12-08T09:59:30Z", "endedBy": by})
}

// The nodes control service alone tells the desk of a lost node (nodes-144).
func TestTheNodesAloneAreHeard(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.now = f.now.Add(time.Second)
	f.on("NodeLost", nodeLost("2026-12-08T09:50:00Z"))
	f.now = f.now.Add(time.Second)
	f.on("NodeBack", nodeBack("2026-12-08T09:50:00Z", "2026-12-08T09:58:00Z"))
	f.now = f.now.Add(time.Second)
	f.on("NodeMaintenanceStarted", nodeMaintenance("2026-12-08T18:00:00Z", "alice"))
	lost := nodeLost("2026-12-08T09:59:00Z")
	lost["maintenance"] = map[string]any{"since": "2026-12-08T09:59:00Z", "until": "2026-12-08T18:00:00Z", "reason": "kernel upgrade"}
	f.now = f.now.Add(time.Second)
	f.on("NodeLost", lost)
	f.now = f.now.Add(time.Second)
	f.on("NodeMaintenanceEnded", nodeMaintenanceOver(nil))
	same(t, f.told("p1"),
		"offline since 09:50Z (switched off, asleep or cut off) | connection (nodes) DISCONNECTED",
		"online since 09:58Z | connection (nodes) CONNECTED",
		"entered maintenance until 18:00Z (\"kernel upgrade\"; by alice; its containers are stopped): being offline until then"+
			" is not an outage | maintenance (nodes) until 2026-12-08T18:00:00Z: kernel upgrade",
		"offline since 09:59Z: in maintenance (\"kernel upgrade\", until 18:00Z), not an outage (it went or came back 3 times within an hour) | connection (nodes) DISCONNECTED",
		"left maintenance (time ran out) and is still offline since 09:59Z: an outage | maintenance (nodes) ended (time ran out)")
}

// While both services tell of a machine, each thing is one line, in whatever
// order they tell it, and also when this service restarts between any two.
func TestBothServicesTellItOnce(t *testing.T) {
	type said struct {
		name    string
		payload map[string]any
	}
	system := []said{
		{"TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:50:00Z")},
		{"TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:58:00Z")},
		{"TargetMaintenanceStarted", maintenanceStarted("kernel upgrade", "2026-12-08T18:00:00Z", "2026-12-08T09:59:00Z")},
		{"TargetMaintenanceEnded", maintenanceEnded("alice", "2026-12-08T09:59:30Z")},
	}
	nodes := []said{
		{"NodeLost", nodeLost("2026-12-08T09:50:00Z")},
		{"NodeBack", nodeBack("2026-12-08T09:50:00Z", "2026-12-08T09:58:00Z")},
		{"NodeMaintenanceStarted", nodeMaintenance("2026-12-08T18:00:20Z", "alice")},
		{"NodeMaintenanceEnded", nodeMaintenanceOver("alice")},
	}
	for name, first := range map[string][2][]said{"qits-system first": {system, nodes}, "nodes control first": {nodes, system}} {
		for _, restart := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", with restarts"}[restart], func(t *testing.T) {
				f := setup(t)
				f.project("p1", "qits")
				var got []string
				for i := range system {
					for _, service := range first {
						f.now = f.now.Add(time.Second)
						if restart {
							f.s = desktriggers.New(f.env.Deps)
						}
						payload := service[i].payload
						if _, ok := payload["occurredAt"]; ok {
							payload["occurredAt"] = f.now.Format(time.RFC3339)
						}
						f.on(service[i].name, payload)
					}
				}
				for _, l := range f.told("p1") {
					got = append(got, strings.Replace(strings.SplitN(strings.SplitN(l, " | ", 2)[1], ":", 2)[0], "(nodes) ", "", 1))
				}
				same(t, got, "connection DISCONNECTED", "connection CONNECTED", "maintenance until 2026-12-08T18", "maintenance ended (ended by alice)")
			})
		}
	}
}

// A machine is back when both say so, and a maintenance is over when neither
// has one.
func TestTheLongerWordOfTwoServicesHolds(t *testing.T) {
	at := func(clock string) time.Time {
		when, err := time.Parse(time.RFC3339, "2026-12-08T"+clock+":00Z")
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	f := setup(t)
	f.now = at("09:00")
	f.project("p1", "qits")
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:00:00Z"))
	f.now = at("09:10")
	f.on("NodeLost", nodeLost("2026-12-08T09:10:00Z"))
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:20:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v1", "", "2026-12-08T09:30:00Z"))
	f.now = at("09:40")
	f.on("NodeBack", nodeBack("2026-12-08T09:10:00Z", "2026-12-08T09:40:00Z"))
	f.on("TargetMaintenanceStarted", maintenanceStarted("disk", "2026-12-08T12:00:00Z", "2026-12-08T09:45:00Z"))
	f.now = at("09:46")
	f.on("NodeMaintenanceStarted", nodeMaintenance("2026-12-08T18:00:00Z", "alice"))
	f.on("TargetMaintenanceEnded", maintenanceEnded("alice", "2026-12-08T09:50:00Z"))
	f.now = at("09:55")
	f.on("NodeMaintenanceEnded", nodeMaintenanceOver("alice"))
	var got []string
	for _, l := range f.told("p1") {
		got = append(got, strings.SplitN(l, " (", 2)[0])
	}
	same(t, got, "online since 09:00Z", "offline since 09:10Z", "online since 09:40Z",
		"entered maintenance until 12:00Z", "entered maintenance until 18:00Z", "left maintenance")
}

// A kill for memory that both services tell of is one line: the nodes control
// service names what was killed.
func TestAKillForMemoryIsToldOnce(t *testing.T) {
	kill := func(id string, at string) map[string]any {
		return map[string]any{"nodeId": node, "nodeName": "ws-proof", "containerId": id, "reference": "desk", "serviceId": nil, "serviceName": nil,
			"consumer": "qits-workspaces", "memoryMb": 512, "runs": false, "killedAt": at}
	}
	target := func(delta int, at string) map[string]any {
		return map[string]any{"targetId": proof, "targetName": "ws-proof", "delta": delta, "projectIds": []string{"p1"}, "occurredAt": at}
	}
	lines := func(f *fixture) (out []string) {
		for _, w := range f.windows("p1") {
			for _, l := range f.lines(w.ID) {
				out = append(out, l.ItemRef+": "+text(l.Label))
			}
		}
		return out
	}
	const ofNode = `node ws-proof: the out-of-memory killer killed the container c1 ("desk") of qits-workspaces, which may use 512 MiB`
	const ofTarget = "target ws-proof: the out-of-memory killer killed 1 process"

	f := setup(t)
	f.project("p1", "qits")
	f.on("NodeContainerOomKilled", kill("c1", "2026-12-08T09:50:00Z"))
	f.on("TargetOomKilled", target(1, "2026-12-08T09:51:00Z"))
	same(t, lines(f), ofNode)
	f.on("TargetOomKilled", target(1, "2026-12-08T09:58:00Z")) // another one
	same(t, lines(f), ofNode, ofTarget)

	f = setup(t)
	f.project("p1", "qits")
	f.on("TargetOomKilled", target(1, "2026-12-08T09:50:00Z"))
	f.on("NodeContainerOomKilled", kill("c1", "2026-12-08T09:49:00Z"))
	same(t, lines(f), ofTarget)

	f = setup(t)
	f.project("p1", "qits")
	f.on("NodeContainerOomKilled", kill("c1", "2026-12-08T09:50:00Z"))
	f.on("TargetOomKilled", target(3, "2026-12-08T09:51:00Z")) // more than the one
	if got := lines(f); len(got) != 2 {
		t.Fatal(got)
	}
}

// A node that was renamed is still the target of the same id, also after a restart.
func TestARenamedNodeIsTheSameMachine(t *testing.T) {
	for _, restart := range []bool{false, true} {
		f := setup(t)
		f.project("p1", "qits")
		f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:50:00Z"))
		f.on("TargetOomKilled", map[string]any{"targetId": proof, "targetName": "ws-proof", "delta": 1, "projectIds": []string{"p1"},
			"occurredAt": "2026-12-08T09:50:00Z"})
		if restart {
			f.s = desktriggers.New(f.env.Deps)
		}
		lost := nodeLost("2026-12-08T09:50:00Z")
		lost["nodeName"] = "attic"
		f.on("NodeLost", lost)
		f.on("NodeContainerOomKilled", map[string]any{"nodeId": node, "nodeName": "attic", "containerId": "c1", "killedAt": "2026-12-08T09:50:30Z"})
		if n := len(f.lines(f.only("p1").ID)); n != 2 {
			t.Fatalf("restart %v: %d lines", restart, n)
		}
	}
}

// labels are the lines about targets, without what is in brackets.
func (f *fixture) labels() (out []string) {
	f.t.Helper()
	for _, w := range f.windows("p1") {
		for _, l := range f.lines(w.ID) {
			if l.Source == "target-connectivity" {
				out = append(out, l.ItemRef+" "+strings.SplitN(text(l.Label), " (", 2)[0])
			}
		}
	}
	return out
}

func hour(t *testing.T, clock string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, "2026-12-08T"+clock+":00Z")
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// qits-system went silent while a machine was offline and in maintenance
// there: from then on the nodes control service is heard, also after a restart.
func TestANewerWordOfTheNodesWins(t *testing.T) {
	for _, restart := range []bool{false, true} {
		f := setup(t)
		f.now = hour(t, "09:00")
		f.project("p1", "qits")
		on := func(clock, name string, payload map[string]any) {
			if restart {
				f.s = desktriggers.New(f.env.Deps)
			}
			f.now = hour(t, clock)
			f.on(name, payload)
		}
		on("09:00", "TargetMaintenanceStarted", maintenanceStarted("disk", "", "2026-12-08T09:00:00Z")) // until cleared, which nobody does
		on("09:01", "TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:01:00Z"))
		on("09:06", "NodeLost", nodeLost("2026-12-08T09:01:00Z"))
		on("11:00", "NodeBack", nodeBack("2026-12-08T09:01:00Z", "2026-12-08T11:00:00Z"))
		on("13:00", "NodeLost", nodeLost("2026-12-08T12:55:00Z"))
		on("15:00", "NodeMaintenanceStarted", nodeMaintenance("2026-12-08T18:00:00Z", "alice"))
		on("16:00", "NodeMaintenanceEnded", nodeMaintenanceOver("alice"))
		same(t, f.labels(), "ws-proof entered maintenance until cleared by hand", "ws-proof offline since 09:01Z: in maintenance",
			"ws-proof online since 11:00Z", "ws-proof offline since 12:55Z", "ws-proof entered maintenance until 18:00Z", "ws-proof left maintenance")
	}
}

// Only the runner was offline, for hours: a loss of the machine is news.
func TestALossAfterAnOldWordOfQitsSystem(t *testing.T) {
	f := setup(t)
	f.now = hour(t, "09:00")
	f.project("p1", "qits")
	f.on("TargetConnectionChanged", connection("DISCONNECTED", "v1", "", "2026-12-08T09:00:00Z"))
	f.now = hour(t, "13:00")
	f.on("NodeLost", nodeLost("2026-12-08T12:55:00Z"))
	same(t, f.labels(), "ws-proof offline since 09:00Z", "ws-proof offline since 12:55Z")
}

// A name that passes to another node does not hide the loss of that one, in
// memory or after a restart, and each keeps its line in the message.
func TestTwoNodesOfOneNameAreTwoMachines(t *testing.T) {
	for _, restart := range []bool{false, true} {
		f := setup(t)
		f.now = hour(t, "09:00")
		f.project("p1", "qits")
		f.on("NodeLost", nodeLost("2026-12-08T08:55:00Z"))
		if restart {
			f.s = desktriggers.New(f.env.Deps)
		}
		f.now = hour(t, "09:02")
		second := nodeLost("2026-12-08T08:57:00Z")
		second["nodeId"] = "0b5e0000-0000-4000-8000-000000000002"
		f.on("NodeLost", second)
		same(t, f.labels(), "ws-proof offline since 08:55Z", "ws-proof offline since 08:57Z")
		for _, s := range f.s.Sources {
			if s.ID() == "target-connectivity" {
				if gone := s.Resolved(bg, "p1", f.lines(f.only("p1").ID)); len(gone) != 0 {
					t.Fatal(gone)
				}
			}
		}
	}
}

// After a restart the upgrade of a runner does not bring back a node that only
// the nodes control service has lost.
func TestAnUpgradeAfterARestartIsNoReturn(t *testing.T) {
	f := setup(t)
	f.now = hour(t, "09:00")
	f.project("p1", "qits")
	f.on("NodeLost", nodeLost("2026-12-08T08:55:00Z"))
	f.s = desktriggers.New(f.env.Deps)
	f.on("TargetConnectionChanged", connection("UPGRADING", "v1", "v2", "2026-12-08T09:01:00Z"))
	f.on("TargetConnectionChanged", connection("CONNECTED", "v2", "", "2026-12-08T09:02:00Z"))
	same(t, f.labels(), "ws-proof offline since 08:55Z")
}

// A laptop that wakes and sleeps every few minutes: there and back at once,
// then one message in 30 minutes, with the last word and the count.
func TestAMachineThatComesAndGoes(t *testing.T) {
	f := setup(t)
	f.now = hour(t, "09:00")
	f.project("p1", "qits")
	start := f.now
	pass := func() {
		taken := f.now
		f.p.reading = desktriggers.Reading{TakenAt: &taken}
		f.pass(time.Minute)
	}
	for i := range 11 { // a change every six minutes, until 10:00
		at := start.Add(time.Duration(i) * 6 * time.Minute)
		f.now = at
		if i%2 == 0 {
			f.on("NodeLost", nodeLost(at.Format(time.RFC3339)))
		} else {
			f.on("NodeBack", nodeBack("", at.Format(time.RFC3339)))
		}
		for range 6 {
			pass()
		}
	}
	for range 60 {
		pass()
	}
	var got []string
	for _, m := range f.p.prompts {
		for _, l := range strings.Split(m, "\n") {
			if strings.Contains(l, "ws-proof") {
				got = append(got, l)
			}
		}
	}
	t.Log(strings.Join(got, "\n"))
	if len(got) != 4 || !strings.Contains(got[0], "offline since 09:00Z") || !strings.Contains(got[1], "online since 09:06Z") ||
		!strings.Contains(got[2], "came back") || !strings.Contains(got[3], "offline since 10:00Z") || !strings.Contains(got[3], "came back 11 times within an hour") {
		t.Fatalf("%d", len(got))
	}
}
