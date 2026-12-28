package work

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
)

// WrapperEndingsConsumer keys the wrapper-endings listener's claims and
// watermark. It is storage: a new value is a new consumer.
const WrapperEndingsConsumer = "projects-goservice-wrapper-endings"

// branchDeliveryChanged is the part of a BranchDeliveryChanged this service
// reads (the Java vocabulary qits-release publishes, epic qits-3367).
type branchDeliveryChanged struct {
	events.NamedProject
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Step       string `json:"step"`
}

// Listeners are the listeners that act on the platform's events.
//
// The first: a ticket's branch going LIVE, in any repository, has the VERIFIED
// ticket looked at, which is DONE when nothing else of it is left to release
// (closesoon.go). It starts at the head of the log.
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
//
// The seventh: the agent of an item is not busy any more (closesoon.go).
func Listeners(d *app.Deps) []eventstream.Listener {
	s := Service{D: d}
	return []eventstream.Listener{{
		ConsumerID: WrapperEndingsConsumer,
		Names:      []string{"BranchDeliveryChanged"},
		Selects: func(f eventstream.Frame) bool {
			var ev branchDeliveryChanged
			return f.Decode(&ev) == nil && ev.Step == "LIVE" && (strings.HasPrefix(ev.Branch, "ticket/") || app.IsExternal(ev.Branch))
		},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev branchDeliveryChanged
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable BranchDeliveryChanged is skipped", "event", f.ID, "error", err)
				return nil
			}
			return s.branchLive(ctx, ev.Branch)
		},
	}, projects.Service{D: d}.Listener(), s.needsListener(), s.needRenamesListener(),
		s.endedAgentsListener(), s.returnedBranchesListener(), s.finishedAgentsListener()}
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
