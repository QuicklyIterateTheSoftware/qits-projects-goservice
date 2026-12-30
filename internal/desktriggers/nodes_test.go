package desktriggers_test

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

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

// told is what the project's desk is told about nodes, in the order
// admitted: "<label> | <cause>".
func (f *fixture) told(projectID string) []string {
	f.t.Helper()
	var out []string
	for _, w := range f.windows(projectID) {
		for _, l := range f.lines(w.ID) {
			if l.Source != "target-connectivity" {
				continue
			}
			if l.ItemRef != "ws-proof" || text(l.ItemID) != node {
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

func hour(t *testing.T, clock string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, "2026-12-08T"+clock+":00Z")
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// at offers an event of that time of the day. A window keeps a line of the same
// words once, so an event that is to be told only once must read differently the
// second time: else the test passes without the source's own check.
func (f *fixture) at(clock, name string, payload map[string]any) {
	f.t.Helper()
	f.now = hour(f.t, clock)
	f.on(name, payload)
}

// Lost, back, and both in a maintenance (nodes-144).
func TestTheNodesAreHeard(t *testing.T) {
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

// The desk hears nothing of qits-system any more (qits-6007).
func TestQitsSystemIsNotHeard(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	about := map[string]any{"targetId": node, "targetName": "ws-proof", "connected": false, "connectionState": "DISCONNECTED",
		"delta": 1, "projectIds": []string{"p1"}, "occurredAt": "2026-12-08T09:58:00Z"}
	for _, name := range []string{"TargetConnectionChanged", "TargetMaintenanceStarted", "TargetMaintenanceEnded", "TargetOomKilled"} {
		f.on(name, about)
		for _, s := range f.s.Sources {
			for _, read := range s.Names() {
				if read == name {
					t.Errorf("%s reads %s", s.ID(), name)
				}
			}
		}
	}
	if n := len(f.windows("p1")); n != 0 {
		t.Fatalf("%d windows", n)
	}
}

// A second project is told nothing, a loss of days ago is dated, and each
// change is counted.
func TestNodeConnectivity(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	if err := f.q().InsertProject(bg, store.InsertProjectParams{ID: "p2", Name: "beta", Slug: "beta"}); err != nil {
		t.Fatal(err)
	}
	f.at("09:58", "NodeLost", nodeLost("2026-12-08T09:55:00Z"))
	f.at("09:59", "NodeLost", nodeLost("2026-12-08T09:56:00Z")) // told already
	f.at("10:01", "NodeBack", nodeBack("", "2026-12-08T10:01:00Z"))
	f.at("10:02", "NodeBack", nodeBack("", "2026-12-08T10:02:00Z"))
	f.at("10:07", "NodeLost", nodeLost("2026-12-06T10:00:00Z"))
	f.on("NodeBack", map[string]any{"nodeName": "nobody"})
	same(t, f.told("p1"),
		"offline since 09:55Z (switched off, asleep or cut off) | connection (nodes) DISCONNECTED",
		"online since 10:01Z | connection (nodes) CONNECTED",
		"offline since 2026-12-06T10:00Z (switched off, asleep or cut off) (it went or came back 3 times within an hour) | connection (nodes) DISCONNECTED")
	if len(f.windows("p2")) != 0 {
		t.Fatal("delivery off: told")
	}
}

// A node still offline when its window ends, or offline after it, is an outage.
func TestANodeOfflineAfterItsWindowIsAnOutage(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	during := func(payload map[string]any, until any, reason string) map[string]any {
		payload["maintenance"] = map[string]any{"until": until, "reason": reason}
		return payload
	}
	f.at("08:00", "NodeMaintenanceStarted", nodeMaintenance("", ""))
	f.at("08:05", "NodeLost", during(nodeLost("2026-12-08T08:05:00Z"), nil, ""))
	f.at("08:10", "NodeBack", during(nodeBack("", "2026-12-08T08:10:00Z"), nil, ""))
	f.at("08:15", "NodeLost", during(nodeLost("2026-12-08T08:15:00Z"), nil, ""))
	f.at("08:30", "NodeMaintenanceEnded", nodeMaintenanceOver(nil))
	f.at("08:31", "NodeMaintenanceEnded", nodeMaintenanceOver("bob")) // told already
	f.at("09:40", "NodeBack", nodeBack("", "2026-12-08T09:40:00Z"))
	// A window whose until passed is over, its end not yet heard.
	f.at("09:56", "NodeLost", during(nodeLost("2026-12-08T09:54:00Z"), "2026-12-08T09:55:00Z", "disk swap"))
	same(t, f.told("p1"),
		"entered maintenance until cleared by hand (\"kernel upgrade\"; scheduled; its containers are stopped): being offline until then is not"+
			" an outage | maintenance (nodes) until cleared: kernel upgrade",
		"offline since 08:05Z: in maintenance (until cleared by hand), not an outage | connection (nodes) DISCONNECTED",
		"online since 08:10Z: in maintenance (until cleared by hand), getting no new containers | connection (nodes) CONNECTED",
		"offline since 08:15Z: in maintenance (until cleared by hand), not an outage (it went or came back 3 times within an hour) | connection (nodes) DISCONNECTED",
		"left maintenance (time ran out) and is still offline since 08:15Z: an outage | maintenance (nodes) ended (time ran out)",
		"online since 09:40Z | connection (nodes) CONNECTED",
		"offline since 09:54Z (switched off, asleep or cut off) | connection (nodes) DISCONNECTED")
}

// After a restart, what the source remembered is read off its own lines, those
// of qits-system's events included: what was told is not told again, and an end
// while offline is an outage.
func TestNodeConnectivityAfterARestart(t *testing.T) {
	for _, of := range []string{"", "(nodes) "} {
		f := setup(t)
		f.project("p1", "qits")
		f.stored("w-1", "DELIVERED", "l-1", "target-connectivity", "ws-proof", "offline", "", hour(t, "09:00"), nil)
		f.exec("update desk_trigger_event set item_id = $1, cause = $2", node, "connection "+of+"DISCONNECTED")
		f.at("09:03", "NodeLost", nodeLost("2026-12-08T09:00:00Z"))
		f.at("09:05", "NodeMaintenanceStarted", nodeMaintenance("2026-12-08T09:30:00Z", "alice"))
		f.s = desktriggers.New(f.env.Deps)
		f.at("09:30", "NodeMaintenanceEnded", nodeMaintenanceOver(nil))
		f.s = desktriggers.New(f.env.Deps)
		f.at("09:35", "NodeMaintenanceEnded", nodeMaintenanceOver("bob"))
		f.at("09:40", "NodeBack", nodeBack("", "2026-12-08T09:40:00Z"))
		same(t, f.labels(), "ws-proof entered maintenance until 09:30Z", "ws-proof left maintenance", "ws-proof online since 09:40Z", "ws-proof offline")
	}
}

// A node that called long after the desk was told that it is offline, and is
// lost again, is told as lost, also when nobody told that it was back.
func TestALossAfterACallIsNews(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.at("09:00", "NodeLost", nodeLost("2026-12-08T08:57:00Z"))
	f.at("09:05", "NodeLost", nodeLost("2026-12-08T09:02:00Z"))
	f.at("13:00", "NodeLost", nodeLost("2026-12-08T12:55:00Z"))
	same(t, f.labels(), "ws-proof offline since 08:57Z", "ws-proof offline since 12:55Z")
}

// An event offered again reads as it did the first time, so a line lost to
// a failed admission comes back.
func TestNodeEventOfferedAgain(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	f.at("09:00", "NodeBack", nodeBack("", "2026-12-08T09:00:00Z"))
	f.now = hour(t, "09:05")
	ev := f.frame("NodeLost", nodeLost("2026-12-08T09:02:00Z"))
	for range 2 {
		f.exec("delete from desk_trigger_event where cause = 'connection (nodes) DISCONNECTED'")
		if err := f.s.OnFrame(bg, ev); err != nil {
			t.Fatal(err)
		}
	}
	same(t, f.labels(), "ws-proof online since 09:00Z", "ws-proof offline since 09:02Z")
}

// Only the newest line about a node holds in a window.
func TestNodeNewestLineHolds(t *testing.T) {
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

// What was killed for memory is named (nodes-144): a container by its reference,
// a service by its name, and whether it runs on.
func TestAKillForMemoryIsTold(t *testing.T) {
	kill := func(more map[string]any) map[string]any {
		m := map[string]any{"nodeId": node, "nodeName": "ws-proof", "containerId": nil, "serviceName": nil, "consumer": "qits-workspaces",
			"memoryMb": 512, "runs": false, "killedAt": "2026-12-08T09:50:00Z"}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	f := setup(t)
	f.project("p1", "qits")
	f.on("NodeContainerOomKilled", kill(map[string]any{"containerId": "c1", "reference": "desk"}))
	f.on("NodeContainerOomKilled", kill(map[string]any{"serviceName": "shop", "runs": true, "killedAt": "2026-12-08T09:51:00Z"}))
	f.on("NodeContainerOomKilled", kill(map[string]any{"nodeId": "", "nodeName": ""}))
	var got []string
	for _, l := range f.lines(f.only("p1").ID) {
		if text(l.ProjectID) != "p1" || text(l.Cause) != "oom "+node[:8] {
			t.Fatalf("%+v", l)
		}
		got = append(got, l.ItemRef+": "+text(l.Label))
	}
	same(t, got, `node ws-proof: the out-of-memory killer killed the container c1 ("desk") of qits-workspaces, which may use 512 MiB`,
		"node ws-proof: the out-of-memory killer killed a process in the service shop of qits-workspaces, which may use 512 MiB; it runs on")
}

// labels are the lines about nodes, without what is in brackets.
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
