package ideas_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// setupWithRepository is setup with the githost knowing repo-a of alpha,
// which a TASK names.
func setupWithRepository(t *testing.T) *fixture {
	t.Helper()
	gh := &testkit.Githost{Repos: []githost.Repository{{ID: "repo-a", ProjectSlug: "alpha"}}}
	env := testkit.StartWith(t, func(d *app.Deps) { d.Githost = gh })
	q := store.New(env.Deps.DB)
	for _, p := range [][2]string{{"p-alpha", "alpha"}, {"p-beta", "beta"}} {
		if err := q.InsertProject(context.Background(), store.InsertProjectParams{ID: p[0], Name: p[1], Slug: p[1]}); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{t: t, env: env, admin: env.Idp.Person(t, "qits:admin"),
		desk:   env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:desk"),
		agent:  env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:agent"),
		beta:   env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:desk"),
		reader: env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")}
}

// ideaEvents are the idea events published so far, by name and payload.
func (f *fixture) ideaEvents() []map[string]any {
	var out []map[string]any
	for _, e := range f.env.Bus.Snapshot() {
		raw, _ := json.Marshal(e.Payload)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if m == nil {
			m = map[string]any{}
		}
		m["@name"] = e.Name
		out = append(out, m)
	}
	return out
}

func (f *fixture) status(id string) string {
	f.t.Helper()
	return f.must(200, "GET", "/ideas/"+id, f.agent, nil)["status"].(string)
}

// setWorkStatus puts a work item at status, as a walk through the work
// lifecycle would leave it, and makes the work write that re-derives its
// idea (the lifecycle's gates are the work package's to test).
func (f *fixture) setWorkStatus(id, status string) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set status = $2 where id = $1", id, status); err != nil {
		f.t.Fatal(err)
	}
	f.must(200, "PATCH", "/work/"+id, f.admin, map[string]any{"title": "Walked to " + status})
}

func (f *fixture) ticket(idea any) string {
	f.t.Helper()
	b := map[string]any{"archetype": "TICKET", "title": "Bug", "project": "alpha", "ticketType": "BUG", "impetus": "broke"}
	if idea != nil {
		b["inspiredBy"] = idea
	}
	return f.must(201, "POST", "/work", f.admin, b)["id"].(string)
}

// PLANNED, then QUEUED once work names it, and DONE only when the work is
// DONE: VERIFIED is not enough; the move that finishes it is announced
// once, with the status before (Java IdeaStatusRecomputeTest
// plannedThenQueuedThenDoneAndVerifiedIsNotEnough, droppedWorkIsNotCounted).
func TestTheStatusFollowsTheWork(t *testing.T) {
	f := setup(t)
	idea := f.idea("Walk it")
	if f.status(idea) != "PLANNED" {
		t.Fatal(f.status(idea))
	}
	f.env.Bus.Reset()
	ticket := f.ticket(idea)
	if f.status(idea) != "QUEUED" {
		t.Fatal(f.status(idea))
	}
	if e := f.ideaEvents()[0]; e["@name"] != "IdeaUpdated" || e["statusBefore"] != "PLANNED" || e["status"] != "QUEUED" || e["ideaId"] != idea ||
		e["projectId"] != "alpha" || e["changedBy"] == nil {
		t.Fatalf("%v", e)
	}
	f.setWorkStatus(ticket, "VERIFIED")
	if f.status(idea) != "QUEUED" {
		t.Fatal("VERIFIED is not DONE:", f.status(idea))
	}
	f.env.Bus.Reset()
	f.setWorkStatus(ticket, "DONE")
	if f.status(idea) != "DONE" {
		t.Fatal(f.status(idea))
	}
	var updated []map[string]any
	for _, e := range f.ideaEvents() {
		if e["@name"] == "IdeaUpdated" {
			updated = append(updated, e)
		}
	}
	if len(updated) != 1 || updated[0]["statusBefore"] != "QUEUED" || updated[0]["status"] != "DONE" {
		t.Fatalf("the move that finished it announced it once: %v", updated)
	}

	// A second, open ticket holds it QUEUED; dropped, it no longer does.
	open := f.ticket(idea)
	if f.status(idea) != "QUEUED" {
		t.Fatal(f.status(idea))
	}
	f.must(200, "POST", "/work/"+open+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if f.status(idea) != "DONE" {
		t.Fatal("the dropped ticket no longer holds it open:", f.status(idea))
	}
	// Only dropped work is no work.
	alone := f.idea("Only dropped")
	dropped := f.ticket(alone)
	f.must(200, "POST", "/work/"+dropped+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
	if f.status(alone) != "PLANNED" {
		t.Fatal(f.status(alone))
	}
}

// Moving a work item's idea re-derives the idea it left and the one it
// names now; clearing it re-derives the one it left; an inspiredBy edit is
// allowed at every status (Java IdeaStatusRecomputeTest
// clearingOrMovingInspiredByReDerivesBothIdeas,
// anInspiredByEditIsAllowedAtEveryStatus).
func TestMovingTheIdeaReDerivesBoth(t *testing.T) {
	f := setup(t)
	first, second := f.idea("First"), f.idea("Second")
	ticket := f.ticket(first)
	if f.status(first) != "QUEUED" || f.status(second) != "PLANNED" {
		t.Fatal(f.status(first), f.status(second))
	}
	f.must(200, "PATCH", "/work/"+ticket, f.admin, map[string]any{"inspiredBy": second})
	if f.status(first) != "PLANNED" || f.status(second) != "QUEUED" {
		t.Fatal("the idea it left and the one it names now:", f.status(first), f.status(second))
	}
	if w := f.must(200, "PATCH", "/work/"+ticket, f.admin, map[string]any{"inspiredBy": nil}); w["inspiredByQualifiedId"] != nil {
		t.Fatalf("%v", w)
	}
	if f.status(second) != "PLANNED" {
		t.Fatal(f.status(second))
	}

	late := f.idea("Late")
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Epic", "project": "alpha"})["id"].(string)
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update entity set status = 'IMPLEMENTING' where id = $1", epic); err != nil {
		t.Fatal(err)
	}
	f.must(200, "PATCH", "/work/"+epic, f.admin, map[string]any{"inspiredBy": late})
	if f.status(late) != "QUEUED" {
		t.Fatal(f.status(late))
	}
}

// Every archetype names an idea: a feature under an epic and a task under
// the feature too, and a merge patch's null clears one while the other
// still holds it (Java IdeaServiceTest.everyArchetypeIsInspired, IdeaApiTest
// aFeatureAndATaskNameAnIdeaToo).
func TestAFeatureAndATaskNameAnIdeaToo(t *testing.T) {
	f := setupWithRepository(t)
	idea := f.idea("For features too")
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Epic", "project": "alpha", "inspiredBy": idea})
	if epic["inspiredByQualifiedId"] != f.name(idea) {
		t.Fatalf("%v", epic)
	}
	feature := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "FEATURE", "parent": epic["qualifiedId"], "title": "A part",
		"inspiredBy": idea})
	if feature["inspiredByQualifiedId"] != f.name(idea) {
		t.Fatalf("%v", feature)
	}
	fid := feature["id"].(string)
	if w := f.must(200, "GET", "/work/"+fid, f.agent, nil); w["inspiredByQualifiedId"] != f.name(idea) {
		t.Fatalf("%v", w)
	}
	task := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "TASK", "parent": feature["qualifiedId"], "title": "Do it",
		"repositoryId": "repo-a"})["id"].(string)
	if w := f.must(200, "PATCH", "/work/"+task, f.admin, map[string]any{"inspiredBy": idea}); w["inspiredByQualifiedId"] != f.name(idea) {
		t.Fatalf("%v", w)
	}
	archetypes := func() []string {
		var out []string
		for _, w := range f.must(200, "GET", "/ideas/"+idea, f.agent, nil)["inspired"].([]any) {
			out = append(out, w.(map[string]any)["archetype"].(string))
		}
		slices.Sort(out)
		return out
	}
	if got := archetypes(); fmt.Sprint(got) != "[EPIC FEATURE TASK]" || f.status(idea) != "QUEUED" {
		t.Fatal(got, f.status(idea))
	}
	f.must(200, "PATCH", "/work/"+task, f.admin, map[string]any{"inspiredBy": nil})
	f.must(200, "PATCH", "/work/"+epic["id"].(string), f.admin, map[string]any{"inspiredBy": nil})
	if got := archetypes(); fmt.Sprint(got) != "[FEATURE]" || f.status(idea) != "QUEUED" {
		t.Fatal(got, f.status(idea))
	}
}

// A reshape through the whole-state door keeps the idea, and a drop stated
// there re-derives it (Java IdeaApiTest.aReshapeIntoAFeatureKeepsTheIdea,
// IdeaStatusRecomputeTest.theWholeStateTransitionReDerivesToo).
func TestTheWholeStateDoorKeepsAndReDerivesTheIdea(t *testing.T) {
	f := setup(t)
	idea := f.idea("Survives a reshape")
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Epic", "project": "alpha"})
	ticket := f.ticket(idea)
	out := f.must(200, "POST", "/work/transition", f.admin, map[string]any{ticket: map[string]any{"archetype": "FEATURE",
		"title": "Turns out to be scope", "status": "REPORTED", "membership": map[string]any{"parent": epic["qualifiedId"], "position": nil}}})
	if out[ticket].(map[string]any)["archetype"] != "FEATURE" {
		t.Fatalf("%v", out)
	}
	if w := f.must(200, "GET", "/work/"+ticket, f.agent, nil); w["archetype"] != "FEATURE" || w["inspiredByQualifiedId"] != f.name(idea) {
		t.Fatalf("%v", w)
	}
	d := f.must(200, "GET", "/ideas/"+idea, f.agent, nil)
	if d["status"] != "QUEUED" || len(d["inspired"].([]any)) != 1 || d["inspired"].([]any)[0].(map[string]any)["archetype"] != "FEATURE" {
		t.Fatalf("%v", d)
	}

	other := f.idea("Reshaped")
	inspired := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "Inspired", "project": "alpha",
		"inspiredBy": other})["id"].(string)
	if f.status(other) != "QUEUED" {
		t.Fatal(f.status(other))
	}
	f.must(200, "POST", "/work/transition", f.admin, map[string]any{inspired: map[string]any{"archetype": "EPIC", "title": "Inspired",
		"status": "DROPPED", "outcome": "WONT_DO"}})
	if f.status(other) != "PLANNED" {
		t.Fatal("the idea's only work is no longer counted:", f.status(other))
	}
	if w := f.must(200, "GET", "/work/"+inspired, f.agent, nil); w["inspiredByQualifiedId"] != f.name(other) {
		t.Fatalf("the transition keeps the idea: %v", w)
	}
}

// An archived idea may enable another, and null clears the enabler; an
// edit naming no idea, or a blank one, is a 400 (Java IdeaServiceTest
// anArchivedTargetIsAllowedAndNullClears, theTargetIsOfTheSameProjectAndExists).
func TestAnArchivedEnablerIsAllowed(t *testing.T) {
	f := setup(t)
	enabler := f.idea("Archived enabler")
	f.must(200, "POST", "/ideas/"+enabler+"/archive", f.desk, map[string]any{"reason": "parked"})
	enabled := f.must(201, "POST", "/ideas", f.desk, map[string]any{"projectId": "p-alpha", "title": "Still enabled", "enabledBy": enabler})
	if enabled["enabledByQualifiedId"] != f.name(enabler) {
		t.Fatalf("%v", enabled)
	}
	id := f.id(enabled)
	f.refused(400, "enabledBy names no idea: nope", "PATCH", "/ideas/"+id, f.desk, map[string]any{"enabledBy": "nope"})
	f.refused(400, "enabledBy must not be blank; null clears it", "PATCH", "/ideas/"+id, f.desk, map[string]any{"enabledBy": " "})
	if out := f.must(200, "PATCH", "/ideas/"+id, f.desk, map[string]any{"enabledBy": nil}); out["enabledByQualifiedId"] != nil {
		t.Fatalf("%v", out)
	}
	// A caller without a name is announced as no one.
	f.env.Bus.Reset()
	nameless := f.env.Idp.MintClaims(t, map[string]any{"sub": ""}, "qits:admin")
	f.must(201, "POST", "/ideas", nameless, map[string]any{"project": "alpha", "title": "By no one"})
	if e := f.ideaEvents(); len(e) != 1 || e[0]["@name"] != "IdeaCreated" || e[0]["changedBy"] != nil {
		t.Fatalf("%v", e)
	}
	// Archiving keeps the status; every answer carries the priority, null until ranked.
	raw := f.raw(200, "GET", "/ideas?project=alpha&archived=true", f.agent, nil)
	var list struct{ Ideas []map[string]any }
	_ = json.Unmarshal(raw, &list)
	for _, i := range list.Ideas {
		if p, ok := i["priority"]; !ok || p != nil || i["status"] != "PLANNED" {
			t.Fatalf("%v", i)
		}
	}
}

// A drop ranks the idea and those above it, and announces only what moved
// (Java IdeaServiceTest.aDropRanksTheIdeaAndThoseAboveItAndAnnouncesWhatMoved,
// IdeaPriorityApiTest.aDropRanksTheIdeaTheListingAnswersAsDroppedAndTheMovedOnesAreAnnounced).
func TestADropAnnouncesWhatMoved(t *testing.T) {
	f := setup(t)
	a, b, c, d := f.idea("A"), f.idea("B"), f.idea("C"), f.idea("D")
	f.must(200, "PATCH", "/ideas/"+a, f.admin, map[string]any{"priority": 2})
	listed := func() string {
		return fmt.Sprint(f.ids(f.must(200, "GET", "/ideas?project=alpha", f.agent, nil)["ideas"].([]any)))
	}
	if listed() != fmt.Sprint([]string{a, b, c, d}) {
		t.Fatal(listed())
	}
	ranked := func(items []any) string {
		var out []string
		for _, i := range items {
			m := i.(map[string]any)
			out = append(out, fmt.Sprintf("%s=%v", f.id(m), m["priority"]))
		}
		return fmt.Sprint(out)
	}
	moved := func() []string {
		var out []string
		for _, e := range f.ideaEvents() {
			if e["@name"] == "IdeaUpdated" {
				out = append(out, e["ideaId"].(string))
			}
		}
		return out
	}
	// d directly below a: a keeps 2, d takes 1, b and c are left alone.
	f.env.Bus.Reset()
	items := f.must(200, "PUT", "/ideas/"+d+"/priority", f.desk, map[string]any{"below": a})["items"].([]any)
	if ranked(items) != fmt.Sprint([]string{a + "=2", d + "=1"}) {
		t.Fatal(ranked(items))
	}
	if listed() != fmt.Sprint([]string{a, d, b, c}) {
		t.Fatal(listed())
	}
	if got := moved(); !slices.Equal(got, []string{d}) {
		t.Fatal("a is written its own priority again and is not announced:", got)
	}
	if p := f.must(200, "GET", "/ideas/"+b, f.agent, nil)["priority"]; p != nil {
		t.Fatal(p)
	}
	// c dropped between a and d: c and a are renumbered above d, so both moved.
	f.env.Bus.Reset()
	items = f.must(200, "PUT", "/ideas/"+c+"/priority", f.desk, map[string]any{"above": d})["items"].([]any)
	if ranked(items) != fmt.Sprint([]string{a + "=3", c + "=2"}) {
		t.Fatal(ranked(items))
	}
	if listed() != fmt.Sprint([]string{a, c, d, b}) {
		t.Fatal(listed())
	}
	if got := moved(); !slices.Equal(got, []string{a, c}) {
		t.Fatal(got)
	}
}

// There is no delete; a platform service and a plain agent read; the agent
// is refused every write (Java IdeaApiTest thereIsNoDelete,
// aPlatformServiceReadsAndDoesNotWrite,
// aPlainAgentIsRefusedEveryIdeaWriteAndStillReads). Java's 403 for the
// service's writes is not ported: qits:system is admitted to every route by
// the guard (qits-3092, internal/api).
func TestWhoReadsAndWhoWrites(t *testing.T) {
	f := setup(t)
	id, other := f.idea("Read me"), f.idea("Another")
	if code, _ := f.env.Call(t, "DELETE", api+"/ideas/"+id, f.admin, nil); code != 405 {
		t.Fatal("there is no delete:", code)
	}
	service := f.env.Idp.ServiceClient(t, "dev-qits-maintenance", "qits:system")
	for _, bearer := range []string{service, f.agent} {
		if l := f.must(200, "GET", "/ideas?project=p-alpha", bearer, nil)["ideas"].([]any); len(l) != 2 {
			t.Fatal(l)
		}
		if d := f.must(200, "GET", "/ideas/"+id, bearer, nil); d["title"] != "Read me" || d["archived"] != false {
			t.Fatalf("%v", d)
		}
	}
	{
		bearer := f.agent
		for _, w := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/ideas", map[string]any{"project": "alpha", "title": "Not mine"}},
			{"PATCH", "/ideas/" + id, map[string]any{"title": "Renamed"}},
			{"PUT", "/ideas/" + id + "/priority", map[string]any{"above": other}},
			{"POST", "/ideas/" + id + "/archive", map[string]any{"reason": "no"}},
			{"POST", "/ideas/" + id + "/unarchive", nil},
		} {
			if code, raw := f.env.Call(t, w.method, api+w.path, bearer, w.body); code != 403 {
				t.Fatalf("%s %s: %d %s", w.method, w.path, code, raw)
			}
		}
	}
	// The desk writes but does not read the ideas.
	if code, _ := f.env.Call(t, "GET", api+"/ideas/"+id, f.desk, nil); code != 403 {
		t.Fatal(code)
	}
	if d := f.must(200, "GET", "/ideas/"+id, f.agent, nil); d["title"] != "Read me" {
		t.Fatalf("nothing was written: %v", d)
	}
}

// Recompute skips a nil, a repeated and an unknown id, and writes and
// answers only the ideas whose status moved (Java IdeaStatusRecomputeTest
// theRuleItself).
func TestRecomputeSkipsWhatItCannotName(t *testing.T) {
	f := setup(t)
	moved, same := f.idea("Moved"), f.idea("Same")
	f.ticket(moved)
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update idea set status = 'PLANNED' where id = $1", moved); err != nil {
		t.Fatal(err)
	}
	unknown := "no-such-idea"
	by := "alice"
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := store.New(f.env.Deps.DB)
	changes, err := ideas.Recompute(context.Background(), q, []*string{nil, &moved, &unknown, &moved, &same}, &by, now)
	if err != nil || len(changes) != 1 {
		t.Fatal(changes, err)
	}
	c := changes[0]
	if c.Name != "IdeaUpdated" || c.Idea.ID != moved || c.Idea.Status != "QUEUED" || *c.StatusBefore != "PLANNED" || *c.ChangedBy != "alice" ||
		!c.At.Equal(now) {
		t.Fatalf("%+v", c)
	}
	if row, _ := q.GetIdea(context.Background(), moved); row.Status != "QUEUED" || !row.UpdatedAt.Equal(now) {
		t.Fatalf("%+v", row)
	}
	for statuses, want := range map[string]string{"": "PLANNED", "DROPPED": "PLANNED", "DONE": "DONE", "DONE,DROPPED": "DONE",
		"DONE,VERIFIED": "QUEUED"} {
		var in []string
		if statuses != "" {
			in = strings.Split(statuses, ",")
		}
		if got := ideas.Derive(in); got != want {
			t.Fatalf("%q: %s, want %s", statuses, got, want)
		}
	}
}

// A body larger than any API reads is a 413.
func TestTooLargeABody(t *testing.T) {
	f := setup(t)
	id := f.idea("A")
	big := testkit.PaddedJSON(`{"title":"x"}`, app.MaxBody+1)
	msg := fmt.Sprintf("The request body is larger than %d bytes.", app.MaxBody)
	f.refused(413, msg, "POST", "/ideas", f.admin, big)
	f.refused(413, msg, "PATCH", "/ideas/"+id, f.admin, big)
}

// A storage that refuses a write answers a 500, announces nothing and
// leaves the idea as it was; one that cannot read answers a 500 too.
func TestStorageFailures(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	broken := func(method, path string, body any) {
		t.Helper()
		f.refused(500, "Internal Server Error", method, path, f.admin, body)
	}
	a, b := f.idea("A"), f.idea("B")
	parked := f.idea("Parked")
	f.must(200, "POST", "/ideas/"+parked+"/archive", f.admin, map[string]any{"reason": "later"})
	f.ticket(a)
	exec("update idea set status = 'DONE' where id = '" + b + "'")
	f.env.Bus.Reset()

	// Every idea write is refused.
	exec(`create function refuse_idea_write() returns trigger language plpgsql as $$ begin raise exception 'refused'; end $$`)
	exec(`create trigger refuse_idea_write before update on idea for each row execute function refuse_idea_write()`)
	broken("POST", "/ideas/"+a+"/archive", map[string]any{"reason": "no"})
	broken("POST", "/ideas/"+parked+"/unarchive", nil)
	f.refused(400, "The anchor names no idea: "+parked+"x", "PUT", "/ideas/"+a+"/priority", f.admin, map[string]any{"above": parked + "x"})
	c := f.idea("C")
	broken("PUT", "/ideas/"+c+"/priority", map[string]any{"above": a})
	svc := ideas.Service{D: f.env.Deps}
	if n, err := svc.ReconcileAll(ctx); err == nil || n != 0 {
		t.Fatal("the drifted status is not written:", n, err)
	}
	if got := f.env.Bus.Names(); !slices.Equal(got, []string{"IdeaCreated"}) {
		t.Fatal("only the create was announced:", got)
	}
	if d := f.must(200, "GET", "/ideas/"+parked, f.agent, nil); d["archived"] != true {
		t.Fatalf("%v", d)
	}
	exec("drop trigger refuse_idea_write on idea")

	// The work cannot be read: the detail and the reconcile fail.
	exec("alter table entity rename to entity_gone")
	broken("GET", "/ideas/"+a, nil)
	if _, err := svc.ReconcileAll(ctx); err == nil {
		t.Fatal("no work table")
	}
	exec("alter table entity_gone rename to entity")

	// The numbers cannot be taken: a create fails.
	exec("alter table idea_number_sequence rename to idea_number_sequence_gone")
	broken("POST", "/ideas", map[string]any{"project": "alpha", "title": "D"})
	exec("alter table idea_number_sequence_gone rename to idea_number_sequence")

	// The ideas cannot be read.
	exec("alter table idea rename to idea_gone")
	broken("GET", "/ideas?project=alpha", nil)
	broken("GET", "/ideas/"+a, nil)
	broken("POST", "/ideas", map[string]any{"project": "alpha", "title": "D", "enabledBy": a})
}

// Every idea event names the idea by its qualified id (qits-4970).
func TestTheEventsHaveTheQualifiedID(t *testing.T) {
	f := setup(t)
	f.idea("First")
	second := f.idea("Second")
	f.must(200, "PATCH", "/ideas/"+second, f.admin, map[string]any{"title": "Renamed"})
	f.must(200, "POST", "/ideas/"+second+"/archive", f.desk, map[string]any{"reason": "gone"})
	f.must(200, "POST", "/ideas/"+second+"/unarchive", f.desk, nil)
	f.ticket(second)
	var got []string
	for _, e := range f.ideaEvents() {
		if strings.HasPrefix(e["@name"].(string), "Idea") {
			got = append(got, fmt.Sprintf("%v %v", e["@name"], e["qualifiedId"]))
		}
	}
	want := []string{"IdeaCreated alpha-i-1", "IdeaCreated alpha-i-2", "IdeaUpdated alpha-i-2", "IdeaArchived alpha-i-2",
		"IdeaUnarchived alpha-i-2", "IdeaUpdated alpha-i-2"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}
