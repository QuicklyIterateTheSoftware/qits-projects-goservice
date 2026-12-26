package work_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/db"
)

// The work of all projects (qits-5417): the rows of each project's own list,
// newest first, for a caller of any project.
func TestTheWorkOfAllProjects(t *testing.T) {
	f := setup(t)
	system := f.env.Idp.Mint(t, "qits:system")
	issue := func(project, title string) string {
		return str(f.must(201, "POST", "/work", system, map[string]any{"archetype": "ISSUE", "project": project, "title": title, "description": "d"}), "qualifiedId")
	}
	a := issue("alpha", "Lift the lease")
	f.ticket("alpha", "Bug")
	b := issue("beta", "Renew the key")
	epic := str(f.epic("beta", "Epic"), "qualifiedId")
	feature := str(f.child(epic, "Feature", nil), "qualifiedId")
	resolved := issue("beta", "Answered")
	f.must(200, "POST", "/work/"+resolved+"/status", f.admin, map[string]any{"target": "RESOLVED", "reason": "done"})
	needy := str(f.ticket("beta", "Waits"), "qualifiedId")
	f.must(200, "PATCH", "/work/"+needy, f.admin, map[string]any{"needs": []any{map[string]any{"item": epic, "status": "DONE"}}})
	const holder = "00000000-0000-0000-0000-000000000003"
	if _, err := f.env.Deps.DB.Exec(t.Context(), "update entity set assignee = 'ada', assignee_type = 'AGENT', assignee_id = $1 where title = 'Waits'", holder); err != nil {
		t.Fatal(err)
	}

	list := func(query, bearer string) []map[string]any {
		t.Helper()
		out := f.must(200, "GET", "/work"+query, bearer, nil)
		rows := []map[string]any{}
		for _, r := range out["entities"].([]any) {
			rows = append(rows, r.(map[string]any))
		}
		return rows
	}
	for query, want := range map[string][]string{
		"?archetype=ISSUE&status=OPEN":        {b, a},
		"?archetype=issue":                    {resolved, b, a},
		"?archetype=ISSUE&active=true":        {resolved, b, a},
		"?archetype=ISSUE&limit=1":            {resolved},
		"?status=RESOLVED":                    {resolved},
		"?assigneeId=" + holder:               {needy},
		"?archetype=FEATURE&parent=" + epic:   {feature},
		"?archetype=TASK":                     {},
		"?archetype=TICKET&unassigned=true":   {"alpha-2"},
		"?archetype=TICKET&order=priority":    {"alpha-2", needy},
		"?status=REPORTED&assignee=ada":       {needy},
		"?archetype=ISSUE&outcome=DUPLICATE":  {},
		"?archetype=TICKET&supersededBy=" + a: {},
	} {
		got := []string{}
		for _, r := range list(query, f.admin) {
			got = append(got, str(r, "qualifiedId"))
			if slug, _, _ := strings.Cut(str(r, "qualifiedId"), "-"); str(r, "projectSlug") != slug {
				t.Errorf("%s: %v is said to be of %v", query, r["qualifiedId"], r["projectSlug"])
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}

	// A row is the one the project's own list answers, with its parent and needs.
	for _, q := range []string{"?archetype=FEATURE", "?archetype=TICKET", "?archetype=ISSUE"} {
		var own struct{ Entities []json.RawMessage }
		_, raw := f.env.Call(t, "GET", api+"/projects/beta/work"+q, f.admin, nil)
		if err := json.Unmarshal(raw, &own); err != nil || len(own.Entities) == 0 {
			t.Fatal(q, err)
		}
		_, across := f.env.Call(t, "GET", api+"/work"+q, f.admin, nil)
		for _, row := range own.Entities {
			if !strings.Contains(string(across), string(row)) {
				t.Errorf("%s lacks %s: %s", q, row, across)
			}
		}
	}

	// An agent reads the work of every project, not of its own alone.
	agent := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-agent", "project": f.beta}, "qits:agent")
	if rows := list("?archetype=ISSUE&status=OPEN", agent); len(rows) != 2 {
		t.Errorf("an agent of beta reads %v", rows)
	}

	const whole = "the work of all projects needs at least one of archetype, status and assigneeId"
	for q, msg := range map[string]string{
		"": whole, "?archetype=%20": whole, "?active=true&limit=5": whole, "?assignee=ada": whole,
		"?archetype=saga": "Unknown archetype: saga",
		"?assigneeId=x":   "assigneeId must be the id of a user or an agent (a UUID); by name, use assignee",
	} {
		f.refused(400, msg, "GET", "/work"+q, f.admin, nil)
	}
	f.refused(404, "Entity not found: alpha-99", "GET", "/work?archetype=TASK&parent=alpha-99", f.admin, nil)
}

// queries records what a pool sends.
type queries struct {
	mu   sync.Mutex
	sent []pgx.TraceQueryStartData
	// rows is how many rows each list of all projects read from the database.
	rows []int64
}

type listing struct{}

func (q *queries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sent = append(q.sent, d)
	return context.WithValue(ctx, listing{}, strings.Contains(d.SQL, "ListEntityRows"))
}

func (q *queries) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ctx.Value(listing{}) == true {
		q.rows = append(q.rows, d.CommandTag.RowsAffected())
	}
}

// The app asks for the open issues on every page: with thousands of items in
// many projects the read takes a few queries, finds its rows by an index and
// reads no other project's tree.
func TestTheOpenIssuesOfAllProjectsAreCheap(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	pool := f.env.Deps.DB
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range strings.Split(strings.ReplaceAll(burstSeed, "$1", "'"+f.alpha+"'"), ";\n\n") {
		if strings.TrimSpace(stmt) != "" {
			exec(stmt)
		}
	}
	exec(`insert into project (id, name, slug) select 'p-' || g, 'p' || g, 'p' || g from generate_series(1, 20) g`)
	exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
		select 'i-' || g, 'p-' || g, 'ISSUE', 1, 'Issue', 'issue', 'p-' || g, 'OPEN', 0, now(), now() from generate_series(1, 20) g`)
	exec("analyze entity")

	seen := &queries{}
	cfg := pool.Config()
	cfg.ConnConfig.Tracer = seen
	traced, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	f.env.Deps.DB = traced
	defer func() { f.env.Deps.DB = pool }()
	got := f.must(200, "GET", "/work?archetype=ISSUE&status=OPEN", f.admin, nil)["entities"].([]any)
	if len(got) != 61 {
		t.Fatalf("%d open issues", len(got))
	}
	// The rows, their criteria, tags and parents, the slugs, the two kinds of needs.
	if len(seen.sent) > 7 {
		t.Errorf("%d queries for %d projects", len(seen.sent), 21)
	}
	// list() filters again, so only the rows read prove that the database filters.
	if fmt.Sprint(seen.rows) != "[61]" {
		t.Errorf("the database answers %v rows for 61 open issues", seen.rows)
	}

	// Postgres may plan once for all callers: the plan that knows no value uses
	// the index too, as does the one of a project's own list.
	f.must(200, "GET", "/projects/beta/work", f.admin, nil)
	plans := map[string]string{"-- name: ListEntityRowsByStatus ": "idx_entity_archetype_status", "-- name: ListProjectEntityRows ": "idx_entity_project"}
	for name, index := range plans {
		at := slices.IndexFunc(seen.sent, func(d pgx.TraceQueryStartData) bool { return strings.HasPrefix(d.SQL, name) })
		if at < 0 {
			t.Fatalf("%s is not asked", name)
		}
		var lines []string
		err := pool.AcquireFunc(ctx, func(c *pgxpool.Conn) error {
			read, err := c.Conn().PgConn().Exec(ctx, "explain (generic_plan) "+seen.sent[at].SQL).ReadAll()
			for _, r := range read {
				for _, row := range r.Rows {
					lines = append(lines, string(row[0]))
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if plan := strings.Join(lines, "\n"); !strings.Contains(plan, index) {
			t.Errorf("%s does not use %s:\n%s", name, index, plan)
		}
	}

	// Without a limit the list is cut at 200, in the database, which reads one
	// more to know it; a filter that runs
	// after it sees every row.
	exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, error_issue, created_at, updated_at)
		select 'd-' || g, 'p-1', 'ISSUE', 1000 + g, 'Closed', 'closed', 'closed-' || g, 'OBSOLETE', 0, case when g > 250 then repeat('a', 32) end,
			now() + g * interval '1 second', now() from generate_series(1, 255) g`)
	for query, want := range map[string][2]int{
		"?status=OBSOLETE": {200, 201}, "?archetype=ISSUE&status=OBSOLETE": {200, 201}, "?status=OBSOLETE&limit=3": {3, 4},
		"?archetype=ISSUE&status=OPEN&limit=61":                  {61, 61},
		"?status=OBSOLETE&errorIssue=" + strings.Repeat("a", 32): {5, 255}, "?status=OBSOLETE&order=priority": {200, 255},
	} {
		seen.rows = nil
		answer := f.must(200, "GET", "/work"+query, f.admin, nil)
		got := answer["entities"].([]any)
		// The answer says that the limit left items out, and only then.
		if cut := answer["truncated"] == true; cut != (len(got) < want[1] && !strings.Contains(query, "errorIssue")) {
			t.Errorf("%s: truncated is %v", query, answer["truncated"])
		}
		if len(got) != want[0] || fmt.Sprint(seen.rows) != fmt.Sprintf("[%d]", want[1]) {
			t.Errorf("%s: %d items of %v rows, want %v", query, len(got), seen.rows, want)
		}
	}

	// A project with a few new items is in the list beside one with hundreds, and
	// a project's own list says that it was cut too.
	first := f.must(200, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "project": "beta", "title": "New", "description": "d"})
	exec("update entity set created_at = now() + interval '1 day' where title = 'New'")
	newest := f.must(200, "GET", "/work?archetype=ISSUE", f.admin, nil)
	if got := newest["entities"].([]any)[0].(map[string]any); got["qualifiedId"] != first["qualifiedId"] || newest["truncated"] != true {
		t.Errorf("%v is first, want %v", got["qualifiedId"], first["qualifiedId"])
	}
	for query, want := range map[string]any{"?limit=1": true, "": nil} {
		if got := f.must(200, "GET", "/projects/p1/work"+query, f.admin, nil)["truncated"]; got != want {
			t.Errorf("the project's list%s: truncated is %v", query, got)
		}
	}
}
