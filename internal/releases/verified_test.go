package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// platform is qits-release as far as a VERIFIED item's branches go: its
// ledger rows and requests by "<repository> <branch>", and what it answers
// to a new request instead of taking it. A request it takes is JOINED.
type platform struct {
	steps    map[string]string
	requests map[string]string // the row's request, or the list's when there is no row
	answers  map[string]func(http.ResponseWriter)
	down     bool   // the ledger answers 502
	project  string // the project's requests, JSON; "" answers 502
	posts    []string
	names    map[string]string // the repositories' names in the ledger, by id
	at       map[string]string // the row's request, when the list has another one
	deleted  map[string]string // deletedCommit on the ledger row, by "<repository> <branch>"
}

func (p *platform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/release/api/")
	switch {
	case path == "branch-deliveries" && p.down:
		w.WriteHeader(http.StatusBadGateway)
	case path == "branch-deliveries":
		rows := []string{}
		for key, step := range p.steps {
			repo, branch, _ := strings.Cut(key, " ")
			if branch != r.URL.Query().Get("branch") || r.URL.Query().Get("project") != "p1" {
				continue
			}
			qid := "null"
			if step != "PUSHED" {
				qid = `"` + repo + `-rr-1"`
			}
			del := "null"
			if sha := p.deleted[key]; sha != "" {
				del = `"` + sha + `"`
			}
			rows = append(rows, `{"repository":"`+p.names[repo]+`","step":"`+step+`","qualifiedId":`+qid+`,"deletedCommit":`+del+`}`)
		}
		_, _ = w.Write([]byte(`{"deliveries":[` + strings.Join(rows, ",") + `]}`))
	case path == "projects/p1/release-requests" && p.project == "":
		w.WriteHeader(http.StatusBadGateway)
	case path == "projects/p1/release-requests":
		_, _ = w.Write([]byte(`{"requests":` + p.project + `}`))
	case strings.HasPrefix(path, "projects/p1/release-requests/"):
		key := strings.TrimSuffix(strings.TrimPrefix(path, "projects/p1/release-requests/"), "-rr-1") + " " + b1
		answer := p.requests[key]
		if at := p.at[key]; at != "" {
			answer = at
		} else if answer == "" { // a request like any other that is on its way
			answer = request("PENDING", "", "c1")
		}
		_, _ = w.Write([]byte(`{"request":` + answer + `}`))
	default:
		repo := strings.TrimSuffix(strings.TrimPrefix(path, "repositories/"), "/release-requests")
		if r.Method == http.MethodGet {
			var out []string
			for key, req := range p.requests {
				if strings.HasPrefix(key, repo+" ") {
					out = append(out, req)
				}
			}
			_, _ = w.Write([]byte(`{"requests":[` + strings.Join(out, ",") + `]}`))
			return
		}
		var body struct {
			Branch string `json:"branch"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		key := repo + " " + body.Branch
		p.posts = append(p.posts, key)
		if say := p.answers[repo]; say != nil {
			say(w)
			return
		}
		p.steps[key] = "JOINED"
		_, _ = w.Write([]byte(`{"request":{"qualifiedId":"` + repo + `-rr-1","state":"PENDING"},"placement":{"outcome":"CREATED"}}`))
	}
}

const b1 = "ticket/qits-1"

// verified is a ticket with the branch b1 at commit c1 in each of repos, the
// last one its wrapper, and the platform that answers about it.
func verified(t *testing.T, repos ...string) (*platform, *Client, app.VerifiedItem) {
	t.Helper()
	p := &platform{project: "[]", steps: map[string]string{}, requests: map[string]string{}, answers: map[string]func(http.ResponseWriter){}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	branches := fakeBranches{}
	item := app.VerifiedItem{Archetype: "TICKET", ProjectID: "p1", ProjectSlug: "p", Repositories: listed(append(repos, "wrap")...),
		WrapperRepositoryID: "wrap", WrapperBranch: b1}
	p.names = item.Repositories
	for _, r := range repos {
		branches[r] = []githost.Branch{{Name: "main", Sha: "m"}, {Name: b1, Sha: "c1"}}
		item.Branches = append(item.Branches, app.ItemBranch{RepositoryID: r, Branch: b1})
	}
	return p, &Client{BaseURL: srv.URL, HTTP: srv.Client(), Githost: branches}, item
}

func request(state, detail, head string) string {
	return fmt.Sprintf(`{"id":"x","qualifiedId":"sub-rr-1","state":%q,"detail":%q,"sources":[{"name":"main","headSha":"m"},{"name":%q,"headSha":%q}]}`,
		state, detail, b1, head)
}

func answers(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
}

// Asking for a release that fails, whatever way, leaves something to
// release; the reason reads the same on every attempt; and asking again asks
// for the branches that are on no request only (qits-4666).
func TestAFailedAskIsAskedAgain(t *testing.T) {
	for name, fail := range map[string]func(http.ResponseWriter){
		"a 500":                     answers(500, `{"message":"The request failed; see the service's log."}`),
		"a 503":                     answers(503, `{"message":"The githost could not be read","code":"GITHOST_UNAVAILABLE"}`),
		"a gateway's 404":           answers(404, `<html>404 Not Found</html>`),
		"a gateway's 409":           answers(409, `<html>409</html>`),
		"a 403":                     answers(403, `{"message":"no"}`),
		"an answer that is no JSON": answers(200, `<html>`),
		"no answer":                 func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
	} {
		p, c, item := verified(t, "sub", "other", "wrap")
		p.answers["other"] = fail
		ask := func() app.Released {
			t.Helper()
			got, err := c.ReleaseVerified(context.Background(), item)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return got
		}
		got := ask()
		if got.NothingToRelease || !got.Failed || len(got.Held) != 1 || !strings.Contains(got.Held[0], b1) ||
			!strings.Contains(got.Sentence, "`sub-rr-1`") || !strings.Contains(got.Sentence, "`wrap-rr-1`") {
			t.Fatalf("%s: %+v", name, got)
		}
		item.Again = true
		if again := ask(); again.NothingToRelease || !again.Failed || !slices.Equal(again.Held, got.Held) || again.Sentence != "" {
			t.Errorf("%s, again: %+v", name, again)
		}
		p.answers["other"] = nil
		if fixed := ask(); fixed.NothingToRelease || fixed.Failed || len(fixed.Held) != 0 || !strings.Contains(fixed.Sentence, "`other-rr-1`") {
			t.Errorf("%s, fixed: %+v", name, fixed)
		}
		if quiet := ask(); quiet.NothingToRelease || quiet.Sentence != "" || len(quiet.Held) != 0 {
			t.Errorf("%s, on its way: %+v", name, quiet)
		}
		if want := []string{"sub " + b1, "other " + b1, "wrap " + b1, "other " + b1, "other " + b1}; !slices.Equal(p.posts, want) {
			t.Errorf("%s: asked for %v, want %v", name, p.posts, want)
		}
	}
}

// What qits-release already knows of a branch decides whether it is asked
// for: never twice for one commit, and never against a withdrawal when only
// the pass asks.
func TestWhereABranchStandsDecides(t *testing.T) {
	const emptyFold = "Withdrawn: the fold adds nothing to main once its source automations ran; nothing to build or release (publish only if changed)"
	for name, tc := range map[string]struct {
		step, request         string
		gone, again, readOnly bool
		asked, held, nothing  bool
	}{
		"never asked for":                       {step: "PUSHED", asked: true},
		"never asked for, no row":               {asked: true},
		"never asked for, the branch gone":      {step: "PUSHED", gone: true, nothing: true},
		"no row, the branch gone":               {gone: true, nothing: true},
		"on an open request":                    {step: "JOINED"},
		"on an open request, no row":            {request: request("PENDING", "", "c1")},
		"on a failed request":                   {step: "FAILED"},
		"tagged, not live":                      {step: "RELEASED"},
		"tagged, not live, the branch gone":     {step: "RELEASED", gone: true},
		"released":                              {step: "LIVE", request: request("FINALIZED", "", "c1"), nothing: true},
		"released, the branch gone":             {step: "LIVE", gone: true, nothing: true},
		"released, no row":                      {request: request("FINALIZED", "", "c1"), nothing: true},
		"an older commit released":              {step: "LIVE", request: request("FINALIZED", "", "c0"), asked: true},
		"an older commit released, the pass":    {step: "LIVE", request: request("FINALIZED", "", "c0"), again: true, asked: true},
		"an older commit released, no row":      {request: request("FINALIZED", "", "c0"), asked: true},
		"nothing to release":                    {step: "WITHDRAWN", request: request("WITHDRAWN", emptyFold, "c1"), nothing: true},
		"withdrawn, then VERIFIED again":        {step: "WITHDRAWN", request: request("WITHDRAWN", "by dana", "c1"), asked: true},
		"withdrawn, the pass":                   {step: "WITHDRAWN", request: request("WITHDRAWN", "by dana", "c1"), again: true, held: true},
		"withdrawn, no row, the pass":           {request: request("WITHDRAWN", "by dana", "c1"), again: true, held: true},
		"withdrawn, the branch gone, the pass":  {step: "WITHDRAWN", request: request("WITHDRAWN", "by dana", "c1"), again: true, gone: true, nothing: true},
		"nobody's to ask for":                   {step: "PUSHED", readOnly: true, held: true},
		"nobody's to ask for, on its way":       {step: "JOINED", readOnly: true},
		"nobody's to ask for, released already": {step: "LIVE", request: request("FINALIZED", "", "c1"), readOnly: true, nothing: true},
	} {
		p, c, item := verified(t, "sub")
		if tc.step != "" {
			p.steps["sub "+b1] = tc.step
		}
		if tc.request != "" {
			p.requests["sub "+b1] = tc.request
		}
		if tc.gone {
			c.Githost = fakeBranches{"sub": {{Name: "main", Sha: "m"}}}
		}
		item.Again, item.ReadOnly = tc.again, tc.readOnly
		if tc.readOnly {
			item.Branches = nil // the ledger alone names it
		}
		got, err := c.ReleaseVerified(context.Background(), item)
		if err != nil || got.NothingToRelease != tc.nothing || (len(p.posts) == 1) != tc.asked || (len(got.Held) == 1) != tc.held || got.Failed {
			t.Errorf("%s: %+v %v, asked for %v", name, got, err, p.posts)
		}
	}
}

// The pass asks anew for the very request that the move allowed it to, and for
// no other one that was withdrawn since.
func TestThePassAsksAnewForTheOneRequestOfTheMove(t *testing.T) {
	for reopens, asked := range map[string]bool{"sub-rr-1": true, "sub-rr-0": false} {
		p, c, item := verified(t, "sub")
		p.steps["sub "+b1], p.requests["sub "+b1] = "WITHDRAWN", request("WITHDRAWN", "Withdrawn by dana", "c1")
		item.Again, item.Reopen = true, map[app.ItemBranch]string{{RepositoryID: "sub", Branch: b1}: reopens}
		got, err := c.ReleaseVerified(context.Background(), item)
		if err != nil || (len(p.posts) == 1) != asked || (len(got.Withdrawn) == 0) != asked {
			t.Errorf("%s: %+v %v, asked for %v", reopens, got, err, p.posts)
		}
	}
}

// The wrapper's branch that is gone after its request was withdrawn proves
// nothing to the pass (the UNPROVEN closing): it is named, not closed.
func TestAWithdrawnWrapperWhoseBranchIsGoneIsNamed(t *testing.T) {
	p, c, item := verified(t)
	p.steps["wrap "+b1], p.requests["wrap "+b1] = "WITHDRAWN", request("WITHDRAWN", "by dana", "c1")
	item.Again = true
	if got, err := c.ReleaseVerified(context.Background(), item); err != nil || got.NothingToRelease || got.Failed || len(got.Held) != 1 ||
		!strings.Contains(got.Held[0], "`wrap-rr-1`") {
		t.Fatalf("%+v %v", got, err)
	}
}

// A refusal of qits-release's own is no failure: it is named with its words.
// It is still asked again, so the ticket goes on once a person has resolved
// it.
func TestARefusalIsNamed(t *testing.T) {
	p, c, item := verified(t, "sub")
	item.Repositories["sub"] = "qits-sub"
	c.Githost = fakeBranches{"qits-sub": {{Name: b1, Sha: "c1"}}}
	p.answers["sub"] = answers(409, `{"message":"Repository qits-sub is archived; it cannot open or accept release requests.","code":"REPOSITORY_ARCHIVED"}`)
	got, err := c.ReleaseVerified(context.Background(), item)
	if err != nil || got.NothingToRelease || got.Failed || len(got.Held) != 1 || !strings.Contains(got.Held[0], "is archived") ||
		!strings.Contains(got.Held[0], "`qits-sub`") {
		t.Fatalf("%+v %v", got, err)
	}
	p.answers["sub"], item.Again = nil, true
	if got, _ := c.ReleaseVerified(context.Background(), item); len(got.Held) != 0 || !strings.Contains(got.Sentence, "`sub-rr-1`") {
		t.Fatalf("resolved: %+v", got)
	}
}

// Where the branches stand is not known: nothing is asked for, and nothing is
// taken as released.
func TestAnUnreadableLedgerHoldsTheItem(t *testing.T) {
	p, c, item := verified(t, "sub", "wrap")
	p.down = true
	got, err := c.ReleaseVerified(context.Background(), item)
	if err != nil || got.NothingToRelease || !got.Failed || len(got.Held) == 0 || len(p.posts) != 0 {
		t.Fatalf("%+v %v %v", got, err, p.posts)
	}
}

// An open request of the project that carries a branch of the item leaves
// something to release, also a branch with a suffix that no agent of the item
// reported (qits-4802).
func TestAnOpenRequestOfTheProjectHoldsTheItem(t *testing.T) {
	on := func(state, branch string) string {
		return fmt.Sprintf(`[{"qualifiedId":"other-rr-1","state":%q,"sources":[{"name":"main"},{"name":%q}]}]`, state, branch)
	}
	for name, tc := range map[string]struct {
		requests     string
		held, failed bool
	}{
		"none":                         {requests: "[]"},
		"the branch":                   {requests: on("FOLDED", b1), held: true},
		"with a suffix":                {requests: on("PENDING", b1+"-pact"), held: true},
		"rejected":                     {requests: on("REJECTED", b1+"-pact"), held: true},
		"released, not live":           {requests: on("RELEASED", b1+"-pact"), held: true},
		"finalized":                    {requests: on("FINALIZED", b1+"-pact")},
		"withdrawn":                    {requests: on("WITHDRAWN", b1+"-pact")},
		"an item whose number is ours": {requests: on("FOLDED", b1+"786")},
		"that item with a suffix":      {requests: on("FOLDED", b1+"786-pact")},
		"another kind of branch":       {requests: on("FOLDED", "maintenance/"+b1)},
		"unread":                       {held: true, failed: true},
	} {
		for _, readOnly := range []bool{false, true} {
			p, c, item := verified(t)
			p.project, item.Again, item.ReadOnly = tc.requests, true, readOnly
			got, err := c.ReleaseVerified(context.Background(), item)
			if err != nil || got.NothingToRelease == tc.held || got.Failed != tc.failed || len(p.posts) != 0 || got.Sentence != "" {
				t.Errorf("%s: %+v %v, asked for %v", name, got, err, p.posts)
			}
		}
	}
	p, c, item := verified(t)
	p.project = on("REJECTED", b1+"-pact")
	if got, _ := c.ReleaseVerified(context.Background(), item); got.Sentence != "Already on a release request: `other-rr-1` (`"+b1+"-pact`)." {
		t.Fatalf("said %q", got.Sentence)
	}
}

// Commits pushed after the release are open work; a branch that stands where
// it was released, or that only took main in, is settled (qits-5068). The
// branches are read from the git host's own answer.
func TestNewCommitsOnAReleasedBranchAreOpenWork(t *testing.T) {
	const c1, c2 = "00000000000000000000000000000000000000c1", "00000000000000000000000000000000000000c2"
	const emptyFold = "Withdrawn: the fold adds nothing to main once its source automations ran; nothing to build or release (publish only if changed)"
	at := func(sha string, ahead int) string {
		return fmt.Sprintf(`{"name":%q,"sha":%q,"canCleanup":false,"parent":"main","ahead":%d,"behind":1}`, b1, sha, ahead)
	}
	for name, tc := range map[string]struct {
		step, request, branch string
		readOnly              bool
		asked, held           bool
	}{
		"new commits":                         {step: "LIVE", request: request("FINALIZED", "", c1), branch: at(c2, 1), asked: true},
		"new commits, no row":                 {request: request("FINALIZED", "", c1), branch: at(c2, 1), asked: true},
		"new commits, nobody's to ask for":    {step: "LIVE", request: request("FINALIZED", "", c1), branch: at(c2, 1), readOnly: true, held: true},
		"no new commits":                      {step: "LIVE", request: request("FINALIZED", "", c1), branch: at(c1, 0)},
		"main merged in only":                 {step: "LIVE", request: request("FINALIZED", "", c1), branch: at(c2, 0)},
		"a merge commit that adds nothing":    {step: "WITHDRAWN", request: request("WITHDRAWN", emptyFold, c2), branch: at(c2, 1)},
		"new commits, a git host without sha": {step: "LIVE", request: request("FINALIZED", "", c1), branch: fmt.Sprintf(`{"name":%q,"canCleanup":false,"parent":"main","ahead":1,"behind":1}`, b1)},
	} {
		// The ticket's wrapper branch is released in the wrapper too.
		for _, repo := range []string{"sub", "wrap"} {
			p, c, item := verified(t, repo)
			if tc.step != "" {
				p.steps[repo+" "+b1] = tc.step
			}
			p.requests[repo+" "+b1] = tc.request
			gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() == "/githost/api/repositories/wrap/branches?project=p" && repo != "wrap" {
					_, _ = w.Write([]byte(`{"branches":[]}`))
					return
				}
				if r.URL.RequestURI() != "/githost/api/repositories/"+repo+"/branches?project=p" {
					answers(404, `{"error":"no-such-repository"}`)(w)
					return
				}
				_, _ = w.Write([]byte(`{"branches":[{"name":"main","sha":"` + c1 + `","canCleanup":false,"parent":null,"ahead":null,"behind":null},` + tc.branch + `]}`))
			}))
			t.Cleanup(gh.Close)
			c.Githost = &githost.Client{BaseURL: gh.URL, HTTP: gh.Client()}
			item.Again, item.ReadOnly = true, tc.readOnly
			got, err := c.ReleaseVerified(context.Background(), item)
			if err != nil || got.Failed || got.NothingToRelease == (tc.asked || tc.held) || (len(p.posts) == 1) != tc.asked || (len(got.Held) == 1) != tc.held {
				t.Errorf("%s in %s: %+v %v, asked for %v", name, repo, got, err, p.posts)
			}
		}
	}
}

// A branch that somebody gave up needs no release while it is gone, whatever
// the ledger says of it; pushed again, it is open work like any other (qits-5025).
func TestAGivenUpBranchIsSettledWhileItIsGone(t *testing.T) {
	given := func(repos ...string) (out []app.ItemBranch) {
		for _, r := range repos {
			out = append(out, app.ItemBranch{RepositoryID: r, Branch: b1})
		}
		return out
	}
	for _, step := range []string{"WITHDRAWN", "JOINED", "PUSHED"} {
		p, c, item := verified(t)
		p.steps["wrap "+b1], p.requests["wrap "+b1] = step, request("WITHDRAWN", "by dana", "c1")
		item.Again, item.GivenUp = true, given("wrap")
		if got, err := c.ReleaseVerified(context.Background(), item); err != nil || !got.NothingToRelease || got.Failed || len(got.Held) != 0 {
			t.Fatalf("%s: %+v %v", step, got, err)
		}
		// There again.
		c.Githost = fakeBranches{"wrap": {{Name: b1, Sha: "c1"}}}
		got, err := c.ReleaseVerified(context.Background(), item)
		if err != nil || got.NothingToRelease {
			t.Fatalf("%s, pushed again: %+v %v", step, got, err)
		}
	}
	// The one in the other repository is still asked for.
	p, c, item := verified(t, "sub", "wrap")
	c.Githost.(fakeBranches)["sub"] = nil
	item.GivenUp = given("sub")
	if got, err := c.ReleaseVerified(context.Background(), item); err != nil || got.NothingToRelease || !slices.Equal(p.posts, []string{"wrap " + b1}) {
		t.Fatalf("%+v %v %v", got, err, p.posts)
	}
	// An open request that names the item's branch holds the ticket all the same.
	p, c, item = verified(t)
	item.GivenUp = given("wrap")
	p.project = fmt.Sprintf(`[{"qualifiedId":"other-rr-1","state":"SOMETHING_NEW","sources":[{"name":%q}]}]`, b1)
	if got, err := c.ReleaseVerified(context.Background(), item); err != nil || got.NothingToRelease {
		t.Fatalf("%+v %v", got, err)
	}
}

// A branch that its request carries no more is not on its way, though its row
// still says so (qits-5549): deleted, it is named, unless its work was released
// or main has it; there again, it is judged anew.
func TestABranchThatItsRequestCarriesNoMore(t *testing.T) {
	const emptyFold = "Withdrawn: the fold adds nothing to main"
	without := func(state string) string {
		return `{"qualifiedId":"sub-rr-1","state":"` + state + `","sources":[{"name":"main","headSha":"m"},{"name":"ticket/qits-2","headSha":"c9"}]}`
	}
	for name, tc := range map[string]struct {
		step, at, older      string
		there                bool
		held, asked, nothing bool
	}{
		"finalized without it":                 {step: "JOINED", at: without("FINALIZED"), held: true},
		"withdrawn, as it was deleted":         {step: "JOINED", at: without("WITHDRAWN"), held: true},
		"open without it":                      {step: "CONFLICTED", at: without("PENDING"), held: true},
		"an older request says nothing of it":  {step: "JOINED", at: without("FINALIZED"), older: request("WITHDRAWN", emptyFold, "c0"), held: true},
		"on its way":                           {step: "JOINED", at: request("PENDING", "", "c1")},
		"there again":                          {step: "JOINED", at: without("FINALIZED"), there: true, asked: true},
		"there again, as it was released":      {step: "JOINED", at: without("FINALIZED"), older: request("FINALIZED", "", "c1"), there: true, nothing: true},
		"released, and deleted before its end": {step: "RELEASED", at: request("RELEASED", "", "c1")},
	} {
		p, c, item := verified(t, "sub")
		p.steps["sub "+b1], p.at = tc.step, map[string]string{"sub " + b1: tc.at}
		if tc.older != "" {
			p.requests["sub "+b1] = tc.older
		}
		if !tc.there {
			c.Githost = fakeBranches{"sub": {{Name: "main", Sha: "m"}}}
		}
		item.Again = true
		got, err := c.ReleaseVerified(context.Background(), item)
		if err != nil || got.Failed || got.NothingToRelease != tc.nothing || (len(got.Held) == 1) != tc.held || (len(p.posts) == 1) != tc.asked {
			t.Errorf("%s: %+v %v, asked for %v", name, got, err, p.posts)
		}
		if tc.held && (len(got.Withdrawn) != 1 || !strings.Contains(strings.Join(got.Held, ""), "`"+b1+"` in repository `sub` was deleted while release request `sub-rr-1`")) {
			t.Errorf("%s: said %q", name, got.Held)
		}
	}
}

type ancestryHost struct {
	fakeBranches
	repos       map[string]githost.Repository
	onMain      map[string]bool
	repoErr     error
	containsErr error
}

func (h ancestryHost) Repository(_ context.Context, id string) (githost.Repository, error) {
	if h.repoErr != nil {
		return githost.Repository{}, h.repoErr
	}
	r, ok := h.repos[id]
	if !ok {
		return githost.Repository{}, githost.ErrNotFound
	}
	return r, nil
}

func (h ancestryHost) Contains(_ context.Context, _, _, commit, in string) (bool, error) {
	if h.containsErr != nil {
		return false, h.containsErr
	}
	return in == "main" && h.onMain[commit], nil
}

// A deleted branch whose deletedCommit reached main through another branch is
// settled even when it was deleted before VERIFIED (so item.Commits is empty).
// When deletedCommit is not on main or unknown, the question is still raised.
// A newer unmerged deletedCommit overrides an older merged item.Commits entry.
// An unreachable git host fails/holds so the pass retries without a false alarm
// or closing (qits-5789).
func TestDeletedBranchMainAncestry(t *testing.T) {
	pause := githost.InsistPause
	githost.InsistPause = time.Millisecond
	t.Cleanup(func() { githost.InsistPause = pause })

	without := func(qid, state string) string {
		return `{"qualifiedId":"` + qid + `","state":"` + state + `","sources":[{"name":"main","headSha":"m"},{"name":"ticket/qits-2","headSha":"c9"}]}`
	}
	subRepo := map[string]githost.Repository{"sub": {ID: "sub"}, "wrap": {ID: "wrap"}}

	for name, tc := range map[string]struct {
		repo          string
		step, at, req string
		deletedCommit string
		itemCommit    string
		onMain        map[string]bool
		repoErr       error
		containsErr   error
		again         bool
		wantNothing   bool
		wantHeld      bool
		wantWithdrawn bool
		wantFailed    bool
		wantSubstr    string
	}{
		"deleted before VERIFIED, single-source withdrawn, on main": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "WITHDRAWN"),
			deletedCommit: "fe7dba6", onMain: map[string]bool{"fe7dba6": true},
			wantNothing: true,
		},
		"deleted before VERIFIED, multi-source finalized, on main": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "FINALIZED"),
			deletedCommit: "fe7dba6", onMain: map[string]bool{"fe7dba6": true},
			wantNothing: true,
		},
		"withdrawn wrapper deleted before VERIFIED, on main": {
			repo: "wrap", step: "WITHDRAWN", req: request("WITHDRAWN", "by dana", "fe7dba6"),
			deletedCommit: "fe7dba6", onMain: map[string]bool{"fe7dba6": true}, again: true,
			wantNothing: true,
		},
		"deletedCommit not on main still raises question": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "WITHDRAWN"),
			deletedCommit: "unmerged1", onMain: map[string]bool{"fe7dba6": true},
			wantHeld: true, wantWithdrawn: true, wantSubstr: "was deleted while release request `sub-rr-1`",
		},
		"unknown commit (neither deletedCommit nor item.Commits) still raises question": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "WITHDRAWN"),
			onMain:   map[string]bool{"fe7dba6": true},
			wantHeld: true, wantWithdrawn: true, wantSubstr: "was deleted while release request `sub-rr-1`",
		},
		"withdrawn wrapper deleted, commit not on main still raises question": {
			repo: "wrap", step: "WITHDRAWN", req: request("WITHDRAWN", "by dana", "unmerged1"),
			deletedCommit: "unmerged1", onMain: map[string]bool{"fe7dba6": true}, again: true,
			wantHeld: true, wantWithdrawn: true, wantSubstr: "Release request `wrap-rr-1`",
		},
		"newer unmerged deletedCommit overrides merged item.Commits": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "FINALIZED"),
			deletedCommit: "c2-unmerged", itemCommit: "c1-merged",
			onMain:   map[string]bool{"c1-merged": true},
			wantHeld: true, wantWithdrawn: true, wantSubstr: "was deleted while release request `sub-rr-1`",
		},
		"fallback to item.Commits when deletedCommit is null": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "FINALIZED"),
			itemCommit: "c1-merged", onMain: map[string]bool{"c1-merged": true},
			wantNothing: true,
		},
		"unreachable git host on Contains holds and fails without false alarm": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "WITHDRAWN"),
			deletedCommit: "fe7dba6", containsErr: errors.New("githost answered 502"),
			wantHeld: true, wantFailed: true, wantSubstr: "The git host could not say whether `" + b1 + "` in repository `sub` reached main",
		},
		"unreachable git host on Repository holds and fails without false alarm": {
			repo: "sub", step: "JOINED", at: without("sub-rr-1", "WITHDRAWN"),
			deletedCommit: "fe7dba6", repoErr: errors.New("githost answered 503"),
			wantHeld: true, wantFailed: true, wantSubstr: "The git host could not say whether `" + b1 + "` in repository `sub` reached main",
		},
		"unreachable git host on withdrawn wrapper holds and fails": {
			repo: "wrap", step: "WITHDRAWN", req: request("WITHDRAWN", "by dana", "fe7dba6"),
			deletedCommit: "fe7dba6", containsErr: errors.New("githost answered 502"), again: true,
			wantHeld: true, wantFailed: true, wantSubstr: "The git host could not say whether `" + b1 + "` in repository `wrap` reached main",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var repos []string
			if tc.repo != "wrap" {
				repos = []string{tc.repo}
			}
			p, c, item := verified(t, repos...)
			key := tc.repo + " " + b1
			p.steps[key] = tc.step
			if tc.at != "" {
				p.at = map[string]string{key: tc.at}
			}
			if tc.req != "" {
				p.requests[key] = tc.req
			}
			if tc.deletedCommit != "" {
				p.deleted = map[string]string{key: tc.deletedCommit}
			}
			if tc.itemCommit != "" {
				item.Commits = map[app.ItemBranch]string{{RepositoryID: tc.repo, Branch: b1}: tc.itemCommit}
			}
			item.Again = tc.again
			c.Githost = ancestryHost{
				fakeBranches: fakeBranches{tc.repo: {{Name: "main", Sha: "m"}}},
				repos:        subRepo,
				onMain:       tc.onMain,
				repoErr:      tc.repoErr,
				containsErr:  tc.containsErr,
			}
			got, err := c.ReleaseVerified(context.Background(), item)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.NothingToRelease != tc.wantNothing || (len(got.Held) == 1) != tc.wantHeld ||
				(len(got.Withdrawn) == 1) != tc.wantWithdrawn || got.Failed != tc.wantFailed {
				t.Fatalf("got %+v (want nothing=%v held=%v withdrawn=%v failed=%v)",
					got, tc.wantNothing, tc.wantHeld, tc.wantWithdrawn, tc.wantFailed)
			}
			if tc.wantSubstr != "" && !strings.Contains(strings.Join(got.Held, "\n"), tc.wantSubstr) {
				t.Fatalf("held = %q, want substring %q", got.Held, tc.wantSubstr)
			}
		})
	}
}
