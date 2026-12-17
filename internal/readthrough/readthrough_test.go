package readthrough

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

func TestReadThroughMigratesEntityCommentsAndActiveDossierOnly(t *testing.T) {
	env := testkit.Start(t)
	dossierHits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/api/projects/p1":
			_, _ = w.Write([]byte(`{"project":{"id":"p1","name":"Demo","slug":"demo","frontDeskLifecycle":"ON_DEMAND","delivery":{"enabled":false,"startRefined":false,"approves":[]}}}`))
		case "/projects/api/work/demo-1":
			_, _ = w.Write([]byte(`{"entity":{"id":"e1","archetype":"TICKET","projectId":"p1","number":1,"title":"Open bug","slug":"open-bug","slugScope":"p1","status":"IMPLEMENTING","priority":0,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-01T10:00:00Z","tags":["CONDITION"]}}`))
		case "/projects/api/work/e1/comments":
			_, _ = w.Write([]byte(`{"comments":[{"id":"c1","entityId":"e1","author":"dev","body":"hello","createdAt":"2026-12-01T11:00:00Z","updatedAt":"2026-12-01T11:00:00Z"}]}`))
		case "/projects/api/work/e1/dossier":
			dossierHits["e1"]++
			_, _ = w.Write([]byte(`{"pages":[{"id":"dp1","ticketId":"e1","slug":"notes","title":"Notes","position":0,"body":"keep me","version":1,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-01T10:00:00Z"}]}`))
		case "/projects/api/work/demo-2":
			_, _ = w.Write([]byte(`{"entity":{"id":"e2","archetype":"TICKET","projectId":"p1","number":2,"title":"Done bug","slug":"done-bug","slugScope":"p1","status":"VERIFIED","priority":0,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-01T10:00:00Z","tags":[]}}`))
		case "/projects/api/work/e2/comments":
			_, _ = w.Write([]byte(`{"comments":[{"id":"c2","entityId":"e2","author":"dev","body":"verified comment","createdAt":"2026-12-01T11:00:00Z","updatedAt":"2026-12-01T11:00:00Z"}]}`))
		case "/projects/api/work/e2/dossier":
			dossierHits["e2"]++
			_, _ = w.Write([]byte(`{"pages":[{"id":"dp2","ticketId":"e2","slug":"old","title":"Old","position":0,"body":"drop me","version":1,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-01T10:00:00Z"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m := &Migrator{BaseURL: srv.URL, HTTP: srv.Client(), DB: env.Deps.DB, Log: env.Deps.Log}
	ctx := app.WithReadThrough(context.Background(), m)
	q := store.New(env.Deps.DB)

	e1, err := resolve.Entity(ctx, q, "demo-1")
	if err != nil || e1.ID != "e1" || e1.Title != "Open bug" {
		t.Fatalf("resolve demo-1 = %+v, %v", e1, err)
	}
	comments1, err := q.ListCommentsOf(ctx, []string{"e1"})
	if err != nil || len(comments1) != 1 || comments1[0].Body != "hello" {
		t.Fatalf("comments e1 = %+v, %v", comments1, err)
	}
	pages1, err := q.ListDossierPages(ctx, "e1")
	if err != nil || len(pages1) != 1 || pages1[0].Body != "keep me" {
		t.Fatalf("dossier e1 = %+v, %v", pages1, err)
	}

	e2, err := resolve.Entity(ctx, q, "demo-2")
	if err != nil || e2.ID != "e2" {
		t.Fatalf("resolve demo-2 = %+v, %v", e2, err)
	}
	comments2, err := q.ListCommentsOf(ctx, []string{"e2"})
	if err != nil || len(comments2) != 1 {
		t.Fatalf("comments e2 = %+v, %v", comments2, err)
	}
	if dossierHits["e2"] != 0 {
		t.Fatalf("expected VERIFIED item e2 dossier not to be fetched, got %d hits", dossierHits["e2"])
	}
	var nextNum int64
	if err := env.Deps.DB.QueryRow(ctx, "select next_number from entity_number_sequence where project_id = 'p1'").Scan(&nextNum); err != nil || nextNum != 3 {
		t.Fatalf("next_number = %d, %v; want 3", nextNum, err)
	}
}

// An idea read through takes its project's next number (qits-3611).
func TestReadThroughNumbersAnIdea(t *testing.T) {
	env := testkit.Start(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/api/projects/p1":
			_, _ = w.Write([]byte(`{"project":{"id":"p1","name":"Demo","slug":"demo","frontDeskLifecycle":"ON_DEMAND","delivery":{"enabled":false,"startRefined":false,"approves":[]}}}`))
		case "/projects/api/ideas/i1":
			_, _ = w.Write([]byte(`{"id":"i1","projectId":"p1","title":"Faster builds","status":"PLANNED","archived":false,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-01T10:00:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	m := &Migrator{BaseURL: srv.URL, HTTP: srv.Client(), DB: env.Deps.DB, Log: env.Deps.Log}
	ctx := context.Background()
	q := store.New(env.Deps.DB)
	if _, err := q.NextIdeaNumber(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureIdea(ctx, "i1"); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureIdea(ctx, "i1"); err != nil {
		t.Fatal(err)
	}
	if id, found, err := resolve.IdeaID(ctx, q, "demo-i-2"); err != nil || !found || id != "i1" {
		t.Fatalf("demo-i-2 = %q, %v, %v", id, found, err)
	}
}
