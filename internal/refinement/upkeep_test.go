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
	f.open(f.item("alpha", "TICKET", "t", "REPORTED"))
	f.hold("t", "tok-1")
	f.open(f.item("alpha", "TICKET", "u", "REPORTED")) // holds none
	now := time.Now()
	f.tokens.live = []idptokens.Live{
		{TokenID: "tok-1", ContextKind: refinement.TokenKind, ContextID: "1", CreatedAt: now.Add(-time.Hour)},
		{TokenID: "orphan", ContextKind: refinement.TokenKind, ContextID: "7", CreatedAt: now.Add(-time.Hour)},
		{TokenID: "undated", ContextKind: refinement.TokenKind, ContextID: "8"},
		{TokenID: "young", ContextKind: refinement.TokenKind, ContextID: "9", CreatedAt: now.Add(-time.Minute)},
		{TokenID: "desk", ContextKind: "agent-container", ContextID: "p", CreatedAt: now.Add(-time.Hour)},
	}
	revoked, err := rooms.Reconcile(bg, now)
	if err != nil || revoked != 2 {
		t.Fatal(revoked, err)
	}
	if gone := f.tokens.gone(); !slices.Equal(gone, []string{"orphan", "undated"}) {
		t.Fatal("only refinement tokens no room claims, past the grace", gone)
	}

	// A listing that failed revokes nothing; a revoke qits-idp refuses is not counted.
	f.tokens.listFails = true
	if revoked, _ := rooms.Reconcile(bg, now); revoked != 0 {
		t.Fatal(revoked)
	}
	f.tokens.listFails, f.tokens.keep = false, true
	if revoked, _ := rooms.Reconcile(bg, now); revoked != 0 {
		t.Fatal(revoked)
	}

	f.env.Deps.DB.Close()
	if _, err := rooms.Reconcile(bg, now); err == nil {
		t.Fatal("a database that does not answer")
	}
}

func TestSweep(t *testing.T) {
	f := setup(t)
	rooms := refinement.Rooms{D: f.env.Deps}
	f.open(f.item("alpha", "TICKET", "kept", "REPORTED"))
	f.open(f.item("alpha", "TICKET", "gone", "REPORTED"))
	f.hold("gone", "tok-2")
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
	f.tokens.live = []idptokens.Live{{TokenID: "orphan", ContextKind: refinement.TokenKind}}
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { refinement.Rooms{D: f.env.Deps}.Upkeep(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if len(f.tokens.gone()) > 0 {
			break
		}
	}
	cancel()
	<-done
	if gone := f.tokens.gone(); len(gone) != 1 {
		t.Fatal("the boot pass reconciles", gone)
	}
	// A pass that fails is a warning, and the loop goes on until the end.
	f.env.Deps.DB.Close()
	ctx, cancel = context.WithCancel(bg)
	cancel()
	refinement.Rooms{D: f.env.Deps}.Upkeep(ctx)
}
