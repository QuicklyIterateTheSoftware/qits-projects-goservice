package work_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
)

// Concurrent creates of one title under one scope each get a slug of their own: the slug a racing
// create took is picked again, never answered as a 500 (qits-4711).
func TestConcurrentCreatesOfOneTitleGetDistinctSlugs(t *testing.T) {
	f := setup(t)
	const n = 8
	type answer struct {
		code int
		body string
	}
	answers := make([]answer, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			code, raw := f.env.Call(t, "POST", api+"/work", f.admin, map[string]any{
				"archetype": "TICKET", "title": "Same title", "project": "alpha", "ticketType": "BUG", "impetus": "it broke"})
			answers[i] = answer{code, string(raw)}
		}()
	}
	close(start)
	wg.Wait()
	for i, a := range answers {
		if a.code != 201 {
			t.Errorf("create %d: %d %s", i, a.code, a.body)
		}
	}
	rows, err := f.env.Deps.DB.Query(context.Background(), "select slug from entity where slug_scope = $1 order by slug", f.alpha)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"same-title"}
	for i := 2; i <= n; i++ {
		want = append(want, fmt.Sprintf("same-title-%d", i))
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("slugs: want %v, got %v", want, got)
	}
}
