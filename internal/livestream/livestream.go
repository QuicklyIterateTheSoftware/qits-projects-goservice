// Package livestream serves GET /projects/api/live (qits-5603): what an open
// page follows of one refinement room, with the list of its project's other
// rooms, or of one named agent, as it changes.
// The rows are told by refinement.Rooms and desk.Service, through app.Deps.Live.
//
// It is for open pages only: nothing is kept and nothing comes again. What
// another part or a person acts on later goes to qits-events.
package livestream

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/live"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
)

// API serves the stream.
type API struct {
	D     *app.Deps
	Rooms refinement.Rooms
	Desk  *desk.Service
}

// StreamLive answers GET /projects/api/live.
func (a API) StreamLive(w http.ResponseWriter, r *http.Request) {
	sub, err := a.subscription(r)
	if err == nil {
		if c := auth.ClaimsFrom(r.Context()); c != nil && c.ExpiresAt != nil {
			sub.Until = c.ExpiresAt.Time
		}
		err = a.D.Live.Serve(w, r, sub)
	}
	if errors.Is(err, live.ErrTooMany) || errors.Is(err, live.ErrClosed) {
		err = app.Errorf(http.StatusServiceUnavailable, "No live stream now: %s. Dial again.", strings.TrimPrefix(err.Error(), "live: "))
	}
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
	}
}

// subscription is what the caller asked for and may read.
func (a API) subscription(r *http.Request) (live.Subscription, error) {
	c, q := caller.From(r.Context()), r.URL.Query()
	room, agent := strings.TrimSpace(q.Get("refinement")), strings.TrimSpace(q.Get("agent"))
	if (room == "") == (agent == "") {
		return live.Subscription{}, app.Errorf(http.StatusBadRequest, "Name one work item (refinement=<its qualified id>) or one named agent (agent=<its name>).")
	}
	if a.D.Live == nil {
		return live.Subscription{}, app.Errorf(http.StatusServiceUnavailable, "The live stream is not served here.")
	}
	if room != "" {
		followed, err := a.Rooms.Followed(r.Context(), c, room)
		return live.Subscription{Sees: func(f live.Frame) bool { return followed.Sees(c, f) }}, err
	}
	named, err := a.Desk.FollowedAgent(r.Context(), c, agent)
	return live.Subscription{
		Sees:  func(f live.Frame) bool { return f.Kind == desk.LiveKind && f.ID == named.Name },
		State: func(ctx context.Context) ([]live.Frame, error) { return a.Desk.LiveAgents(ctx) },
	}, err
}
