package ideas

import (
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

func TestOrder(t *testing.T) {
	p := func(n int32) *int32 { return &n }
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []store.Idea{
		{ID: "e", CreatedAt: t0},
		{ID: "d", CreatedAt: t0},
		{ID: "c", Priority: p(1), CreatedAt: t0.Add(time.Hour)},
		{ID: "b", Priority: p(1), CreatedAt: t0},
		{ID: "a", Priority: p(5), CreatedAt: t0.Add(time.Hour)},
	}
	slices.SortStableFunc(rows, order)
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, []string{"a", "b", "c", "d", "e"}) {
		t.Fatal(got)
	}
}

func TestDerive(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, apigen.IdeaStatusPlanned.String()},
		{[]string{"DROPPED"}, apigen.IdeaStatusPlanned.String()},
		{[]string{"DONE", "DROPPED"}, apigen.IdeaStatusDone.String()},
		{[]string{"DONE", "REPORTED"}, apigen.IdeaStatusQueued.String()},
	} {
		if got := Derive(c.in); got != c.want {
			t.Errorf("%v: %s", c.in, got)
		}
	}
}

func TestReadPatchText(t *testing.T) {
	if _, err := readPatch([]byte(`{"enabledBy":1}`)); err == nil || err.Error() == "" {
		t.Fatal("a number is no idea id")
	}
	e, err := readPatch([]byte(`{"enabledBy":"x","description":"d","priority":-2}`))
	if err != nil || *e.enabledBy != "x" || *e.description != "d" || *e.priority != -2 {
		t.Fatal(e, err)
	}
}
