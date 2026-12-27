package desk

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The rooms whose item is ready for dev (qits-5413): an hour later their agent
// goes, and comes back when somebody opens the room.

// room is a refinement room of any project, with what its agent is named by:
// the qualified id, the title and the status of its item.
type room struct {
	store.Refinement
	item, title, status string
}

// rooms are the rooms of every project, oldest first. One without its item, or
// whose project has no slug, has no name for an agent: it is left out, and the
// others are not held up by it.
func (s *Service) rooms(ctx context.Context) ([]room, error) {
	rows, err := s.q().ListRooms(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]room, 0, len(rows))
	for _, r := range rows {
		item := resolve.ItemIn(store.Project{Slug: strings.TrimSpace(r.Slug)}, store.Entity{Number: r.Number})
		if item.QualifiedID == "" {
			continue
		}
		out = append(out, room{Refinement: r.Refinement, item: item.QualifiedID, title: r.Title, status: r.Status})
	}
	return out, nil
}

// doneRooms are the rooms that are to have no agent, by their id, each with
// when it was last asked for.
type doneRooms map[int64]*time.Time

// roomWants: the room wants its agent. One the keeper did not find done after
// its hour does, also stopped: it has a message to hear first.
func (s *Service) roomWants(r store.Refinement, done doneRooms, now time.Time) bool {
	if _, ok := done[r.ID]; ok {
		return false
	}
	return refinement.Wanted(s.D.Config.Desk, r, now) || r.LastDemandAt != nil && s.D.Config.Desk.RoomDone(r.ReadySince, now)
}

// readAgents are the home's agents by name, read once in a pass.
type readAgents func() (map[string]projectAgent, error)

// settleRooms keeps since when each room's item is ready, and tells the rooms
// that are done with their agent. An error says that it could not tell.
func (s *Service) settleRooms(ctx context.Context, home string, now time.Time, live readAgents) (doneRooms, error) {
	rooms, err := s.rooms(ctx)
	if err != nil || len(rooms) == 0 || s.Runner == nil {
		return nil, err
	}
	done := doneRooms{}
	for _, r := range rooms {
		if ready := lifecycle.IsAtOrPast(r.status, lifecycle.ReadyForDev); ready != (r.ReadySince != nil) {
			r.ReadySince = nil
			if ready {
				r.ReadySince = &now
			}
			if err := s.q().SetRefinementReadySince(ctx, store.SetRefinementReadySinceParams{ID: r.ID, ReadySince: r.ReadySince}); err != nil {
				return nil, err
			}
		}
		over, err := s.agentIsOver(ctx, home, r, now, live)
		if err != nil {
			return nil, err
		}
		if over {
			done[r.ID] = r.LastDemandAt
		}
	}
	return done, nil
}

// agentIsOver: the room is to have no agent. A removal deletes the message an
// agent has not heard, so one that has any, or works, is kept.
func (s *Service) agentIsOver(ctx context.Context, home string, r room, now time.Time, live readAgents) (bool, error) {
	name := roomAgent(r.item)
	if r.LastDemandAt == nil {
		// It has no agent and nobody asked for one: it gets none by itself.
		_, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: home, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	if !s.D.Config.Desk.RoomDone(r.ReadySince, now) {
		return false, nil
	}
	// Asked for after its hour, it goes an hour after its last use; else soon
	// after it has nothing left to do.
	idle := config.RoomGrace
	if r.LastDemandAt != nil && !r.LastDemandAt.Before(r.ReadySince.Add(config.RoomReadyFor)) {
		idle = config.RoomReadyFor
	}
	if r.LastDemandAt != nil && now.Sub(*r.LastDemandAt) < idle {
		return false, nil
	}
	running, err := live()
	if err != nil {
		return false, err
	}
	return !inUse(running[name], idle, now), nil
}
