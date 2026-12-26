package desk

import (
	"context"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
)

// What the external tests reach of the package's own.

type Pin = pin

func Pins(cfg config.Desk) []Pin { return pins(cfg) }

// Reported is a session as qits-workspaces said it is.
func Reported(key, state, commandID, sessionID, detail string) reported {
	return reported{key, state, commandID, sessionID, detail}
}

func (s *Service) Report(projectID string, sessions ...reported) { s.onReport(bg, projectID, sessions) }

func (s *Service) ObserveAgents(projectID string) { s.named.observe(bg, projectID) }

// ObserveWaits: a look at the project's named agents waits for the running one.
func (s *Service) ObserveWaits(projectID string) bool {
	t := &s.named.observing
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.keys[projectID] != nil && t.keys[projectID].waiting
}

// PassWaiters is how many callers wait for the project's next pass.
func (s *Service) PassWaiters(projectID string) int {
	s.passes.mu.Lock()
	defer s.passes.mu.Unlock()
	if q := s.passes.projects[projectID]; q != nil && q.next != nil {
		return q.next.callers
	}
	return 0
}

var bg = context.Background()
