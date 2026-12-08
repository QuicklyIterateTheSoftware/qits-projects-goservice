package desk_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

// The keeper reaps this service's desk tokens no desk or named agent holds,
// once at its first pass and then hourly; young ones, other kinds and a
// failed listing are left alone (Java FrontDeskTokenReconcile).
func TestTheKeeperReapsUnclaimedTokens(t *testing.T) {
	f := setup(t, owned)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON', delivery_enabled = true where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	row := f.row()
	old := now.Add(-time.Hour)
	f.tokens.Live = []idptokens.Live{
		{TokenID: *row.SessionTokenID, ContextKind: desk.KindSession, CreatedAt: old},
		{TokenID: *row.DeliveryTokenID, ContextKind: desk.KindDelivery, CreatedAt: old},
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

// A quiet window no shorter than the activity rollup's horizon is named at
// start (Java AgentActivityHorizonAudit); a shorter one is not.
func TestTheHorizonWarning(t *testing.T) {
	const warning = "is not shorter than the activity rollup's horizon"
	f := setup(t, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) {
			d.Config.Desk.QuietWindow = daemon.StaleActivityTTL
			desk.Attach(d, nil)
		}
	})
	if !strings.Contains(f.log.String(), warning) {
		t.Fatal("not named")
	}
	if g := setup(t); strings.Contains(g.log.String(), warning) {
		t.Fatal("the default is named")
	}
}
