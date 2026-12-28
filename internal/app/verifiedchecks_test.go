package app

import (
	"slices"
	"testing"
	"time"
)

// A ticket has one time, the earlier one. No more are taken than asked for, the
// longest due first, and none that runs.
func TestTakeVerifiedChecks(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	d := &Deps{Now: func() time.Time { return now }}
	start := now
	take := func(n int, running map[string]bool, next time.Duration, want ...string) {
		t.Helper()
		ids, at := d.TakeVerifiedChecks(n, running)
		if !slices.Equal(ids, want) || (at == nil) != (next < 0) || at != nil && !at.Equal(start.Add(next)) {
			t.Fatalf("took %v, next %v; want %v, %v", ids, at, want, next)
		}
	}
	take(4, nil, -1)
	d.CheckVerifiedSoon("a", 10*time.Second)
	d.CheckVerifiedSoon("b", 5*time.Second)
	d.CheckVerifiedSoon("a", 8*time.Second)
	d.CheckVerifiedSoon("b", 9*time.Second) // later: the first stays
	select {
	case <-d.VerifiedChecksWake():
	default:
		t.Fatal("the loop is not told")
	}
	take(4, nil, 5*time.Second)
	now = start.Add(8 * time.Second)
	take(0, nil, 5*time.Second)
	take(1, nil, 8*time.Second, "b")
	take(4, map[string]bool{"a": true}, -1)
	take(4, nil, -1, "a")
	take(4, nil, -1)
}
