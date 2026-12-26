package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// V0025 leaves the rooms that are there as they are, with no ready_since: the
// keeper's first pass sets it. The version before runs beside it.
func TestTheRoomsAlreadyThereHaveNoReadySince(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0025"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	insert := func(entity string) {
		t.Helper()
		if _, err := pool.Exec(bg, `with r as (insert into refinement (entity_id, project_id, repository_id, label, created_at, last_demand_at,
				session_id, session_state) values ($1, 'p', 'r', 'l', $2, $2, 's', 'RUNNING') returning id)
			insert into refinement_design (id, refinement_id_fk, title, html, html_bytes, created_by, created_at, updated_at)
			select $1, id, 't', '<p>', 3, 'me', $2, $2 from r`, entity, at(0)); err != nil {
			t.Fatal(err)
		}
	}
	insert("before")
	if _, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	insert("beside") // as the version before writes it
	q := store.New(pool)
	for _, entity := range []string{"before", "beside"} {
		r, err := q.GetRefinementByEntity(bg, entity)
		if err != nil || r.ReadySince != nil || r.LastDemandAt == nil || !r.LastDemandAt.Equal(at(0)) || *r.SessionID != "s" {
			t.Fatalf("%s: %+v %v", entity, r, err)
		}
		if d, err := q.ListDesigns(bg, r.ID); err != nil || len(d) != 1 {
			t.Fatalf("%s: %v %v", entity, d, err)
		}
	}
}
