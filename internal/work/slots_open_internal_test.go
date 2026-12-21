package work

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// A slot is open when the capacity is known, a lease is grantable and no
// item of the project waits for one (Java RunningItems / DeskSlots); an
// unknown capacity counts only the project's own agents.
func TestASlotIsOpen(t *testing.T) {
	n := func(v int) *int { return &v }
	items := func(k int) []store.Entity { return make([]store.Entity, k) }
	for _, c := range []struct {
		name        string
		r           SlotReading
		known, open bool
		total       int
	}{
		{"unknown capacity", SlotReading{Running: items(2), Yielded: 1}, false, false, 3},
		{"a free lease", SlotReading{Running: items(1), Held: 1, Free: n(1)}, true, true, 2},
		{"none free", SlotReading{Running: items(1), Held: 2, Free: n(0)}, true, false, 2},
		{"free, but an item waits", SlotReading{Waiting: items(1), Free: n(2)}, true, false, 2},
	} {
		if c.r.Known() != c.known || c.r.Open() != c.open || c.r.Total() != c.total {
			t.Errorf("%s: known %v open %v total %d", c.name, c.r.Known(), c.r.Open(), c.r.Total())
		}
	}
	r := SlotReading{Targets: []systemleases.TargetCapacity{
		{Name: "a", Grantable: 0, Detail: "target a is draining"},
		{Name: "b", Grantable: 1, Detail: "target b has room"},
		{Name: "c", Grantable: 0},
		{Name: "d", Grantable: 0, Detail: "out of memory"},
	}}
	if got := r.Refusals(); got != "a is draining; out of memory" {
		t.Errorf("refusals: %q", got)
	}
}
