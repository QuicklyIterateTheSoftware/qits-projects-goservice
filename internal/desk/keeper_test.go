package desk_test

import (
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

// The keeper reaps this service's desk tokens no desk or named agent holds,
// once at its first pass and then hourly; young ones, other kinds and a
// failed listing are left alone (Java FrontDeskTokenReconcile).
func TestTheKeeperReapsUnclaimedTokens(t *testing.T) {
	f := setup(t, elsewhere(&runner{}))
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.ensure()
	f.sql("update front_desk set session_token_id = 'held-session', delivery_token_id = 'held-delivery'")
	old := now.Add(-time.Hour)
	f.tokens.Live = []idptokens.Live{
		{TokenID: "held-session", ContextKind: desk.KindSession, CreatedAt: old},
		{TokenID: "held-delivery", ContextKind: desk.KindDelivery, CreatedAt: old},
		{TokenID: "lost-desk", ContextKind: desk.KindDesk, ContextID: "p-alpha", CreatedAt: old},
		{TokenID: "lost-agent", ContextKind: desk.KindNamedAgent},
		{TokenID: "young", ContextKind: desk.KindDesk, CreatedAt: now.Add(-time.Minute)},
		{TokenID: "a-room", ContextKind: "refinement", CreatedAt: old},
	}
	f.tokens.Deleted = nil
	f.svc.Pass(bg)
	if !slices.Equal(f.tokens.Deleted, []string{"lost-desk", "lost-agent"}) {
		t.Fatal(f.tokens.Deleted)
	}
	f.tokens.Deleted = nil
	now = now.Add(30 * time.Minute)
	f.svc.Pass(bg)
	if len(f.tokens.Deleted) != 0 {
		t.Fatal("within the hour", f.tokens.Deleted)
	}
	f.tokens.ListFails = true
	if n, err := f.svc.ReapTokens(bg, now); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	f.tokens.ListFails = false
	f.env.Deps.DB.Close()
	if _, err := f.svc.ReapTokens(bg, now); err == nil {
		t.Fatal("no database")
	}
}
