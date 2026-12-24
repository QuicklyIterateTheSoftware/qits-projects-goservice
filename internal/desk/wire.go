package desk

import (
	"context"
	"strconv"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// The surfaces of a desk's own sessions.
const (
	roomSurface = "epic.chat"
	deskSurface = "project.work"
)

// The hint topics a projectChanged frame names (Java AgentDaemonRegistry).
var topics = map[string]string{"EPICS": "epics", "TICKETS": "tickets", "COMMANDS": "agent-activity"}

// wire is the desks' ear on the daemons' control sockets.
type wire struct{ s *Service }

// Hello: a daemon said hello. It is sent its credentials and sessions, and
// the prompts held for its named agents (Java AgentDaemonRegistry.onHello);
// when the desks are owned, its harness capabilities are read
// (AgentCapabilityRelay).
func (w wire) Hello(projectID string) {
	if w.s.Leases != nil {
		go w.s.relayCapabilities(context.Background(), projectID)
	}
	go func() {
		ctx := context.Background()
		w.s.pushCredentials(ctx, projectID)
		w.s.pushSessions(ctx, projectID)
		w.s.deliverPending(ctx, projectID)
		w.s.named.observe(ctx, projectID)
	}()
}

// Frame handles the frames that move the desks' rows.
func (w wire) Frame(projectID string, f daemon.Frame) {
	s := w.s
	if daemon.EvidencesUse(f) {
		s.evidenced(projectID, f.CommandID, daemon.UsedAt(f, s.D.Clock()))
	}
	switch f.Type {
	case daemon.TypeSessionReport:
		go s.onReport(context.Background(), projectID, f.Sessions)
	case daemon.TypeProjectChanged:
		if topic, ok := topics[f.Topic]; ok && s.D.Hints != nil {
			s.D.Hints.Hint(projectID, topic)
		}
		if f.Topic == "COMMANDS" {
			go s.named.observe(context.Background(), projectID)
		}
	case daemon.TypeAgentActivity:
		if s.D.Hints != nil {
			s.D.Hints.Hint(projectID, "agent-activity")
		}
		if f.State == daemon.ActivityIdle && s.OnIdle != nil {
			s.OnIdle()
		}
	}
}

// Gone: the daemon went; its named agents read STARTING or STOPPED now.
func (w wire) Gone(projectID string) {
	go w.s.named.observe(context.Background(), projectID)
}

// evidenced stamps use at a time on a running desk and on the named agent
// whose command it is, at most once a minute each (Java
// FrontDeskDemand.evidenced and NamedAgentHost.evidenced).
func (s *Service) evidenced(projectID, commandID string, at time.Time) {
	if !s.due(projectID, at) {
		return
	}
	go func() {
		ctx := context.Background()
		if err := s.q().StampFrontDeskEvidence(ctx, store.StampFrontDeskEvidenceParams{ProjectID: projectID, UsedAt: at}); err != nil {
			s.D.Log.Debug("could not stamp demand on the desk", "project", projectID, "error", err)
		}
		if name := s.named.commandAgent(projectID, commandID); name != "" {
			floor := s.D.Config.Desk.IdleFloor(s.D.Clock())
			_ = s.q().StampNamedAgentEvidence(ctx, store.StampNamedAgentEvidenceParams{ProjectID: projectID, Name: name,
				UsedAt: at, Floor: floor})
		}
	}()
}

func (s *Service) due(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.evidence[key]; ok && now.Sub(last) < evidenceInterval {
		return false
	}
	s.evidence[key] = now
	return true
}

// credentials are the tokens the project's daemon's sessions run on (Java
// DeskSessionCredentials.compose): the front desk's (delivery while
// delivery is on, else session), the desk's agents', each room's and each
// named agent's.
func (s *Service) credentials(ctx context.Context, projectID string) (daemon.SessionCredentials, error) {
	out := daemon.SessionCredentials{Type: daemon.TypeSessionCredentials, Credentials: []daemon.Credential{}}
	q := s.q()
	add := func(key string, tok, sub *string) {
		if tok != nil && *tok != "" {
			out.Credentials = append(out.Credentials, daemon.Credential{Key: key, Token: *tok, Subject: text(sub)})
		}
	}
	if row, ok, err := s.deskOf(ctx, projectID); err != nil {
		return out, err
	} else if ok {
		p, err := q.GetProject(ctx, projectID)
		if err == nil && p.DeliveryEnabled && row.DeliveryTokenValue != nil && *row.DeliveryTokenValue != "" {
			add(daemon.FrontDeskKey, row.DeliveryTokenValue, row.DeliveryTokenSubject)
		} else {
			add(daemon.FrontDeskKey, row.SessionTokenValue, row.SessionTokenSubject)
		}
		add(daemon.DeskAgentsKey, row.SessionTokenValue, row.SessionTokenSubject)
	}
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil {
		return out, err
	}
	for _, r := range rooms {
		if r.TokenSubject != nil && *r.TokenSubject != "" {
			add(r.EntityID, r.TokenValue, r.TokenSubject)
		}
	}
	agents, err := q.ListNamedAgents(ctx, projectID)
	if err != nil {
		return out, err
	}
	for _, a := range agents {
		add(daemon.AgentKey(a.Name), a.TokenValue, a.TokenSubject)
	}
	return out, nil
}

// pushCredentials sends the daemon its sessions' tokens, when it takes them.
// The log names keys and subjects, never a token.
func (s *Service) pushCredentials(ctx context.Context, projectID string) {
	if !s.Host.Registry.Accepts(projectID, daemon.SessionCredentialsCapability) {
		return
	}
	frame, err := s.credentials(ctx, projectID)
	if err == nil {
		err = s.Host.Registry.Send(ctx, projectID, frame)
	}
	if err != nil {
		s.D.Log.Warn("could not send the desk daemon its session credentials", "project", projectID)
		return
	}
	keys := make([]string, len(frame.Credentials))
	for i, c := range frame.Credentials {
		keys[i] = c.Key + " (" + c.Subject + ")"
	}
	s.D.Log.Debug("sent the desk daemon its session credentials", "project", projectID, "credentials", keys)
}

// sessions are the sessions the daemon is asked to keep (Java
// RefinementSessions.compose).
func (s *Service) sessions(ctx context.Context, projectID string) (daemon.Sessions, error) {
	out := daemon.Sessions{Type: daemon.TypeSessions, Sessions: []daemon.Session{}}
	q := s.q()
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return out, err
	}
	now := s.D.Clock()
	row, ok, err := s.deskOf(ctx, projectID)
	if err != nil {
		return out, err
	}
	var resume *string
	if ok && row.SessionID != nil && *row.SessionID != "" {
		resume = row.SessionID
	}
	if p.FrontDeskLifecycle == AlwaysOn {
		out.Sessions = append(out.Sessions, daemon.Session{Key: daemon.FrontDeskKey, Surface: deskSurface, State: daemon.Running, ResumeSessionID: resume})
	} else if resume != nil {
		out.Sessions = append(out.Sessions, daemon.Session{Key: daemon.FrontDeskKey, Surface: deskSurface, State: daemon.Stopped, ResumeSessionID: resume})
	}
	rooms, err := q.ListProjectRefinements(ctx, projectID)
	if err != nil {
		return out, err
	}
	for _, r := range rooms {
		state := daemon.Stopped
		if s.recent(r.LastDemandAt, now) {
			state = daemon.Running
		}
		out.Sessions = append(out.Sessions, daemon.Session{Key: r.EntityID, Surface: roomSurface, State: state,
			ResumeSessionID: r.SessionID, Entity: s.entity(ctx, q, p, r.EntityID)})
	}
	if s.Host.Registry.Accepts(projectID, daemon.NamedAgentsCapability) {
		agents, err := q.ListNamedAgents(ctx, projectID)
		if err != nil {
			return out, err
		}
		for _, a := range agents {
			if a.LastDemandAt == nil {
				continue // every named agent is kept: wanted once asked for
			}
			var resume *string
			if a.SessionID != nil && *a.SessionID != "" {
				resume = a.SessionID
			}
			out.Sessions = append(out.Sessions, daemon.Session{Key: daemon.AgentKey(a.Name), Surface: a.Surface,
				State: daemon.Running, ResumeSessionID: resume})
		}
	}
	return out, nil
}

// entity is what a room's session is told of its work item (Java
// RefinementSessions.factsOf); nil when it cannot be read.
func (s *Service) entity(ctx context.Context, q *store.Queries, p store.Project, entityID string) *daemon.Entity {
	e, err := q.GetEntity(ctx, entityID)
	if err != nil {
		return nil
	}
	out := &daemon.Entity{Title: e.Title, Status: e.Status}
	if e.Number >= 1 && p.Slug != "" {
		qid := p.Slug + "-" + strconv.FormatInt(int64(e.Number), 10)
		out.QualifiedID = &qid
	}
	out.Blocked, out.BlockSource = work.BlockSource(e, s.D.Clock())
	return out
}

// pushSessions sends the daemon the sessions it is to keep, when it takes
// them.
func (s *Service) pushSessions(ctx context.Context, projectID string) {
	if !s.Host.Registry.Accepts(projectID, daemon.SessionsCapability) {
		return
	}
	frame, err := s.sessions(ctx, projectID)
	if err == nil {
		err = s.Host.Registry.Send(ctx, projectID, frame)
	}
	if err != nil {
		s.D.Log.Warn("could not send the desk daemon its sessions", "project", projectID, "error", err)
	}
}

// onReport records a daemon's session report (Java RefinementSessions.apply
// and NamedAgentHost.onReport): the desk's session, the named agents'
// sessions and commands, and each room's session state. The report is written
// in one transaction, and the rooms are hinted after it commits, so a reader
// never sees it half applied.
func (s *Service) onReport(ctx context.Context, projectID string, report []daemon.ReportedState) {
	namesAnAgent := false
	for _, e := range report {
		if name, ok := daemon.AgentName(e.Key); ok {
			namesAnAgent = true
			s.named.note(projectID, name, e.CommandID, e.SessionID)
		}
	}
	var moved []int64
	err := s.inTx(ctx, func(q *store.Queries) error {
		moved = moved[:0]
		if desk, ok := daemon.Find(report, daemon.FrontDeskKey); ok && desk.SessionID != "" {
			if err := q.SetFrontDeskSessionID(ctx, store.SetFrontDeskSessionIDParams{ProjectID: projectID, SessionID: &desk.SessionID}); err != nil {
				return err
			}
		}
		for _, e := range report {
			name, ok := daemon.AgentName(e.Key)
			if !ok || e.SessionID == "" {
				continue
			}
			if err := q.SetNamedAgentSessionID(ctx, store.SetNamedAgentSessionIDParams{ProjectID: projectID, Name: name, SessionID: &e.SessionID}); err != nil {
				return err
			}
		}
		rooms, err := q.ListProjectRefinements(ctx, projectID)
		if err != nil {
			return err
		}
		for _, r := range rooms {
			e, _ := daemon.Find(report, r.EntityID)
			state := e.State
			if state == "" {
				state = daemon.Stopped
			}
			detail, command := optional(e.Detail), optional(e.CommandID)
			session := r.SessionID
			if e.SessionID != "" {
				session = &e.SessionID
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
		s.D.Log.Warn("could not record the desk daemon's session report", "project", projectID, "error", err)
		return
	}
	if s.D.RoomHints != nil {
		for _, id := range moved {
			s.D.RoomHints.Hint(strconv.FormatInt(id, 10), "process")
		}
	}
	if namesAnAgent {
		s.deliverPending(ctx, projectID)
		s.named.observe(ctx, projectID)
	}
}
