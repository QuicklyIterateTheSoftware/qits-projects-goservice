package work_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Storage failures part way through a write (Java FailingAudit,
// FailingEpicWrites, AcceptCascadeTest.aFailureOnTheLastPieceRollsBackTheEpicAndEveryPiece):
// every write runs in one transaction, so a refused statement anywhere in it
// answers 500, leaves every row as it was and announces nothing.

var faults int

// failing arms a storage failure: the next op (INSERT, UPDATE or DELETE) on
// table raises, for every row matching cond, or for every statement when
// cond is "". The returned func disarms it.
func (f *fixture) failing(table, op, cond string) func() {
	f.t.Helper()
	faults++
	name := fmt.Sprintf("qits_test_fault_%d", faults)
	stmt := "create or replace function qits_test_fault() returns trigger language plpgsql as $$ " +
		"begin raise exception 'injected storage failure on % of %', TG_OP, TG_TABLE_NAME; end $$"
	level := "for each statement"
	if cond != "" {
		level = "for each row when (" + cond + ")"
	}
	trigger := "create trigger " + name + " before " + op + " on " + table + " " + level + " execute function qits_test_fault()"
	for _, s := range []string{stmt, trigger} {
		if _, err := f.env.Deps.DB.Exec(context.Background(), s); err != nil {
			f.t.Fatalf("%s: %v", s, err)
		}
	}
	return func() {
		if _, err := f.env.Deps.DB.Exec(context.Background(), "drop trigger "+name+" on "+table); err != nil {
			f.t.Fatal(err)
		}
	}
}

// broken is a call that fails on storage: a 500 that names no detail and
// announces nothing.
func (f *fixture) broken(method, path, bearer string, body any) {
	f.t.Helper()
	f.env.Bus.Reset()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if code != 500 || !strings.Contains(string(raw), "Internal Server Error") || strings.Contains(string(raw), "injected") {
		f.t.Fatalf("%s %s: want a bare 500, got %d %s", method, path, code, raw)
	}
	if names := f.env.Bus.Names(); len(names) != 0 {
		f.t.Fatalf("%s %s: a failed write announced %v", method, path, names)
	}
}

// count is the number of rows a query counts.
func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.env.Deps.DB.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestACreateThatFailsWritesNothing(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	f.ticket("alpha", "Other")
	full := map[string]any{"archetype": "TICKET", "title": "Full", "project": "alpha", "ticketType": "BUG", "impetus": "i",
		"tags": []string{"CONDITION"}, "acceptanceCriteria": []string{"It works."},
		"needs": []any{map[string]any{"item": "alpha-2", "status": "DONE"}}}
	for _, c := range []struct{ table, op string }{
		{"entity", "insert"},
		{"entity_acceptance_criterion", "delete"},
		{"entity_acceptance_criterion", "insert"},
		{"entity_tag", "delete"},
		{"entity_tag", "insert"},
		{"audit_entry", "insert"},
		{"work_need", "delete"},
		{"work_need", "insert"},
	} {
		heal := f.failing(c.table, c.op, "")
		f.broken("POST", "/work", f.admin, full)
		heal()
		if n := f.count("select count(*) from entity where title = 'Full'"); n != 0 {
			t.Fatalf("a failed create left %d rows", n)
		}
	}
	// A child: its edge is part of the same write.
	heal := f.failing("entity_membership", "insert", "")
	f.broken("POST", "/work/alpha-1/children", f.admin, map[string]any{"title": "Part"})
	heal()
	if n := f.count("select count(*) from entity where title = 'Part'"); n != 0 {
		t.Fatalf("a failed child create left %d rows", n)
	}
	// Healed, the same create goes through.
	f.must(201, "POST", "/work", f.admin, full)
}

func TestAPatchThatFailsChangesNothing(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Needed")
	tk := f.ticket("alpha", "Patched")
	tid := f.idOf(tk)
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"tags": []string{"CONDITION"}, "acceptanceCriteria": []string{"Old."}})
	edit := map[string]any{"title": "New", "tags": []string{}, "acceptanceCriteria": []string{"New."},
		"needs": []any{map[string]any{"item": "alpha-1", "status": "DONE"}}}
	needsOnly := map[string]any{"needs": []any{map[string]any{"item": "alpha-1", "status": "DONE"}}}
	for _, c := range []struct {
		table, op string
		body      map[string]any
	}{
		{"entity", "update", edit},
		{"entity_acceptance_criterion", "delete", edit},
		{"entity_acceptance_criterion", "insert", edit},
		{"entity_tag", "delete", edit},
		{"audit_entry", "insert", edit},
		{"work_need", "delete", edit},
		{"work_need", "insert", edit},
		{"work_need", "delete", needsOnly},
		{"entity", "update", needsOnly},
		{"audit_entry", "insert", needsOnly},
	} {
		heal := f.failing(c.table, c.op, "")
		f.broken("PATCH", "/work/alpha-2", f.admin, c.body)
		heal()
		got := f.must(200, "GET", "/work/alpha-2", f.admin, nil)
		if str(got, "title") != "Patched" || fmt.Sprint(got["tags"]) != "[CONDITION]" ||
			fmt.Sprint(got["acceptanceCriteria"]) != "[Old.]" || got["unmetNeeds"] != 0.0 {
			t.Fatalf("a failed patch changed %s: %v", tid, got)
		}
		if n := f.count("select count(*) from work_need where entity_id = $1", tid); n != 0 {
			t.Fatalf("a failed patch wrote %d needs", n)
		}
	}
}

func TestAStatusMoveThatFailsMovesNothing(t *testing.T) {
	f := setup(t)
	eid := f.idOf(f.epic("alpha", "Plan"))
	feat := f.child("alpha-1", "Part", nil)
	f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	// The epic's own audit row, then a piece's: either rolls the epic and its plan back.
	for _, cond := range []string{"NEW.entity_id = '" + eid + "'", "NEW.entity_id = '" + f.idOf(feat) + "'"} {
		heal := f.failing("audit_entry", "insert", cond)
		f.broken("POST", "/work/alpha-1/status", f.admin, target("REFINED"))
		heal()
		if f.status("alpha-1") != "REPORTED" || f.status(str(feat, "qualifiedId")) != "REPORTED" {
			t.Fatalf("a failed move moved the plan")
		}
	}
	heal := f.failing("entity", "update", "NEW.id = '"+f.idOf(feat)+"'")
	f.broken("POST", "/work/alpha-1/status", f.admin, target("REFINED"))
	heal()
	if f.status("alpha-1") != "REPORTED" {
		t.Fatal("the epic moved without its feature")
	}
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	if f.status(str(feat, "qualifiedId")) != "REFINED" {
		t.Fatal("healed, the plan moves with its epic")
	}
}

func TestADeleteThatFailsKeepsTheSubtree(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	feat := f.child("alpha-1", "Part", nil)
	f.child("alpha-1", "Later", nil)
	task := f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.must(200, "POST", "/work/"+str(task, "qualifiedId")+"/comments", f.admin, map[string]any{"body": "hi"})
	for _, c := range []struct{ table, op, cond string }{
		{"audit_entry", "insert", "NEW.operation = 'DELETE' and NEW.entity_type = 'COMMENT'"},
		{"audit_entry", "insert", "NEW.operation = 'DELETE' and NEW.entity_type = 'TASK'"},
		{"audit_entry", "insert", "NEW.operation = 'DELETE' and NEW.entity_type = 'FEATURE'"},
		{"entity", "delete", ""},
		{"entity", "delete", "OLD.id = '" + f.idOf(feat) + "'"},
		{"entity_comment", "delete", ""},
		{"entity_membership", "delete", ""},
		{"entity_membership", "update", ""},
	} {
		heal := f.failing(c.table, c.op, c.cond)
		f.broken("DELETE", "/work/"+str(feat, "qualifiedId"), f.admin, nil)
		heal()
		f.must(200, "GET", "/work/"+str(task, "qualifiedId"), f.admin, nil)
		if n := f.count("select count(*) from entity_comment"); n != 1 {
			t.Fatalf("a failed delete removed the comment: %d", n)
		}
	}
	f.must(200, "DELETE", "/work/"+str(feat, "qualifiedId"), f.admin, nil)
}

func TestACommentWriteThatFailsLeavesTheThread(t *testing.T) {
	f := setup(t)
	tq := str(f.ticket("alpha", "T"), "qualifiedId")
	heal := f.failing("entity_comment", "insert", "")
	f.broken("POST", "/work/"+tq+"/comments", f.admin, map[string]any{"body": "hi"})
	heal()
	c := comment(f.must(200, "POST", "/work/"+tq+"/comments", f.admin, map[string]any{"body": "hi"}))
	cid := str(c, "id")
	for _, fault := range []struct{ table, op string }{{"entity_comment", "update"}, {"audit_entry", "insert"}} {
		heal := f.failing(fault.table, fault.op, "")
		f.broken("PATCH", "/work/"+tq+"/comments/"+cid, f.admin, map[string]any{"body": "edited"})
		heal()
	}
	for _, fault := range []struct{ table, op string }{{"entity_comment", "delete"}, {"audit_entry", "insert"}} {
		heal := f.failing(fault.table, fault.op, "")
		f.broken("DELETE", "/work/"+tq+"/comments/"+cid, f.admin, nil)
		heal()
	}
	thread := f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil)["entries"].([]any)
	if len(thread) != 1 || comment(thread[0].(map[string]any))["body"] != "hi" {
		t.Fatalf("thread: %v", thread)
	}
}

func TestABlockAndARankThatFailChangeNothing(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "One")
	f.ticket("alpha", "Two")
	for _, fault := range []struct{ table, op string }{{"entity", "update"}, {"audit_entry", "insert"}} {
		heal := f.failing(fault.table, fault.op, "")
		f.broken("POST", "/work/alpha-1/blocked", f.admin, map[string]any{"blocked": true, "reason": "waiting"})
		heal()
	}
	heal := f.failing("entity", "update", "")
	f.broken("PUT", "/work/alpha-1/priority", f.admin, map[string]any{"above": "alpha-2"})
	heal()
	got := f.must(200, "GET", "/work/alpha-1", f.admin, nil)
	if got["blocked"] != false || got["priority"] != 0.0 {
		t.Fatalf("a failed write changed the item: %v", got)
	}
}

// unreadable takes table away until the returned func gives it back: every
// statement that names it fails.
func (f *fixture) unreadable(table string) func() {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(), "alter table "+table+" rename to "+table+"_away"); err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if _, err := f.env.Deps.DB.Exec(context.Background(), "alter table "+table+"_away rename to "+table); err != nil {
			f.t.Fatal(err)
		}
	}
}

// A read that cannot be answered whole is a 500, never a partial or empty
// answer: the criteria, tags, edges and needs are part of every item read.
func TestAReadThatFailsAnswersNoPartialItem(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	feat := f.child("alpha-1", "Part", nil)
	f.ticket("alpha", "T")
	f.must(200, "POST", "/work/alpha-3/comments", f.admin, map[string]any{"body": "hi"})
	reads := []string{"/work/alpha-1", "/work/alpha-1/children", "/projects/alpha/work", "/work/" + str(feat, "qualifiedId"),
		"/projects/alpha/work?order=priority", "/projects/alpha/work?archetype=TICKET", "/projects/alpha/work?unassigned=true"}
	for _, table := range []string{"entity_acceptance_criterion", "entity_tag", "entity_membership", "work_need"} {
		func() {
			back := f.unreadable(table)
			defer back()
			for _, path := range reads {
				if table == "entity_acceptance_criterion" && strings.HasPrefix(path, "/projects/") {
					f.must(200, "GET", path, f.admin, nil) // no list row has criteria
					continue
				}
				f.broken("GET", path, f.admin, nil)
			}
		}()
	}
	func() {
		back := f.unreadable("entity")
		defer back()
		f.broken("GET", "/projects/alpha/work/briefs?id=alpha-1", f.admin, nil)
		f.broken("GET", "/projects/alpha/work/workspaces", f.admin, nil)
		f.broken("GET", "/projects/alpha/wrapper-closings", f.admin, nil)
	}()
	func() {
		back := f.unreadable("given_up_branch")
		defer back()
		f.broken("GET", "/work/alpha-3", f.admin, nil)
	}()
	func() {
		back := f.unreadable("entity_comment")
		defer back()
		f.broken("GET", "/work/alpha-3/comments", f.admin, nil)
	}()
	func() {
		back := f.unreadable("audit_entry")
		defer back()
		f.broken("GET", "/work/alpha-3/audit", f.admin, nil)
	}()
	for _, path := range reads {
		f.must(200, "GET", path, f.admin, nil)
	}
	// A write reads the item whole first: it fails before it writes.
	writes := []struct {
		method, path string
		body         any
	}{
		{"PATCH", "/work/alpha-3", map[string]any{"title": "x"}},
		{"POST", "/work/alpha-3/status", target("REFINED")},
		{"PUT", "/work/alpha-3/priority", map[string]any{"above": "alpha-1"}},
		{"DELETE", "/work/alpha-3", nil},
		{"PUT", "/work/alpha-3", ticketState("REPORTED", nil)},
	}
	for _, table := range []string{"entity_tag", "entity_membership"} {
		func() {
			back := f.unreadable(table)
			defer back()
			for _, w := range writes {
				if strings.HasSuffix(w.path, "/priority") && table != "entity_membership" {
					continue // a rank reads the edges alone
				}
				f.broken(w.method, w.path, f.admin, w.body)
			}
		}()
	}
	if got := f.must(200, "GET", "/work/alpha-3", f.admin, nil); str(got, "title") != "T" {
		t.Fatalf("a failed read wrote: %v", got)
	}
}

// A transition is one write over every entry it states (Java
// EntityTransitionServiceTest): a statement refused part way rolls back the
// rows, the criteria, the edges and the audit together.
func TestATransitionThatFailsMovesNothing(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "One")
	f.epic("alpha", "Two")
	a := f.child("alpha-1", "Part", nil)
	aq, aid := str(a, "qualifiedId"), f.idOf(a)
	f.ticket("alpha", "Bug")
	body := map[string]any{
		aq:        state("FEATURE", "Moved", "REPORTED", map[string]any{"membership": map[string]any{"parent": "alpha-2", "position": 0}}),
		"alpha-4": ticketState("REPORTED", map[string]any{"acceptanceCriteria": []string{"It works."}}),
	}
	for _, c := range []struct{ table, op string }{
		{"entity", "update"},
		{"entity_acceptance_criterion", "delete"},
		{"entity_acceptance_criterion", "insert"},
		{"entity_membership", "update"},
		{"audit_entry", "insert"},
	} {
		heal := f.failing(c.table, c.op, "")
		f.broken("POST", "/work/transition", f.admin, body)
		heal()
		got := f.must(200, "GET", "/work/"+aid, f.admin, nil)
		if str(got, "title") != "Part" || str(got, "parentQualifiedId") != "alpha-1" {
			t.Fatalf("%s %s: a failed transition moved the feature: %v", c.table, c.op, got)
		}
		if tk := f.must(200, "GET", "/work/alpha-4", f.admin, nil); len(tk["acceptanceCriteria"].([]any)) != 0 {
			t.Fatalf("a failed transition wrote criteria: %v", tk)
		}
	}
	f.must(200, "POST", "/work/transition", f.admin, body)
	if got := f.must(200, "GET", "/work/"+aid, f.admin, nil); str(got, "title") != "Moved" {
		t.Fatalf("healed: %v", got)
	}
}

// A dossier write is one transaction with its figure references and its
// audit row (Java DossierServiceTest, DossierAssetServiceTest): refused part
// way, the page, its neighbours and the figures stay as they were.
func TestADossierWriteThatFailsChangesNoPage(t *testing.T) {
	for _, spelling := range spellings {
		t.Run(spelling.name, func(t *testing.T) { failingDossierWrites(t, spelling.of) })
	}
}

func failingDossierWrites(t *testing.T, address func(epicID, qid, asset string) string) {
	f := setup(t)
	fig := &figures{id: "sketch-1", label: "Flow"}
	f.env.Deps.Figures = fig
	epic := f.epic("alpha", "Export")
	fig.epic = f.idOf(epic)
	qid := str(epic, "qualifiedId")
	d := "/work/" + qid + "/dossier"
	f.must(200, "POST", "/work/"+qid+"/dossier-assets", f.admin, map[string]any{"sourceId": "sketch-1", "kind": "IMAGE"})
	url := address(fig.epic, qid, "sketch-1")
	f.must(201, "POST", d, f.admin, map[string]any{"title": "One", "body": "![f](" + url + ")"})
	f.must(201, "POST", d, f.admin, map[string]any{"title": "Two"})
	pages := func() string { return pageIDs(f.must(200, "GET", d, f.admin, nil)["pages"]) }
	figures := func() int {
		return len(f.must(200, "GET", "/work/"+qid+"/dossier-assets", f.admin, nil)["assets"].([]any))
	}
	for _, c := range []struct {
		table, op    string
		method, path string
		body         any
	}{
		{"dossier_page", "insert", "POST", d, map[string]any{"title": "Three", "body": "![f](" + url + ")"}},
		{"dossier_page_attachment", "insert", "POST", d, map[string]any{"title": "Three", "body": "![f](" + url + ")"}},
		{"audit_entry", "insert", "POST", d, map[string]any{"title": "Three"}},
		{"dossier_page_attachment", "delete", "PUT", d + "/one", map[string]any{"body": "none", "version": 0}},
		{"entity_attachment", "delete", "PUT", d + "/one", map[string]any{"body": "none", "version": 0}},
		{"dossier_page", "update", "PUT", d + "/two", map[string]any{"body": "b", "version": 0}},
		{"audit_entry", "insert", "PUT", d + "/two", map[string]any{"body": "b", "version": 0}},
		{"dossier_page", "update", "POST", d + "/one/move", map[string]any{"position": 1}},
		{"audit_entry", "insert", "POST", d + "/one/move", map[string]any{"position": 1}},
		{"dossier_page_attachment", "delete", "DELETE", d + "/one", nil},
		{"dossier_page", "delete", "DELETE", d + "/one", nil},
		{"audit_entry", "insert", "DELETE", d + "/two", nil},
	} {
		heal := f.failing(c.table, c.op, "")
		f.broken(c.method, c.path, f.admin, c.body)
		heal()
		if got := pages(); got != "one@0,two@1" {
			t.Fatalf("%s %s on %s: the pages moved: %s", c.method, c.path, c.table, got)
		}
		if n := figures(); n != 1 {
			t.Fatalf("%s %s on %s: the figure went", c.method, c.path, c.table)
		}
	}
	// The gap a delete closes is part of its write too.
	heal := f.failing("dossier_page", "update", "")
	f.broken("DELETE", d+"/one", f.admin, nil)
	heal()
	if got := pages(); got != "one@0,two@1" {
		t.Fatalf("a failed delete left a gap: %s", got)
	}
}

// A supersede writes the successor and a copy of the whole plan in the same
// transaction as the drop (Java EpicLifecycleTest supersede, FailingEpicWrites):
// any copy refused leaves the epic REFINED and no successor behind.
func TestASupersedeThatFailsLeavesNoSuccessor(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	feat := f.child("alpha-1", "Part", nil)
	f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}, "tags": []string{"CONDITION"}})
	f.move(200, "alpha-1", f.admin, target("REFINED"))
	for _, c := range []struct{ table, op, cond string }{
		{"entity", "insert", ""},
		{"entity", "insert", "NEW.archetype = 'FEATURE'"},
		{"entity_acceptance_criterion", "insert", ""},
		{"entity_tag", "insert", ""},
		{"entity_membership", "insert", ""},
		{"audit_entry", "insert", "NEW.operation = 'CREATE' and NEW.entity_type = 'EPIC'"},
		{"audit_entry", "insert", "NEW.operation = 'CREATE' and NEW.entity_type = 'TASK'"},
		{"entity", "update", ""},
	} {
		heal := f.failing(c.table, c.op, c.cond)
		f.broken("POST", "/work/alpha-1/status", f.admin, target("SUPERSEDED"))
		heal()
		if f.status("alpha-1") != "REFINED" || f.count("select count(*) from entity") != 3 {
			t.Fatalf("%s %s %s: a failed supersede left a trace", c.table, c.op, c.cond)
		}
	}
	f.move(200, "alpha-1", f.admin, target("SUPERSEDED"))
	if n := f.count("select count(*) from entity"); n != 6 {
		t.Fatalf("healed, the plan is copied: %d rows", n)
	}
}

// A move to IMPLEMENTED stamps and moves every piece below it in its own
// transaction (Java PlanPieceLifecycleTest): a piece refused rolls back the
// whole carry.
func TestAnImplementedCarryThatFailsStampsNothing(t *testing.T) {
	f := setup(t)
	eid := f.idOf(f.epic("alpha", "Plan"))
	feat := f.child("alpha-1", "Part", nil)
	task := f.child(str(feat, "qualifiedId"), "Do", map[string]any{"repositoryId": f.repoA})
	f.set(eid, "status", "IMPLEMENTING")
	f.set(f.idOf(feat), "status", "IMPLEMENTING")
	f.set(f.idOf(task), "status", "IMPLEMENTING")
	for _, c := range []struct{ table, op, cond string }{
		{"audit_entry", "insert", "NEW.entity_id = '" + f.idOf(task) + "'"},
		{"entity", "update", "NEW.id = '" + f.idOf(task) + "'"},
		{"audit_entry", "insert", "NEW.entity_id = '" + f.idOf(feat) + "'"},
	} {
		heal := f.failing(c.table, c.op, c.cond)
		f.broken("POST", "/work/"+str(feat, "qualifiedId")+"/status", f.admin, target("IMPLEMENTED"))
		heal()
		got := f.must(200, "GET", "/work/"+str(task, "qualifiedId"), f.admin, nil)
		if got["status"] != "IMPLEMENTING" || got["implementedAt"] != nil || f.status(str(feat, "qualifiedId")) != "IMPLEMENTING" {
			t.Fatalf("%s: a failed carry stamped the task: %v", c.table, got)
		}
	}
	f.move(200, str(feat, "qualifiedId"), f.admin, target("IMPLEMENTED"))
	if f.status(str(task, "qualifiedId")) != "IMPLEMENTED" {
		t.Fatal("healed, the task is carried")
	}
}
