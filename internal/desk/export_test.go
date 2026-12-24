package desk

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// What the external tests reach of the package's own.

func Classify(route string, notFoundIsContract bool, status int, body string) Reply {
	return classify(route, notFoundIsContract, daemon.Answer{Status: status, Body: []byte(body)})
}

func (s *Service) Unreachable(projectID string, err error) Reply {
	return s.unreachable(bg, projectID, err)
}

type Pin = pin

func Pins(cfg config.Desk) []Pin { return pins(cfg) }

func Image(cfg config.Desk, domain string) (string, error) { return image(cfg, domain) }

func Compose(cfg config.Desk, domain string, p store.Project, row store.FrontDesk, document []byte) (systemleases.Spec, string, string, error) {
	c, err := compose(cfg, domain, p, row, document)
	return c.spec, string(c.json), c.hash, err
}

func FromDaemon(reported, activity string) string { return fromDaemon(reported, activity) }

// SetPoll sets how often a removed desk's ending lease is read.
func (s *Service) SetPoll(d time.Duration) { s.poll = d }

func (s *Service) Observe(l systemleases.Lease) bool { return s.observe(bg, l) }

func (s *Service) Roll(projectID string) { s.roll(bg, projectID) }

func (s *Service) Evidenced(projectID, commandID string) {
	s.evidenced(projectID, commandID, s.D.Clock())
}

// SetStarted sets when the process took up the desks.
func (s *Service) SetStarted(t time.Time) { s.started = t }

func (s *Service) CommandAgent(projectID, commandID string) string {
	return s.named.commandAgent(projectID, commandID)
}

func (s *Service) Note(projectID, name, commandID, sessionID string) {
	s.named.note(projectID, name, commandID, sessionID)
}

func (s *Service) DeliverPending(projectID string) { s.deliverPending(bg, projectID) }

func (s *Service) ObserveAgents(projectID string) { s.named.observe(bg, projectID) }

var bg = context.Background()

// SetEndingDeadline sets how long a removed desk's lease is waited on.
func SetEndingDeadline(d time.Duration) { endingDeadline = d }

// SetRelayPace sets the capability relay's attempts and waits.
func SetRelayPace(attempts int, initial, most time.Duration) {
	relayAttempts, relayInitial, relayMax = attempts, initial, most
}

// Relay runs one capability relay window.
func (s *Service) Relay(ctx context.Context, projectID string) { s.relayCapabilities(ctx, projectID) }

// SetRefreshCooldown sets how long a refreshed lease is left alone.
func SetRefreshCooldown(d time.Duration) { refreshCooldown = d }

// DeliveryWaits: a delivery of the project's held prompts waits for the
// running one.
func (s *Service) DeliveryWaits(projectID string) bool { return s.delivering.waits(projectID) }

// ObserveWaits: a look at the project's named agents waits for the running one.
func (s *Service) ObserveWaits(projectID string) bool { return s.named.observing.waits(projectID) }

func (t *turns) waits(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.keys[key] != nil && t.keys[key].waiting
}
