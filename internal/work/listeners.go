package work

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
)

// WrapperEndingsConsumer keys the wrapper-endings listener's claims and
// watermark. It is storage: a new value is a new consumer.
const WrapperEndingsConsumer = "projects-goservice-wrapper-endings"

// branchDeliveryChanged is the part of a BranchDeliveryChanged this service
// reads (the Java vocabulary qits-release publishes, epic qits-3367).
type branchDeliveryChanged struct {
	ProjectID   string `json:"projectId"`
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	RequestID   string `json:"requestId"`
	QualifiedID string `json:"qualifiedId"`
	Step        string `json:"step"`
	Version     string `json:"version"`
}

// Own wires the dispatch when this service owns it
// (QITS_PROJECTS_DISPATCH_OWNED): d.Dispatch is client, and the answer the
// listeners to register. Not owned, nothing is wired and no listener is
// answered.
func Own(d *app.Deps, owned bool, client app.Dispatcher) []eventstream.Listener {
	if !owned {
		return nil
	}
	d.Dispatch = client
	return Listeners(d)
}

// Listeners are the listeners that act on the platform's events. They are
// registered only when this service owns the dispatch
// (QITS_PROJECTS_DISPATCH_OWNED): until the cutover the Java service owns
// those events, and a second owner would move the same items twice.
//
// The one listener: a ticket's wrapper branch going LIVE (its wrapper
// release request finalized) moves the VERIFIED ticket to DONE (Java
// TicketWrapperDone.ended with FINALIZED). It starts at the head of the
// log.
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
	}}
}

// wrapperLive closes the ticket a LIVE wrapper branch names. A branch that
// names no ticket of its project, or a repository that is not the
// project's wrapper, closes nothing; only a database that cannot be read
// fails, so the event is offered again.
func (s Service) wrapperLive(ctx context.Context, ev branchDeliveryChanged) error {
	if ev.Step != "LIVE" || !strings.HasPrefix(ev.Branch, "ticket/") {
		return nil
	}
	p, err := s.resolveProject(ctx, ev.ProjectID)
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
	if e.Archetype != lifecycle.Ticket || e.ProjectID != p.ID || s.qualifiedIDOf(ctx, e) != qualified {
		return nil
	}
	request := ev.QualifiedID
	if request == "" {
		request = ev.RequestID
	}
	s.done(ctx, e, endedSentence(ev.Branch, app.WrapperEnding{Ending: "FINALIZED", QualifiedID: request, Version: ev.Version}))
	return nil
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
