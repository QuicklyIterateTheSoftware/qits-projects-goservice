package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// V0046 renames ui-builder to refiner in named_agent, runner_agent, and
// non-USER entity assignees without duplicating existing refiner rows (qits-6153).
func TestMigrationV0046RenamesUIBuilderToRefiner(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0045"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	exec(`insert into project (id, name, slug) values ('p1', 'One', 'one'), ('p2', 'Two', 'two')`)

	// p1 has only ui-builder; p2 has both ui-builder and refiner (duplicate guard).
	exec(`insert into named_agent (project_id, name, surface, session_id, last_demand_at, created_at) values
		('p1', 'ui-builder', 'project.ui-builder', 's-p1', $1, $1),
		('p1', 'other', 'project.other', 's-other', $1, $1),
		('p2', 'ui-builder', 'project.ui-builder', 's-p2-old', $1, $1),
		('p2', 'refiner', 'project.refiner', 's-p2-keep', $1, $1)`, at(1))

	exec(`insert into runner_agent (project_id, name, agent_id, token_subject) values
		('p1', 'ui-builder', 'a-p1', 'sub-p1'),
		('p1', 'desk', 'a-desk', 'sub-desk'),
		('p2', 'ui-builder', 'a-p2-old', 'sub-p2-old'),
		('p2', 'refiner', 'a-p2-keep', 'sub-p2-keep')`)

	const (
		agentUUID = "01a2a3c0-6e65-79ba-ac94-e68ae42e8d97"
		userUUID  = "01a2a3c0-6e65-79ba-ac94-e68ae42e8d98"
	)
	exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, assignee, assignee_type, assignee_id, created_at, updated_at) values
		('e-untyped', 'p1', 'TICKET', 1, 'Untyped', 'e-untyped', 'p1', 'REPORTED', 'ui-builder', null, null, $1, $1),
		('e-agent', 'p1', 'TICKET', 2, 'Agent', 'e-agent', 'p1', 'REPORTED', ' UI-Builder ', 'AGENT', $2, $1, $1),
		('e-user', 'p1', 'TICKET', 3, 'User', 'e-user', 'p1', 'REPORTED', 'ui-builder', 'USER', $3, $1, $1),
		('e-worker', 'p1', 'TICKET', 4, 'Worker', 'e-worker', 'p1', 'REPORTED', 'worker-1', 'AGENT', $2, $1, $1),
		('e-none', 'p1', 'TICKET', 5, 'None', 'e-none', 'p1', 'REPORTED', null, null, null, $1, $1)`, at(1), agentUUID, userUUID)

	if n, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil || n < 1 {
		t.Fatalf("migrate to latest: n=%d err=%v", n, err)
	}

	q := store.New(pool)

	p1Named, err := q.ListNamedAgents(bg, "p1")
	if err != nil || len(p1Named) != 2 {
		t.Fatalf("p1 named_agent: %+v %v", p1Named, err)
	}
	// ListNamedAgents orders by name: other, refiner.
	if p1Named[0].Name != "other" || p1Named[1].Name != "refiner" || p1Named[1].Surface != "project.refiner" ||
		p1Named[1].SessionID == nil || *p1Named[1].SessionID != "s-p1" {
		t.Fatalf("p1 named_agent rows: %+v", p1Named)
	}

	p2Named, err := q.ListNamedAgents(bg, "p2")
	if err != nil || len(p2Named) != 1 || p2Named[0].Name != "refiner" || p2Named[0].Surface != "project.refiner" ||
		p2Named[0].SessionID == nil || *p2Named[0].SessionID != "s-p2-keep" {
		t.Fatalf("p2 named_agent rows: %+v %v", p2Named, err)
	}

	p1Runner, err := q.ListRunnerAgents(bg, "p1")
	if err != nil || len(p1Runner) != 2 {
		t.Fatalf("p1 runner_agent: %+v %v", p1Runner, err)
	}
	p1ByName := map[string]store.RunnerAgent{}
	for _, r := range p1Runner {
		p1ByName[r.Name] = r
	}
	if p1ByName["refiner"].AgentID != "a-p1" || p1ByName["desk"].AgentID != "a-desk" {
		t.Fatalf("p1 runner_agent map: %+v", p1ByName)
	}

	p2Runner, err := q.ListRunnerAgents(bg, "p2")
	if err != nil || len(p2Runner) != 1 || p2Runner[0].Name != "refiner" || p2Runner[0].AgentID != "a-p2-keep" {
		t.Fatalf("p2 runner_agent: %+v %v", p2Runner, err)
	}

	for id, want := range map[string]string{
		"e-untyped": "refiner",
		"e-agent":   "refiner",
		"e-user":    "ui-builder",
		"e-worker":  "worker-1",
		"e-none":    "",
	} {
		e, err := q.GetEntity(bg, id)
		if err != nil {
			t.Fatal(id, err)
		}
		got := ""
		if e.Assignee != nil {
			got = *e.Assignee
		}
		if got != want {
			t.Errorf("%s: assignee=%q, want %q", id, got, want)
		}
	}
}
