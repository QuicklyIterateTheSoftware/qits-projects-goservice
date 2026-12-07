package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

var bg = context.Background()

// at is a fixed instant plus n seconds, so orders do not depend on the
// clock.
func at(n int) time.Time {
	return time.Date(2026, 12, 7, 10, 0, n, 0, time.UTC)
}

func ptr[T any](v T) *T { return &v }

// code is the SQLSTATE of a refusal; "" when err is not one.
func code(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
	checkViolation      = "23514"
)

// item is a reported ticket of project p, created at(n), its slug its id,
// scoped to the project.
func item(id string, n int64, created int) store.InsertEntityParams {
	return store.InsertEntityParams{
		ID: id, ProjectID: "p", Archetype: "TICKET", Number: n, Title: "title " + id, Slug: id,
		SlugScope: "p", Status: "REPORTED", CreatedAt: at(created), UpdatedAt: at(created),
	}
}

func put(t *testing.T, q *store.Queries, p store.InsertEntityParams) {
	t.Helper()
	if err := q.InsertEntity(bg, p); err != nil {
		t.Fatal(err)
	}
}

// child hangs child under parent at position.
func child(t *testing.T, q *store.Queries, parent, kid string, position int32) {
	t.Helper()
	if err := q.InsertMembership(bg, store.InsertMembershipParams{
		ID: kid, ParentID: parent, ChildID: kid, Position: position, CreatedAt: at(0), UpdatedAt: at(0),
	}); err != nil {
		t.Fatal(err)
	}
}

func entityIDs(rows []store.Entity) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func childIDs(rows []store.EntityMembership) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.ChildID)
	}
	return out
}
