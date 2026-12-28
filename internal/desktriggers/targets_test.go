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
		"offline since 10:04Z | connection DISCONNECTED",
		"online (upgrading from v2 to v3) since 10:05Z | connection UPGRADING",
		"offline since 2026-12-08T10:06Z | connection DISCONNECTED")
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
		"offline since 09:45Z | connection DISCONNECTED",
		"entered maintenance until 09:55Z (\"disk swap\"; ad hoc by alice; running leases drain): being offline until then is"+
			" not an outage | maintenance until 2026-12-08T09:55:00Z: disk swap",
		"online since 09:52Z (runner v1): in maintenance (\"disk swap\", until 09:55Z), taking no new leases | connection CONNECTED",
		"offline since 09:56Z | connection DISCONNECTED")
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
