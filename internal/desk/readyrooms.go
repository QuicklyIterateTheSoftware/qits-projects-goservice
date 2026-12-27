package desk

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The rooms whose item is ready for dev (qits-5413): an hour later their agent
// goes, and comes back when somebody opens the room.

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

// readAgents are the project's agents by name, read once in a pass.
type readAgents func() (map[string]workspaces.RunningAgent, error)

// settleRooms keeps since when each room's item is ready, and tells the rooms
// that are done with their agent. An error says that it could not tell.
func (s *Service) settleRooms(ctx context.Context, projectID string, now time.Time, live readAgents) (doneRooms, error) {
	q := s.q()
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil || len(rooms) == 0 || s.Runner == nil {
		return nil, err
	}
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	done := doneRooms{}
	for _, r := range rooms {
		e, err := q.GetEntity(ctx, r.EntityID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // the room is discarded with its item
		}
		if err != nil {
			return nil, err
		}
		if ready := lifecycle.IsAtOrPast(e.Status, lifecycle.ReadyForDev); ready != (r.ReadySince != nil) {
			r.ReadySince = nil
			if ready {
				r.ReadySince = &now
			}
			if err := q.SetRefinementReadySince(ctx, store.SetRefinementReadySinceParams{ID: r.ID, ReadySince: r.ReadySince}); err != nil {
				return nil, err
			}
		}
		item := resolve.ItemIn(p, e)
		if item.QualifiedID == "" {
			continue
		}
		over, err := s.agentIsOver(ctx, r, roomAgent(item.QualifiedID), now, live)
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
func (s *Service) agentIsOver(ctx context.Context, r store.Refinement, name string, now time.Time, live readAgents) (bool, error) {
	if r.LastDemandAt == nil {
		// It has no agent and nobody asked for one: it gets none by itself.
		_, err := s.q().GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: r.ProjectID, Name: name})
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
