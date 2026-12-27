package releases

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// branchesErr is a githost whose branch list answers err for a repository.
type branchesErr struct {
	rows map[string][]githost.Branch
	errs map[string]error
}

func (branchesErr) Repository(context.Context, string) (githost.Repository, error) {
	return githost.Repository{}, githost.ErrNotFound
}

func (branchesErr) Contains(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func (b branchesErr) ListBranches(_ context.Context, _, id string) ([]githost.Branch, error) {
	if err := b.errs[id]; err != nil {
		return nil, err
	}
	return b.rows[id], nil
}

// recorder is a qits-release stand-in that answers by "METHOD path" and keeps
// every request it was sent.
type recorder struct {
	mu     sync.Mutex
	routes map[string]func(http.ResponseWriter, *http.Request)
	seen   []string
	ctype  []string
	// unasked answers a read no route names with no ledger row and no request.
	unasked bool
}

// posts is how many requests were asked for.
func (r *recorder) posts() int {
	n := 0
	for _, s := range r.seen {
		if strings.HasPrefix(s, "POST") {
			n++
		}
	}
	return n
}

func newRecorder(routes map[string]func(http.ResponseWriter, *http.Request)) (*recorder, *Client) {
	rec := &recorder{routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.seen = append(rec.seen, r.Method+" "+r.URL.RequestURI())
		rec.ctype = append(rec.ctype, r.Header.Get("Content-Type"))
		rec.mu.Unlock()
		if h, ok := rec.routes[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		if r.Method == http.MethodGet && rec.unasked {
			_, _ = w.Write([]byte(`{"deliveries":[],"requests":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	return rec, &Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

func say(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

type tokenSource struct{}

func (tokenSource) Token(context.Context) (string, error) { return "t", nil }

func TestNewTrimsTheBase(t *testing.T) {
	c := New("https://release.example.test///", httpx.TokenSource(tokenSource{}), nil)
	if c.BaseURL != "https://release.example.test" || c.HTTP == nil || c.HTTP.Timeout == 0 {
		t.Fatalf("%+v", c)
	}
}

func TestOpenCarryingSkipsEndedRequests(t *testing.T) {
	var states []string
	for _, s := range []string{"FINALIZED", "WITHDRAWN", "DECLINED", "OBSOLETE", "SUPERSEDED"} {
		states = append(states, `{"qualifiedId":"r-`+s+`","state":"`+s+`","sources":[{"name":"b"}]}`)
	}
	states = append(states, `{"qualifiedId":"r-open","state":"PENDING","sources":[{"name":"x"},{"name":"b"}]}`)
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"GET /release/api/repositories/r/1/release-requests": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"requests":[` + strings.Join(states, ",") + `]}`))
		},
	})
	got, err := c.OpenCarrying(context.Background(), "r/1", "b")
	if err != nil || got != "r-open" {
		t.Fatalf("OpenCarrying = %q, %v", got, err)
	}
	// With no state filter: every request is read and the ended ones skipped.
	if len(rec.seen) != 1 || rec.seen[0] != "GET /release/api/repositories/r%2F1/release-requests" {
		t.Fatalf("asked %v", rec.seen)
	}
}

func TestReadsSurfaceRefusalsAndMalformedAnswers(t *testing.T) {
	ctx := context.Background()
	for name, status := range map[string]int{"a 500": 500, "a 403": 403} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/repositories/r/release-requests": say(status, "nope"),
		})
		if _, err := c.OpenCarrying(ctx, "r", "b"); err == nil || !strings.Contains(err.Error(), "release answered") {
			t.Errorf("%s: %v", name, err)
		}
	}
	long := strings.Repeat("x", 400)
	_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"GET /release/api/repositories/r/release-requests": say(500, long),
		"GET /release/api/repositories/j/release-requests": say(200, `{`),
		"GET /release/api/branch-deliveries":               say(200, `[`),
		"GET /release/api/projects/p/release-requests/bad": say(200, `<html>`),
		"GET /release/api/projects/p/release-requests/err": say(503, "down"),
	})
	if _, err := c.OpenCarrying(ctx, "r", "b"); err == nil || !strings.HasSuffix(err.Error(), "…") || len(err.Error()) > 340 {
		t.Errorf("a long refusal is not cut: %v", err)
	}
	if _, err := c.OpenCarrying(ctx, "j", "b"); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("malformed list: %v", err)
	}
	if _, err := c.WrapperRow(ctx, "p", "w", "b"); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("malformed deliveries: %v", err)
	}
	if _, err := c.RequestState(ctx, "p", "bad"); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("malformed request: %v", err)
	}
	if _, err := c.RequestState(ctx, "p", "err"); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("a 503 request read: %v", err)
	}
}

func TestAnUnreachableOrMalformedBaseIsAnError(t *testing.T) {
	ctx := context.Background()
	for _, base := range []string{"http://127.0.0.1:1", "http://bad host"} {
		c := &Client{BaseURL: base, HTTP: http.DefaultClient}
		if _, err := c.OpenCarrying(ctx, "r", "b"); err == nil {
			t.Errorf("%s: OpenCarrying passed", base)
		}
		if _, err := c.RequestState(ctx, "p", "x"); err == nil {
			t.Errorf("%s: RequestState passed", base)
		}
		if _, err := c.WrapperEnded(ctx, "p", "w", "w", "b"); err == nil {
			t.Errorf("%s: WrapperEnded passed", base)
		}
		if _, _, err := c.openOrJoin(ctx, "r", "b"); err == nil {
			t.Errorf("%s: openOrJoin passed", base)
		}
	}
}

func TestADeliveryReadWithoutAProjectDoesNotNameOne(t *testing.T) {
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"GET /release/api/branch-deliveries": say(200, `{"deliveries":[{"repository":"other","step":"LIVE","qualifiedId":"other-rr-1"}]}`),
	})
	row, err := c.WrapperRow(context.Background(), "", "w", "b")
	if err != nil || row != nil {
		t.Fatalf("a row of another repository answered: %+v, %v", row, err)
	}
	if rec.seen[0] != "GET /release/api/branch-deliveries?branch=b&repository=w-w" {
		t.Fatalf("asked %q", rec.seen[0])
	}
}

func TestWrapperEndedOfAWithdrawnRowNeedsItsRequest(t *testing.T) {
	_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"GET /release/api/branch-deliveries":                  say(200, `{"deliveries":[{"repository":"w-w","step":"WITHDRAWN","qualifiedId":"w-rr-1"}]}`),
		"GET /release/api/projects/p/release-requests/w-rr-1": say(502, "bad gateway"),
	})
	if _, err := c.WrapperEnded(context.Background(), "p", "w", "w", "b"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("a request that cannot be read ended the wrapper: %v", err)
	}
}

// Without a ledger row the repository's requests naming the branch decide,
// then the githost's branches.
func TestWrapperEndedWithoutARow(t *testing.T) {
	requests := ""
	_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"GET /release/api/branch-deliveries": say(200, `{"deliveries":[]}`),
		"GET /release/api/repositories/w/release-requests": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("state") != "all" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`{"requests":[` + requests + `]}`))
		},
	})
	req := func(qid, state, detail, source string) string {
		return `{"qualifiedId":"` + qid + `","state":"` + state + `","version":"v1","detail":"` + detail + `","sources":[{"name":"` + source + `"}]}`
	}
	ctx := context.Background()
	gh := branchesErr{rows: map[string][]githost.Branch{"w-w": {{Name: "b"}}}}
	cases := []struct {
		name     string
		requests string
		githost  BranchLister
		want     app.WrapperEnding
	}{
		{"finalized", req("w-rr-1", "FINALIZED", "", "b"), nil, app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "w-rr-1", Version: "v1"}},
		{"withdrawn empty", req("w-rr-2", "WITHDRAWN", "Withdrawn: no changes", "b"), nil, app.WrapperEnding{Ending: "EMPTY", QualifiedID: "w-rr-2"}},
		{"withdrawn by a person falls to the githost", req("w-rr-3", "WITHDRAWN", "by dana", "b"), gh, app.WrapperEnding{}},
		{"a request for another branch is ignored", req("w-rr-4", "FINALIZED", "", "other"), gh, app.WrapperEnding{}},
		{"declined ones are passed over", req("w-rr-5", "DECLINED", "", "b") + "," + req("w-rr-6", "SUPERSEDED", "", "b") + "," + req("w-rr-7", "OBSOLETE", "", "b"), nil, app.WrapperEnding{}},
		{"an open request has not ended", req("w-rr-8", "PENDING", "", "b"), branchesErr{}, app.WrapperEnding{}},
		{"no request, the branch is there", "", gh, app.WrapperEnding{}},
		{"no request, the branch is gone", "", branchesErr{rows: map[string][]githost.Branch{"w-w": {{Name: "main"}}}}, app.WrapperEnding{Ending: "NO_BRANCH"}},
	}
	for _, tc := range cases {
		requests = tc.requests
		c.Githost = tc.githost
		got, err := c.WrapperEnded(ctx, "p", "w", "w", "b")
		if err != nil || got != tc.want {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
	// A githost that fails is an error, not an ending.
	requests, c.Githost = "", branchesErr{errs: map[string]error{"w-w": errors.New("down")}}
	if got, err := c.WrapperEnded(ctx, "p", "w", "w", "b"); err == nil || got.Ending != "" {
		t.Errorf("the githost fails: %+v, %v", got, err)
	}
	// The repository's request list failing is an error, not an ending.
	c.BaseURL += "/nowhere"
	if _, err := c.WrapperEnded(ctx, "p", "w", "w", "b"); err == nil {
		t.Error("an unreadable ledger ended the wrapper")
	}
}

func TestWithdrawnEmpty(t *testing.T) {
	for detail, want := range map[string]bool{
		javaEmptyWrapperWithdrawn:   true,
		"Withdrawn: Empty wrapper":  true,
		"There were NO CHANGES":     true,
		"Withdrawn by dana":         false,
		"":                          false,
		"the fold adds some things": false,
	} {
		if got := withdrawnEmpty(detail); got != want {
			t.Errorf("%q: %v", detail, got)
		}
	}
}

func TestReleaseVerifiedAsksOncePerExistingBranch(t *testing.T) {
	var bodies []string
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"POST /release/api/repositories/sub/release-requests": func(w http.ResponseWriter, r *http.Request) {
			b := make([]byte, 200)
			n, _ := r.Body.Read(b)
			bodies = append(bodies, string(b[:n]))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"request":{"qualifiedId":"sub-rr-1"}}`))
		},
		"POST /release/api/repositories/wrap/release-requests": say(201, `{"request":{"qualifiedId":"wrap-rr-1"}}`),
	})
	rec.unasked = true
	c.Githost = branchesErr{rows: map[string][]githost.Branch{
		"sub":  {{Name: "ticket/qits-1"}},
		"wrap": {{Name: "ticket/qits-1"}, {Name: "ticket/qits-1-fix"}, {Name: "ticket/qits-10"}, {Name: "main"}},
	}}
	got, err := c.ReleaseVerified(context.Background(), app.VerifiedItem{
		Archetype:           "TICKET",
		Repositories:        listed("wrap", "sub"),
		WrapperRepositoryID: "wrap",
		WrapperBranch:       "ticket/qits-1",
		Branches: []app.ItemBranch{
			{RepositoryID: "sub", Branch: "ticket/qits-1"},
			{RepositoryID: "sub", Branch: "ticket/qits-1"}, // twice: asked once
			{RepositoryID: "sub", Branch: "ticket/qits-gone"},
			{RepositoryID: "", Branch: "x"},
			{RepositoryID: "sub", Branch: ""},
		},
		OutOfScope: []string{"ticket/qits-2", "ticket/qits-3"},
	})
	if err != nil || got.NothingToRelease {
		t.Fatalf("%+v %v", got, err)
	}
	for _, want := range []string{"`sub-rr-1` (`ticket/qits-1`)", "`wrap-rr-1` (`ticket/qits-1`)",
		"Branches outside this item's scope were not released: ticket/qits-2, ticket/qits-3."} {
		if !strings.Contains(got.Sentence, want) {
			t.Errorf("sentence %q lacks %q", got.Sentence, want)
		}
	}
	// wrapper and sub: one each. The -fix sibling is only named, ticket/qits-10 is another item's.
	if len(got.Held) != 1 || !strings.Contains(got.Held[0], "No release request carries `ticket/qits-1-fix`") {
		t.Fatalf("held %q", got.Held)
	}
	if rec.posts() != 2 {
		t.Fatalf("asked %d times: %v", rec.posts(), rec.seen)
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"branch":"ticket/qits-1"`) || !strings.Contains(bodies[0], `"priority":"MEDIUM"`) {
		t.Fatalf("body %v", bodies)
	}
	for i, s := range rec.seen {
		if strings.HasPrefix(s, "POST") && rec.ctype[i] != "application/json" {
			t.Errorf("a POST without JSON content type: %q", rec.ctype[i])
		}
	}
}

func TestReleaseVerifiedAnswersWhatQitsReleaseRefuses(t *testing.T) {
	open := `{"requests":[{"qualifiedId":"c-rr-9","state":"PENDING","sources":[{"name":"ticket/qits-1"}]}]}`
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"POST /release/api/repositories/conflict/release-requests": say(409, `{"message":"already open"}`),
		"GET /release/api/repositories/conflict/release-requests":  say(200, open),
		"POST /release/api/repositories/refused/release-requests":  say(400, `{"message":"  nothing to fold "}`),
		"GET /release/api/repositories/refused/release-requests":   say(200, `{"requests":[]}`),
		"POST /release/api/repositories/mute/release-requests":     say(409, `not json`),
		"GET /release/api/repositories/mute/release-requests":      say(200, `{"requests":[]}`),
		"POST /release/api/repositories/broken/release-requests":   say(500, `boom`),
		"POST /release/api/repositories/garbled/release-requests":  say(201, `<html>`),
	})
	rec.unasked = true
	ctx := context.Background()
	item := func(repo string) app.VerifiedItem {
		return app.VerifiedItem{Archetype: "EPIC", Branches: []app.ItemBranch{{RepositoryID: repo, Branch: "ticket/qits-1"}}}
	}
	// 409 and the branch already rides an open request: that request is the answer.
	got, err := c.ReleaseVerified(ctx, item("conflict"))
	if err != nil || got.NothingToRelease || !strings.Contains(got.Sentence, "`c-rr-9` (`ticket/qits-1`)") {
		t.Errorf("conflict: %+v %v", got, err)
	}
	// 400 with a message and no open request: the message, trimmed, is why it is held.
	got, _ = c.ReleaseVerified(ctx, item("refused"))
	if got.NothingToRelease || got.Failed || len(got.Held) != 1 || !strings.HasSuffix(got.Held[0], ": nothing to fold") {
		t.Errorf("refused: %+v", got)
	}
	// No words of qits-release's, a 500, and a request whose answer is no JSON: failures, and the
	// ticket is not finished on them (qits-4666).
	for repo, cause := range map[string]string{"mute": "answered 409", "broken": "release answered 500: boom", "garbled": "answered non-JSON"} {
		got, err = c.ReleaseVerified(ctx, item(repo))
		if err != nil || got.NothingToRelease || !got.Failed || len(got.Held) != 1 || !strings.Contains(got.Cause.Error(), cause) {
			t.Errorf("%s: %+v %v", repo, got, err)
		}
	}
	// Nothing to ask: say so, in the archetype's word.
	got, _ = c.ReleaseVerified(ctx, app.VerifiedItem{Archetype: "EPIC"})
	if !got.NothingToRelease || got.Sentence != "Nothing was left to release for this epic." {
		t.Errorf("empty: %+v", got)
	}
}

// With no githost to check, every named branch is asked for.
func TestReleaseVerifiedWithoutAGithostAsksEveryBranch(t *testing.T) {
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"POST /release/api/repositories/a/release-requests": say(201, `{"request":{"qualifiedId":"a-rr-1"}}`),
	})
	rec.unasked = true
	got, err := c.ReleaseVerified(context.Background(), app.VerifiedItem{
		WrapperRepositoryID: "w", WrapperBranch: "ticket/qits-1",
		Branches: []app.ItemBranch{{RepositoryID: "a", Branch: "b"}},
	})
	if err != nil || got.NothingToRelease || rec.posts() != 1 {
		t.Fatalf("%+v %v %v", got, err, rec.seen)
	}
}

// A githost that cannot list a repository's branches, and still cannot when
// asked again, is not a repository without the branch: nothing is asked for,
// the thread hears why, and the ticket is not finished (qits-4626).
func TestReleaseVerifiedWhenTheGithostCannotListBranches(t *testing.T) {
	quick(t)
	item := app.VerifiedItem{Archetype: "TICKET", Repositories: listed("a", "w"), WrapperRepositoryID: "w", WrapperBranch: "t",
		Branches: []app.ItemBranch{{RepositoryID: "a", Branch: "b"}}}
	for name, errs := range map[string]map[string]error{
		"both":        {"a": errors.New("down"), "w": errors.New("down")},
		"the wrapper": {"w": errors.New("down")},
		"the other":   {"a": errors.New("down")},
	} {
		rec, c := newRecorder(nil)
		rec.unasked = true
		c.Githost = branchesErr{errs: errs, rows: map[string][]githost.Branch{"a": {{Name: "b"}}, "w": {{Name: "t"}}}}
		got, err := c.ReleaseVerified(context.Background(), item)
		if err != nil || got.NothingToRelease || !got.Failed || !strings.Contains(strings.Join(got.Held, ""), "no release was asked for") || rec.posts() != 0 {
			t.Errorf("%s: %+v %v %v", name, got, err, rec.seen)
		}
	}
	// One failure is asked again.
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
		"POST /release/api/repositories/a/release-requests": say(201, `{"request":{"qualifiedId":"a-rr-1"}}`),
	})
	rec.unasked = true
	c.Githost = &onceDown{rows: map[string][]githost.Branch{"a": {{Name: "b"}}}}
	if got, err := c.ReleaseVerified(context.Background(), item); err != nil || got.NothingToRelease || !strings.Contains(got.Sentence, "a-rr-1") {
		t.Errorf("once down: %+v %v", got, err)
	}
}

// onceDown is a githost whose first answer is a failure.
type onceDown struct {
	asked bool
	rows  map[string][]githost.Branch
}

func (*onceDown) Repository(context.Context, string) (githost.Repository, error) {
	return githost.Repository{}, githost.ErrNotFound
}

func (*onceDown) Contains(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func (o *onceDown) ListBranches(_ context.Context, _, id string) ([]githost.Branch, error) {
	if !o.asked {
		o.asked = true
		return nil, errors.New("a gateway's 404")
	}
	return o.rows[id], nil
}

func quick(t *testing.T) {
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })
}

// A wrapper has no branch only when the githost's list lacks it: no 404 ends a
// ticket, a gateway's (qits-4626) nor one that says that the wrapper's name, or
// the project's slug, leads nowhere.
func TestNo404EndsAWrapper(t *testing.T) {
	for name, a := range map[string]struct {
		status int
		body   string
		ending string
		fails  bool
	}{
		"the repository is named missing": {404, `{"error":"no-such-repository"}`, "", true},
		"the branch is not listed":        {200, `{"branches":[{"name":"main"}]}`, "NO_BRANCH", false},
		"the repository is empty":         {200, `{"branches":[]}`, "NO_BRANCH", false},
		"the branch is listed":            {200, `{"branches":[{"name":"b"}]}`, "", false},
		"an empty 404":                    {404, ``, "", true},
		"a gateway's page":                {404, `<html>404 Not Found</html>`, "", true},
		"the project is not known":        {404, `{"error":"no-such-project"}`, "", true},
		"a 503":                           {503, ``, "", true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(say(a.status, a.body)))
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/branch-deliveries":               say(200, `{"deliveries":[]}`),
			"GET /release/api/repositories/w/release-requests": say(200, `{"requests":[]}`),
		})
		c.Githost = &githost.Client{BaseURL: srv.URL, HTTP: srv.Client()}
		got, err := c.WrapperEnded(context.Background(), "p", "w", "w", "b")
		srv.Close()
		if got.Ending != a.ending || (err != nil) != a.fails {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// A release request is unknown only by its code, or, from a qits-release
// that sends none, by its exact sentence (qits-4626).
func TestOnlyA404ThatNamesTheRequestIsUnknown(t *testing.T) {
	ctx := context.Background()
	const sentence = "No release request rq in project p."
	for name, a := range map[string]struct {
		status int
		body   string
		gone   bool
	}{
		"the code":                       {404, `{"code":"NO_SUCH_RELEASE_REQUEST","message":"reworded"}`, true},
		"the sentence and no code":       {404, `{"message":"` + sentence + `"}`, true},
		"another code with the sentence": {404, `{"code":"NO_SUCH_ROUTE","message":"` + sentence + `"}`, false},
		"another request's sentence":     {404, `{"message":"No release request rx in project p."}`, false},
		"an empty 404":                   {404, ``, false},
		"a gateway's page":               {404, `<html>404 Not Found</html>`, false},
		"the code with a 500":            {500, `{"code":"NO_SUCH_RELEASE_REQUEST"}`, false},
	} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/branch-deliveries":              say(200, `{"deliveries":[{"repository":"w-w","step":"WITHDRAWN","qualifiedId":"rq"}]}`),
			"GET /release/api/projects/p/release-requests/rq": say(a.status, a.body),
		})
		if got, err := c.RequestState(ctx, "p", "rq"); got != nil || (err == nil) != a.gone {
			t.Errorf("RequestState, %s: %+v, %v", name, got, err)
		}
		if row, err := c.WrapperRow(ctx, "p", "w", "b"); (err == nil) != a.gone || a.gone && (row == nil || row.Request != nil) {
			t.Errorf("WrapperRow, %s: %+v, %v", name, row, err)
		}
		if got, err := c.WrapperEnded(ctx, "p", "w", "w", "b"); got.Ending != "" || (err == nil) != a.gone {
			t.Errorf("WrapperEnded, %s: %+v, %v", name, got, err)
		}
	}
}

// catalog is a githost with branches by "<slug>/<name>" and rows by id; it
// remembers what it was asked.
type catalog struct {
	branches map[string][]githost.Branch
	rows     map[string]error
	asked    []string
}

func (g *catalog) ListBranches(_ context.Context, slug, name string) ([]githost.Branch, error) {
	g.asked = append(g.asked, slug+"/"+name)
	b, ok := g.branches[slug+"/"+name]
	if !ok {
		return nil, errors.New("githost answered 404: no-such-repository")
	}
	return b, nil
}

func (*catalog) Contains(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func (g *catalog) Repository(_ context.Context, id string) (githost.Repository, error) {
	g.asked = append(g.asked, "row "+id)
	return githost.Repository{ID: id}, g.rows[id]
}

// The branches are read by the project and the name the git host has now: not
// another project's repository of that name, and not the name the ledger had. A
// repository an agent named and the project's list does not hold is gone only
// when the git host says so of its id; a name that leads nowhere holds the ticket
// (qits-4951). A repository that only the ledger names, by a name the project has
// no more, is found by the branch (qits-4922).
func TestTheBranchesAreTheProjectsRepositorys(t *testing.T) {
	quick(t)
	const branch = "ticket/qits-1"
	pushed := []githost.Branch{{Name: branch, Sha: "c1"}}
	item := func(names map[string]string) app.VerifiedItem {
		names["w"] = "one-one"
		return app.VerifiedItem{Archetype: "TICKET", ProjectID: "p1", ProjectSlug: "one", Repositories: names, Again: true,
			WrapperRepositoryID: "w", WrapperBranch: branch}
	}
	ledger := say(200, `{"deliveries":[{"repository":"old-api","step":"PUSHED"}]}`)
	for name, tc := range map[string]struct {
		names         map[string]string
		branches      map[string][]githost.Branch
		rows          map[string]error
		nothing       bool
		failed        bool
		asked, notice string
		reported      bool // an agent of the item reported the branch in r
	}{
		"its branch is there": {names: map[string]string{"r": "api"}, branches: map[string][]githost.Branch{"one/api": pushed, "two/api": {}},
			asked: "one/api", notice: "Ask for its release, or give the branch up (`qits work branch give-up`) if it needs none."},
		"only another project's has the branch": {names: map[string]string{"r": "api"}, branches: map[string][]githost.Branch{"one/api": {}, "two/api": pushed},
			asked: "one/api", nothing: true},
		"it has no name": {names: map[string]string{"r": ""}, branches: map[string][]githost.Branch{"one/r": pushed},
			asked: "one/r", notice: "No release request carries"},
		"its name leads nowhere": {names: map[string]string{"r": "api"}, asked: "one/api", failed: true, notice: "could not be read"},
		"only the ledger names it, and it is gone": {names: map[string]string{"o": "other"}, branches: map[string][]githost.Branch{"one/other": {{Name: "main"}}},
			asked: "one/other", nothing: true},
		"only the ledger names it, and one cannot be read": {names: map[string]string{"o": "other"}, asked: "one/other", failed: true, notice: "could not be read"},
		"deleted":                           {reported: true, rows: map[string]error{"r": githost.ErrNotFound}, asked: "row r", nothing: true},
		"not listed, but there":             {reported: true, asked: "row r", failed: true, notice: "could not be read"},
		"not listed, and nobody can say so": {reported: true, rows: map[string]error{"r": errors.New("down")}, asked: "row r", failed: true, notice: "could not be read"},
	} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/branch-deliveries":                ledger,
			"GET /release/api/projects/p1/release-requests":     say(200, `{"requests":[]}`),
			"GET /release/api/repositories/w/release-requests":  say(200, `{"requests":[]}`),
			"GET /release/api/repositories/r/release-requests":  say(200, `{"requests":[]}`),
			"POST /release/api/repositories/r/release-requests": say(500, ``),
		})
		if tc.branches == nil {
			tc.branches = map[string][]githost.Branch{}
		}
		if tc.names == nil {
			tc.names = map[string]string{}
		}
		tc.branches["one/one-one"] = nil
		gh := &catalog{branches: tc.branches, rows: tc.rows}
		c.Githost = gh
		it := item(tc.names)
		if tc.reported {
			it.Branches = []app.ItemBranch{{RepositoryID: "r", Branch: branch}}
		}
		got, err := c.ReleaseVerified(context.Background(), it)
		if err != nil || got.NothingToRelease != tc.nothing || got.Failed != tc.failed || !strings.Contains(strings.Join(got.Held, ""), tc.notice) ||
			!slices.Contains(gh.asked, tc.asked) || slices.Contains(gh.asked, "two/api") || slices.Contains(gh.asked, "one/old-api") {
			t.Errorf("%s: %+v %v, asked %v", name, got, err, gh.asked)
		}
	}
}

// A ledger row that does not say whose it is, or which request it is about,
// decides nothing: the repository's own requests do (qits-4922).
func TestAnUnclearLedgerRowLeavesItToTheRequests(t *testing.T) {
	for name, rows := range map[string]string{
		"no qualified id":            `{"repository":"api","step":"LIVE","requestId":"rq","qualifiedId":null}`,
		"two repositories, one name": `{"repository":"api","step":"LIVE","qualifiedId":"a-rr-1"},{"repository":"api","step":"PUSHED","qualifiedId":null}`,
	} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/branch-deliveries":               say(200, `{"deliveries":[`+rows+`]}`),
			"GET /release/api/repositories/r/release-requests": say(200, `{"requests":[{"qualifiedId":"api-rr-7","state":"FOLDED","sources":[{"name":"b"}]}]}`),
		})
		c.Githost = branchesErr{rows: map[string][]githost.Branch{"api": {{Name: "b", Sha: "c1"}}}}
		got, err := c.ReleaseVerified(context.Background(), app.VerifiedItem{ProjectID: "p1", ProjectSlug: "one", Repositories: map[string]string{"r": "api"},
			Branches: []app.ItemBranch{{RepositoryID: "r", Branch: "b"}}})
		if err != nil || got.NothingToRelease || got.Failed || !strings.Contains(got.Sentence, "`api-rr-7`") {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

// Every state that has not ended counts as open, also RELEASED, which waits for
// its deploy, and one this service does not know (qits-5025).
func TestOpenCarryingTakesAnUnknownStateForOpen(t *testing.T) {
	for _, state := range []string{"PENDING", "BLOCKED", "READY", "RUNNING", "FAILED", "RELEASED", "SOMETHING_NEW", ""} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/repositories/r/release-requests": say(200, `{"requests":[{"qualifiedId":"r-1","state":"`+state+`","sources":[{"name":"b"}]}]}`),
		})
		if got, err := c.OpenCarrying(context.Background(), "r", "b"); err != nil || got != "r-1" {
			t.Errorf("%q: %q %v", state, got, err)
		}
	}
}
