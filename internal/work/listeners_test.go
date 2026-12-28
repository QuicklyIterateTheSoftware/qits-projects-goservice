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
// the wrapper-configuration listener the needs' two listeners, the ended agents' one, the returned branches' one and the finished agents' one, starting from the head of the log.
func TestListeners(t *testing.T) {
	f := setup(t)
	got := work.Listeners(f.env.Deps)
	if len(got) != 7 || got[6].ConsumerID != work.FinishedAgentsConsumer || got[6].ReplayFromEpoch || got[5].ConsumerID != work.ReturnedBranchesConsumer || got[5].ReplayFromEpoch || got[4].ConsumerID != work.EndedAgentsConsumer || got[4].ReplayFromEpoch || got[3].ConsumerID != work.NeedRenamesConsumer || got[3].ReplayFromEpoch || got[2].ConsumerID != work.NeedsConsumer || got[2].ReplayFromEpoch || got[1].ConsumerID != projects.ConfigConsumer || got[0].ConsumerID != work.WrapperEndingsConsumer ||
		len(got[0].Names) != 1 || got[0].Names[0] != "BranchDeliveryChanged" || got[0].ReplayFromEpoch {
		t.Fatalf("listeners: %+v", got)
	}
}

// A ticket's wrapper branch going LIVE has the VERIFIED ticket looked at, and
// DONE says how the wrapper's release ended; any other event closes nothing.
func TestAWrapperGoingLiveClosesItsTicket(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.released = app.Released{NothingToRelease: true}
	rel.ending = app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "qits-release-7", Version: "2026.1207.1"}
	l := work.Listeners(f.env.Deps)[0]
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	for payload, want := range map[string]bool{
		`{"step":"LIVE","branch":"ticket/x-1"}`: true, `{"step":"LIVE","branch":"external/x-1"}`: true, `{"step":"MERGED","branch":"ticket/x-1"}`: false,
		`{"step":"LIVE","branch":"epic/x-1"}`: false, `{"step":"LIVE","branch":"main"}`: false, "nope": false,
	} {
		if l.Selects(eventstream.Frame{Payload: payload}) != want {
			t.Fatal(payload)
		}
	}
	// Not VERIFIED yet: nothing moves.
	f.wrapperLive(t, "alpha", "ticket/"+q)
	f.is(q, "REPORTED", "not VERIFIED")
	f.set(id, "status", "VERIFIED")
	f.wrapperLive(t, "alpha", "ticket/"+id)
	f.is(q, "VERIFIED", "by its technical id")
	if err := l.Handle(context.Background(), nil, eventstream.Frame{Payload: "nope"}); err != nil {
		t.Fatalf("unreadable: %v", err)
	}
	f.wrapperLive(t, "alpha", "ticket/"+q)
	f.is(q, "DONE", "LIVE")
	if got := last(f.said(q)); got != "The wrapper release request `qits-release-7` carrying `ticket/"+q+"` is **FINALIZED**: `2026.1207.1`"+
		" reached main. The platform moves this ticket to **DONE**." {
		t.Fatalf("said %q", got)
	}
	// A database that cannot be read fails, so the event is offered again.
	f.env.Deps.DB.Close()
	if err := l.Handle(context.Background(), nil, frame(t, m{"step": "LIVE", "branch": "ticket/" + q})); err == nil {
		t.Fatal("no database, no error")
	}
}
