package ideas_test

import (
	"context"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// At boot every idea's stored status is re-derived: one that moved is
// written and announced, one that matches is left alone (Java
// IdeaStatusReconcile).
func TestReconcileAllAtBoot(t *testing.T) {
	f := setup(t)
	ok := f.must(201, "POST", "/ideas", f.desk, map[string]any{"projectId": "p-alpha", "title": "Right"})
	off := f.must(201, "POST", "/ideas", f.desk, map[string]any{"projectId": "p-alpha", "title": "Wrong"})
	if _, err := f.env.Deps.DB.Exec(context.Background(), "update idea set status = 'DONE' where id = $1", off["id"]); err != nil {
		t.Fatal(err)
	}
	f.env.Bus.Reset()
	svc := ideas.Service{D: f.env.Deps}
	n, err := svc.ReconcileAll(context.Background())
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	q := store.New(f.env.Deps.DB)
	for _, id := range []any{ok["id"], off["id"]} {
		if row, _ := q.GetIdea(context.Background(), id.(string)); row.Status != "PLANNED" {
			t.Fatal(row.Status)
		}
	}
	if got := f.env.Bus.Names(); !slices.Equal(got, []string{"IdeaUpdated"}) {
		t.Fatal(got)
	}
	if n, err := svc.ReconcileAll(context.Background()); n != 0 || err != nil {
		t.Fatal("again", n, err)
	}
	f.env.Deps.DB.Close()
	if _, err := svc.ReconcileAll(context.Background()); err == nil {
		t.Fatal("no database")
	}
}
