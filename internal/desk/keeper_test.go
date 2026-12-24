package desk_test

import (
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

// This service's desk tokens no desk or named agent holds are reaped; young
// ones, other kinds and a failed listing are left alone (Java
// FrontDeskTokenReconcile).
func TestUnclaimedTokensAreReaped(t *testing.T) {
	f := setup(t)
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
	if n, err := f.svc.ReapTokens(bg, now); n != 2 || err != nil || !slices.Equal(f.tokens.Deleted, []string{"lost-desk", "lost-agent"}) {
		t.Fatal(n, err, f.tokens.Deleted)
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

// The tokens from before the move are revoked once qits-workspaces runs the
// project's agents, at the keeper's first pass and then hourly, and only the
// token is forgotten (qits-4854). Another project's stay.
func TestTokensFromBeforeTheMoveAreRevoked(t *testing.T) {
	r := &runner{}
	f := setup(t, elsewhere(r))
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.sql("insert into project (id, name, slug) values ('p-unmoved', 'unmoved', '')")
	f.sql(`insert into front_desk (project_id, created_at, token_id, token_value, token_subject, session_token_id, session_token_value,
		session_token_subject, delivery_token_id, delivery_token_value, delivery_token_subject)
		values ('p-alpha', now(), 'a-desk', 'v', 's-desk', 'b-session', 'v', 's-session', 'c-delivery', 'v', 's-delivery'),
			('p-unmoved', now(), 'unmoved', 'v', 's-unmoved', null, null, null, null, null, null)`)
	f.sql(`insert into named_agent (project_id, name, surface, created_at, token_id, token_value, token_subject)
		values ('p-alpha', 'ui-builder', 'project.ui-builder', now(), 'd-agent', 'v', 's-agent')`)
	f.sql(`insert into refinement (project_id, entity_id, repository_id, label, created_at, token_id, token_value, token_subject)
		values ('p-alpha', 'e', 'r', 'l', now(), 'e-room', 'v', 's-room')`)
	left := func() string {
		t.Helper()
		var out string
		if err := f.env.Deps.DB.QueryRow(bg, `select concat_ws(' ', d.token_id, d.token_value, d.token_subject, d.session_token_id,
			d.session_token_value, d.session_token_subject, d.delivery_token_id, d.delivery_token_value, d.delivery_token_subject,
			a.token_id, a.token_value, a.token_subject, r.token_id, r.token_value, r.token_subject)
			from front_desk d join named_agent a using (project_id) join refinement r using (project_id)
			where project_id = 'p-alpha'`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := left()
	f.alwaysOn(false)

	// qits-idp refuses: every token stays for the next time.
	f.tokens.Keep = true
	f.svc.Pass(bg)
	if left() != all {
		t.Fatal("refused, the rows hold", left())
	}
	f.tokens.Keep, f.tokens.Deleted = false, nil
	now = now.Add(30 * time.Minute)
	f.svc.Pass(bg)
	if len(f.tokens.Deleted) != 0 {
		t.Fatal("within the hour", f.tokens.Deleted)
	}
	now = now.Add(31 * time.Minute)
	f.svc.Pass(bg)
	if !slices.Equal(f.tokens.Deleted, []string{"a-desk", "b-session", "c-delivery", "d-agent", "e-room"}) {
		t.Fatal(f.tokens.Deleted)
	}
	if got := left(); got != "s-desk s-session s-delivery s-agent s-room" {
		t.Fatal("the rows hold", got)
	}
	// Again: nothing is left to revoke.
	f.tokens.Deleted = nil
	now = now.Add(2 * time.Hour)
	f.svc.Pass(bg)
	if len(f.tokens.Deleted) != 0 {
		t.Fatal(f.tokens.Deleted)
	}
}
