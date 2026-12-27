package desk_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
)

// What qits-workspaces said is recorded: the desk's session, the named agents'
// and each room's. What it says nothing of is stopped.
func TestTheSessionsAreRecorded(t *testing.T) {
	f := setup(t)
	f.ensure()
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-1', 'r', 'l', now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-2', 'r', 'l', now())`)
	f.svc.Report("p-alpha", desk.Reported("front-desk", "RUNNING", "", "desk-session-7", ""),
		desk.Reported("agent:ui-builder", "RUNNING", "ui-cmd-7", "ui-session-7", ""), desk.Reported("e-1", "FAILED", "c-1", "s-1", "no clone"))
	room, _ := f.q.GetRefinementByEntity(bg, "e-1")
	if *room.SessionState != "FAILED" || *room.SessionDetail != "no clone" || *room.SessionCommandID != "c-1" || *room.SessionID != "s-1" {
		t.Fatal(room)
	}
	if other, _ := f.q.GetRefinementByEntity(bg, "e-2"); other.SessionState == nil || *other.SessionState != "STOPPED" {
		t.Fatal("a room the report does not name is stopped", other.SessionState)
	}
	agents, err := f.q.ListNamedAgents(bg, "p-alpha")
	if err != nil || len(agents) != 1 || *agents[0].SessionID != "ui-session-7" || *f.row().SessionID != "desk-session-7" {
		t.Fatal("the desk's and the agent's sessions are recorded", agents, err)
	}
	// Gone, a session's id stays: the next start resumes it.
	f.svc.Report("p-alpha")
	if room, _ := f.q.GetRefinementByEntity(bg, "e-1"); *room.SessionState != "STOPPED" || *room.SessionID != "s-1" || room.SessionCommandID != nil {
		t.Fatal(room)
	}
}

// A report is written whole or not at all: when one room's write fails, nothing of it stays.
func TestAReportIsOneTransaction(t *testing.T) {
	f := setup(t)
	f.ensure()
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-1', 'r', 'l', now())`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at) values ('p-alpha', 'e-2', 'r', 'l', now())`)
	f.sql(`create function refuse_e2() returns trigger language plpgsql as $$ begin raise exception 'refused'; end $$`)
	f.sql(`create trigger refuse_e2 before update on refinement for each row when (new.entity_id = 'e-2') execute function refuse_e2()`)
	t.Cleanup(func() {
		f.sql("drop trigger refuse_e2 on refinement")
		f.sql("drop function refuse_e2()")
	})
	f.svc.Report("p-alpha", desk.Reported("front-desk", "RUNNING", "", "desk-session-7", ""), desk.Reported("e-1", "FAILED", "c-1", "s-1", "no clone"))
	if !strings.Contains(f.log.String(), "could not record the agents' sessions") {
		t.Fatal(f.log.String())
	}
	if room, _ := f.q.GetRefinementByEntity(bg, "e-1"); room.SessionState != nil || room.SessionID != nil {
		t.Fatal("a room written before the failing one is rolled back", room.SessionState)
	}
	if f.row().SessionID != nil {
		t.Fatal("the desk's session is rolled back with the rooms")
	}
}

func TestPins(t *testing.T) {
	f := setup(t)
	got := f.must(200, "GET", "/pins", f.admin, nil)
	if fmt.Sprint(got["pins"]) != "[]" || got["generatedAt"] == nil {
		t.Fatal(got)
	}
	pins := desk.Pins(config.Desk{AgentImageRepo: "registry.qits.x.test/qits/project-agent", AgentImageVersion: "v1",
		RefinementImageRepo: "qits/workspace", RefinementImageVersion: "v2"})
	if fmt.Sprint(pins) != "[{qits/project-agent v1 agent} {qits/workspace v2 refinement}]" {
		t.Fatal(pins)
	}
	// Both launch the same image: ordered by what they launch.
	pins = desk.Pins(config.Desk{AgentImageRepo: "localhost:5000/qits/one", AgentImageVersion: "v1", RefinementImageRepo: "qits/one",
		RefinementImageVersion: "v1"})
	if fmt.Sprint(pins) != "[{qits/one v1 agent} {qits/one v1 refinement}]" {
		t.Fatal(pins)
	}
	pins = desk.Pins(config.Desk{AgentImageRepo: "b/one", AgentImageVersion: "v1", RefinementImageRepo: "a/one", RefinementImageVersion: "v1"})
	if pins[0].Image != "a/one" {
		t.Fatal(pins)
	}
}

func TestDeskTriggerMessages(t *testing.T) {
	f := setup(t)
	for _, limit := range []string{"0", "101", "x", ""} {
		code, body := f.call("GET", "/projects/p-alpha/desk-triggers?limit="+limit, f.admin, nil)
		if code != 400 || body["message"] != "limit must be between 1 and 100, was "+limit {
			t.Fatal(limit, code, body)
		}
	}
	if code, _ := f.call("GET", "/projects/p-nope/desk-triggers", f.admin, nil); code != 404 {
		t.Fatal(code)
	}
	if got := f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil); fmt.Sprint(got["messages"]) != "[]" {
		t.Fatal(got)
	}
	opened := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		id := fmt.Sprintf("16040000-0000-4000-8000-00000000000%d", i+1)
		f.sql(`insert into desk_trigger_window (id, project_id, opened_at, state) values ($1, 'p-alpha', $2, 'OPEN')`,
			id, opened.Add(time.Duration(i)*time.Hour))
		if i < 2 {
			f.sql(`update desk_trigger_window set state = 'DELIVERED' where id = $1`, id)
		}
	}
	f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, item_id, event_id, occurred_at, admitted_at, dropped_at, dropped_reason)
		values ('16040000-0000-4000-8000-000000000011', '16040000-0000-4000-8000-000000000003', 'work-verified', 'alpha-1', '16040000-0000-4000-8000-000000000031',
		'16040000-0000-4000-8000-000000000021', $1, $1, $1, 'moved on')`, opened)
	got := f.must(200, "GET", "/projects/p-alpha/desk-triggers?limit=2", f.admin, nil)["messages"].([]any)
	if len(got) != 2 {
		t.Fatal(got)
	}
	newest := got[0].(map[string]any)
	events := newest["events"].([]any)
	if newest["id"] != "16040000-0000-4000-8000-000000000003" || len(events) != 1 ||
		events[0].(map[string]any)["droppedReason"] != "moved on" || fmt.Sprint(got[1].(map[string]any)["events"]) != "[]" {
		t.Fatal(got)
	}
	// The line names the item as the desk is shown it, never by its own id (qits-4936).
	if line := events[0].(map[string]any); line["itemRef"] != "alpha-1" || strings.Contains(fmt.Sprint(line), "16040000-0000-4000-8000-000000000031") {
		t.Fatal(line)
	}
	// Each line names the project it is about: the window's, unless it has its own (qits-5417).
	f.sql(`insert into project (id, name, slug) values ('p-other', 'Other', 'other')`)
	f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, project_id, event_id, occurred_at, admitted_at)
		values ('16040000-0000-4000-8000-000000000012', '16040000-0000-4000-8000-000000000003', 'approval-needed', 'some-service-rr-1', 'p-other',
		'16040000-0000-4000-8000-000000000022', $1, $1)`, opened)
	slugs := map[string]any{}
	for _, m := range f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil)["messages"].([]any) {
		for _, e := range m.(map[string]any)["events"].([]any) {
			slugs[e.(map[string]any)["itemRef"].(string)] = e.(map[string]any)["projectSlug"]
		}
	}
	if fmt.Sprint(slugs) != "map[alpha-1:alpha some-service-rr-1:other]" {
		t.Fatal(slugs)
	}
	// A wait's line shows what the wait was about, not the wait's id and the desk's
	// whole turn; one stored before the first line of that turn (qits-5450).
	f.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, project_id, event_id, occurred_at, admitted_at,
		shown_ref, shown_project_id, shown_label) values
		('16040000-0000-4000-8000-000000000013', '16040000-0000-4000-8000-000000000001', 'wait', 'w-1', 'w-1', E'Turn.\nMore.', 'by', 'p-alpha',
			'16040000-0000-4000-8000-000000000023', $1, $1, 'other-rr-7', 'p-other', 'it is live: matched'),
		('16040000-0000-4000-8000-000000000014', '16040000-0000-4000-8000-000000000001', 'wait', 'w-2', 'w-2', E'Turn.\nMore.', 'by', 'p-alpha',
			'16040000-0000-4000-8000-000000000024', $1, $2, null, null, 'a timer: timed out'),
		('16040000-0000-4000-8000-000000000015', '16040000-0000-4000-8000-000000000001', 'wait', 'w-3', 'w-3', E'Turn.\nMore.', 'by', null,
			'16040000-0000-4000-8000-000000000025', $1, $3, null, null, null)`, opened, opened.Add(time.Second), opened.Add(2*time.Second))
	var waits []string
	for _, m := range f.must(200, "GET", "/projects/p-alpha/desk-triggers", f.admin, nil)["messages"].([]any) {
		for _, e := range m.(map[string]any)["events"].([]any) {
			if l := e.(map[string]any); l["source"] == "wait" {
				waits = append(waits, fmt.Sprintf("%q %v %v %v", l["itemRef"], l["projectSlug"], l["label"], l["cause"]))
			}
		}
	}
	if got := strings.Join(waits, "\n"); got != "\"other-rr-7\" other it is live: matched <nil>\n\"\" alpha a timer: timed out <nil>\n\"\" alpha Turn. <nil>" {
		t.Fatal(got)
	}
	// An agent reads only its own project's messages, a 403 after the 404 (Java
	// AgentAccess.requireCallerProject, qits-3454).
	agent := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-agent", "project": "p-beta"}, "qits:agent")
	if code, body := f.call("GET", "/projects/p-alpha/desk-triggers", agent, nil); code != 403 ||
		body["message"] != "This token may act only in its own project, and this belongs to another." {
		t.Fatal(code, body)
	}
	if code, _ := f.call("GET", "/projects/p-nope/desk-triggers", agent, nil); code != 404 {
		t.Fatal(code)
	}
	own := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-own", "project": "p-alpha"}, "qits:agent")
	f.must(200, "GET", "/projects/p-alpha/desk-triggers", own, nil)
}
