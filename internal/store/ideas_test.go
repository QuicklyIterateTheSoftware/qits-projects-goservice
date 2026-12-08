package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func idea(id, project string, created int) store.InsertIdeaParams {
	return store.InsertIdeaParams{ID: id, ProjectID: project, Title: "idea " + id, Status: "PLANNED", CreatedAt: at(created)}
}

func TestIdeas(t *testing.T) {
	q := store.New(testkit.Database(t))
	for _, i := range []store.InsertIdeaParams{idea("b", "p", 1), idea("a", "p", 1), idea("c", "p", 0), idea("x", "o", 0)} {
		if err := q.InsertIdea(bg, i); err != nil {
			t.Fatal(err)
		}
	}
	e := idea("e", "p", 2)
	e.EnabledBy = ptr("c")
	if err := q.InsertIdea(bg, e); err != nil {
		t.Fatal(err)
	}
	self := idea("s", "p", 2)
	self.EnabledBy = ptr("s")
	if err := q.InsertIdea(bg, self); code(err) != checkViolation {
		t.Fatal(err)
	}
	ghost := idea("g", "p", 2)
	ghost.EnabledBy = ptr("nope")
	if err := q.InsertIdea(bg, ghost); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
	if all, err := q.ListIdeaIDs(bg); err != nil || len(all) != 5 || all[0] != "a" || all[4] != "x" {
		t.Fatal(all, err)
	}
	got, err := q.GetIdea(bg, "a")
	if err != nil || got.ProjectID != "p" || got.Status != "PLANNED" || got.Archived || !got.UpdatedAt.Equal(at(1)) {
		t.Fatal(got, err)
	}
	a, _ := q.GetIdeaForUpdate(bg, "a")
	a.Archived, a.ArchiveReason, a.ArchivedAt, a.Status, a.Priority, a.UpdatedAt = true, ptr("why"), ptr(at(3)), "QUEUED", ptr(int32(4)), at(3)
	if err := q.SaveIdea(bg, store.SaveIdeaParams{ID: a.ID, Title: "new", Status: a.Status, Archived: a.Archived,
		ArchiveReason: a.ArchiveReason, ArchivedAt: a.ArchivedAt, Priority: a.Priority, UpdatedAt: a.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetIdea(bg, "a"); got.Title != "new" || *got.Priority != 4 || !got.Archived || *got.ArchiveReason != "why" {
		t.Fatal(got)
	}
	names := func(l []store.Idea) (out []string) {
		for _, i := range l {
			out = append(out, i.ID)
		}
		return out
	}
	open, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectID: "p"})
	all, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectID: "p", IncludeArchived: true})
	queued, _ := q.ListProjectIdeas(bg, store.ListProjectIdeasParams{ProjectID: "p", IncludeArchived: true, Status: ptr("QUEUED")})
	if s := names(open); len(s) != 3 || s[0] != "c" || s[1] != "b" || s[2] != "e" {
		t.Fatal(s)
	}
	if s := names(all); len(s) != 4 || s[1] != "a" {
		t.Fatal(s)
	}
	if s := names(queued); len(s) != 1 || s[0] != "a" {
		t.Fatal(s)
	}
	if l, _ := q.ListIdeasEnabledBy(bg, ptr("c")); len(l) != 1 || l[0].ID != "e" {
		t.Fatal(l)
	}
	if yes, _ := q.IdeaEnablesAny(bg, ptr("c")); !yes {
		t.Fatal("c enables e")
	}
	if yes, _ := q.IdeaEnablesAny(bg, ptr("e")); yes {
		t.Fatal("e enables none")
	}
	put(t, q, item("w1", 1, 0))
	w2 := item("w2", 2, 1)
	w2.InspiredBy, w2.Status = ptr("c"), "DONE"
	put(t, q, w2)
	w3 := item("w3", 3, 0)
	w3.InspiredBy = ptr("c")
	put(t, q, w3)
	if l, _ := q.ListInspiredBy(bg, ptr("c")); len(l) != 2 || l[0].ID != "w3" {
		t.Fatal(l)
	}
	if s, _ := q.StatusesInspiredBy(bg, ptr("c")); len(s) != 2 {
		t.Fatal(s)
	}
	bad := item("w4", 4, 0)
	bad.InspiredBy = ptr("nope")
	if err := q.InsertEntity(bg, bad); code(err) != foreignKeyViolation {
		t.Fatal(err)
	}
}
