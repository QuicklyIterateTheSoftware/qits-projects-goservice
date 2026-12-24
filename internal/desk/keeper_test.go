package desk_test

import (
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

// What is left of this service's desk tokens is reaped; young ones, other
// kinds and a failed listing are left alone (Java FrontDeskTokenReconcile).
func TestLeftTokensAreReaped(t *testing.T) {
	f := setup(t)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	old := now.Add(-time.Hour)
	f.tokens.Live = []idptokens.Live{
		{TokenID: "a-session", ContextKind: desk.KindSession, CreatedAt: old},
		{TokenID: "a-delivery", ContextKind: desk.KindDelivery, CreatedAt: old},
		{TokenID: "a-desk", ContextKind: desk.KindDesk, ContextID: "p-alpha", CreatedAt: old},
		{TokenID: "an-agent", ContextKind: desk.KindNamedAgent},
		{TokenID: "young", ContextKind: desk.KindDesk, CreatedAt: now.Add(-time.Minute)},
		{TokenID: "a-room", ContextKind: "refinement", CreatedAt: old},
	}
	f.tokens.Deleted = nil
	if n := f.svc.ReapTokens(bg, now); n != 4 || !slices.Equal(f.tokens.Deleted, []string{"a-session", "a-delivery", "a-desk", "an-agent"}) {
		t.Fatal(n, f.tokens.Deleted)
	}
	f.tokens.ListFails = true
	if n := f.svc.ReapTokens(bg, now); n != 0 {
		t.Fatal(n)
	}
}

// The keeper reaps at its first pass and then hourly.
func TestTheKeeperReapsHourly(t *testing.T) {
	f := setup(t, elsewhere(&runner{}))
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.tokens.Live = []idptokens.Live{{TokenID: "a-desk", ContextKind: desk.KindDesk}}
	for _, step := range []struct {
		later time.Duration
		want  int
	}{{0, 1}, {59 * time.Minute, 1}, {time.Minute, 2}} {
		now = now.Add(step.later)
		f.svc.Pass(bg)
		if len(f.tokens.Deleted) != step.want {
			t.Fatal(step, f.tokens.Deleted)
		}
	}
}
