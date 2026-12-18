package desktriggers_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The switch: off builds nothing and registers no listener, and its sweep
// runs nothing; on registers the one listener, reading this service's own
// events under its prefix and the others' bare, from the head of the log.
func TestTheDesksSwitch(t *testing.T) {
	f := setup(t)
	s, l := desktriggers.Own(f.env.Deps, false)
	if s != nil || l != nil {
		t.Fatalf("off: %v %v", s, l)
	}
	s.Keep(bg, time.Millisecond) // a nil Service returns at once
	f.env.Deps.Config.EventPrefix = "shadow."
	s, l = desktriggers.Own(f.env.Deps, true)
	if s == nil || len(l) != 1 || l[0].ConsumerID != desktriggers.ConsumerID || l[0].ReplayFromEpoch || l[0].Selects != nil {
		t.Fatalf("on: %+v", l)
	}
	want := []string{"DeskWaitClosed", "shadow.EntityTransitioned", "ApprovalRequirementChanged", "shadow.EntityCommented",
		"ReleaseRequestThreadCommented", "ReleaseRequestStateChanged", "TargetOomKilled", "ErrorIssueOpened", "ReleaseRequestStalled", "AgentWaitClosed",
		"TargetConnectionChanged",
		"TargetMaintenanceStarted", "TargetMaintenanceEnded", "AgentObsolete", "AgentRemoved"}
	if !slices.Equal(l[0].Names, want) {
		t.Fatal(l[0].Names)
	}
	// The handler reads the prefixed name as the bare one.
	f.project("p1", "alpha")
	ev := f.frame("shadow.EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	if err := l[0].Handle(bg, nil, ev); err != nil {
		t.Fatal(err)
	}
	if w := f.only("p1"); w.State != "OPEN" || len(f.lines(w.ID)) != 1 {
		t.Fatal(w)
	}
	// A foreign event that only looks prefixed stays as it is.
	if err := l[0].Handle(bg, nil, f.frame("shadow.TargetOomKilled", map[string]any{})); err != nil {
		t.Fatal(err)
	}
}

// The defaults, and settings that override them.
func TestTheSettings(t *testing.T) {
	f := setup(t)
	if f.s.Window != desktriggers.DefaultWindow || f.s.GiveUp != desktriggers.DefaultGiveUp ||
		f.s.ConfirmWithin != desktriggers.DefaultConfirmWithin {
		t.Fatalf("%+v", f.s)
	}
	f.env.Deps.Config.Desk.TriggerWindow = time.Minute
	f.env.Deps.Config.Desk.TriggerGiveUp = time.Hour
	f.env.Deps.Config.Desk.TriggerConfirmWithin = time.Second
	s := desktriggers.New(f.env.Deps)
	if s.Window != time.Minute || s.GiveUp != time.Hour || s.ConfirmWithin != time.Second {
		t.Fatalf("%+v", s)
	}
	var order []int
	for _, src := range s.Sources {
		order = append(order, src.Order())
	}
	if !slices.IsSorted(order) {
		t.Fatal(order)
	}
}

// The drops (Java DeskTriggerListener.admissible): an unknown project, a
// project with delivery off, and what the desk caused itself; a wait the
// desk declared is admitted all the same.
func TestTheDrops(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	if err := f.q().InsertProject(bg, store.InsertProjectParams{ID: "p2", Name: "beta", Slug: "beta"}); err != nil {
		t.Fatal(err)
	}
	f.on("EntityTransitioned", verified("nope", 1, "x", "dana"))
	f.on("TargetOomKilled", map[string]any{"targetName": "lab", "delta": 1, "projectIds": []string{"nope"}})
	f.on("EntityTransitioned", verified("p2", 1, "x", "dana"))
	if len(f.windows("p2")) != 0 {
		t.Fatal("delivery off")
	}
	f.exec("insert into front_desk (project_id, delivery_token_subject, session_token_subject, token_subject) values ('p1', 'sub-d', 'sub-s', 'sub-t')")
	for _, by := range []string{"sub-d", "sub-s", "sub-t"} {
		f.on("EntityTransitioned", verified("p1", 1, "x", by))
	}
	if len(f.windows("p1")) != 0 {
		t.Fatal("caused by the desk")
	}
	wait := map[string]any{"waitId": "w-1", "projectId": "beta", "label": "ci", "state": "MATCHED", "turn": "Go on."}
	f.on("DeskWaitClosed", wait)
	w := f.only("p2")
	if !w.ClosesAt.Equal(f.now) || len(f.lines(w.ID)) != 1 {
		t.Fatal("a wait is admitted with delivery off and closes its window at once", w)
	}
	f.on("EntityTransitioned", verified("p1", 1, "x", "sub-other"))
	if len(f.windows("p1")) != 1 {
		t.Fatal("somebody else's move is admitted")
	}
	if !strings.Contains(f.log.String(), "caused itself") || !strings.Contains(f.log.String(), "delivery off") ||
		!strings.Contains(f.log.String(), "no known project") {
		t.Fatal(f.log.String())
	}
}

// The window (Java DeskTriggerWindows.admit): triggers share the open one,
// whose close is never pushed back; a repeat is one line; a line some
// earlier window holds opens nothing.
func TestTheWindow(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	ev := f.frame("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	if err := f.s.OnFrame(bg, ev); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	f.on("EntityTransitioned", verified("p1", 8, "Other", "dana"))
	w := f.only("p1")
	if !w.ClosesAt.Equal(w.OpenedAt.Add(desktriggers.DefaultWindow)) || len(f.lines(w.ID)) != 2 {
		t.Fatal(w, f.lines(w.ID))
	}
	if err := f.s.OnFrame(bg, ev); err != nil || len(f.lines(w.ID)) != 2 {
		t.Fatal("a repeat is one line", err)
	}
	f.exec("update desk_trigger_window set state = 'DELIVERED' where id = $1", w.ID)
	if err := f.s.OnFrame(bg, ev); err != nil {
		t.Fatal(err)
	}
	if len(f.windows("p1")) != 1 {
		t.Fatal("the line an earlier window holds opens no window")
	}
	// Into a closed window's slot: the next trigger opens a new one.
	f.on("EntityTransitioned", verified("p1", 9, "New", "dana"))
	if l := f.windows("p1"); len(l) != 2 || l[0].State != "OPEN" {
		t.Fatal(l)
	}
	// A trigger with no time of its own is admitted at now.
	id, err := f.s.Admit(f.s.Sources[1], desktriggers.Trigger{ProjectID: "p1", ItemRef: "alpha-10",
		EventID: "00000000-0000-4000-8000-000000000010"}, f.now)
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
}

// A source that cannot read an event is warned about and the others go
// on.
func TestAnEventThatCannotBeRead(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	if err := f.s.OnFrame(bg, eventstream.Frame{ID: "x", Name: "EntityCommented", Payload: "nope"}); err != nil {
		t.Fatal(err)
	}
	bad := f.frame("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	bad.ID = "not-a-uuid"
	if err := f.s.OnFrame(bg, bad); err != nil {
		t.Fatal(err)
	}
	if len(f.windows("p1")) != 0 || !strings.Contains(f.log.String(), "could not read an event") {
		t.Fatal(f.log.String())
	}
}

// What the admission writes fails as a whole: each step's error is the
// event's.
func TestAdmissionFailures(t *testing.T) {
	f := setup(t)
	f.project("p1", "alpha")
	src := f.s.Sources[0]
	for _, c := range []struct{ name, sql string }{
		{"window", "create function boom() returns trigger language plpgsql as $$ begin raise exception 'boom'; end $$;" +
			" create trigger boom before insert on desk_trigger_window for each row execute function boom()"},
		{"line", "drop trigger boom on desk_trigger_window;" +
			" create trigger boom before insert on desk_trigger_event for each row execute function boom()"},
		{"forward", "drop trigger boom on desk_trigger_event;" +
			" create trigger boom before update on desk_trigger_window for each row execute function boom()"},
	} {
		f.exec(c.sql)
		if _, err := f.s.Admit(src, desktriggers.Trigger{ProjectID: "p1", ItemRef: "w-" + c.name, EventID: "00000000-0000-4000-8000-000000000001"},
			f.now); err == nil {
			t.Fatal(c.name)
		}
	}
	f.exec("drop trigger boom on desk_trigger_window")
}
