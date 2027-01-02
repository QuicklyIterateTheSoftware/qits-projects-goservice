package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// V0048 adds named_agent.harness so chosen harnesses for named project agents
// (e.g. refiner) persist across reconciles (qits-6221).
func TestMigrationV0048NamedAgentHarness(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0048"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	exec(`insert into project (id, name, slug) values ('p1', 'One', 'one')`)
	exec(`insert into named_agent (project_id, name, surface, session_id, last_demand_at, created_at)
		values ('p1', 'refiner', 'project.refiner', 's-1', $1, $1)`, at(1))

	if n, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil || n < 1 {
		t.Fatalf("migrate to latest: n=%d err=%v", n, err)
	}

	q := store.New(pool)

	rows, err := q.ListNamedAgents(bg, "p1")
	if err != nil || len(rows) != 1 {
		t.Fatalf("list named agents: %+v %v", rows, err)
	}
	if rows[0].Harness != nil {
		t.Fatalf("existing row should start with nil harness, got %v", *rows[0].Harness)
	}

	n, err := q.SetNamedAgentHarness(bg, store.SetNamedAgentHarnessParams{
		ProjectID: "p1",
		Name:      "refiner",
		Harness:   "AGY",
	})
	if err != nil || n != 1 {
		t.Fatalf("set AGY: n=%d err=%v", n, err)
	}
	// Setting the same harness is a no-op (0 rows affected).
	n, err = q.SetNamedAgentHarness(bg, store.SetNamedAgentHarnessParams{
		ProjectID: "p1",
		Name:      "refiner",
		Harness:   "AGY",
	})
	if err != nil || n != 0 {
		t.Fatalf("repeat AGY: n=%d err=%v", n, err)
	}

	rows, err = q.ListNamedAgents(bg, "p1")
	if err != nil || len(rows) != 1 || rows[0].Harness == nil || *rows[0].Harness != "AGY" {
		t.Fatalf("after AGY: %+v %v", rows, err)
	}

	n, err = q.SetNamedAgentHarness(bg, store.SetNamedAgentHarnessParams{
		ProjectID: "p1",
		Name:      "refiner",
		Harness:   "CLAUDE",
	})
	if err != nil || n != 1 {
		t.Fatalf("set CLAUDE: n=%d err=%v", n, err)
	}
	rows, err = q.ListNamedAgents(bg, "p1")
	if err != nil || len(rows) != 1 || rows[0].Harness == nil || *rows[0].Harness != "CLAUDE" {
		t.Fatalf("after CLAUDE: %+v %v", rows, err)
	}

	// Check constraint refuses unknown harnesses.
	if _, err := q.SetNamedAgentHarness(bg, store.SetNamedAgentHarnessParams{
		ProjectID: "p1",
		Name:      "refiner",
		Harness:   "KIMI",
	}); err == nil {
		t.Fatal("expected check constraint error for invalid harness KIMI")
	}
}
