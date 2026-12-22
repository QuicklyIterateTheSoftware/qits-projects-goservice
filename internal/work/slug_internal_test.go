package work

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

func uniqueViolation(key, detail string) error {
	return fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: key, Detail: detail})
}

// A write that still runs into a slug key is a 409 naming the slug and its scope (qits-4711).
func TestSlugConflictIsA409NamingTheSlugAndTheScope(t *testing.T) {
	var he *app.HTTPError
	err := slugConflict(uniqueViolation(entitySlugKey, "Key (slug_scope, slug)=(p-alpha, same-title) already exists."))
	if !errors.As(err, &he) || he.Status != http.StatusConflict || he.Message != "the slug same-title is already taken under p-alpha" {
		t.Fatalf("got %v", err)
	}
	err = slugConflict(uniqueViolation(epicPageSlugKey, "Key (epic_id, slug)=(e1, scope) already exists."))
	if !errors.As(err, &he) || he.Status != http.StatusConflict || he.Message != "the slug scope is already taken under e1" {
		t.Fatalf("got %v", err)
	}
	err = slugConflict(uniqueViolation(entitySlugKey, ""))
	if !errors.As(err, &he) || he.Status != http.StatusConflict {
		t.Fatalf("got %v", err)
	}
	for _, other := range []error{nil, errors.New("x"), uniqueViolation("some_other_key", "Key (a, b)=(1, 2) already exists."),
		&pgconn.PgError{Code: "23503", ConstraintName: entitySlugKey}} {
		if got := slugConflict(other); got != other {
			t.Errorf("%v: got %v", other, got)
		}
	}
}

// Only a violation of the slug's own key picks the slug again; the slug that collided is skipped.
func TestInsertWithFreeSlugRetriesOnlyItsKey(t *testing.T) {
	ctx := context.Background()
	q := store.New(nil)
	taken := func(*store.Queries) ([]string, error) { return []string{"base"}, nil }

	var tried []string
	slug, err := insertWithFreeSlug(ctx, q, "base", "scope", entitySlugKey, taken, func(_ *store.Queries, slug string) error {
		tried = append(tried, slug)
		if len(tried) < 3 {
			return uniqueViolation(entitySlugKey, "")
		}
		return nil
	})
	if err != nil || slug != "base-4" || !slices.Equal(tried, []string{"base-2", "base-3", "base-4"}) {
		t.Fatalf("got %q %v, tried %v", slug, err, tried)
	}

	other := uniqueViolation("some_other_key", "")
	tried = nil
	_, err = insertWithFreeSlug(ctx, q, "base", "scope", entitySlugKey, taken, func(_ *store.Queries, slug string) error {
		tried = append(tried, slug)
		return other
	})
	if !errors.Is(err, other) || len(tried) != 1 {
		t.Fatalf("got %v, tried %v", err, tried)
	}

	tried = nil
	_, err = insertWithFreeSlug(ctx, q, "base", "scope", entitySlugKey, taken, func(_ *store.Queries, slug string) error {
		tried = append(tried, slug)
		return uniqueViolation(entitySlugKey, "")
	})
	var he *app.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusConflict || len(tried) != slugAttempts ||
		he.Message != fmt.Sprintf("the slug base-%d is already taken under scope", slugAttempts+1) {
		t.Fatalf("got %v, tried %v", err, tried)
	}
}
