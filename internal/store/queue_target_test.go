package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// V0047 adds target_per_worker to work_queue_setting, backfilling existing rows
// to 2 * per_worker, defaulting new rows to 20, and enforcing 1..100 and >= per_worker (qits-6222).
func TestMigrationV0047QueueTargetPerWorker(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0046"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values
		('ON', 1, 0, 1, 'admin', 'Admin', $1),
		('ON', 10, 5, 1, 'admin', 'Admin', $2),
		('ON', 50, 10, 1, 'admin', 'Admin', $3)`, at(1), at(2), at(3))

	if n, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil || n < 1 {
		t.Fatalf("migrate to latest: n=%d err=%v", n, err)
	}

	rows, err := pool.Query(bg, `select per_worker, target_per_worker from work_queue_setting order by id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type pair struct{ per, target int32 }
	var got []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.per, &p.target); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []pair{{1, 2}, {10, 20}, {50, 100}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, got[i], want[i])
		}
	}

	// Inserting without target_per_worker defaults to 20.
	exec(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at)
		values ('DRY', 8, 3, 1, 'admin', 'Admin', $1)`, at(4))
	latest, err := store.New(pool).GetQueueSetting(bg)
	if err != nil {
		t.Fatal(err)
	}
	if latest.PerWorker != 8 || latest.TargetPerWorker != 20 {
		t.Fatalf("latest setting: per=%d target=%d, want 8 and 20", latest.PerWorker, latest.TargetPerWorker)
	}

	// CHECK constraint rejects < 1, > 100, and < per_worker.
	for _, tc := range []struct {
		name        string
		per, target int32
	}{
		{"zero target", 1, 0},
		{"above 100", 10, 101},
		{"below per_worker", 10, 9},
	} {
		if _, err := pool.Exec(bg, `insert into work_queue_setting (mode, per_worker, target_per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at)
			values ('ON', $1, $2, 0, 1, 'admin', 'Admin', $3)`, tc.per, tc.target, at(5)); err == nil {
			t.Errorf("%s: expected CHECK violation, got nil", tc.name)
		}
	}
}
