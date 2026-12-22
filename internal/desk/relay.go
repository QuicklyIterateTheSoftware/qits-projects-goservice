package desk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
)

// The daemon route the relay reads.
const agentsAvailable = "agents/available"

// The relay's pace (Java qits.projects.agent-capabilities.relay-*): twelve
// reads, the wait doubling from 2 s up to 30 s, about four minutes in all.
var (
	relayAttempts = 12
	relayInitial  = 2 * time.Second
	relayMax      = 30 * time.Second
)

// relayKind is what one read of the capability report came to.
type relayKind int

const (
	// relayRecorded: a report was written. Done.
	relayRecorded relayKind = iota
	// relayAbsent: the daemon names no capabilities, an older one. Done.
	relayAbsent
	// relayBroken: not this contract, or a harness the platform does not
	// know. Done, and warned about.
	relayBroken
	// relayNotReady: nothing answered, or the answer said "not yet". Asked
	// again.
	relayNotReady
)

// relayCapabilities reads the desk's harness capability report once its
// daemon said hello and records it in the catalogue (Java
// AgentCapabilityRelay). One window per project at a time; a daemon not
// ready yet is asked again with a growing wait, and a window that ends
// unanswered is warned about. Nothing here fails anything.
func (s *Service) relayCapabilities(ctx context.Context, projectID string) {
	s.mu.Lock()
	if s.relaying == nil {
		s.relaying = map[string]bool{}
	}
	if s.relaying[projectID] {
		s.mu.Unlock()
		return
	}
	s.relaying[projectID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.relaying, projectID)
		s.mu.Unlock()
	}()
	wait := relayInitial
	detail := "no attempt was made"
	for attempt := 1; attempt <= relayAttempts; attempt++ {
		var kind relayKind
		kind, detail = s.readCapabilities(ctx, projectID)
		if kind != relayNotReady {
			return
		}
		if attempt == relayAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(relayMax, wait*2)
	}
	s.D.Log.Warn("gave up reading the harness capability report; the catalogue keeps what it has, and the next hello"+
		" relays again", "project", projectID, "attempts", relayAttempts, "last", detail)
}

// readCapabilities is one read, classified: a 404 is absent, another
// non-2xx or no answer is not ready.
func (s *Service) readCapabilities(ctx context.Context, projectID string) (relayKind, string) {
	a, err := s.Host.Get(ctx, projectID, agentsAvailable)
	var big *daemon.TooLarge
	if errors.As(err, &big) {
		return relayBroken, err.Error() // the client warned about it
	}
	if err != nil {
		return relayNotReady, "could not reach the daemon: " + unreachable(projectID, err).Message
	}
	if a.Status == 404 {
		return relayAbsent, "the daemon answered 404 for " + agentsAvailable
	}
	if a.Status/100 != 2 {
		return relayNotReady, "the daemon answered " + itoa(a.Status) + " for " + agentsAvailable
	}
	return s.ingestCapabilities(ctx, projectID, a.Body)
}

// ingestCapabilities decodes and records one answer. No body is not ready;
// a body that is not a report is broken; one naming no capabilities is an
// older daemon. The report's reporter and image version are filled in when
// the daemon names neither.
func (s *Service) ingestCapabilities(ctx context.Context, projectID string, body []byte) (relayKind, string) {
	if strings.TrimSpace(string(body)) == "" {
		return relayNotReady, "the daemon answered with an empty body"
	}
	var r agentconfig.CapabilityReport
	if err := json.Unmarshal(body, &r); err != nil {
		s.D.Log.Warn("a daemon answered with a body that is not a capability report", "project", projectID, "error", err)
		return relayBroken, "the body is not a capability report"
	}
	if len(r.Capabilities) == 0 {
		s.D.Log.Debug("a daemon reports no harness capabilities; the catalogue keeps what it has", "project", projectID)
		return relayAbsent, "the daemon named no capabilities"
	}
	if r.ReportedBy == nil || strings.TrimSpace(*r.ReportedBy) == "" {
		by := "project-agent/" + projectID
		r.ReportedBy = &by
	}
	if r.ImageVersion == nil || strings.TrimSpace(*r.ImageVersion) == "" {
		pin := s.D.Config.Desk.AgentImageVersion
		r.ImageVersion = &pin
	}
	n, err := agentconfig.Service{D: s.D}.Record(ctx, r)
	if err != nil {
		var he *app.HTTPError
		if errors.As(err, &he) {
			s.D.Log.Warn("a desk's capability report was refused", "project", projectID, "reason", he.Message)
			return relayBroken, "the report was refused: " + he.Message
		}
		s.D.Log.Warn("could not record a desk's capability report", "project", projectID, "error", err)
		return relayBroken, "could not record the report"
	}
	s.D.Log.Info("recorded the harness capability reports of a desk", "project", projectID, "reports", n)
	return relayRecorded, "recorded"
}
