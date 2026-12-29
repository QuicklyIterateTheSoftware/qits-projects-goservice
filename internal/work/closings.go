package work

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The shapes of the API, as docs/openapi.yml has them.
type (
	WrapperClosings = apigen.WrapperClosings
	WrapperClosing  = apigen.WrapperClosing
)

// verdictOf is Java TicketWrapperDone.verdictOf: the close rules
// (app.WrapperRow.Ended, the rules closeIfDelivered and ReconcileVerified
// act on through WrapperEnded) over one ticket's wrapper ledger row; nil is
// no row (or no wrapper).
func verdictOf(row *app.WrapperRow) apigen.WrapperClosingVerdict {
	if row == nil || row.QualifiedID == nil {
		return apigen.WrapperClosingVerdictNoRequest
	}
	if _, ok := row.Ended(); ok {
		return apigen.WrapperClosingVerdictClosing
	}
	if row.RowEnded() {
		return apigen.WrapperClosingVerdictUnproven
	}
	return apigen.WrapperClosingVerdictInFlight
}

// closingOf is the answer's row for a ticket at branch with its ledger row.
func closingOf(ticket, branch string, row *app.WrapperRow) WrapperClosing {
	c := WrapperClosing{Ticket: ticket, Branch: branch, Verdict: verdictOf(row),
		Step: nil, RequestQualifiedID: nil, RequestState: nil, Approval: nil, Version: nil}
	if row == nil {
		return c
	}
	c.Step, c.Version = &row.Step, row.Version
	c.RequestQualifiedID = row.QualifiedID
	if r := row.Request; r != nil {
		if r.QualifiedID != "" {
			c.RequestQualifiedID = &r.QualifiedID
		}
		c.RequestState, c.Approval = nonEmpty(r.State), nonEmpty(r.ApprovalState)
	}
	return c
}

// waitsElsewhere is c, or, where c says that no wrapper request holds e, the row
// of another project's wrapper that carries e's branch and is under way: the
// ticket is not DONE before that one is (qits-5428).
func (s Service) waitsElsewhere(ctx context.Context, e store.Entity, c WrapperClosing) (WrapperClosing, error) {
	if c.Verdict != apigen.WrapperClosingVerdictClosing && c.Verdict != apigen.WrapperClosingVerdictNoRequest {
		return c, nil
	}
	listed, err := s.D.ReleasesOf().ItemBranches(ctx, c.Branch)
	if err != nil {
		return c, err
	}
	for _, l := range listed {
		if l.Branch != c.Branch || verdictOf(&l.Row) != apigen.WrapperClosingVerdictInFlight {
			continue
		}
		p, err := s.projectOf(ctx, l)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return c, err
		}
		if p.ID == e.ProjectID || l.Repository != githost.WrapperName(p.Slug) {
			continue
		}
		row, err := s.D.ReleasesOf().WrapperRow(ctx, p.ID, p.Slug, c.Branch)
		if err != nil {
			return c, err
		}
		if there := closingOf(c.Ticket, c.Branch, row); there.Verdict == apigen.WrapperClosingVerdictInFlight {
			return there, nil
		}
	}
	return c, nil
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
// qits-release's. A wrapper branch that ended without proof and was given up
// closes (qits-5025). It asks the git host for no branch and moves nothing. A
// project with no slug has no wrapper branch to name: an empty list. When
// qits-release cannot be read for any ticket the whole read fails (502;
// 503 when it is not wired), rather than answer a verdict it does not know.
func (s Service) wrapperClosings(ctx context.Context, project string) (WrapperClosings, error) {
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return WrapperClosings{}, err
	}
	return s.closingsIn(ctx, p)
}

// closingsAcross is GET /wrapper-closings: wrapperClosings of each project
// named, or of all, by the project's slug and then the ticket's number. When one
// project's cannot be read, the whole read fails.
func (s Service) closingsAcross(ctx context.Context, named []string) (WrapperClosings, error) {
	out := WrapperClosings{Closings: []WrapperClosing{}}
	projects, err := s.projectsNamed(ctx, named)
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		of, err := s.closingsIn(ctx, p)
		if err != nil {
			return WrapperClosings{}, err
		}
		out.Closings = append(out.Closings, of.Closings...)
	}
	return out, nil
}

func (s Service) closingsIn(ctx context.Context, p store.Project) (WrapperClosings, error) {
	out := WrapperClosings{Closings: []WrapperClosing{}}
	if p.Slug == "" {
		return out, nil
	}
	rows, err := s.q().ListProjectEntities(ctx, p.ID)
	if err != nil {
		return out, err
	}
	var tickets []int
	for i, e := range rows {
		if e.Archetype == apigen.ArchetypeTicket.String() && e.Status == lifecycle.Verified && e.Number >= 1 {
			tickets = append(tickets, i)
		}
	}
	if len(tickets) == 0 {
		return out, nil
	}
	slices.SortFunc(tickets, func(a, b int) int { return cmp.Compare(rows[a].Number, rows[b].Number) })
	wrapper, found, err := s.repositoriesOf(p.ID).wrapper(ctx)
	if err != nil {
		return out, app.Errorf(http.StatusBadGateway, "The project's wrapper repository could not be read from the git host: %v", err)
	}
	given, err := s.q().ListGivenUpOfVerified(ctx)
	if err != nil {
		return out, err
	}
	for _, i := range tickets {
		e := rows[i]
		q := renderQualified(p.Slug, e.Number)
		branch := branchOf(e, q)
		var row *app.WrapperRow
		if found {
			if row, err = s.D.ReleasesOf().WrapperRow(ctx, p.ID, p.Slug, branch); err != nil {
				if errors.Is(err, app.ErrUnknown) {
					return WrapperClosings{}, app.Errorf(http.StatusServiceUnavailable,
						"qits-release is not configured, so no wrapper closing can be read.")
				}
				return WrapperClosings{}, app.Errorf(http.StatusBadGateway,
					"The wrapper delivery of %s could not be read from qits-release: %v", q, err)
			}
		}
		closing := closingOf(q, branch, row)
		if closing.Verdict == apigen.WrapperClosingVerdictUnproven && slices.ContainsFunc(given, func(b store.GivenUpBranch) bool {
			return b.EntityID == e.ID && b.RepositoryID == wrapper.ID && b.Branch == branch
		}) {
			closing.Verdict = apigen.WrapperClosingVerdictClosing
		}
		if found {
			if closing, err = s.waitsElsewhere(ctx, e, closing); err != nil {
				return WrapperClosings{}, app.Errorf(http.StatusBadGateway,
					"The branches of %s in other projects could not be read from qits-release: %v", q, err)
			}
		}
		out.Closings = append(out.Closings, closing)
	}
	return out, nil
}
