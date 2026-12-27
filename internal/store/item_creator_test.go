package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// V0034 gives an item the agent that made it only where the comments leave no
// doubt about it, and the item it works on only where they agree (qits-5164).
func TestTheItemsAlreadyThereGetTheirAgentFromItsComments(t *testing.T) {
	pool := fresh(t)
	if _, err := db.Migrate(bg, pool, before(t, "V0033"), db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	number := 0
	insert := func(id string, by any) { // as the version before writes it
		t.Helper()
		number++
		exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_by, created_at, updated_at)
			values ($1, 'p', 'TICKET', $2, $1, $1, 'p', 'REPORTED', $3, $4, $4)`, id, number, by, at(0))
	}
	const (
		one    = "01a2b714-d5d2-7883-980a-2155a91df5f6"
		upper  = "01A2B714-D5D2-7884-980A-2155A91DF5F6"
		twinA  = "01a2b714-d5d2-7885-980a-000000000001"
		twinB  = "01a2b714-d5d2-7885-980a-000000000002"
		torn   = "01a2b714-d5d2-7886-980a-2155a91df5f6"
		noWork = "01a2b714-d5d2-7887-980a-2155a91df5f6"
		agent  = "tok-workspace-agent-"
		admin  = "tok-workspace-admin-agent-"
	)
	type want struct{ by, agent, work any }
	cases := map[string]want{
		"one":        {agent + "01a2b714-d5d2-7883-jazB5e6DgGvx8Kl5xEzcpA", one, "w1"},
		"admin":      {admin + "01a2b714-d5d2-7883-x_-9", one, "w1"},
		"case":       {agent + "01a2b714-D5D2-7884-x", "01a2b714-d5d2-7884-980a-2155a91df5f6", "w1"},
		"two":        {agent + "01a2b714-d5d2-7885-x", nil, nil},
		"disagree":   {agent + "01a2b714-d5d2-7886-x", torn, nil},
		"noWork":     {agent + "01a2b714-d5d2-7887-x", noWork, nil},
		"none":       {agent + "01a2b714-d5d2-7888-x", nil, nil},
		"person":     {"dana", nil, nil},
		"personID":   {one, nil, nil},
		"nobody":     {nil, nil, nil},
		"wildcard":   {agent + "%-____-____-x", nil, nil},
		"short":      {agent + "01a2b714-d5d2-x", nil, nil},
		"otherToken": {"tok-desk-delivery-01a2b714-d5d2-7883-x", nil, nil},
		"inside":     {"x" + agent + "01a2b714-d5d2-7883-x", nil, nil},
	}
	for id, c := range cases {
		insert(id, c.by)
	}
	for i, c := range [][2]any{{one, "w1"}, {one, "w1"}, {one, nil}, {upper, "w1"}, {"01a2b714-d5d2-7884-980a-2155a91df5f6", "w1"},
		{twinA, "w1"}, {twinB, "w1"}, {torn, "w1"}, {torn, "w2"}, {noWork, nil}, {"dana", nil}, {nil, nil},
		{"01a2b714-d5d2-7888-not-an-agent", "w1"}, {agent + "01a2b714-d5d2-7888-x", "w1"}} {
		exec(`insert into entity_comment (id, entity_id, author, author_work_id, body, created_at, updated_at)
			values ($1::int::text, 'one', $2, $3, 'b', $4, $4)`, i, c[0], c[1], at(0))
	}
	if n, err := db.Migrate(bg, pool, migrations.FS, db.MigrateOptions{}); err != nil || n < 2 {
		t.Fatal(n, err)
	}
	insert("beside", agent+"01a2b714-d5d2-7883-x")
	cases["beside"] = want{agent + "01a2b714-d5d2-7883-x", nil, nil}
	value := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	for id, c := range cases {
		e, err := store.New(pool).GetEntity(bg, id)
		if err != nil {
			t.Fatal(id, err)
		}
		if got := (want{value(e.CreatedBy), value(e.CreatedByAgentID), value(e.CreatedByWorkID)}); got != c || !e.UpdatedAt.Equal(at(0)) {
			t.Errorf("%s: %v, want %v", id, got, c)
		}
	}
}
