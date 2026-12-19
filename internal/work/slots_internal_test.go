package work

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// RunningText's buckets always add up to the total, a bucket at 0 left
// out but running and free always said (qits-4235).
func TestRunningText(t *testing.T) {
	n := func(v int) *int { return &v }
	items := func(k int) []store.Entity { return make([]store.Entity, k) }
	for _, c := range []struct {
		r    SlotReading
		want string
	}{
		{SlotReading{Running: items(1), Held: 3, Free: n(0)}, "running 1, other 2, free 0 of 3"},
		{SlotReading{Running: items(1), Yielded: 1, Held: 3, Free: n(0)}, "running 1, yielded 1, other 1, free 0 of 3"},
		{SlotReading{Running: items(2), Held: 2, Free: n(1)}, "running 2, free 1 of 3"},
		{SlotReading{Held: 0, Free: n(0)}, "running 0, free 0 of 0"},
		// a held count read a moment before the project's agents
		{SlotReading{Running: items(2), Yielded: 1, Held: 1, Free: n(1)}, "running 2, yielded 1, free 1 of 4"},
		{SlotReading{Running: items(2), Yielded: 1, Held: 5}, "running 2"},
	} {
		if got := c.r.RunningText(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
		if c.r.Free != nil {
			if sum := len(c.r.Running) + c.r.Yielded + c.r.Other() + *c.r.Free; sum != c.r.Total() ||
				c.r.Held >= len(c.r.Running)+c.r.Yielded && sum != c.r.Held+*c.r.Free {
				t.Errorf("%+v: the buckets add up to %d of %d", c.r, sum, c.r.Total())
			}
		}
	}
}
