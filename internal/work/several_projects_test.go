package work_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/db"
)

// The work of all projects or of some, by a repeated project parameter (qits-5892).

// items are the items GET path answers bearer, and whether it says that it was cut.
func (f *fixture) items(path, bearer string) ([]listed, bool) {
	f.t.Helper()
	code, body := f.env.Call(f.t, "GET", api+path, bearer, nil)
	var answer struct {
		Entities  []json.RawMessage
		Truncated bool
	}
	if err := json.Unmarshal(body, &answer); err != nil || code != 200 {
		f.t.Fatalf("%s: %d %v %.300s", path, code, err, body)
	}
	out := make([]listed, len(answer.Entities))
	for i, raw := range answer.Entities {
		out[i] = listed{raw: string(raw)}
		if err := json.Unmarshal(raw, &out[i]); err != nil {
			f.t.Fatal(err)
		}
	}
	return out, answer.Truncated
}

func raws(rows []listed) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.raw
	}
	return out
}

// The list in tree order over projects has the rows of each project's own list,
// byte for byte, all of them, and a filter leaves of it what matches, in its order.
func TestTheListOfSeveralProjectsIsTheirListsTogether(t *testing.T) {
	f := setup(t)
	seedFilters(t, f)
	f.exec(`insert into project (id, name, slug) values ('p-gamma', 'Gamma', 'gamma')`)
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
		select 'g-' || g, 'p-gamma', 'TICKET', g, 'Gamma ' || g, 'gamma-' || g, 'p-gamma', 'IMPLEMENTING', g % 5,
			timestamptz '2026-01-01' + g * interval '1 hour', now() from generate_series(1, 13) g`)
	// What a deleted project left behind is in no list.
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
		values ('gone', 'p-gone', 'TICKET', 1, 'Gone', 'gone', 'p-gone', 'IMPLEMENTING', 0, now(), now())`)

	own := map[string][]listed{}
	for _, p := range []string{"alpha", "beta", "gamma"} {
		own[p], _ = f.items("/projects/"+p+"/work", f.admin)
	}
	projectOf := func(r listed) string { slug, _, _ := strings.Cut(r.QualifiedID, "-"); return slug }
	for query, of := range map[string][]string{
		"": {"alpha", "beta", "gamma"}, "&project=alpha&project=beta": {"alpha", "beta"}, "&project=gamma&project=beta": {"beta", "gamma"},
		"&project=beta": {"beta"}, "&project=beta&project=" + f.beta + "&project=%20beta": {"beta"}, "&project=alpha": {"alpha"},
	} {
		got, cut := f.items("/work?order=tree"+query, f.admin)
		var want []string
		for _, p := range of {
			want = append(want, raws(own[p])...)
		}
		sorted := raws(got)
		slices.Sort(want)
		slices.Sort(sorted)
		if cut || !slices.Equal(sorted, want) {
			t.Fatalf("%q: %d items (truncated %v), want the %d of %v", query, len(got), cut, len(want), of)
		}
		// Each project's items stay in the order of its own list, but for those
		// below an item of another project, which now stand there.
		moved := map[string]bool{}
		for _, r := range got {
			parent := r.ParentQualifiedID
			if parent != "" && (moved[parent] || !strings.HasPrefix(parent, projectOf(r)+"-") && slices.Contains(of, strings.Split(parent, "-")[0])) {
				moved[r.QualifiedID] = true
			}
		}
		for _, p := range of {
			left := func(rows []listed) []string {
				return raws(slices.DeleteFunc(slices.Clone(rows), func(r listed) bool { return projectOf(r) != p || moved[r.QualifiedID] }))
			}
			if !slices.Equal(left(got), left(own[p])) {
				t.Errorf("%q: the items of %s are not in the order of its own list", query, p)
			}
		}
		if len(of) == 3 && len(moved) == 0 {
			t.Error("no item stands below one of another project: the case proves nothing")
		}
	}

	whole, _ := f.items("/work?order=tree", f.admin)
	for _, values := range filterValues {
		name, _, _ := strings.Cut(values[0], "=")
		if name == "order" {
			continue
		}
		some := 0
		for _, v := range values {
			for _, of := range []string{"", "&project=beta&project=alpha", "&project=gamma"} {
				var want []listed
				for _, r := range whole {
					_, value, _ := strings.Cut(v, "=")
					if r.matches(name, value) && (of == "" || strings.Contains(of, projectOf(r))) {
						want = append(want, r)
					}
				}
				limit, cut := 0, false
				if n, _ := fmt.Sscanf(v, "limit=%d", &limit); n == 1 && len(want) > limit {
					want, cut = want[:limit], true
				}
				got, truncated := f.items("/work?order=tree&"+v+of, f.admin)
				if truncated != cut || !slices.Equal(raws(got), raws(want)) {
					t.Errorf("%s%s: %d items (truncated %v), want %d (%v)", v, of, len(got), truncated, len(want), cut)
				}
				some += len(got)
			}
		}
		if some == 0 {
			t.Errorf("%v answers nothing: the case proves nothing", values)
		}
	}
}

// Items of two projects made at one time stand in one order, whatever the order
// of the parameters, and a limit keeps the first of just that order.
func TestTheOrderOverProjectsIsStable(t *testing.T) {
	f := setup(t)
	// Made in turn, all at one time, all of one priority: only the id tells them apart.
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
		select 'r-' || g, case g % 2 when 1 then $1 else $2 end, case when g > 6 then 'FEATURE' else 'EPIC' end, 10 + g, 'Item ' || g, 'item-' || g, 'p', 'REPORTED', 0,
			timestamptz '2026-01-01', timestamptz '2026-01-01' from generate_series(1, 9) g`, f.alpha, f.beta)
	// 9 and 7 of alpha stand below 1, 8 of beta below 2.
	f.exec(`insert into entity_membership (id, parent_id, child_id, position, created_at, updated_at) values
		('r-9', 'r-1', 'r-9', 0, now(), now()), ('r-7', 'r-1', 'r-7', 1, now(), now()), ('r-8', 'r-2', 'r-8', 0, now(), now())`)
	for query, want := range map[string]string{
		"?order=tree":                     "alpha-11 alpha-19 alpha-17 beta-12 beta-18 alpha-13 beta-14 alpha-15 beta-16",
		"?status=REPORTED":                "alpha-19 beta-18 alpha-17 beta-16 alpha-15 beta-14 alpha-13 beta-12 alpha-11",
		"?status=REPORTED&order=priority": "alpha-11 beta-12 alpha-13 beta-14 alpha-15 beta-16 alpha-17 beta-18 alpha-19",
	} {
		ids := strings.Fields(want)
		for _, projects := range []string{"", "&project=alpha&project=beta", "&project=beta&project=alpha"} {
			for limit := 0; limit <= len(ids); limit++ {
				path, first := "/work"+query+projects, ids
				if limit > 0 {
					path, first = fmt.Sprintf("%s&limit=%d", path, limit), ids[:limit]
				}
				rows, cut := f.items(path, f.admin)
				var got []string
				for _, r := range rows {
					got = append(got, r.QualifiedID)
				}
				if !slices.Equal(got, first) || cut != (len(first) < len(ids)) {
					t.Errorf("%s: %v (truncated %v), want %v", path, got, cut, first)
				}
			}
		}
	}
}

// The merged lists answer each caller what the lists of the single projects
// answer the same caller, and refuse whom they refuse.
func TestTheMergedListsShowNobodyMore(t *testing.T) {
	o := orphans(t)
	for _, project := range []string{"alpha", "beta"} {
		o.item(project, "Orphaned", "dana")
		o.set(o.idOf(o.ticket(project, "Verified")), "status", "VERIFIED")
	}
	o.h.RemoveUser("dana")
	for _, role := range []string{"qits:admin", "qits:admin-agent", "qits:desk-admin", "qits:system", "qits:agent", "qits:desk", "qits:ci-run", "qits:nothing"} {
		bearer := o.env.Idp.MintClaims(t, map[string]any{"sub": "tok", "project": o.beta}, role)
		read := func(path, member string) (int, []string) {
			t.Helper()
			code, body := o.env.Call(t, "GET", api+path, bearer, nil)
			if code != 200 {
				return code, nil
			}
			var answer map[string][]json.RawMessage
			if err := json.Unmarshal(body, &answer); err != nil {
				t.Fatal(path, err)
			}
			var out []string
			for _, raw := range answer[member] {
				out = append(out, string(raw))
			}
			slices.Sort(out)
			return code, out
		}
		for _, door := range []struct{ single, merged, member string }{
			{"/work", "/work?order=tree", "entities"}, {"/work/orphaned", "/work/orphaned?", "entities"}, {"/wrapper-closings", "/wrapper-closings?", "closings"},
		} {
			codeA, a := read("/projects/alpha"+door.single, door.member)
			codeB, b := read("/projects/beta"+door.single, door.member)
			both := slices.Sorted(slices.Values(slices.Concat(a, b)))
			if codeA != codeB || codeA == 200 && (len(a) == 0 || len(b) == 0) {
				t.Fatalf("%s of %s: %d with %d and %d with %d", door.single, role, codeA, len(a), codeB, len(b))
			}
			for query, want := range map[string][]string{"": both, "&project=alpha&project=beta": both, "&project=alpha": a, "&project=beta": b} {
				if code, got := read(door.merged+query, door.member); code != codeA || !slices.Equal(got, want) {
					t.Errorf("%s%s of %s: %d %v, want %d %v", door.merged, query, role, code, got, codeA, want)
				}
			}
		}
	}
}

// A project that is not there, blank or not one is refused, also beside others.
func TestTheProjectsOfAListAreChecked(t *testing.T) {
	f := orphans(t).fixture
	f.exec(`insert into project (id, name, slug) values ('t-1', 'Twin', 'twin-1'), ('t-2', 'Twin', 'twin-2')`)
	for _, door := range []string{"/work?order=tree", "/work?status=REPORTED", "/work/orphaned?", "/wrapper-closings?"} {
		f.refused(404, "Project not found: nope", "GET", door+"&project=nope", f.admin, nil)
		f.refused(404, "Project not found: nope", "GET", door+"&project=alpha&project=nope&project=beta", f.admin, nil)
		f.refused(404, "Project not found: alpha,beta", "GET", door+"&project=alpha,beta", f.admin, nil)
		f.refused(400, "project must not be blank", "GET", door+"&project=", f.admin, nil)
		f.refused(400, "project must not be blank", "GET", door+"&project=alpha&project=%20", f.admin, nil)
		f.refused(409, "'Twin' names more than one project: twin-1, twin-2. Use the slug.", "GET", door+"&project=Twin", f.admin, nil)
		f.must(200, "GET", door+"&project=alpha", f.admin, nil)
	}
	const whole = "the work of all projects needs at least one of archetype, status and assigneeId"
	f.refused(400, whole, "GET", "/work?project=alpha", f.admin, nil)
	f.refused(400, "order must be priority or tree", "GET", "/work?status=OPEN&order=age", f.admin, nil)
	// A project's own list has the one order it had.
	f.refused(400, "order must be priority", "GET", "/projects/alpha/work?order=tree", f.admin, nil)
}

// The orphaned work of all projects: the newest change first over all of them,
// and of one time by project; not known of one is not known at all.
func TestTheOrphanedWorkOfSeveralProjects(t *testing.T) {
	o := orphans(t)
	merged := func(query string) string {
		t.Helper()
		var out []string
		rows, _ := o.items("/work/orphaned"+query, o.admin)
		for _, r := range rows {
			out = append(out, r.QualifiedID)
		}
		return strings.Join(out, " ")
	}
	want(t, merged(""), "")
	for i, project := range []string{"beta", "alpha", "beta", "alpha", "alpha", "beta"} {
		if i < 4 {
			o.after(500 * time.Millisecond) // the last three change at one time
		}
		o.item(project, fmt.Sprint("Item ", i), "dana")
	}
	o.h.RemoveUser("dana")
	const all = "alpha-3 alpha-2 beta-3 beta-2 alpha-1 beta-1"
	want(t, merged(""), all)
	want(t, merged("?project=beta&project=alpha&project=beta"), all)
	want(t, merged("?project=beta"), "beta-3 beta-2 beta-1")
	o.h.Fail(errors.New("down"), nil)
	o.refused(503, "qits-idp does not answer, so it is not known which work is orphaned. Try again.", "GET", "/work/orphaned", o.admin, nil)
}

// The closings of all projects: by project, then by number; one that cannot be
// read fails the whole.
func TestTheWrapperClosingsOfSeveralProjects(t *testing.T) {
	f, _, rel := dispatching(t)
	for _, project := range []string{"beta", "alpha", "beta", "alpha"} {
		f.set(f.idOf(f.ticket(project, "Verified")), "status", "VERIFIED")
	}
	tickets := func(query string) string {
		t.Helper()
		var out []string
		for _, c := range f.must(200, "GET", "/wrapper-closings"+query, f.admin, nil)["closings"].([]any) {
			out = append(out, str(c.(map[string]any), "ticket"))
		}
		return strings.Join(out, " ")
	}
	want(t, tickets(""), "alpha-1 alpha-2 beta-1 beta-2")
	want(t, tickets("?project=beta&project="+url.QueryEscape(f.alpha)), "alpha-1 alpha-2 beta-1 beta-2")
	want(t, tickets("?project=beta"), "beta-1 beta-2")
	rel.fails(errors.New("qits-release answered 500"))
	if code, _ := f.call("GET", "/wrapper-closings", f.admin, nil); code != 502 {
		t.Errorf("a failing qits-release: %d", code)
	}
}

// A list over projects takes no more queries for more projects, and the
// database leaves out the projects that are not chosen.
func TestTheListOfSeveralProjectsIsCheap(t *testing.T) {
	f := setup(t)
	f.exec(`insert into project (id, name, slug) select 'p-' || g, 'p' || g, 'p' || g from generate_series(1, 20) g`)
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
		select 'p-' || g || '-' || n, 'p-' || g, 'TICKET', n, 'Item', 'item-' || n, 'p-' || g, 'REPORTED', 0, now(), now()
		from generate_series(1, 20) g, generate_series(1, 30) n`)
	pool, seen := f.env.Deps.DB, &queries{}
	cfg := pool.Config()
	cfg.ConnConfig.Tracer = seen
	traced, err := db.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	f.env.Deps.DB = traced
	defer func() { f.env.Deps.DB = pool }()
	for query, most := range map[string]int{"?order=tree": 6, "?order=tree&active=true": 8, "?order=tree&unassigned=true": 9} {
		seen.sent = nil
		if rows, _ := f.items("/work"+query, f.admin); len(rows) != 600 {
			t.Errorf("%s: %d items", query, len(rows))
		}
		if len(seen.sent) > most {
			t.Errorf("%s: %d queries for 22 projects, want at most %d", query, len(seen.sent), most)
		}
	}
	for query, want := range map[string][2]int{"?status=REPORTED&project=p1&project=p2": {60, 60}, "?archetype=TICKET&status=REPORTED&project=p1": {30, 30},
		"?archetype=TICKET&status=REPORTED&project=p1&limit=5": {5, 6}, "?status=REPORTED": {200, 201}} {
		seen.rows = nil
		if rows, cut := f.items("/work"+query, f.admin); len(rows) != want[0] || cut != (want[1] > want[0]) || fmt.Sprint(seen.rows) != fmt.Sprintf("[%d]", want[1]) {
			t.Errorf("%s: %d items of %v rows (truncated %v), want %v", query, len(rows), seen.rows, cut, want)
		}
	}
}
