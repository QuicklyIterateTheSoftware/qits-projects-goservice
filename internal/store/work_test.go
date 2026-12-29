package store_test

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

func TestNumbersArePerProjectAndNeverReused(t *testing.T) {
	ctx := context.Background()
	q := store.New(testkit.Database(t))
	for i, want := range []int64{1, 2, 3} {
		n, err := q.NextEntityNumber(ctx, "p1")
		if err != nil || n != want {
			t.Fatalf("take %d: %d %v", i, n, err)
		}
	}
	if n, _ := q.NextEntityNumber(ctx, "p2"); n != 1 {
		t.Fatalf("another project starts at 1: %d", n)
	}
}

func TestTheSchemaHoldsAWorkTree(t *testing.T) {
	ctx := context.Background()
	pool := testkit.Database(t)
	q := store.New(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	insert := func(id, archetype, scope string, number int64) {
		t.Helper()
		if err := q.InsertEntity(ctx, store.InsertEntityParams{
			ID: id, ProjectID: "p", Archetype: archetype, Number: number, Title: id, Slug: id,
			SlugScope: scope, Status: "REPORTED", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert("e", "EPIC", "p", 1)
	insert("f", "FEATURE", "e", 2)
	if err := q.InsertMembership(ctx, store.InsertMembershipParams{ID: "f", ParentID: "e", ChildID: "f", Position: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if p, err := q.MaxPosition(ctx, "e"); err != nil || p != 0 {
		t.Fatal(p, err)
	}
	if err := q.InsertNeed(ctx, store.InsertNeedParams{EntityID: "e", NeededEntityID: "f", Status: "DONE", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	needs, err := q.ListProjectNeeds(ctx, []string{"p"})
	if err != nil || len(needs) != 1 || needs[0].CurrentStatus != "REPORTED" {
		t.Fatal(needs, err)
	}
	roots, err := q.ListProjectRoots(ctx, "p")
	if err != nil || len(roots) != 1 || roots[0].ID != "e" {
		t.Fatal(roots, err)
	}
	// A slug is unique in its scope, and a need never names its own item.
	if err := q.InsertEntity(ctx, store.InsertEntityParams{
		ID: "x", ProjectID: "p", Archetype: "TICKET", Number: 3, Title: "x", Slug: "e", SlugScope: "p",
		Status: "REPORTED", CreatedAt: now, UpdatedAt: now,
	}); err == nil {
		t.Fatal("a second slug e in scope p was stored")
	}
	if err := q.InsertNeed(ctx, store.InsertNeedParams{EntityID: "e", NeededEntityID: "e", Status: "DONE", CreatedAt: now}); err == nil {
		t.Fatal("a need on itself was stored")
	}
	// Deleting the epic takes its edge and its needs with it.
	if err := q.DeleteEntity(ctx, "e"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetMembership(ctx, "f"); err == nil {
		t.Fatal("the edge outlived its parent")
	}
}
