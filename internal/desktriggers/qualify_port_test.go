package desktriggers_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// qualifying is, per event name, a payload some source turns into a line of
// project p1 (slug qits).
func qualifying() map[string]any {
	return map[string]any{
		"EntityTransitioned": map[string]any{"transitionedAt": "2026-12-08T09:59:00Z", "entities": []map[string]any{
			entry("p1", "TICKET", "VERIFIED", "IMPLEMENTING", 1), entry("p1", "ISSUE", "RESOLVED", "OPEN", 2)}},
		"EntityCommented": map[string]any{"commentId": "c0123456789", "entityId": "e-9", "projectId": "p1", "archetype": "ISSUE",
			"number": 9, "author": "erin", "changedBy": "erin", "mentions": []string{"desk"}},
		"ReleaseRequestThreadCommented": map[string]any{"projectId": "p1", "releaseRequestQualifiedId": "qits-rr-7",
			"threadId": "0194aaaa-bbbb", "commentId": "0194c0de", "author": "erin", "mentions": []string{"desk"}},
		"DeskWaitClosed":             map[string]any{"waitId": "w-1", "projectId": "p1", "label": "ci", "state": "MATCHED"},
		"AgentWaitClosed":            map[string]any{"agentId": "agent-1", "workId": "e-1", "projectId": "p1", "waitId": "w-1", "state": "BROKEN"},
		"AgentAttentionChanged":      map[string]any{"agentId": "agent-1", "projectId": "p1", "code": "DIALOG_OPEN", "since": "2026-12-08T09:50:00Z"},
		"TargetOomKilled":            map[string]any{"targetId": "t-1", "targetName": "lab", "delta": 1, "projectIds": []string{"p1"}},
		"ErrorIssueOpened":           errorPayload(testErrorFP),
		"TargetConnectionChanged":    connection("DISCONNECTED", "v1", "", "2026-12-08T09:58:00Z"),
		"TargetMaintenanceStarted":   maintenanceStarted("kernel upgrade", "2026-12-08T18:00:00Z", "2026-12-08T09:00:00Z"),
		"TargetMaintenanceEnded":     maintenanceEnded("alice", "2026-12-08T09:30:00Z"),
		"ApprovalRequirementChanged": requirementChanged("p1", "OPEN", "desk"),
		"ReleaseRequestStateChanged": stateChanged("p1", "REJECTED", nil, "main", "ticket/qits-3"),
		"ReleaseRequestStalled":      stalled("p1", "PENDING", nil),
	}
}

// An event a source cannot read is that source's alone (Java
// DeskTriggerListener.anUnreadablePayloadIsWarnedAboutAndSkipped, for every
// source): a payload that is not JSON, an id that is not a UUID, a database
// that does not answer. The source answers an error, the listener warns and
// admits nothing, and the event is not failed, so it is not offered again.
func TestEverySourceRefusesAnEventItCannotRead(t *testing.T) {
	payloads := qualifying()
	gone, cancel := context.WithCancel(bg)
	cancel()
	for _, mode := range []string{"not JSON", "no UUID", "no database"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			f.project("p1", "qits")
			read := map[string]bool{}
			for _, src := range f.s.Sources {
				for _, name := range src.Names() {
					payload, ok := payloads[name]
					if !ok {
						continue // the capacity source: see TestCapacityOpened
					}
					fr := f.frame(name, payload)
					ctx := bg
					switch mode {
					case "not JSON":
						fr.Payload = "{not json"
					case "no UUID":
						fr.ID = "not-a-uuid"
					case "no database":
						ctx = gone
					}
					got, err := src.Qualify(ctx, f.q(), name, fr)
					// The error source reads no table: its events need no database.
					if mode == "no database" && src.ID() == "error-opened" {
						if err != nil || len(got) != 1 {
							t.Errorf("%s: %v %v", src.ID(), got, err)
						}
						continue
					}
					if err == nil || got != nil {
						t.Errorf("%s on %s: %v %v", src.ID(), name, got, err)
					}
					read[src.ID()] = true
					if mode == "no database" {
						continue
					}
					if err := f.s.OnFrame(ctx, fr); err != nil {
						t.Errorf("%s: the event fails: %v", name, err)
					}
				}
			}
			if len(read) < 11 {
				t.Fatal(read)
			}
			if len(f.windows("p1")) != 0 {
				t.Fatal("nothing is admitted from an event no source could read")
			}
			if mode != "no database" && !strings.Contains(f.log.String(), "source=request-stalled") {
				t.Fatal(f.log.String())
			}
		})
	}
}

// Every source reads the project an event names by its id and by its slug,
// and a slug no project holds admits nothing (Java DeskTriggerProjectForms).
func TestEverySourceReadsTheProjectByIDOrSlug(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	byName := qualifying()
	slugged := map[string]any{
		"ReleaseRequestThreadCommented": map[string]any{"projectSlug": "qits", "releaseRequestQualifiedId": "qits-rr-8",
			"threadId": "0194aaaa-cccc", "commentId": "0194c0df", "author": "erin", "mentions": []string{"desk"}},
		"DeskWaitClosed":             map[string]any{"waitId": "w-2", "projectId": "qits", "label": "ci", "state": "MATCHED"},
		"AgentWaitClosed":            map[string]any{"agentId": "agent-2", "projectId": "qits", "waitId": "w-2", "state": "BROKEN"},
		"AgentAttentionChanged":      map[string]any{"agentId": "agent-2", "projectId": "qits", "code": "DIALOG_OPEN", "since": "2026-12-08T09:50:00Z"},
		"TargetOomKilled":            map[string]any{"targetId": "t-2", "targetName": "lab2", "delta": 1, "projectIds": []string{"qits"}},
		"ApprovalRequirementChanged": requirementChanged("qits", "OPEN", "desk"),
		"ReleaseRequestStalled":      stalled("qits", "READY", nil),
	}
	slugged["ApprovalRequirementChanged"].(map[string]any)["releaseRequestQualifiedId"] = "qits-rr-8"
	slugged["ReleaseRequestStalled"].(map[string]any)["releaseRequestQualifiedId"] = "qits-rr-12"
	for name, payload := range slugged {
		f.on(name, byName[name])
		f.on(name, payload)
	}
	// A slug no project holds.
	for name, payload := range slugged {
		raw := map[string]any{}
		for k, v := range payload.(map[string]any) {
			raw[k] = v
		}
		if _, ok := raw["projectIds"]; ok {
			raw["projectIds"] = []string{"gamma"}
		} else {
			delete(raw, "projectSlug")
			raw["projectId"] = "gamma"
		}
		f.on(name, raw)
	}
	bySource := map[string]int{}
	for _, l := range f.said("p1") {
		bySource[strings.Fields(l)[0]]++
	}
	for _, src := range []string{"review-mentioned", "wait", "wait-broken", "dialog-open", "target-oom-killed", "approval-needed", "request-stalled"} {
		if bySource[src] != 2 {
			t.Errorf("%s: %d lines, %v", src, bySource[src], f.said("p1"))
		}
	}
}

// probe is a source added to the service alone (Java
// DeskTriggerSourceExtension): it qualifies what it was given.
type probe struct {
	triggers []desktriggers.Trigger
	asked    bool
}

func (*probe) ID() string            { return "probe" }
func (*probe) Order() int            { return 70 }
func (*probe) Names() []string       { return []string{"ProbeHappened"} }
func (*probe) RequestedByDesk() bool { return false }
func (p *probe) Qualify(context.Context, *store.Queries, string, eventstream.Frame) ([]desktriggers.Trigger, error) {
	p.asked = true
	return p.triggers, nil
}
func (*probe) Resolved(context.Context, string, []store.DeskTriggerEvent) map[string]bool { return nil }
func (*probe) Render(lines []store.DeskTriggerEvent) []string {
	var out []string
	for _, l := range lines {
		out = append(out, "Probe: "+l.ItemRef)
	}
	return out
}

// A third source's triggers are admitted, windowed and rendered with no
// change to the listener or the windows; one naming no project is dropped,
// and the real sources never see its event.
func TestASourceOfItsOwnIsAdmittedLikeAnyOther(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	p := &probe{triggers: []desktriggers.Trigger{
		{ProjectID: "qits", ItemRef: "probe-1", EventID: "00000000-0000-4000-8000-0000000000a1"},
		{ProjectID: " ", ItemRef: "probe-2", EventID: "00000000-0000-4000-8000-0000000000a2"},
	}}
	f.s.Sources = append(f.s.Sources, p)
	if !slices.Contains(f.s.Listener().Names, "ProbeHappened") {
		t.Fatal(f.s.Listener().Names)
	}
	f.on("ProbeHappened", map[string]any{})
	if !p.asked {
		t.Fatal("the probe was not asked")
	}
	if got := f.said("p1"); len(got) != 1 || !strings.HasPrefix(got[0], "probe probe-1") {
		t.Fatal(got)
	}
	if !strings.Contains(f.log.String(), "names no known project") {
		t.Fatal(f.log.String())
	}
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: 409}
	f.pass(0)
	if len(f.p.prompts) != 1 || !strings.Contains(f.p.prompts[0], "\n- Probe: probe-1") {
		t.Fatal(f.p.prompts)
	}
	// The real listener, without the probe, reads nothing of its event.
	real := desktriggers.New(f.env.Deps)
	if slices.Contains(real.Listener().Names, "ProbeHappened") {
		t.Fatal("the real listener sees the probe")
	}
}

// A window that cannot be written fails the event, so it is offered again:
// the read of the agent that caused it fails, or the line cannot be inserted.
func TestAnEventWhoseWindowCannotBeWrittenFails(t *testing.T) {
	f := setup(t)
	f.project("p1", "qits")
	ev := f.frame("EntityTransitioned", verified("p1", 7, "Fix", "dana"))
	f.exec("alter table runner_agent rename to runner_agent_gone")
	if err := f.s.OnFrame(bg, ev); err == nil {
		t.Fatal("an agent that cannot be read fails the event")
	}
	f.exec("alter table runner_agent_gone rename to runner_agent")
	f.exec(`create function boom() returns trigger language plpgsql as $$ begin raise exception 'boom'; end $$;
		create trigger boom before insert on desk_trigger_event for each row execute function boom()`)
	if err := f.s.OnFrame(bg, ev); err == nil {
		t.Fatal("a line that cannot be written fails the event")
	}
	f.exec("drop trigger boom on desk_trigger_event")
	if err := f.s.OnFrame(bg, ev); err != nil {
		t.Fatal(err)
	}
	if len(f.lines(f.only("p1").ID)) != 1 {
		t.Fatal("offered again, it is one line")
	}
}
