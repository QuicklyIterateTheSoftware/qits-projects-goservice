package work_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// spellings are the addresses a page may name a figure by (qits-5256): the
// old one, which no route serves, and the route's own, as a path and with the
// service's public origin.
var spellings = []struct {
	name string
	of   func(epicID, qid, asset string) string
}{
	{"old", func(epicID, _, asset string) string {
		return "/epics/" + epicID + "/dossier-assets/" + asset + "/content"
	}},
	{"path", func(_, qid, asset string) string {
		return "/projects/api/work/" + qid + "/dossier-assets/" + asset + "/content"
	}},
	{"absolute", func(_, qid, asset string) string {
		return testkit.PublicURL + "/projects/api/work/" + qid + "/dossier-assets/" + asset + "/content"
	}},
	{"attachment-path", func(_, qid, asset string) string {
		return "/projects/api/work/" + qid + "/attachments/" + asset + "/content"
	}},
	{"attachment-absolute", func(_, qid, asset string) string {
		return testkit.PublicURL + "/projects/api/work/" + qid + "/attachments/" + asset + "/content"
	}},
}

// illustrated is an epic whose dossier holds the figure sketch-1.
type illustrated struct {
	*fixture
	id, qid, dossier string
}

func illustratedEpic(t *testing.T) illustrated {
	t.Helper()
	f := setup(t)
	epic := f.epic("alpha", "Export")
	e := illustrated{fixture: f, id: f.idOf(epic), qid: str(epic, "qualifiedId")}
	e.dossier = "/work/" + e.qid + "/dossier"
	f.env.Deps.Figures = &figures{epic: e.id, id: "sketch-1", label: "Flow"}
	f.must(200, "POST", "/work/"+e.qid+"/dossier-assets", f.admin, map[string]any{"sourceId": "sketch-1", "kind": "IMAGE"})
	return e
}

// page makes a page and returns its id.
func (e illustrated) page(title, body string) string {
	e.t.Helper()
	return str(e.must(201, "POST", e.dossier, e.admin, map[string]any{"title": title, "body": body}), "id")
}

// drop writes the page's body anew, without a figure.
func (e illustrated) drop(slug string, version int) {
	e.t.Helper()
	e.must(200, "PUT", e.dossier+"/"+slug, e.admin, map[string]any{"body": "none", "version": version})
}

// forget deletes the page's references, as a version that does not know the
// address of its figure leaves it.
func (e illustrated) forget(pageID string) {
	e.t.Helper()
	tag, err := e.env.Deps.DB.Exec(context.Background(), "delete from dossier_page_attachment where page_id = $1", pageID)
	if err != nil || tag.RowsAffected() != 1 {
		e.t.Fatalf("no reference to forget: %v %v", tag, err)
	}
}

// held checks that the dossier holds the figure, referenced by exactly pages.
func (e illustrated) held(when string, pages ...string) {
	e.t.Helper()
	list := e.must(200, "GET", "/work/"+e.qid+"/dossier-assets", e.admin, nil)["assets"].([]any)
	if len(list) != 1 {
		e.t.Fatalf("%s: the figure went: %v", when, list)
	}
	slices.Sort(pages)
	if got := fmt.Sprint(list[0].(map[string]any)["pageIds"]); got != fmt.Sprint(pages) {
		e.t.Fatalf("%s: referenced by %s, want %v", when, got, pages)
	}
}

func (e illustrated) gone(when string) {
	e.t.Helper()
	if list := e.must(200, "GET", "/work/"+e.qid+"/dossier-assets", e.admin, nil)["assets"].([]any); len(list) != 0 {
		e.t.Fatalf("%s: the figure stayed: %v", when, list)
	}
}

// A page created or saved with any spelling references its figure.
func TestAPageReferencesItsFigureInEverySpelling(t *testing.T) {
	for _, s := range spellings {
		t.Run(s.name, func(t *testing.T) {
			e := illustratedEpic(t)
			body := "![f](" + s.of(e.id, e.qid, "sketch-1") + ") ![g](" + s.of(e.id, e.qid, "ghost") + ")"
			one := e.page("One", body)
			e.held("created", one)
			e.must(200, "PUT", e.dossier+"/one", e.admin, map[string]any{"body": body + " more", "version": 0})
			e.held("saved again", one)
			two := e.page("Two", "none")
			e.must(200, "PUT", e.dossier+"/two", e.admin, map[string]any{"body": body, "version": 0})
			e.held("saved into a second page", one, two)
			e.must(200, "DELETE", e.dossier+"/one", e.admin, nil)
			e.held("one of two pages deleted", two)
			e.must(200, "DELETE", e.dossier+"/two", e.admin, nil)
			e.gone("both pages deleted")
		})
	}
}

// A stored page in the old address keeps its figure when it is saved in a new one.
func TestAPageRespelledKeepsItsFigure(t *testing.T) {
	e := illustratedEpic(t)
	one := e.page("One", spellings[0].of(e.id, e.qid, "sketch-1"))
	for v, s := range []int{1, 2, 0} {
		e.must(200, "PUT", e.dossier+"/one", e.admin, map[string]any{"body": spellings[s].of(e.id, e.qid, "sketch-1"), "version": v})
		e.held("respelled as "+spellings[s].name, one)
	}
}

// Two pages name one figure, each in its own spelling: the figure stays
// until both dropped it.
func TestAFigureStaysWhilePagesNameItInDifferentSpellings(t *testing.T) {
	for _, first := range spellings {
		for _, second := range spellings {
			if first.name == second.name {
				continue
			}
			t.Run(first.name+" then "+second.name, func(t *testing.T) {
				e := illustratedEpic(t)
				one := e.page("One", first.of(e.id, e.qid, "sketch-1"))
				two := e.page("Two", second.of(e.id, e.qid, "sketch-1"))
				e.held("both", one, two)
				e.drop("one", 0)
				e.held("dropped by one", two)
				e.drop("two", 0)
				e.gone("dropped by both")
			})
		}
	}
}

// A page that names a figure without a reference to it protects it, and gets
// its reference back when another page lets the figure go.
func TestAPageWithoutAReferenceProtectsItsFigure(t *testing.T) {
	for _, s := range spellings {
		t.Run(s.name, func(t *testing.T) {
			for _, c := range []struct {
				name  string
				write func(e illustrated)
			}{
				{"update", func(e illustrated) { e.drop("one", 0) }},
				{"delete", func(e illustrated) { e.must(200, "DELETE", e.dossier+"/one", e.admin, nil) }},
			} {
				t.Run(c.name, func(t *testing.T) {
					e := illustratedEpic(t)
					e.page("One", spellings[0].of(e.id, e.qid, "sketch-1"))
					two := e.page("Two", s.of(e.id, e.qid, "sketch-1"))
					three := e.page("Three", s.of(e.id, e.qid, "sketch-1"))
					e.forget(two)
					e.forget(three)
					c.write(e)
					e.held("let go by one", two, three)
					e.drop("two", 0)
					e.drop("three", 0)
					e.gone("let go by all")
				})
			}
			t.Run("create", func(t *testing.T) {
				e := illustratedEpic(t)
				one := e.page("One", s.of(e.id, e.qid, "sketch-1"))
				e.forget(one)
				e.page("Two", "none")
				e.held("another page made")
				three := e.page("Three", spellings[0].of(e.id, e.qid, "sketch-1"))
				e.held("a page made that names it", three)
				e.drop("three", 0)
				e.held("let go by that page", one)
			})
		})
	}
}

// A page references and protects its own epic's figures only, whichever
// item the address names.
func TestAForeignFigureIsNeitherLinkedNorProtected(t *testing.T) {
	for _, s := range spellings {
		t.Run(s.name, func(t *testing.T) {
			e := illustratedEpic(t)
			one := e.page("One", s.of(e.id, e.qid, "sketch-1"))
			second := e.epic("alpha", "Second")
			sid, sqid := e.idOf(second), str(second, "qualifiedId")
			d := "/work/" + sqid + "/dossier"
			borrowed := s.of(e.id, e.qid, "sketch-1") + " " + s.of(sid, sqid, "sketch-1")
			e.must(201, "POST", d, e.admin, map[string]any{"title": "Borrowed", "body": borrowed})
			e.held("borrowed", one)
			// Letting the foreign figure go does not delete it.
			e.must(200, "PUT", d+"/borrowed", e.admin, map[string]any{"body": "none", "version": 0})
			e.held("given back", one)
			e.must(200, "PUT", d+"/borrowed", e.admin, map[string]any{"body": borrowed, "version": 1})
			e.drop("one", 0)
			e.gone("let go by its own page")
		})
	}
}

// Two writes to one dossier run one after another: the one that lets a
// figure go while another, not yet committed, names it finds that page and
// keeps the figure, and no write puts back what another replaced.
func TestTwoWritersLoseNoFigure(t *testing.T) {
	type call struct {
		want         int
		method, path string
		body         func(address string) any
	}
	none := func(string) any { return map[string]any{"body": "none", "version": 0} }
	name := func(address string) any { return map[string]any{"title": "Two", "body": address, "version": 0} }
	for _, c := range []struct {
		name          string
		operation     string // of the first write's audit entry
		first, second call
	}{
		{"create, update", "CREATE", call{201, "POST", "", name}, call{200, "PUT", "/one", none}},
		{"create, delete", "CREATE", call{201, "POST", "", name}, call{200, "DELETE", "/one", func(string) any { return nil }}},
		{"update, delete", "UPDATE", call{200, "PUT", "/two", name}, call{200, "DELETE", "/one", func(string) any { return nil }}},
		{"update, update of the same page", "UPDATE", call{200, "PUT", "/two", name}, call{409, "PUT", "/two", none}},
		{"update, move of the same page", "UPDATE", call{200, "PUT", "/two", name},
			call{200, "POST", "/two/move", func(string) any { return map[string]any{"position": 0} }}},
	} {
		for _, s := range spellings {
			t.Run(c.name+", "+s.name, func(t *testing.T) {
				e := illustratedEpic(t)
				e.page("One", spellings[0].of(e.id, e.qid, "sketch-1"))
				if c.operation == "UPDATE" {
					e.page("Two", "none")
				}
				address := s.of(e.id, e.qid, "sketch-1")
				release := e.stopped(c.operation)
				codes := make([]chan string, 2)
				for i, w := range []call{c.first, c.second} {
					codes[i] = make(chan string, 1)
					go func() {
						code, raw := e.env.Call(t, w.method, api+e.dossier+w.path, e.admin, w.body(address))
						codes[i] <- fmt.Sprintf("%d %s", code, raw)
					}()
					e.waiting(i+1, codes[i])
				}
				release()
				for i, w := range []call{c.first, c.second} {
					if got := <-codes[i]; !strings.HasPrefix(got, fmt.Sprint(w.want)+" ") {
						t.Errorf("write %d: want %d, got %s", i+1, w.want, got)
					}
				}
				two := e.must(200, "GET", e.dossier+"/two", e.admin, nil)
				if two["body"] != address {
					t.Fatalf("the page lost its body: %v", two)
				}
				pages := []string{str(two, "id")}
				if c.second.path != "/one" {
					pages = append(pages, str(e.must(200, "GET", e.dossier+"/one", e.admin, nil), "id"))
				}
				e.held("both written", pages...)
			})
		}
	}
}

// stopped holds the next page write of the audit operation at its last
// statement, after all it wrote and before its commit. The returned func
// lets it go on.
func (e illustrated) stopped(operation string) (release func()) {
	e.t.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		"create function qits_test_stop() returns trigger language plpgsql as $$ begin perform pg_advisory_xact_lock(5256); return new; end $$",
		"create trigger qits_test_stop before insert on audit_entry for each row when (new.entity_type = 'DOSSIER_PAGE' and new.operation = '" +
			operation + "') execute function qits_test_stop()",
	} {
		if _, err := e.env.Deps.DB.Exec(ctx, stmt); err != nil {
			e.t.Fatal(err)
		}
	}
	tx, err := e.env.Deps.DB.Begin(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(5256)"); err != nil {
		e.t.Fatal(err)
	}
	return func() {
		if err := tx.Commit(ctx); err != nil {
			e.t.Fatal(err)
		}
	}
}

// waiting returns once n statements wait for a lock, or the last write has
// its answer without waiting.
func (e illustrated) waiting(n int, answer <-chan string) {
	e.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if len(answer) > 0 || e.count("select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'") == n {
			return
		}
	}
	e.t.Fatalf("no %d statements came to wait", n)
}

// fetch answers the bytes at a figure's address as an agent of the project
// gets them, with the scheme and host taken off.
func (e illustrated) fetch(address string) string {
	e.t.Helper()
	path, ok := strings.CutPrefix(address, testkit.PublicURL)
	if !ok {
		e.t.Fatalf("not on the public origin: %s", address)
	}
	code, raw := e.env.Call(e.t, "GET", path, e.env.Idp.MintClaims(e.t, map[string]any{"project": "p-alpha"}, "qits:agent"), nil)
	if code != 200 {
		e.t.Fatalf("GET %s: %d %s", path, code, raw)
	}
	return string(raw)
}

// inlined inlines the figure sketch-1 (once more).
func (e illustrated) inlined(item string) map[string]any {
	e.t.Helper()
	return e.must(200, "POST", "/work/"+item+"/dossier-assets", e.admin, map[string]any{"sourceId": "sketch-1", "kind": "IMAGE"})
}

// listed is the one figure the dossier lists.
func (e illustrated) listed(item string) map[string]any {
	e.t.Helper()
	list := e.must(200, "GET", "/work/"+item+"/dossier-assets", e.admin, nil)["assets"].([]any)
	if len(list) != 1 {
		e.t.Fatalf("%v", list)
	}
	return list[0].(map[string]any)
}

// An agent fetches a figure by the address in the page and nothing else.
func TestAFigureIsFetchedByTheAddressInThePage(t *testing.T) {
	e := illustratedEpic(t)
	want := spellings[4].of(e.id, e.qid, "sketch-1")
	// The epic's id in the path answers the same address as its qualified id.
	for _, item := range []string{e.qid, e.id} {
		for name, got := range map[string]map[string]any{"inlined": e.inlined(item), "listed": e.listed(item)} {
			if got["url"] != want || got["markdown"] != "![Flow]("+want+")" {
				t.Fatalf("%s by %s: %v", name, item, got)
			}
		}
	}
	one := e.page("One", "See "+str(e.inlined(e.qid), "markdown")+".")
	e.held("pasted", one)
	body := str(e.must(200, "GET", e.dossier+"/one", e.admin, nil), "body")
	_, address, _ := strings.Cut(body, "](")
	address, _, _ = strings.Cut(address, ")")
	if got := e.fetch(address); got != string(tinyPNG) {
		t.Fatalf("%s answers %q", address, got)
	}
}

// A stored page in the old address is not rewritten and keeps its figure,
// which is listed and inlined again under the served address.
func TestAnOldPageStaysAsItIs(t *testing.T) {
	e := illustratedEpic(t)
	body := "![Flow](" + spellings[0].of(e.id, e.qid, "sketch-1") + ")"
	one := e.page("One", body)
	want := spellings[4].of(e.id, e.qid, "sketch-1")
	if again, listed := e.inlined(e.qid), e.listed(e.qid); again["url"] != want || listed["url"] != want {
		t.Fatalf("%v %v", again, listed)
	}
	e.page("Two", str(e.inlined(e.qid), "markdown"))
	e.drop("two", 0)
	e.held("a page in the new address came and went", one)
	if got := e.must(200, "GET", e.dossier+"/one", e.admin, nil); got["body"] != body || got["version"] != 0.0 {
		t.Fatalf("the old page changed: %v", got)
	}
}

// While the project's slug cannot be read, a figure's address names the epic
// by its id: the route serves that too, then and later.
func TestAFigureIsAddressedWithoutASlugToo(t *testing.T) {
	e := illustratedEpic(t)
	want := spellings[4].of(e.id, e.id, "sketch-1")
	back := e.unreadable("project")
	inlined, listed := e.inlined(e.id), e.listed(e.id)
	served := e.fetch(want)
	back()
	if inlined["url"] != want || inlined["markdown"] != "![Flow]("+want+")" || listed["url"] != want || served != string(tinyPNG) {
		t.Fatalf("%v %v %q", inlined, listed, served)
	}
	e.held("pasted", e.page("One", str(inlined, "markdown")))
	if got := e.fetch(want); got != string(tinyPNG) {
		t.Fatalf("later: %q", got)
	}
}

// A label cannot end its line early or break it.
func TestAFigureLabelStaysInItsLine(t *testing.T) {
	e := illustratedEpic(t)
	e.env.Deps.Figures = &figures{epic: e.id, id: "sketch-2", label: "a\n\nb [c] \\"}
	got := e.must(200, "POST", "/work/"+e.qid+"/dossier-assets", e.admin, map[string]any{"sourceId": "sketch-2", "kind": "IMAGE"})
	if want := `![a  b \[c\] \\](` + spellings[4].of(e.id, e.qid, "sketch-2") + ")"; got["markdown"] != want {
		t.Fatalf("%v, want %s", got["markdown"], want)
	}
}
