package refinement_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
)

func TestReconcile(t *testing.T) {
	f := setup(t)
	rooms := refinement.Rooms{D: f.env.Deps}
	f.open(f.item("alpha", "TICKET", "t", "REPORTED")) // holds tok-1
	f.tokens.fail = true
	f.open(f.item("alpha", "TICKET", "u", "REPORTED")) // holds none
	f.tokens.fail = false
	now := time.Now()
	f.tokens.live = []idptokens.Live{
		{TokenID: "tok-1", ContextKind: refinement.TokenKind, ContextID: "1", CreatedAt: now.Add(-time.Hour)},
		{TokenID: "orphan", ContextKind: refinement.TokenKind, ContextID: "7", CreatedAt: now.Add(-time.Hour)},
		{TokenID: "undated", ContextKind: refinement.TokenKind, ContextID: "8"},
		{TokenID: "young", ContextKind: refinement.TokenKind, ContextID: "9", CreatedAt: now.Add(-time.Minute)},
		{TokenID: "desk", ContextKind: "agent-container", ContextID: "p", CreatedAt: now.Add(-time.Hour)},
	}
	revoked, minted, err := rooms.Reconcile(bg, now)
	if err != nil || revoked != 2 || minted != 1 {
		t.Fatal(revoked, minted, err)
	}
	if gone := f.tokens.gone(); !slices.Equal(gone, []string{"orphan", "undated"}) {
		t.Fatal("only refinement tokens no room claims, past the grace", gone)
	}
	if row, _ := f.q.GetRefinementByEntity(bg, "u"); row.TokenID == nil {
		t.Fatal("the bare room is minted", row)
	}

	// A listing that failed revokes nothing; a revoke qits-idp refuses is not counted.
	f.tokens.listFails = true
	if revoked, _, _ := rooms.Reconcile(bg, now); revoked != 0 {
		t.Fatal(revoked)
	}
	f.tokens.listFails, f.tokens.keep = false, true
	if revoked, _, _ := rooms.Reconcile(bg, now); revoked != 0 {
		t.Fatal(revoked)
	}
	// A mint that fails again is not counted.
	f.tokens.fail = true
	if _, err := f.env.Deps.DB.Exec(bg, "update refinement set token_id = null"); err != nil {
		t.Fatal(err)
	}
	if _, minted, _ := rooms.Reconcile(bg, now); minted != 0 {
		t.Fatal(minted)
	}

	f.env.Deps.DB.Close()
	if _, _, err := rooms.Reconcile(bg, now); err == nil {
		t.Fatal("a database that does not answer")
	}
	f.tokens.listFails = true
	if _, _, err := rooms.Reconcile(bg, now); err == nil {
		t.Fatal("a database that does not answer")
	}
}

func TestSweep(t *testing.T) {
	f := setup(t)
	rooms := refinement.Rooms{D: f.env.Deps}
	f.open(f.item("alpha", "TICKET", "kept", "REPORTED"))
	f.open(f.item("alpha", "TICKET", "gone", "REPORTED"))
	f.item("beta", "TICKET", "far", "REPORTED")
	// A room in a project that holds no item at all: the sweep does not trust it.
	if _, err := f.env.Deps.DB.Exec(bg, "insert into refinement (entity_id, project_id, repository_id, label, created_at)"+
		" values ('lost', 'p-empty', 'r', 'l', now()), ('lost-too', 'p-empty', 'r', 'l', now())"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "delete from entity where id = 'gone'"); err != nil {
		t.Fatal(err)
	}
	n, err := rooms.Sweep(bg)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for entity, there := range map[string]bool{"kept": true, "gone": false, "lost": true} {
		if _, err := f.q.GetRefinementByEntity(bg, entity); (err == nil) != there {
			t.Errorf("%s: %v", entity, err)
		}
	}
	if gone := f.tokens.gone(); !slices.Equal(gone, []string{"tok-2"}) {
		t.Fatal("the swept room's token is revoked", gone)
	}

	f.env.Deps.DB.Close()
	if _, err := rooms.Sweep(bg); err == nil {
		t.Fatal("a database that does not answer")
	}
}

// Upkeep runs a pass at once, then waits for the interval or the end.
func TestUpkeep(t *testing.T) {
	f := setup(t)
	f.tokens.fail = true
	f.open(f.item("alpha", "TICKET", "t", "REPORTED"))
	f.tokens.fail = false
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { refinement.Rooms{D: f.env.Deps}.Upkeep(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if row, _ := f.q.GetRefinement(bg, 1); row.TokenID != nil {
			break
		}
	}
	cancel()
	<-done
	if row, _ := f.q.GetRefinement(bg, 1); row.TokenID == nil {
		t.Fatal("the boot pass mints", row)
	}
	// A pass that fails is a warning, and the loop goes on until the end.
	f.env.Deps.DB.Close()
	ctx, cancel = context.WithCancel(bg)
	cancel()
	refinement.Rooms{D: f.env.Deps}.Upkeep(ctx)
}
