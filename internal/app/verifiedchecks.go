package app

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// verifiedChecks is when each VERIFIED ticket is to be looked at, by its id. It
// is only in memory: the regular pass finds what a restart forgot.
type verifiedChecks struct {
	mu   sync.Mutex
	due  map[string]time.Time
	wake chan struct{}
}

// CheckVerifiedSoon has the loop that closes VERIFIED tickets
// (work.KeepClosingVerified) look at this one after that time: it may have
// nothing left to release. It never waits. A ticket has one time, the earlier
// one; asked for while it is looked at, it is looked at again.
func (d *Deps) CheckVerifiedSoon(entityID string, after time.Duration) {
	at := d.Clock().Add(after)
	c := &d.verified
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.due[entityID]; ok && !at.Before(old) {
		return
	}
	if c.due == nil {
		c.due = map[string]time.Time{}
	}
	c.due[entityID] = at
	select {
	case c.wakes() <- struct{}{}:
	default:
	}
}

// VerifiedChecksWake is told when CheckVerifiedSoon brought a time forward.
func (d *Deps) VerifiedChecksWake() <-chan struct{} {
	d.verified.mu.Lock()
	defer d.verified.mu.Unlock()
	return d.verified.wakes()
}

// TakeVerifiedChecks takes at most n tickets that are due, the longest due
// first, and leaves those of running. next is when the next of the
// others is due, nil for none.
func (d *Deps) TakeVerifiedChecks(n int, running map[string]bool) (ids []string, next *time.Time) {
	at := d.Clock()
	c := &d.verified
	c.mu.Lock()
	defer c.mu.Unlock()
	waiting := slices.SortedFunc(maps.Keys(c.due), func(a, b string) int { return c.due[a].Compare(c.due[b]) })
	for _, id := range waiting {
		due := c.due[id]
		switch {
		case running[id]:
		case len(ids) < n && !at.Before(due):
			ids = append(ids, id)
			delete(c.due, id)
		default:
			return ids, &due
		}
	}
	return ids, nil
}

// wakes is called with the lock held.
func (c *verifiedChecks) wakes() chan struct{} {
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}
