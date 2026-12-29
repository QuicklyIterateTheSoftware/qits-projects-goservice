package store_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// Criteria read back in order per item; a blank one, a second at the same
// place and one of a missing item are refused; they go with their item.
func TestCriteria(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("a", 1, 0))
	put(t, q, item("b", 2, 1))
	for _, c := range []store.InsertCriterionParams{
		{EntityID: "b", Position: 0, Text: "b0"},
		{EntityID: "a", Position: 1, Text: "a1"},
		{EntityID: "a", Position: 0, Text: "a0"},
	} {
		if err := q.InsertCriterion(bg, c); err != nil {
			t.Fatal(err)
		}
	}
	list := func(ids ...string) []string {
		t.Helper()
		rows, err := q.ListCriteria(bg, ids)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, r := range rows {
			out = append(out, r.Text)
		}
		return out
	}
	if got := list("b", "a"); !slices.Equal(got, []string{"a0", "a1", "b0"}) {
		t.Fatal(got)
	}
	if err := q.InsertCriterion(bg, store.InsertCriterionParams{EntityID: "a", Position: 2, Text: "  "}); code(err) != checkViolation {
		t.Fatalf("a blank criterion: %v", err)
	}
	if err := q.InsertCriterion(bg, store.InsertCriterionParams{EntityID: "a", Position: 0, Text: "again"}); code(err) != uniqueViolation {
		t.Fatalf("a second criterion at 0: %v", err)
	}
	if err := q.InsertCriterion(bg, store.InsertCriterionParams{EntityID: "missing", Position: 0, Text: "x"}); code(err) != foreignKeyViolation {
		t.Fatalf("a criterion of a missing item: %v", err)
	}
	if err := q.DeleteCriteria(bg, "a"); err != nil {
		t.Fatal(err)
	}
	if got := list("a", "b"); !slices.Equal(got, []string{"b0"}) {
		t.Fatal(got)
	}
	if err := q.DeleteEntity(bg, "b"); err != nil {
		t.Fatal(err)
	}
	if got := list("b"); len(got) != 0 {
		t.Fatalf("criteria outlived their item: %v", got)
	}
}

// Tags are the two known ones, each once per item; they go with their
// item.
func TestTags(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("a", 1, 0))
	put(t, q, item("b", 2, 1))
	for _, tag := range []store.InsertTagParams{
		{EntityID: "a", Tag: "RESERVED_FOR_HUMAN"}, {EntityID: "a", Tag: "CONDITION"}, {EntityID: "b", Tag: "CONDITION"},
	} {
		if err := q.InsertTag(bg, tag); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertTag(bg, store.InsertTagParams{EntityID: "a", Tag: "CONDITION"}); code(err) != uniqueViolation {
		t.Fatalf("a tag twice: %v", err)
	}
	if err := q.InsertTag(bg, store.InsertTagParams{EntityID: "a", Tag: "URGENT"}); code(err) != checkViolation {
		t.Fatalf("an unknown tag: %v", err)
	}
	if err := q.InsertTag(bg, store.InsertTagParams{EntityID: "missing", Tag: "CONDITION"}); code(err) != foreignKeyViolation {
		t.Fatalf("a tag of a missing item: %v", err)
	}
	count := func(ids ...string) map[string]int {
		t.Helper()
		rows, err := q.ListTags(bg, ids)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, r := range rows {
			out[r.EntityID]++
		}
		return out
	}
	if got := count("a"); len(got) != 1 || got["a"] != 2 {
		t.Fatal(got)
	}
	if err := q.DeleteTags(bg, "a"); err != nil {
		t.Fatal(err)
	}
	if got := count("a", "b"); got["a"] != 0 || got["b"] != 1 {
		t.Fatal(got)
	}
	_ = q.DeleteEntity(bg, "b")
	if got := count("b"); len(got) != 0 {
		t.Fatalf("tags outlived their item: %v", got)
	}
}

// A need names the waiting item, the needed one and the status it waits
// for; the lists carry the needed item's current row beside it.
func TestNeeds(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("w1", 1, 0))
	put(t, q, item("w2", 2, 1))
	needed := item("n", 3, 2)
	needed.Status = "IMPLEMENTING"
	put(t, q, needed)
	elsewhere := item("x", 1, 3)
	elsewhere.ProjectID, elsewhere.SlugScope = "q", "q"
	put(t, q, elsewhere)
	for _, n := range []store.InsertNeedParams{
		{EntityID: "w2", NeededEntityID: "n", Status: "VERIFIED", CreatedAt: at(5)},
		{EntityID: "w1", NeededEntityID: "n", Status: "DONE", CreatedAt: at(4)},
		{EntityID: "x", NeededEntityID: "n", Status: "DONE", CreatedAt: at(6)},
		{EntityID: "w1", NeededEntityID: "w2", Status: "DONE", CreatedAt: at(4)},
	} {
		if err := q.InsertNeed(bg, n); err != nil {
			t.Fatal(err)
		}
	}
	refusals := map[string]store.InsertNeedParams{
		"a need twice":             {EntityID: "w1", NeededEntityID: "n", Status: "DONE", CreatedAt: at(7)},
		"an end that is no answer": {EntityID: "w2", NeededEntityID: "w1", Status: "OBSOLETE", CreatedAt: at(7)},
		"a need on a missing item": {EntityID: "w2", NeededEntityID: "missing", Status: "DONE", CreatedAt: at(7)},
		"a need of a missing item": {EntityID: "missing", NeededEntityID: "n", Status: "DONE", CreatedAt: at(7)},
		"a need on itself":         {EntityID: "w2", NeededEntityID: "w2", Status: "DONE", CreatedAt: at(7)},
	}
	want := map[string]string{
		"a need twice": uniqueViolation, "an end that is no answer": checkViolation,
		"a need on a missing item": foreignKeyViolation, "a need of a missing item": foreignKeyViolation,
		"a need on itself": checkViolation,
	}
	for name, n := range refusals {
		if err := q.InsertNeed(bg, n); code(err) != want[name] {
			t.Errorf("%s: %v", name, err)
		}
	}

	of, err := q.ListNeedsOf(bg, []string{"w1"})
	if err != nil || len(of) != 2 {
		t.Fatal(of, err)
	}
	// Same creation time: ordered by the needed id.
	if of[0].NeededEntityID != "n" || of[1].NeededEntityID != "w2" {
		t.Fatalf("%+v", of)
	}
	if n := of[0]; n.Status != "DONE" || n.CurrentStatus != "IMPLEMENTING" || n.Title != "title n" ||
		n.Archetype != "TICKET" || n.Number != 3 || n.ProjectID != "p" || !n.CreatedAt.Equal(at(4)) {
		t.Fatalf("%+v", n)
	}
	project, err := q.ListProjectNeeds(bg, []string{"p"})
	if err != nil {
		t.Fatal(err)
	}
	var waiting []string
	for _, n := range project {
		waiting = append(waiting, n.EntityID+">"+n.NeededEntityID)
	}
	// Only the needs of p's items, though x's need is on an item of p.
	if !slices.Equal(waiting, []string{"w1>n", "w1>w2", "w2>n"}) {
		t.Fatal(waiting)
	}
	needers, err := q.NeedersOf(bg, []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	var who []string
	for _, n := range needers {
		who = append(who, n.EntityID+":"+n.Status)
	}
	if !slices.Equal(who, []string{"w1:DONE", "w2:VERIFIED", "x:DONE"}) {
		t.Fatal(who)
	}

	if err := q.DeleteNeeds(bg, "w1"); err != nil {
		t.Fatal(err)
	}
	if of, _ := q.ListNeedsOf(bg, []string{"w1"}); len(of) != 0 {
		t.Fatal(of)
	}
	// A need goes with either of its items.
	_ = q.DeleteEntity(bg, "x")
	_ = q.DeleteEntity(bg, "n")
	if needers, _ := q.NeedersOf(bg, []string{"n"}); len(needers) != 0 {
		t.Fatalf("needs outlived their items: %+v", needers)
	}
}

// The tree: one parent per child, children in position order, positions
// kept dense by closing the gap a leaving child leaves.
func TestMemberships(t *testing.T) {
	q := store.New(testkit.Database(t))
	for i, id := range []string{"e1", "e2", "f1", "f2", "f3"} {
		put(t, q, item(id, int64(i+1), i))
	}
	if p, err := q.MaxPosition(bg, "e1"); err != nil || p != -1 {
		t.Fatalf("no children: %d %v", p, err)
	}
	child(t, q, "e1", "f2", 1)
	child(t, q, "e1", "f1", 0)
	child(t, q, "e1", "f3", 2)
	if err := q.InsertMembership(bg, store.InsertMembershipParams{
		ID: "f1-again", ParentID: "e2", ChildID: "f1", CreatedAt: at(0), UpdatedAt: at(0),
	}); code(err) != uniqueViolation {
		t.Fatalf("a second parent: %v", err)
	}
	if err := q.InsertMembership(bg, store.InsertMembershipParams{
		ID: "m", ParentID: "missing", ChildID: "e2", CreatedAt: at(0), UpdatedAt: at(0),
	}); code(err) != foreignKeyViolation {
		t.Fatalf("a missing parent: %v", err)
	}
	m, err := q.GetMembership(bg, "f1")
	if err != nil || m.ParentID != "e1" || m.Kind != "STRUCTURAL" || m.Position != 0 {
		t.Fatal(m, err)
	}
	if _, err := q.GetMembership(bg, "e1"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("a root's edge: %v", err)
	}
	kids, err := q.ListChildren(bg, "e1")
	if err != nil || !slices.Equal(childIDs(kids), []string{"f1", "f2", "f3"}) {
		t.Fatal(childIDs(kids), err)
	}
	if p, _ := q.MaxPosition(bg, "e1"); p != 2 {
		t.Fatal(p)
	}

	// f1 moves to e2; e1 closes its gap.
	if err := q.SetMembership(bg, store.SetMembershipParams{ChildID: "f1", ParentID: "e2", Position: 0, UpdatedAt: at(5)}); err != nil {
		t.Fatal(err)
	}
	if err := q.CloseGapAfter(bg, store.CloseGapAfterParams{ParentID: "e1", Position: 0, UpdatedAt: at(5)}); err != nil {
		t.Fatal(err)
	}
	kids, _ = q.ListChildren(bg, "e1")
	if !slices.Equal(childIDs(kids), []string{"f2", "f3"}) || kids[0].Position != 0 || kids[1].Position != 1 ||
		!kids[0].UpdatedAt.Equal(at(5)) {
		t.Fatalf("%+v", kids)
	}
	all, err := q.ListChildrenOfAll(bg, []string{"e1", "e2"})
	if err != nil || !slices.Equal(childIDs(all), []string{"f1", "f2", "f3"}) {
		t.Fatal(childIDs(all), err)
	}
	of, err := q.ListMembershipsOf(bg, []string{"f1", "f3", "e1"})
	if err != nil || len(of) != 2 {
		t.Fatal(of, err)
	}

	if err := q.DeleteMembership(bg, "f2"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetMembership(bg, "f2"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	// An edge goes with its child and with its parent.
	_ = q.DeleteEntity(bg, "f3")
	_ = q.DeleteEntity(bg, "e2")
	if left, _ := q.ListMembershipsOf(bg, []string{"f1", "f3"}); len(left) != 0 {
		t.Fatalf("edges outlived their items: %+v", left)
	}
}

// Comments read back per item in the order they were written; an edit
// changes the body and the update time; they go with their item.
func TestComments(t *testing.T) {
	q := store.New(testkit.Database(t))
	put(t, q, item("a", 1, 0))
	put(t, q, item("b", 2, 0))
	for _, c := range []store.InsertCommentParams{
		{ID: "c3", EntityID: "a", Body: "third", CreatedAt: at(3), UpdatedAt: at(3)},
		{ID: "c1", EntityID: "a", Author: ptr("dev"), AuthorWorkID: ptr("w"), Body: "first", CreatedAt: at(1), UpdatedAt: at(1)},
		{ID: "c2", EntityID: "b", Body: "second", CreatedAt: at(2), UpdatedAt: at(2)},
	} {
		if err := q.InsertComment(bg, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertComment(bg, store.InsertCommentParams{ID: "c4", EntityID: "missing", Body: "x", CreatedAt: at(4), UpdatedAt: at(4)}); code(err) != foreignKeyViolation {
		t.Fatalf("a comment on a missing item: %v", err)
	}
	c, err := q.GetComment(bg, "c1")
	if err != nil || *c.Author != "dev" || *c.AuthorWorkID != "w" || c.Body != "first" || c.EntityID != "a" {
		t.Fatal(c, err)
	}
	list := func(ids ...string) []string {
		t.Helper()
		rows, err := q.ListCommentsOf(bg, ids)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	if got := list("a", "b"); !slices.Equal(got, []string{"c1", "c2", "c3"}) {
		t.Fatal(got)
	}
	if err := q.UpdateCommentBody(bg, store.UpdateCommentBodyParams{ID: "c1", Body: "edited", UpdatedAt: at(9)}); err != nil {
		t.Fatal(err)
	}
	c, _ = q.GetComment(bg, "c1")
	if c.Body != "edited" || !c.UpdatedAt.Equal(at(9)) || !c.CreatedAt.Equal(at(1)) {
		t.Fatalf("%+v", c)
	}
	if err := q.DeleteComment(bg, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetComment(bg, "c1"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	_ = q.DeleteEntity(bg, "a")
	if got := list("a"); len(got) != 0 {
		t.Fatalf("comments outlived their item: %v", got)
	}
}

// The audit lists newest first, by subtree root or by item, and outlive
// the rows they are about.
func TestAudit(t *testing.T) {
	q := store.New(testkit.Database(t))
	for _, a := range []store.InsertAuditParams{
		{ID: "1", EntityType: "EPIC", EntityID: "e", EpicID: "e", Operation: "CREATE", ChangedBy: ptr("dev"), ChangedAt: at(1), Snapshot: ptr("{}")},
		{ID: "2", EntityType: "FEATURE", EntityID: "f", EpicID: "e", Operation: "CREATE", ChangedAt: at(2)},
		{ID: "3", EntityType: "FEATURE", EntityID: "f", EpicID: "e", Operation: "UPDATE", ChangedAt: at(3)},
		{ID: "4", EntityType: "FEATURE", EntityID: "f", EpicID: "e", Operation: "DELETE", ChangedAt: at(3)},
		{ID: "5", EntityType: "TICKET", EntityID: "t", EpicID: "t", Operation: "CREATE", ChangedAt: at(4)},
	} {
		if err := q.InsertAudit(bg, a); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(rows []store.AuditEntry, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(q.ListAuditOfRoot(bg, "e")); !slices.Equal(got, []string{"4", "3", "2", "1"}) {
		t.Fatal(got)
	}
	if got := ids(q.ListAuditOfEntity(bg, store.ListAuditOfEntityParams{EntityType: "FEATURE", EntityID: "f"})); !slices.Equal(got, []string{"4", "3", "2"}) {
		t.Fatal(got)
	}
	if got := ids(q.ListAuditOfEntity(bg, store.ListAuditOfEntityParams{EntityType: "EPIC", EntityID: "f"})); len(got) != 0 {
		t.Fatalf("another type's entries: %v", got)
	}
	rows, _ := q.ListAuditOfRoot(bg, "e")
	if first := rows[3]; *first.ChangedBy != "dev" || *first.Snapshot != "{}" || first.Operation != "CREATE" {
		t.Fatalf("%+v", first)
	}
	for name, a := range map[string]store.InsertAuditParams{
		"an unknown type":      {ID: "6", EntityType: "IDEA", EntityID: "i", EpicID: "i", Operation: "CREATE", ChangedAt: at(5)},
		"an unknown operation": {ID: "7", EntityType: "TICKET", EntityID: "t", EpicID: "t", Operation: "MOVE", ChangedAt: at(5)},
	} {
		if err := q.InsertAudit(bg, a); code(err) != checkViolation {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A transaction's writes are seen only once it commits.
func TestWithTx(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	tx, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	put(t, q.WithTx(tx), item("a", 1, 0))
	if _, err := q.GetEntity(bg, "a"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("seen before the commit: %v", err)
	}
	_ = tx.Rollback(bg)
	if _, err := q.GetEntity(bg, "a"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("seen after the rollback: %v", err)
	}
}
