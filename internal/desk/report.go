package desk

import (
	"context"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The surfaces of a desk's own sessions.
const (
	roomSurface = "epic.chat"
	deskSurface = "project.work"
)

// The keys a report names its sessions by: the desk's own, a named agent's
// after agentKeyPrefix, and a room's, which is its work item's id. No
// two items share one, whatever their projects.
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
// RefinementSessions.apply and NamedAgentHost.onReport): the desk's session, the
// named agents' sessions and commands, and the session state of each room of
// every project. A new conversation of the desk is owed its opening message
// (qits-5515), and ends the request that asked for it (qits-5513). The report
// is written in one transaction, and the rooms are hinted after it commits, so
// a reader never sees it half applied.
func (s *Service) onReport(ctx context.Context, home string, report []reported) {
	namesAnAgent := false
	for _, e := range report {
		namesAnAgent = namesAnAgent || strings.HasPrefix(e.key, agentKeyPrefix)
	}
	var moved []int64
	owed := false
	now := s.D.Clock()
	var briefHash string
	if desk := find(report, frontDeskKey); desk.sessionID != "" {
		briefHash = guide.RenderHash(ctx, s.D, "desk")
	}
	err := s.inTx(ctx, func(q *store.Queries) error {
		moved = moved[:0]
		if desk := find(report, frontDeskKey); desk.sessionID != "" {
			n, err := q.SetFrontDeskSessionID(ctx, store.SetFrontDeskSessionIDParams{
				ProjectID: home,
				SessionID: &desk.sessionID,
				At:        &now,
				BriefHash: briefHash,
			})
			if err != nil {
				return err
			}
			if n > 0 { // another conversation than the one before, or the first
				if owed, err = desktriggers.OweOpening(ctx, q, home, desk.sessionID, now); err != nil {
					return err
				}
			}
		}
		for _, e := range report {
			name, ok := strings.CutPrefix(e.key, agentKeyPrefix)
			if !ok || e.sessionID == "" {
				continue
			}
			if err := q.SetNamedAgentSessionID(ctx, store.SetNamedAgentSessionIDParams{ProjectID: home, Name: name, SessionID: &e.sessionID}); err != nil {
				return err
			}
		}
		rooms, err := q.ListRooms(ctx)
		if err != nil {
			return err
		}
		for _, row := range rooms {
			r := row.Refinement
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
		s.D.Log.Warn("could not record the agents' sessions", "project", home, "error", err)
		return
	}
	if owed {
		s.D.Log.Info("the desk's conversation is new; its opening message is owed", "project", home)
		s.Triggers.Wake()
	}
	if s.D.RoomHints != nil {
		for _, id := range moved {
			s.D.RoomHints.Hint(strconv.FormatInt(id, 10), "process")
		}
	}
	if namesAnAgent {
		s.named.observe(ctx)
	}
}
