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

// Slots is slots now.
func (s *Service) Slots(windowID string) string {
	return s.slots(context.Background(), windowID, time.Now())
}

// Message is message, for the Slots section no source fills yet.
func (s *Service) Message(slug, hash string, w window, grouped map[string][]store.DeskTriggerEvent, slots string) string {
	return s.message(slug, hash, w, grouped, slots)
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
