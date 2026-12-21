package app_test

import (
	"context"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

func ptr(s string) *string { return &s }

// Ended is the ledger's own word on the wrapper (Java
// TicketWrapperDone.endedOnTheLedger): only a LIVE row, or a WITHDRAWN row
// whose request was withdrawn as the empty wrapper, has ended.
func TestWrapperRowEnded(t *testing.T) {
	for _, c := range []struct {
		name string
		row  app.WrapperRow
		want app.WrapperEnding
		ok   bool
	}{
		{"no request named", app.WrapperRow{Step: "LIVE", Version: ptr("v")}, app.WrapperEnding{}, false},
		{"live, the request's own qualified id", app.WrapperRow{Step: "LIVE", RequestID: ptr("r"), QualifiedID: ptr("row-1"), Version: ptr("2026.1.1"),
			Request: &app.WrapperRequest{QualifiedID: "req-1"}}, app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "req-1", Version: "2026.1.1"}, true},
		{"live, the row's qualified id without a request", app.WrapperRow{Step: "LIVE", RequestID: ptr("r"), QualifiedID: ptr("row-1")},
			app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "row-1"}, true},
		{"live with nothing named", app.WrapperRow{Step: "LIVE", RequestID: ptr("r")}, app.WrapperEnding{Ending: "FINALIZED"}, true},
		{"withdrawn as the empty wrapper", app.WrapperRow{Step: "WITHDRAWN", RequestID: ptr("r"),
			Request: &app.WrapperRequest{QualifiedID: "req-2", State: "WITHDRAWN", WithdrawnEmpty: true}}, app.WrapperEnding{Ending: "EMPTY", QualifiedID: "req-2"}, true},
		{"withdrawn by a person", app.WrapperRow{Step: "WITHDRAWN", RequestID: ptr("r"),
			Request: &app.WrapperRequest{State: "WITHDRAWN"}}, app.WrapperEnding{}, false},
		{"withdrawn, request unknown", app.WrapperRow{Step: "WITHDRAWN", RequestID: ptr("r")}, app.WrapperEnding{}, false},
		{"released is not live yet", app.WrapperRow{Step: "RELEASED", RequestID: ptr("r")}, app.WrapperEnding{}, false},
	} {
		got, ok := c.row.Ended()
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v; want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// RowEnded: the branch reached no successor when the row is WITHDRAWN or its
// request is WITHDRAWN or OBSOLETE.
func TestWrapperRowRowEnded(t *testing.T) {
	for _, c := range []struct {
		row  app.WrapperRow
		want bool
	}{
		{app.WrapperRow{Step: "WITHDRAWN"}, true},
		{app.WrapperRow{Step: "JOINED", Request: &app.WrapperRequest{State: "WITHDRAWN"}}, true},
		{app.WrapperRow{Step: "JOINED", Request: &app.WrapperRequest{State: "OBSOLETE"}}, true},
		{app.WrapperRow{Step: "JOINED", Request: &app.WrapperRequest{State: "PENDING"}}, false},
		{app.WrapperRow{Step: "JOINED"}, false},
	} {
		if got := c.row.RowEnded(); got != c.want {
			t.Errorf("%+v: %v", c.row, got)
		}
	}
}

type room struct{ discarded []string }

func (r *room) DiscardOf(_ context.Context, id string) { r.discarded = append(r.discarded, id) }

// A wired room is used; an unwired desk answers nothing and tells nobody.
func TestWiredRoomsAndUnwiredDesk(t *testing.T) {
	ctx := context.Background()
	r := &room{}
	d := &app.Deps{Refinements: r}
	d.RoomsOf().DiscardOf(ctx, "e1")
	if len(r.discarded) != 1 || r.discarded[0] != "e1" {
		t.Fatalf("%v", r.discarded)
	}
	desk := (&app.Deps{}).Desks()
	if s, det, ok := desk.Status(ctx, "p"); s != nil || det != nil || ok {
		t.Fatal("an unset desk reports a status")
	}
	desk.RoomsChanged(ctx, "p")
	desk.ProjectChanged(ctx, "p")
	desk.ProjectDeleting(ctx, "p")
	desk.EntityChanged(ctx, "p", "e")
	if (&app.Deps{Desk: app.NoDesk{}}).Desks() != (app.NoDesk{}) {
		t.Fatal("a set desk is not used")
	}
}

func TestRequestStateRequirementLookup(t *testing.T) {
	s := app.RequestState{Requirements: []app.RequirementState{{ID: "a"}, {ID: "b", Satisfied: true}}}
	if r := s.Requirement("b"); r == nil || !r.Satisfied {
		t.Fatal("b")
	}
	if s.Requirement("c") != nil {
		t.Fatal("c")
	}
}
