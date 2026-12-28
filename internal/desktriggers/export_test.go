package desktriggers

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

var (
	NameUUID      = nameUUID
	IsoDuration   = isoDuration
	Cut           = cut
	Human         = human
	RequirementOf = requirementOf
)

// Message is message, with a hash of the test's.
func (s *Service) Message(hash string, w window, grouped map[string][]store.DeskTriggerEvent) string {
	return s.message(hash, w, grouped)
}

// Woken is whether a pass was asked for since the last call.
func (s *Service) Woken() bool {
	select {
	case <-s.wake:
		return true
	default:
		return false
	}
}

// Admit is admit with now.
func (s *Service) Admit(src Source, t Trigger, now time.Time) (string, error) {
	return s.admit(context.Background(), src, t, now)
}

// OpeningWithin bounds an opening message's reads until the test ends.
func OpeningWithin(t *testing.T, d time.Duration) {
	was := openingWithin
	openingWithin = d
	t.Cleanup(func() { openingWithin = was })
}
