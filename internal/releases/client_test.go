package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

type fakeBranches map[string][]githost.Branch

func (f fakeBranches) ListBranches(_ context.Context, repoID string) ([]githost.Branch, error) {
	return f[repoID], nil
}

func TestOpenCarryingAndWrapperEnded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/api/repositories/r1/release-requests":
			_, _ = w.Write([]byte(`{"requests":[{"id":"1","qualifiedId":"repo-rr-5","state":"FOLDED","sources":[{"name":"ticket/qits-9"}]}]}`))
		case "/release/api/branch-deliveries":
			if r.URL.Query().Get("branch") == "ticket/qits-live" {
				_, _ = w.Write([]byte(`{"deliveries":[{"state":"LIVE","version":"2026.1211.1","releaseRequestQualifiedId":"wrap-rr-2"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"deliveries":[]}`))
		case "/release/api/repositories/wrap/release-requests":
			_, _ = w.Write([]byte(`{"requests":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL,
		HTTP:    srv.Client(),
		Githost: fakeBranches{"wrap": {{Name: "main", Sha: "a"}}},
	}
	ctx := context.Background()

	qid, err := c.OpenCarrying(ctx, "r1", "ticket/qits-9")
	if err != nil || qid != "repo-rr-5" {
		t.Fatalf("OpenCarrying = %q, %v", qid, err)
	}
	if none, err := c.OpenCarrying(ctx, "r1", "ticket/other"); err != nil || none != "" {
		t.Fatalf("OpenCarrying none = %q, %v", none, err)
	}

	live, err := c.WrapperEnded(ctx, "p1", "wrap", "ticket/qits-live")
	if err != nil || live.Ending != "FINALIZED" || live.QualifiedID != "wrap-rr-2" || live.Version != "2026.1211.1" {
		t.Fatalf("WrapperEnded live = %+v, %v", live, err)
	}
	gone, err := c.WrapperEnded(ctx, "p1", "wrap", "ticket/qits-gone")
	if err != nil || gone.Ending != "NO_BRANCH" {
		t.Fatalf("WrapperEnded gone = %+v, %v", gone, err)
	}
}

func TestReleaseVerifiedOrdersWrapperLast(t *testing.T) {
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			order = append(order, r.URL.Path+":"+body["branch"])
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"request":{"qualifiedId":"rr-1","state":"OPEN"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL,
		HTTP:    srv.Client(),
		Githost: fakeBranches{
			"sub":  {{Name: "ticket/qits-1", Sha: "1"}},
			"wrap": {{Name: "ticket/qits-1", Sha: "2"}},
		},
	}
	res, err := c.ReleaseVerified(context.Background(), app.VerifiedItem{
		Archetype:           "TICKET",
		WrapperRepositoryID: "wrap",
		WrapperBranch:       "ticket/qits-1",
		Branches: []workspaces.Branch{
			{RepositoryID: "wrap", Branch: "ticket/qits-1"},
			{RepositoryID: "sub", Branch: "ticket/qits-1"},
		},
	})
	if err != nil || res.NothingToRelease {
		t.Fatalf("ReleaseVerified = %+v, %v", res, err)
	}
	want := []string{
		"/release/api/repositories/sub/release-requests:ticket/qits-1",
		"/release/api/repositories/wrap/release-requests:ticket/qits-1",
	}
	if !slices.Equal(order, want) {
		t.Fatalf("order = %v; want %v", order, want)
	}
}
