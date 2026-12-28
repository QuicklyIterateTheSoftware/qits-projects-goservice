package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

type fakeBranches map[string][]githost.Branch

func (f fakeBranches) ListBranches(_ context.Context, _, name string) ([]githost.Branch, error) {
	return f[name], nil
}

func (f fakeBranches) Repository(context.Context, string) (githost.Repository, error) {
	return githost.Repository{}, githost.ErrNotFound
}

func (fakeBranches) Contains(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

// listed are repositories of an item's project, by id, each named as its id.
func listed(ids ...string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		out[id] = id
	}
	return out
}

// ledger fakes qits-release's branch deliveries and project release request
// reads in their real shape (qits-release-service BranchDeliveriesView,
// ProjectReleaseRequest): rows by branch, requests by qualified id.
type ledger struct {
	rows     map[string]string // branch → one BranchDeliveryRow, JSON
	requests map[string]string // qualified id → ReleaseRequestDto, JSON
	asked    []string
}

func (l *ledger) serve(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == "/release/api/branch-deliveries":
		q := r.URL.Query()
		l.asked = append(l.asked, q.Encode())
		if q.Get("repositoryId") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		rows := "[]"
		if row, ok := l.rows[q.Get("branch")]; ok && q.Get("repository") == "proj-proj" && q.Get("project") == "p1" {
			rows = "[" + row + "]"
		}
		_, _ = w.Write([]byte(`{"branch":"` + q.Get("branch") + `","everywhere":null,"deliveries":` + rows + `}`))
		return true
	case strings.HasPrefix(r.URL.Path, "/release/api/projects/p1/release-requests/"):
		id := strings.TrimPrefix(r.URL.Path, "/release/api/projects/p1/release-requests/")
		req, ok := l.requests[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No release request ` + id + ` in project p1.","code":"NO_SUCH_RELEASE_REQUEST"}`))
			return true
		}
		_, _ = w.Write([]byte(`{"request":` + req + `,"checkout":null}`))
		return true
	}
	return false
}

func row(branch, step, qualifiedID, version string) string {
	null := func(s string) string {
		if s == "" {
			return "null"
		}
		return `"` + s + `"`
	}
	return `{"projectId":"p1","repository":"proj-proj","step":"` + step + `","qualifiedId":` + null(qualifiedID) + `,"foldSha":null,"runId":null,"version":` + null(version) +
		`,"changedAt":"2026-12-14T15:17:12Z"}`
}

func TestOpenCarryingAndWrapperEnded(t *testing.T) {
	l := &ledger{
		rows: map[string]string{
			"ticket/qits-live":    row("ticket/qits-live", "LIVE", "wrap-rr-2", "2026.1211.1"),
			"ticket/qits-joined":  row("ticket/qits-joined", "JOINED", "wrap-rr-3", ""),
			"ticket/qits-empty":   row("ticket/qits-empty", "WITHDRAWN", "wrap-rr-4", ""),
			"ticket/qits-person":  row("ticket/qits-person", "WITHDRAWN", "wrap-rr-5", ""),
			"ticket/qits-pushed":  row("ticket/qits-pushed", "PUSHED", "", ""),
			"ticket/qits-release": row("ticket/qits-release", "RELEASED", "wrap-rr-6", "2026.1211.2"),
		},
		requests: map[string]string{
			"wrap-rr-4": `{"id":"rq-empty","qualifiedId":"wrap-rr-4","state":"WITHDRAWN","detail":"Withdrawn: the fold adds nothing to main and the estate pins are fresh","approvalState":"NOT_REQUIRED"}`,
			"wrap-rr-5": `{"id":"rq-person","qualifiedId":"wrap-rr-5","state":"WITHDRAWN","detail":"Withdrawn by dana","approvalState":"NOT_REQUIRED"}`,
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l.serve(w, r) {
			return
		}
		switch r.URL.Path {
		case "/release/api/repositories/r1/release-requests":
			_, _ = w.Write([]byte(`{"requests":[{"id":"1","qualifiedId":"repo-rr-5","state":"FOLDED","sources":[{"name":"ticket/qits-9"}]}]}`))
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
		Githost: fakeBranches{"proj-proj": {{Name: "main", Sha: "a"}}},
	}
	ctx := context.Background()

	qid, err := c.OpenCarrying(ctx, "r1", "ticket/qits-9")
	if err != nil || qid != "repo-rr-5" {
		t.Fatalf("OpenCarrying = %q, %v", qid, err)
	}
	if none, err := c.OpenCarrying(ctx, "r1", "ticket/other"); err != nil || none != "" {
		t.Fatalf("OpenCarrying none = %q, %v", none, err)
	}

	// A LIVE row is FINALIZED, with the row's qualified id and version.
	live, err := c.WrapperEnded(ctx, "p1", "proj", "wrap", "ticket/qits-live")
	if err != nil || live != (app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "wrap-rr-2", Version: "2026.1211.1"}) {
		t.Fatalf("WrapperEnded live = %+v, %v", live, err)
	}
	if got := l.asked[len(l.asked)-1]; got != "branch=ticket%2Fqits-live&project=p1&repository=proj-proj" {
		t.Fatalf("branch deliveries asked %q", got)
	}
	// Withdrawn as the empty wrapper: EMPTY.
	empty, err := c.WrapperEnded(ctx, "p1", "proj", "wrap", "ticket/qits-empty")
	if err != nil || empty != (app.WrapperEnding{Ending: "EMPTY", QualifiedID: "wrap-rr-4"}) {
		t.Fatalf("WrapperEnded empty = %+v, %v", empty, err)
	}
	// Any other row has not ended, whatever the githost says of the branch
	// (it lists only main): NO_BRANCH is for a branch with no row.
	for _, branch := range []string{"ticket/qits-joined", "ticket/qits-person", "ticket/qits-pushed", "ticket/qits-release"} {
		if open, err := c.WrapperEnded(ctx, "p1", "proj", "wrap", branch); err != nil || open.Ending != "" {
			t.Fatalf("WrapperEnded %s = %+v, %v", branch, open, err)
		}
	}
	gone, err := c.WrapperEnded(ctx, "p1", "proj", "wrap", "ticket/qits-gone")
	if err != nil || gone.Ending != "NO_BRANCH" {
		t.Fatalf("WrapperEnded gone = %+v, %v", gone, err)
	}
}

func TestWrapperRow(t *testing.T) {
	l := &ledger{
		rows: map[string]string{
			"ticket/qits-1": row("ticket/qits-1", "JOINED", "wrap-rr-1", ""),
			"ticket/qits-2": row("ticket/qits-2", "LIVE", "wrap-rr-2", "2026.1211.1"),
		},
		requests: map[string]string{
			"wrap-rr-1": `{"id":"rq-1","qualifiedId":"wrap-rr-1","state":"PENDING","detail":"","approvalState":"WAITING"}`,
		},
	}
	failing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if !l.serve(w, r) {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	got, err := c.WrapperRow(ctx, "p1", "proj", "ticket/qits-1")
	if err != nil || got == nil || got.Step != "JOINED" || *got.QualifiedID != "wrap-rr-1" || got.Request == nil ||
		*got.Request != (app.WrapperRequest{QualifiedID: "wrap-rr-1", State: "PENDING", ApprovalState: "WAITING"}) {
		t.Fatalf("WrapperRow joined = %+v, %v", got, err)
	}
	// A request qits-release no longer knows: no request, the row's own ids.
	gone, err := c.WrapperRow(ctx, "p1", "proj", "ticket/qits-2")
	if err != nil || gone == nil || gone.Request != nil || *gone.QualifiedID != "wrap-rr-2" || *gone.Version != "2026.1211.1" {
		t.Fatalf("WrapperRow gone request = %+v, %v", gone, err)
	}
	if none, err := c.WrapperRow(ctx, "p1", "proj", "ticket/qits-3"); err != nil || none != nil {
		t.Fatalf("WrapperRow no row = %+v, %v", none, err)
	}
	failing = true
	if _, err := c.WrapperRow(ctx, "p1", "proj", "ticket/qits-1"); err == nil {
		t.Fatal("a failing qits-release is no error")
	}
	if _, err := c.WrapperEnded(ctx, "p1", "proj", "wrap", "ticket/qits-1"); err == nil {
		t.Fatal("a failing qits-release is no error to WrapperEnded")
	}
}

// RequestState reads a project's request by its qualified id: its state,
// its fold and that fold's requirements; nil for one qits-release does not know.
func TestRequestState(t *testing.T) {
	l := &ledger{requests: map[string]string{
		"wrap-rr-1": `{"id":"rq-1","qualifiedId":"wrap-rr-1","state":"PENDING","mergedSha":"5eed5eed0123",` +
			`"approvalState":"WAITING","approvalRequirements":[{"id":"manual-review","reason":"a person approves",` +
			`"admits":["person","desk"],"excludesAuthors":false,"detail":[],"satisfied":false,"satisfiedBy":null},` +
			`{"id":"agent-review","reason":"","admits":["agent"],"excludesAuthors":true,"detail":[],"satisfied":true,` +
			`"satisfiedBy":{"approver":"a","roles":["agent"],"at":"2026-12-08T09:00:00Z"}}]}`,
		"wrap-rr-2": `{"id":"rq-2","qualifiedId":"wrap-rr-2","state":"QUEUED","mergedSha":null,"approvalRequirements":[],` +
			`"deployHold":true,"deployHoldBy":"ann","deployHoldByAgentId":null,"deployHoldAt":"2026-12-27T09:00:00Z","deployHoldReason":null}`,
	}}
	failing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if !l.serve(w, r) {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	got, err := c.RequestState(ctx, "p1", "wrap-rr-1")
	if err != nil || got == nil || got.QualifiedID != "wrap-rr-1" || got.State != "PENDING" ||
		got.MergedSha != "5eed5eed0123" || !slices.Equal(got.Requirements, []app.RequirementState{{ID: "manual-review"},
		{ID: "agent-review", Satisfied: true}}) {
		t.Fatalf("RequestState = %+v, %v", got, err)
	}
	if got.Requirement("agent-review") == nil || got.Requirement("nope") != nil {
		t.Fatal("Requirement")
	}
	if unfolded, err := c.RequestState(ctx, "p1", "wrap-rr-2"); err != nil || unfolded == nil || unfolded.MergedSha != "" ||
		len(unfolded.Requirements) != 0 {
		t.Fatalf("RequestState unfolded = %+v, %v", unfolded, err)
	}
	if got.Hold != nil {
		t.Fatalf("a request that is not held reads %+v", got.Hold)
	}
	if held, err := c.RequestState(ctx, "p1", "wrap-rr-2"); err != nil || held.Hold == nil || held.Hold.By != "ann" || !held.Hold.At.Equal(nine) {
		t.Fatalf("a held request reads %+v, %v", held, err)
	}
	if gone, err := c.RequestState(ctx, "p1", "wrap-rr-3"); err != nil || gone != nil {
		t.Fatalf("RequestState gone = %+v, %v", gone, err)
	}
	failing = true
	if _, err := c.RequestState(ctx, "p1", "wrap-rr-1"); err == nil {
		t.Fatal("a failing qits-release is no error")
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
		_, _ = w.Write([]byte(`{"deliveries":[],"requests":[]}`))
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
		Repositories:        listed("wrap", "sub"),
		WrapperRepositoryID: "wrap",
		WrapperBranch:       "ticket/qits-1",
		Branches: []app.ItemBranch{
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

// The delivery ledger's rows say where a branch is by the project's slug and the
// repository's name; the ids beside them are not needed (qits-4928).
func TestItemBranches(t *testing.T) {
	const rest = `"branch":"ticket/p-1","step":"PUSHED","qualifiedId":null}`
	by := app.ListedBranch{ProjectSlug: "p", Repository: "app", Branch: "ticket/p-1", Row: app.WrapperRow{Step: "PUSHED"}}
	old := by
	old.ProjectSlug, old.ProjectID = "", "p1"
	for name, c := range map[string]struct {
		row  string
		want *app.ListedBranch
	}{
		"names alone":      {`{"projectSlug":"p","repository":"app",` + rest, &by},
		"ids beside them":  {`{"projectId":"p1","projectSlug":"p","repoId":"r1","repository":"app",` + rest, &by},
		"no slug":          {`{"projectId":"p1","projectSlug":null,"repository":"app",` + rest, &old},
		"no project":       {`{"projectSlug":null,"repository":"app",` + rest, nil},
		"no name":          {`{"projectSlug":"p","repoId":"r1",` + rest, nil},
		"another's branch": {`{"projectSlug":"p","repository":"app","branch":"ticket/p-11","step":"PUSHED"}`, &app.ListedBranch{}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"deliveries":[` + c.row + `]}`))
			}))
			defer srv.Close()
			got, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).ItemBranches(context.Background(), "ticket/p-1")
			switch {
			case (err == nil) != (c.want != nil):
				t.Fatalf("%+v, %v", got, err)
			case err == nil && *c.want == (app.ListedBranch{}) && len(got) != 0,
				err == nil && *c.want != (app.ListedBranch{}) && (len(got) != 1 || got[0] != *c.want):
				t.Fatalf("%+v", got)
			}
		})
	}
}
