package refinement_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
)

func TestSweep(t *testing.T) {
	f := setup(t)
	rooms := refinement.Rooms{D: f.env.Deps}
	f.open(f.item("alpha", "TICKET", "kept", "REPORTED"))
	f.open(f.item("alpha", "TICKET", "gone", "REPORTED"))
	f.open(f.item("alpha", "TICKET", "verified", "REPORTED"))
	f.open(f.item("alpha", "EPIC", "done", "REPORTED"))
	f.item("beta", "TICKET", "far", "REPORTED")
	// Rooms their items' moves could not discard; a VERIFIED item keeps its.
	if _, err := f.env.Deps.DB.Exec(bg, "update entity set status = upper(id) where id in ('verified', 'done')"); err != nil {
		t.Fatal(err)
	}
	// A room in a project that holds no item at all: the sweep does not trust it.
	if _, err := f.env.Deps.DB.Exec(bg, "insert into refinement (entity_id, project_id, repository_id, label, created_at)"+
		" values ('lost', 'p-empty', 'r', 'l', now()), ('lost-too', 'p-empty', 'r', 'l', now())"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "delete from entity where id = 'gone'"); err != nil {
		t.Fatal(err)
	}
	n, err := rooms.Sweep(bg)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	for entity, there := range map[string]bool{"kept": true, "gone": false, "lost": true, "verified": true, "done": false} {
		if _, err := f.q.GetRefinementByEntity(bg, entity); (err == nil) != there {
			t.Errorf("%s: %v", entity, err)
		}
	}

	if _, err := f.env.Deps.DB.Exec(bg, "update entity set status = 'DROPPED' where id = 'kept'"); err != nil {
		t.Fatal(err)
	}
	if n, err := rooms.Sweep(bg); err != nil || n != 1 {
		t.Fatal("a dropped item's room", n, err)
	}

	f.env.Deps.DB.Close()
	if _, err := rooms.Sweep(bg); err == nil {
		t.Fatal("a database that does not answer")
	}
}

// Upkeep runs a pass at once, then waits for the interval or the end.
func TestUpkeep(t *testing.T) {
	f := setup(t)
	f.item("alpha", "TICKET", "kept", "REPORTED")
	f.open(f.item("alpha", "TICKET", "gone", "REPORTED"))
	if _, err := f.env.Deps.DB.Exec(bg, "delete from entity where id = 'gone'"); err != nil {
		t.Fatal(err)
	}
	swept := func() bool {
		_, err := f.q.GetRefinementByEntity(bg, "gone")
		return errors.Is(err, pgx.ErrNoRows)
	}
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { refinement.Rooms{D: f.env.Deps}.Upkeep(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if swept() {
			break
		}
	}
	cancel()
	<-done
	if !swept() {
		t.Fatal("the boot pass sweeps")
	}
	// A pass that fails is a warning, and the loop goes on until the end.
	f.env.Deps.DB.Close()
	ctx, cancel = context.WithCancel(bg)
	cancel()
	refinement.Rooms{D: f.env.Deps}.Upkeep(ctx)
}
