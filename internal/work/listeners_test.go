package work_test

import (
	"context"
	"encoding/json"
	"testing"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

func frame(t *testing.T, payload any) eventstream.Frame {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return eventstream.Frame{ID: "e1", Name: "BranchDeliveryChanged", Payload: string(raw)}
}

// Listeners registers the wrapper-endings listener on BranchDeliveryChanged
// the wrapper-configuration listener the needs' two listeners, the ended agents' one and the returned branches' one, starting from the head of the log.
func TestListeners(t *testing.T) {
	f := setup(t)
	got := work.Listeners(f.env.Deps)
	if len(got) != 6 || got[5].ConsumerID != work.ReturnedBranchesConsumer || got[5].ReplayFromEpoch || got[4].ConsumerID != work.EndedAgentsConsumer || got[4].ReplayFromEpoch || got[3].ConsumerID != work.NeedRenamesConsumer || got[3].ReplayFromEpoch || got[2].ConsumerID != work.NeedsConsumer || got[2].ReplayFromEpoch || got[1].ConsumerID != projects.ConfigConsumer || got[0].ConsumerID != work.WrapperEndingsConsumer ||
		len(got[0].Names) != 1 || got[0].Names[0] != "BranchDeliveryChanged" || got[0].ReplayFromEpoch {
		t.Fatalf("listeners: %+v", got)
	}
}

// A ticket's wrapper branch going LIVE closes the VERIFIED ticket (Java
// TicketWrapperDone.ended); any other event closes nothing.
func TestAWrapperGoingLiveClosesItsTicket(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.released = app.Released{NothingToRelease: true}
	l := work.Listeners(f.env.Deps)[0]
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	live := map[string]any{"projectSlug": "alpha", "repository": "alpha-alpha", "branch": "ticket/" + q,
		"qualifiedId": "qits-release-7", "step": "LIVE", "version": "2026.1207.1"}
	handle := func(p map[string]any) error {
		t.Helper()
		return l.Handle(context.Background(), nil, frame(t, p))
	}
	with := func(k string, v any) map[string]any {
		out := map[string]any{}
		for key, val := range live {
			out[key] = val
		}
		out[k] = v
		return out
	}
	if !l.Selects(frame(t, live)) || l.Selects(frame(t, with("step", "MERGED"))) || l.Selects(frame(t, with("branch", "epic/alpha-1"))) ||
		l.Selects(eventstream.Frame{Payload: "nope"}) {
		t.Fatal("selects")
	}
	// Not VERIFIED yet: nothing moves.
	if err := handle(live); err != nil || f.status(q) != "REPORTED" {
		t.Fatalf("reported: %v %s", err, f.status(q))
	}
	f.set(id, "status", "VERIFIED")
	for _, p := range []map[string]any{
		with("step", "MERGED"), with("repository", "repo-a"), with("projectSlug", "nope"),
		with("branch", "ticket/nope-9"), with("branch", "ticket/"+id),
	} {
		if err := handle(p); err != nil || f.status(q) != "VERIFIED" {
			t.Fatalf("%v: %v %s", p, err, f.status(q))
		}
	}
	ep := f.epic("alpha", "Billing")
	if err := handle(with("branch", "ticket/"+str(ep, "qualifiedId"))); err != nil {
		t.Fatal(err)
	}
	if err := l.Handle(context.Background(), nil, eventstream.Frame{Payload: "nope"}); err != nil {
		t.Fatalf("unreadable: %v", err)
	}
	if err := handle(live); err != nil || f.status(q) != "DONE" {
		t.Fatalf("live: %v %s", err, f.status(q))
	}
	if got := last(f.said(q)); got != "The wrapper release request `qits-release-7` carrying `ticket/"+q+"` is **FINALIZED**: `2026.1207.1`"+
		" reached main. The platform moves this ticket to **DONE**." {
		t.Fatalf("said %q", got)
	}
	// An event of before qits-4876 has no projectSlug: its projectId names the project.
	f.set(id, "status", "VERIFIED")
	old := with("projectId", f.alpha)
	delete(old, "projectSlug")
	if err := handle(old); err != nil || f.status(q) != "DONE" {
		t.Fatalf("by the project's id: %v %s", err, f.status(q))
	}
	// A database that cannot be read fails, so the event is offered again.
	f.env.Deps.DB.Close()
	if err := handle(live); err == nil {
		t.Fatal("no database, no error")
	}
}
