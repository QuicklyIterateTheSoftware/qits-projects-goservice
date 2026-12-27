package work

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// WrapperEndingsConsumer keys the wrapper-endings listener's claims and
// watermark. It is storage: a new value is a new consumer.
const WrapperEndingsConsumer = "projects-goservice-wrapper-endings"

// branchDeliveryChanged is the part of a BranchDeliveryChanged this service
// reads (the Java vocabulary qits-release publishes, epic qits-3367).
type branchDeliveryChanged struct {
	events.NamedProject
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	QualifiedID string `json:"qualifiedId"`
	Step        string `json:"step"`
	Version     string `json:"version"`
}

// Listeners are the listeners that act on the platform's events.
//
// The first: a ticket's wrapper branch going LIVE (its wrapper release
// request finalized) moves the VERIFIED ticket to DONE (Java
// TicketWrapperDone.ended with FINALIZED). It starts at the head of the log.
//
// The second: a wrapper's main branch moving has its project.yml read again
// (projects.Service.Listener).
//
// The third: a release request or a branch that an item needs moved
// (needs.go).
//
// The fourth: a repository whose branch an item needs got another name
// (needs.go).
//
// The fifth: an agent that holds items was ended on purpose (ended.go).
//
// The sixth: a given-up branch was pushed again (givenupsweep.go).
func Listeners(d *app.Deps) []eventstream.Listener {
	s := Service{D: d}
	return []eventstream.Listener{{
		ConsumerID: WrapperEndingsConsumer,
		Names:      []string{"BranchDeliveryChanged"},
		Selects: func(f eventstream.Frame) bool {
			var ev branchDeliveryChanged
			return f.Decode(&ev) == nil && ev.Step == "LIVE" && strings.HasPrefix(ev.Branch, "ticket/")
		},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev branchDeliveryChanged
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable BranchDeliveryChanged is skipped", "event", f.ID, "error", err)
				return nil
			}
			return s.wrapperLive(ctx, ev)
		},
	}, projects.Service{D: d}.Listener(), s.needsListener(), s.needRenamesListener(),
		s.endedAgentsListener(), s.returnedBranchesListener()}
}

// wrapperLive closes the ticket a LIVE wrapper branch names, unless another
// branch of it is left to release (qits-4666), in any project. The wrapper may be
// another project's than the ticket's (qits-5428). A branch that
// names no ticket, or a repository that is not its
// project's wrapper, closes nothing; only a database that cannot be read
// fails, so the event is offered again.
func (s Service) wrapperLive(ctx context.Context, ev branchDeliveryChanged) error {
	if ev.Step != "LIVE" || !strings.HasPrefix(ev.Branch, "ticket/") {
		return nil
	}
	p, err := s.resolveProject(ctx, ev.Named())
	if err != nil {
		return transient(err)
	}
	if ev.Repository != p.Slug+"-"+p.Slug {
		return nil
	}
	qualified := strings.TrimPrefix(ev.Branch, "ticket/")
	e, err := s.resolve(ctx, qualified)
	if err != nil {
		return transient(err)
	}
	if e.Archetype != apigen.ArchetypeTicket.String() || s.qualifiedIDOf(ctx, e) != qualified {
		return nil
	}
	if e.Status != lifecycle.Verified {
		return nil
	}
	others, ok := s.nothingLeft(ctx, e)
	switch {
	case !ok:
	case len(others) > 0:
		s.done(ctx, e, s.releasedEverywhere(ctx, e, others))
	case e.ProjectID != p.ID: // the ledger does not name that wrapper: the reconcile looks again
	default:
		s.done(ctx, e, endedSentence(ev.Branch, app.WrapperEnding{Ending: "FINALIZED", QualifiedID: ev.QualifiedID, Version: ev.Version}))
	}
	return nil
}

// nothingLeft tells whether no branch of the VERIFIED ticket e is left to
// release, and in which other projects it has some. It asks for nothing: the
// reconcile does, and it closes the ticket when the others have followed or
// could not be read now.
func (s Service) nothingLeft(ctx context.Context, e store.Entity) (others []app.VerifiedItem, _ bool) {
	item, answer, ok := s.verifiedItem(ctx, e, true, true)
	if ok {
		item.each(func(i *app.VerifiedItem) { i.ReadOnly = true })
		var err error
		if answer, err = s.release(ctx, item); err != nil {
			answer = app.Released{Cause: err}
		}
	}
	if !answer.NothingToRelease {
		s.D.Log.Info("a ticket's wrapper release is live, but another branch of it is not known to be; the reconcile looks again",
			"ticket", e.ID, "held", answer.Held, "error", answer.Cause)
	}
	return item.others, answer.NothingToRelease
}

// transient is err when the event should be offered again: anything but a
// 404, which names nothing this service holds.
func transient(err error) error {
	var he *app.HTTPError
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return nil
	}
	return err
}
