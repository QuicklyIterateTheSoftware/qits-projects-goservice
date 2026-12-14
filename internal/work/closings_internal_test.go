package work

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// The verdict is the close rules' own classification of the wrapper's
// ledger row (Java TicketWrapperDone.verdictOf), one case per verdict.
func TestVerdictOf(t *testing.T) {
	id, qid, version := "rq-1", "wrap-rr-1", "2026.1214.1"
	request := func(state string, empty bool) *app.WrapperRequest {
		return &app.WrapperRequest{ID: id, QualifiedID: qid, State: state, ApprovalState: "NOT_REQUIRED", WithdrawnEmpty: empty}
	}
	for _, c := range []struct {
		name string
		row  *app.WrapperRow
		want string
	}{
		{"no wrapper or no row", nil, VerdictNoRequest},
		{"a PUSHED row naming no request", &app.WrapperRow{Step: "PUSHED"}, VerdictNoRequest},
		{"JOINED on a PENDING request", &app.WrapperRow{Step: "JOINED", RequestID: &id, Request: request("PENDING", false)}, VerdictInFlight},
		{"RELEASED, not live yet", &app.WrapperRow{Step: "RELEASED", RequestID: &id, Version: &version, Request: request("FINALIZED", false)}, VerdictInFlight},
		{"MOVED to a successor", &app.WrapperRow{Step: "MOVED", RequestID: &id, Request: request("READY", false)}, VerdictInFlight},
		{"FAILED", &app.WrapperRow{Step: "FAILED", RequestID: &id, Request: request("FAILED", false)}, VerdictInFlight},
		{"a request qits-release no longer knows", &app.WrapperRow{Step: "JOINED", RequestID: &id}, VerdictInFlight},
		{"LIVE", &app.WrapperRow{Step: "LIVE", RequestID: &id, Version: &version, Request: request("FINALIZED", false)}, VerdictClosing},
		{"LIVE, its request unread", &app.WrapperRow{Step: "LIVE", RequestID: &id, Version: &version}, VerdictClosing},
		{"WITHDRAWN as the empty wrapper", &app.WrapperRow{Step: "WITHDRAWN", RequestID: &id, Request: request("WITHDRAWN", true)}, VerdictClosing},
		{"WITHDRAWN by a person", &app.WrapperRow{Step: "WITHDRAWN", RequestID: &id, Request: request("WITHDRAWN", false)}, VerdictUnproven},
		{"WITHDRAWN, its request unread", &app.WrapperRow{Step: "WITHDRAWN", RequestID: &id}, VerdictUnproven},
		{"JOINED on an OBSOLETE request", &app.WrapperRow{Step: "JOINED", RequestID: &id, Request: request("OBSOLETE", false)}, VerdictUnproven},
		{"JOINED on a WITHDRAWN request", &app.WrapperRow{Step: "JOINED", RequestID: &id, Request: request("WITHDRAWN", true)}, VerdictUnproven},
	} {
		if got := verdictOf(c.row); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// The answer's request qualified id is the request's, else the row's.
func TestClosingOf(t *testing.T) {
	id, rowQid := "rq-1", "wrap-rr-1"
	unread := closingOf("alpha-1", "ticket/alpha-1", &app.WrapperRow{Step: "JOINED", RequestID: &id, QualifiedID: &rowQid})
	if unread.RequestQualifiedID == nil || *unread.RequestQualifiedID != rowQid || unread.RequestState != nil || unread.Approval != nil {
		t.Fatalf("unread request: %+v", unread)
	}
	read := closingOf("alpha-1", "ticket/alpha-1", &app.WrapperRow{Step: "JOINED", RequestID: &id, QualifiedID: &rowQid,
		Request: &app.WrapperRequest{ID: id, QualifiedID: "wrap-rr-9", State: "PENDING", ApprovalState: "WAITING"}})
	if *read.RequestQualifiedID != "wrap-rr-9" || *read.RequestState != "PENDING" || *read.Approval != "WAITING" || *read.Step != "JOINED" {
		t.Fatalf("read request: %+v", read)
	}
}
