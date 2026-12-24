package work

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// The verdict is the close rules' own classification of the wrapper's
// ledger row (Java TicketWrapperDone.verdictOf), one case per verdict.
func TestVerdictOf(t *testing.T) {
	qid, version := "wrap-rr-1", "2026.1214.1"
	request := func(state string, empty bool) *app.WrapperRequest {
		return &app.WrapperRequest{QualifiedID: qid, State: state, ApprovalState: "NOT_REQUIRED", WithdrawnEmpty: empty}
	}
	for _, c := range []struct {
		name string
		row  *app.WrapperRow
		want string
	}{
		{"no wrapper or no row", nil, apigen.WrapperClosingVerdictNoRequest.String()},
		{"a PUSHED row naming no request", &app.WrapperRow{Step: "PUSHED"}, apigen.WrapperClosingVerdictNoRequest.String()},
		{"JOINED on a PENDING request", &app.WrapperRow{Step: "JOINED", QualifiedID: &qid, Request: request("PENDING", false)}, apigen.WrapperClosingVerdictInFlight.String()},
		{"RELEASED, not live yet", &app.WrapperRow{Step: "RELEASED", QualifiedID: &qid, Version: &version, Request: request("FINALIZED", false)}, apigen.WrapperClosingVerdictInFlight.String()},
		{"MOVED to a successor", &app.WrapperRow{Step: "MOVED", QualifiedID: &qid, Request: request("READY", false)}, apigen.WrapperClosingVerdictInFlight.String()},
		{"FAILED", &app.WrapperRow{Step: "FAILED", QualifiedID: &qid, Request: request("FAILED", false)}, apigen.WrapperClosingVerdictInFlight.String()},
		{"a request qits-release no longer knows", &app.WrapperRow{Step: "JOINED", QualifiedID: &qid}, apigen.WrapperClosingVerdictInFlight.String()},
		{"LIVE", &app.WrapperRow{Step: "LIVE", QualifiedID: &qid, Version: &version, Request: request("FINALIZED", false)}, apigen.WrapperClosingVerdictClosing.String()},
		{"LIVE, its request unread", &app.WrapperRow{Step: "LIVE", QualifiedID: &qid, Version: &version}, apigen.WrapperClosingVerdictClosing.String()},
		{"WITHDRAWN as the empty wrapper", &app.WrapperRow{Step: "WITHDRAWN", QualifiedID: &qid, Request: request("WITHDRAWN", true)}, apigen.WrapperClosingVerdictClosing.String()},
		{"WITHDRAWN by a person", &app.WrapperRow{Step: "WITHDRAWN", QualifiedID: &qid, Request: request("WITHDRAWN", false)}, apigen.WrapperClosingVerdictUnproven.String()},
		{"WITHDRAWN, its request unread", &app.WrapperRow{Step: "WITHDRAWN", QualifiedID: &qid}, apigen.WrapperClosingVerdictUnproven.String()},
		{"JOINED on an OBSOLETE request", &app.WrapperRow{Step: "JOINED", QualifiedID: &qid, Request: request("OBSOLETE", false)}, apigen.WrapperClosingVerdictUnproven.String()},
		{"JOINED on a WITHDRAWN request", &app.WrapperRow{Step: "JOINED", QualifiedID: &qid, Request: request("WITHDRAWN", true)}, apigen.WrapperClosingVerdictUnproven.String()},
	} {
		if got := verdictOf(c.row); got.String() != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// The answer's request qualified id is the request's, else the row's.
func TestClosingOf(t *testing.T) {
	rowQid := "wrap-rr-1"
	unread := closingOf("alpha-1", "ticket/alpha-1", &app.WrapperRow{Step: "JOINED", QualifiedID: &rowQid})
	if unread.RequestQualifiedID == nil || *unread.RequestQualifiedID != rowQid || unread.RequestState != nil || unread.Approval != nil {
		t.Fatalf("unread request: %+v", unread)
	}
	read := closingOf("alpha-1", "ticket/alpha-1", &app.WrapperRow{Step: "JOINED", QualifiedID: &rowQid,
		Request: &app.WrapperRequest{QualifiedID: "wrap-rr-9", State: "PENDING", ApprovalState: "WAITING"}})
	if *read.RequestQualifiedID != "wrap-rr-9" || *read.RequestState != "PENDING" || *read.Approval != "WAITING" || *read.Step != "JOINED" {
		t.Fatalf("read request: %+v", read)
	}
}
