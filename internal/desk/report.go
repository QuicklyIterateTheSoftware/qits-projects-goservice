package desk

import (
	"context"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The surfaces of a desk's own sessions.
const (
	roomSurface = "epic.chat"
	deskSurface = "project.work"
)

// The keys a report names its sessions by: the desk's own, a named agent's
// after agentKeyPrefix, and a room's, which is its work item's id.
const (
	frontDeskKey   = "front-desk"
	agentKeyPrefix = "agent:"
)

// reported is a session as qits-workspaces said it is.
type reported struct{ key, state, commandID, sessionID, detail string }

func find(report []reported, key string) reported {
	for _, r := range report {
		if r.key == key {
			return r
		}
	}
	return reported{}
}

// onReport records what qits-workspaces said of the sessions (Java
// RefinementSessions.apply and NamedAgentHost.onReport): the desk's session, the named agents'
// sessions and commands, and each room's session state. The report is written
// in one transaction, and the rooms are hinted after it commits, so a reader
// never sees it half applied.
func (s *Service) onReport(ctx context.Context, projectID string, report []reported) {
	namesAnAgent := false
	for _, e := range report {
		namesAnAgent = namesAnAgent || strings.HasPrefix(e.key, agentKeyPrefix)
	}
	var moved []int64
	err := s.inTx(ctx, func(q *store.Queries) error {
		moved = moved[:0]
		if desk := find(report, frontDeskKey); desk.sessionID != "" {
			if err := q.SetFrontDeskSessionID(ctx, store.SetFrontDeskSessionIDParams{ProjectID: projectID, SessionID: &desk.sessionID}); err != nil {
				return err
			}
		}
		for _, e := range report {
			name, ok := strings.CutPrefix(e.key, agentKeyPrefix)
			if !ok || e.sessionID == "" {
				continue
			}
			if err := q.SetNamedAgentSessionID(ctx, store.SetNamedAgentSessionIDParams{ProjectID: projectID, Name: name, SessionID: &e.sessionID}); err != nil {
				return err
			}
		}
		rooms, err := q.ListProjectRefinements(ctx, projectID)
		if err != nil {
			return err
		}
		for _, r := range rooms {
			e := find(report, r.EntityID)
			state := e.state
			if state == "" {
				state = Stopped
			}
			detail, command := optional(e.detail), optional(e.commandID)
			session := r.SessionID
			if e.sessionID != "" {
				session = &e.sessionID
			}
			if text(r.SessionState) == state && text(r.SessionDetail) == text(detail) && text(r.SessionCommandID) == text(command) &&
				text(r.SessionID) == text(session) {
				continue
			}
			if err := q.SetRefinementSession(ctx, store.SetRefinementSessionParams{ID: r.ID, SessionState: &state,
				SessionDetail: detail, SessionCommandID: command, SessionID: session}); err != nil {
				return err
			}
			moved = append(moved, r.ID)
		}
		return nil
	})
	if err != nil {
		s.D.Log.Warn("could not record the agents' sessions", "project", projectID, "error", err)
		return
	}
	if s.D.RoomHints != nil {
		for _, id := range moved {
			s.D.RoomHints.Hint(strconv.FormatInt(id, 10), "process")
		}
	}
	if namesAnAgent {
		s.named.observe(ctx, projectID)
	}
}
