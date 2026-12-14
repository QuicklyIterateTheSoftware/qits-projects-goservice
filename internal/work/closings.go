package work

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
)

// The verdicts of the wrapper-closings read (Java TicketWrapperDone.Verdict,
// qits-1873).
const (
	// VerdictNoRequest: no wrapper, no ledger row, or a row naming no
	// request (PUSHED). Nothing carries the wrapper branch toward a release.
	VerdictNoRequest = "NO_REQUEST"
	// VerdictInFlight: the row names a request whose delivery has not ended.
	VerdictInFlight = "IN_FLIGHT"
	// VerdictClosing: the ledger states the ending (app.WrapperRow.Ended):
	// the platform moves the ticket to DONE.
	VerdictClosing = "CLOSING"
	// VerdictUnproven: the row ended (app.WrapperRow.RowEnded) without the
	// ledger proving an ending; only the git host can still close it.
	VerdictUnproven = "UNPROVEN"
)

// WrapperClosings is the wrapper-closings read's answer (Java
// WrapperClosingsController.Answer).
type WrapperClosings struct {
	Closings []WrapperClosing `json:"closings"`
}

// WrapperClosing is one VERIFIED ticket's closing (Java
// WrapperClosingsController.Closing): every member always present, null
// when it has no value.
type WrapperClosing struct {
	Ticket             string  `json:"ticket"`
	Branch             string  `json:"branch"`
	Verdict            string  `json:"verdict"`
	Step               *string `json:"step"`
	RequestID          *string `json:"requestId"`
	RequestQualifiedID *string `json:"requestQualifiedId"`
	RequestState       *string `json:"requestState"`
	Approval           *string `json:"approval"`
	Version            *string `json:"version"`
}

// verdictOf is Java TicketWrapperDone.verdictOf: the close rules
// (app.WrapperRow.Ended, the rules closeIfDelivered and ReconcileVerified
// act on through WrapperEnded) over one ticket's wrapper ledger row; nil is
// no row (or no wrapper).
func verdictOf(row *app.WrapperRow) string {
	if row == nil || row.RequestID == nil {
		return VerdictNoRequest
	}
	if _, ok := row.Ended(); ok {
		return VerdictClosing
	}
	if row.RowEnded() {
		return VerdictUnproven
	}
	return VerdictInFlight
}

// closingOf is the answer's row for a ticket at branch with its ledger row.
func closingOf(ticket, branch string, row *app.WrapperRow) WrapperClosing {
	c := WrapperClosing{Ticket: ticket, Branch: branch, Verdict: verdictOf(row)}
	if row == nil {
		return c
	}
	c.Step, c.RequestID, c.Version = &row.Step, row.RequestID, row.Version
	c.RequestQualifiedID = row.QualifiedID
	if r := row.Request; r != nil {
		if r.QualifiedID != "" {
			c.RequestQualifiedID = &r.QualifiedID
		}
		c.RequestState, c.Approval = nonEmpty(r.State), nonEmpty(r.ApprovalState)
	}
	return c
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// wrapperClosings is Java TicketWrapperDone.closings: every TICKET of the
// project at VERIFIED with a number, ordered by number, with where its
// wrapper closing stands. The wrapper and each branch are named as
// findTarget names them; the wrapper's ledger row and its request are
// qits-release's. It asks the git host for no branch and moves nothing. A
// project with no slug has no wrapper branch to name: an empty list. When
// qits-release cannot be read for any ticket the whole read fails (502;
// 503 when it is not wired), rather than answer a verdict it does not know.
func (s Service) wrapperClosings(ctx context.Context, project string) (WrapperClosings, error) {
	out := WrapperClosings{Closings: []WrapperClosing{}}
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return out, err
	}
	if p.Slug == "" {
		return out, nil
	}
	rows, err := s.q().ListProjectEntities(ctx, p.ID)
	if err != nil {
		return out, err
	}
	var tickets []int
	for i, e := range rows {
		if e.Archetype == lifecycle.Ticket && e.Status == lifecycle.Verified && e.Number >= 1 {
			tickets = append(tickets, i)
		}
	}
	if len(tickets) == 0 {
		return out, nil
	}
	slices.SortFunc(tickets, func(a, b int) int { return cmp.Compare(rows[a].Number, rows[b].Number) })
	wrapper, _, found, err := s.wrapperOf(ctx, p.ID)
	if err != nil && !errors.Is(err, githost.ErrNotFound) {
		return out, app.Errorf(http.StatusBadGateway, "The project's wrapper repository could not be read from the git host: %v", err)
	}
	for _, i := range tickets {
		e := rows[i]
		q := renderQualified(p.Slug, e.Number)
		branch := branchOf(e, q)
		var row *app.WrapperRow
		if found {
			if row, err = s.D.ReleasesOf().WrapperRow(ctx, p.ID, wrapper, branch); err != nil {
				if errors.Is(err, app.ErrUnknown) {
					return WrapperClosings{}, app.Errorf(http.StatusServiceUnavailable,
						"qits-release is not configured, so no wrapper closing can be read.")
				}
				return WrapperClosings{}, app.Errorf(http.StatusBadGateway,
					"The wrapper delivery of %s could not be read from qits-release: %v", q, err)
			}
		}
		out.Closings = append(out.Closings, closingOf(q, branch, row))
	}
	return out, nil
}
