package work_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

const (
	tip1 = "00000000000000000000000000000000000000a1"
	tip2 = "00000000000000000000000000000000000000a2"
)

// branches is alpha-1, a ticket with its branch in repo-a.
type branches struct {
	*fixture
	ws      *testkit.Workspaces
	rel     *releases
	gh      *testkit.Githost
	id, q   string
	key     string
	request m
}

func withBranch(t *testing.T) *branches {
	t.Helper()
	f, ws, rel := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	b := &branches{fixture: f, ws: ws, rel: rel, gh: f.env.Deps.Githost.(*testkit.Githost), id: f.idOf(tk), q: str(tk, "qualifiedId")}
	b.key = testkit.BranchKey("alpha", "repo-a", "ticket/"+b.q)
	b.gh.SetBranch(b.key, tip1)
	b.request = m{"repository": "repo-a", "reason": "The other approach was released."}
	return b
}

func (b *branches) path() string { return "/work/" + b.q + "/given-up-branches" }

// giveUp sends the request and answers the status, the row and the refusal's name and message.
func (b *branches) giveUp(bearer string) (code int, row map[string]any, name, message string) {
	b.t.Helper()
	code, got := b.call("POST", b.path(), bearer, b.request)
	row, _ = got["givenUp"].(map[string]any)
	return code, row, str(got, "error"), str(got, "message")
}

// shown are the given-up branches the item shows.
func (b *branches) shown() []any {
	b.t.Helper()
	rows, _ := b.must(200, "GET", "/work/"+b.q, b.admin, nil)["givenUpBranches"].([]any)
	return rows
}

// untouched: the branch stands, nothing is on the item and nothing was said.
func (b *branches) untouched(when string) {
	b.t.Helper()
	if at, rows, said := b.gh.Branch(b.key), b.shown(), b.said(b.q); at != tip1 || len(rows) != 0 || len(said) != 0 {
		b.t.Fatalf("%s: the branch is at %q, the item shows %v, the thread says %q", when, at, rows, said)
	}
}

func (b *branches) on(operation string, do func() error) {
	b.gh.OnBranch = func(op string) error {
		if op == operation {
			return do()
		}
		return nil
	}
}

func TestGiveUpABranch(t *testing.T) {
	b := withBranch(t)
	b.gh.SetBranch(testkit.BranchKey("alpha", "alpha-alpha", "ticket/"+b.q), tip2)
	code, row, _, _ := b.giveUp(b.admin)
	kept := "refs/qits/given-up/ticket/alpha-1/" + tip1
	if code != 200 || str(row, "repository") != "repo-a" || str(row, "branch") != "ticket/alpha-1" || str(row, "commit") != tip1 ||
		str(row, "keptRef") != kept || str(row, "reason") != "The other approach was released." || str(row, "by") != "dev" || str(row, "at") == "" {
		t.Fatalf("%d %v", code, row)
	}
	if len(row) != 7 {
		t.Fatalf("the answer has other members than the seven: %v", row)
	}
	if b.gh.Branch(b.key) != "" || b.gh.Branch(testkit.BranchKey("alpha", "alpha-alpha", "ticket/"+b.q)) != tip2 {
		t.Fatal("not that branch alone is deleted")
	}
	said := b.said(b.q)
	if len(said) != 1 {
		t.Fatalf("said %q", said)
	}
	for _, part := range []string{"`ticket/alpha-1`", "`repo-a`", tip1, "The other approach was released.",
		"git fetch origin " + kept + "\n", "git push origin FETCH_HEAD:refs/heads/ticket/alpha-1\n"} {
		if !strings.Contains(said[0], part) {
			t.Errorf("the comment lacks %q: %s", part, said[0])
		}
	}
	if rows := b.shown(); len(rows) != 1 || !mapsEqual(rows[0].(map[string]any), row) {
		t.Fatalf("the item shows %v", rows)
	}
	// The same request again, also with another reason: the same answer, nothing more is done or said.
	b.request["reason"] = "Again."
	code, again, _, _ := b.giveUp(b.admin)
	if code != 200 || !mapsEqual(again, row) || len(b.said(b.q)) != 1 || len(b.gh.Deletes()) != 1 {
		t.Fatalf("%d %v, deletes %q", code, again, b.gh.Deletes())
	}
	// Pushed again and given up again: the row is the new one's.
	b.gh.SetBranch(b.key, tip2)
	code, row, _, _ = b.giveUp(b.admin)
	if rows := b.shown(); code != 200 || str(row, "commit") != tip2 || str(row, "reason") != "Again." || len(rows) != 1 || len(b.said(b.q)) != 2 {
		t.Fatalf("%d %v %v", code, row, rows)
	}
}

func mapsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A branch with a suffix, an epic's branch, and the items that are over.
func TestGiveUpInEveryStatus(t *testing.T) {
	for _, status := range []string{"REPORTED", "REFINED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE", "DROPPED"} {
		b := withBranch(t)
		b.set(b.id, "status", status)
		b.gh.SetBranch(b.key+"-fix", tip2)
		b.request["branch"] = "ticket/alpha-1-fix"
		if code, row, _, msg := b.giveUp(b.admin); code != 200 || str(row, "branch") != "ticket/alpha-1-fix" || b.gh.Branch(b.key) != tip1 || b.status(b.q) != status {
			t.Fatalf("%s: %d %v %s", status, code, row, msg)
		}
	}
	b := withBranch(t)
	b.q = str(b.epic("alpha", "Big"), "qualifiedId")
	b.gh.SetBranch(testkit.BranchKey("alpha", "repo-a", "epic/"+b.q), tip1)
	if code, row, _, msg := b.giveUp(b.admin); code != 200 || str(row, "branch") != "epic/"+b.q {
		t.Fatal(code, row, msg)
	}
}

func TestWhoGivesUpABranch(t *testing.T) {
	const desk, deskAdmin, agent = "qits:desk", "qits:desk-admin", "qits:agent"
	holder, other := testkit.HolderID("agent fox"), testkit.HolderID("agent hen")
	deskOf := func(project string) func(*branches) string {
		return func(b *branches) string {
			return b.env.Idp.MintClaims(b.t, m{"project": project, "context_kind": "desk-delivery"}, agent, desk, deskAdmin)
		}
	}
	agentOf := func(project, id string, roles ...string) func(*branches) string {
		return func(b *branches) string {
			return b.env.Idp.MintClaims(b.t, m{"project": project, "agent": id}, append(roles, agent)...)
		}
	}
	for name, c := range map[string]struct {
		bearer func(b *branches) string
		want   int
	}{
		"a person with qits:admin":                {func(b *branches) string { return b.admin }, 200},
		"the assignee":                            {agentOf("p-alpha", holder), 200},
		"the assignee without the project claim":  {func(b *branches) string { return b.freeWorker("fox") }, 200},
		"the desk of the project":                 {deskOf("p-alpha"), 200},
		"the platform's desk":                     {func(b *branches) string { return b.platformDesk() }, 200},
		"the platform's desk without a claim":     {func(b *branches) string { return b.claimlessDesk() }, 200},
		"another agent of the project":            {agentOf("p-alpha", other), 403},
		"another agent without the project claim": {func(b *branches) string { return b.freeWorker("hen") }, 403},
		"the assignee's id in another project":    {agentOf("p-beta", holder), 403},
		"another agent with qits:admin-agent":     {agentOf("p-alpha", other, "qits:admin-agent"), 403},
		"the desk of another project":             {deskOf("p-beta"), 403},
		"a desk admin without the desk":           {func(b *branches) string { return b.env.Idp.MintClaims(b.t, m{"project": "p-alpha"}, deskAdmin, agent) }, 403},
		"a refinement room of the item": {func(b *branches) string {
			return b.free("refinement", m{"entity": b.q})
		}, 403},
		"a platform service": {func(b *branches) string { return b.env.Idp.ServiceClient(b.t, "qits-other", "qits:system") }, 403},
		"a stranger":         {func(b *branches) string { return b.env.Idp.Person(b.t, "qits:other") }, 403},
	} {
		t.Run(name, func(t *testing.T) {
			b := withBranch(t)
			b.platformProject()
			b.freeHolders()
			b.give(b.id, "fox")
			code, _, _, msg := b.giveUp(c.bearer(b))
			if code != c.want {
				t.Fatalf("%d %s, want %d", code, msg, c.want)
			}
			if c.want != 200 {
				b.untouched(name)
			} else if len(b.shown()) != 1 {
				t.Fatal("no row")
			}
		})
	}
}

// Nobody holds the item, or a person does: no agent may.
func TestNoAgentGivesUpABranchOfAnItemItDoesNotHold(t *testing.T) {
	b := withBranch(t)
	b.freeHolders()
	for _, holder := range [][3]any{{nil, nil, nil}, {"dana", "USER", testkit.HolderID("dana")}} {
		b.store(b.id, holder[0], holder[1], holder[2])
		for _, bearer := range []string{b.freeWorker("fox"), b.agent("p-alpha", testkit.HolderID("agent fox"))} {
			if code, _, _, msg := b.giveUp(bearer); code != 403 {
				t.Fatal(holder, code, msg)
			}
			b.untouched("an item of others")
		}
	}
}

// The holder changes after the first look: the write looks again.
func TestTheHolderIsCheckedAgainAtTheWrite(t *testing.T) {
	for name, bearer := range map[string]func(*branches) string{
		"with the claim":    func(b *branches) string { return b.agent("p-alpha", testkit.HolderID("agent fox")) },
		"without the claim": func(b *branches) string { return b.freeWorker("fox") },
	} {
		b := withBranch(t)
		b.freeHolders()
		b.give(b.id, "fox")
		b.on("head", func() error { b.give(b.id, "hen"); return nil })
		if code, _, _, msg := b.giveUp(bearer(b)); code != 403 {
			t.Fatal(name, code, msg)
		}
		b.untouched(name)
	}
}

func TestGivingUpABranchIsRefused(t *testing.T) {
	long := strings.Repeat("x", 200)
	for name, c := range map[string]struct {
		body m
		want int
		says string
	}{
		"no reason":              {m{"repository": "repo-a", "reason": " "}, 400, "reason is required"},
		"no repository":          {m{"reason": "r"}, 400, "repository is required"},
		"another item's branch":  {m{"repository": "repo-a", "reason": "r", "branch": "ticket/alpha-11"}, 400, "no branch of alpha-1"},
		"main":                   {m{"repository": "repo-a", "reason": "r", "branch": "main"}, 400, "no branch of alpha-1"},
		"a suffix of nothing":    {m{"repository": "repo-a", "reason": "r", "branch": "ticket/alpha-1-"}, 400, "no branch of alpha-1"},
		"a name too long":        {m{"repository": "repo-a", "reason": "r", "branch": "ticket/alpha-1-" + long}, 400, "too long"},
		"a name with a plus":     {m{"repository": "repo-a", "reason": "r", "branch": "ticket/alpha-1-a+b"}, 400, "other characters"},
		"an unknown repository":  {m{"repository": "repo-z", "reason": "r"}, 404, "no repository named `repo-z`"},
		"another project's":      {m{"repository": "repo-b", "reason": "r"}, 404, "no repository named `repo-b`"},
		"no such branch there":   {m{"repository": "alpha-alpha", "reason": "r"}, 404, "no branch `ticket/alpha-1`"},
		"a branch never existed": {m{"repository": "repo-a", "reason": "r", "branch": "ticket/alpha-1-x"}, 404, "no branch `ticket/alpha-1-x`"},
	} {
		b := withBranch(t)
		b.gh.SetBranch(b.key+"-a+b", tip2)
		b.gh.SetBranch(b.key+"-"+long, tip2)
		b.request = c.body
		if code, _, _, msg := b.giveUp(b.admin); code != c.want || !strings.Contains(msg, c.says) {
			t.Fatalf("%s: %d %s", name, code, msg)
		}
		b.untouched(name)
		if d := b.gh.Deletes(); len(d) != 0 {
			t.Fatalf("%s: deletes %q", name, d)
		}
	}
	b := withBranch(t)
	epic := b.epic("alpha", "Big")
	b.q = str(b.child(str(epic, "qualifiedId"), "Part", nil), "qualifiedId")
	if code, _, _, msg := b.giveUp(b.admin); code != 409 || !strings.Contains(msg, "a feature has none") {
		t.Fatal(code, msg)
	}
	b.q = "alpha-99"
	if code, _, _, msg := b.giveUp(b.admin); code != 404 {
		t.Fatal(code, msg)
	}
}

func TestAnOpenReleaseRequestKeepsItsBranch(t *testing.T) {
	b := withBranch(t)
	b.rel.open = "repo-a-rr-7"
	code, _, name, msg := b.giveUp(b.admin)
	if code != 409 || name != work.BranchInRelease || !strings.Contains(msg, "`repo-a-rr-7`") || !strings.Contains(msg, "withdraw") {
		t.Fatal(code, name, msg)
	}
	b.untouched("on a request")
	if !slices.Contains(b.rel.asked, "repo-a ticket/alpha-1") {
		t.Fatalf("asked %q", b.rel.asked)
	}
	b.rel.open = ""
	b.rel.fails(errors.New("down"))
	if code, _, _, msg := b.giveUp(b.admin); code != 503 || !strings.Contains(msg, "Nothing was changed") {
		t.Fatal(code, msg)
	}
	b.untouched("qits-release down")
}

// The git host fails at each step. The same request again completes what was begun.
func TestAGitHostThatDoesNotAnswer(t *testing.T) {
	down := func() error { return errors.New("connection refused") }
	b := withBranch(t)
	b.gh.Err = errors.New("down")
	if code, _, _, msg := b.giveUp(b.admin); code != 503 || !strings.Contains(msg, "Nothing was changed") {
		t.Fatal(code, msg)
	}
	b.gh.Err = nil
	b.untouched("the repositories")
	b.on("head", down)
	if code, _, _, msg := b.giveUp(b.admin); code != 503 || !strings.Contains(msg, "Nothing was changed") {
		t.Fatal(code, msg)
	}
	b.untouched("the head")
	b.on("delete", down)
	if code, _, _, msg := b.giveUp(b.admin); code != 503 || !strings.Contains(msg, "again") {
		t.Fatal(code, msg)
	}
	b.untouched("the delete") // a row not confirmed does not show
	// The delete reached the git host, its answer was lost.
	b.on("delete", func() error {
		b.gh.OnBranch = nil
		if err := b.gh.GiveUpBranch(context.Background(), "alpha", "repo-a", "ticket/alpha-1", tip1); err != nil {
			t.Error(err)
		}
		return errors.New("reset")
	})
	if code, _, _, msg := b.giveUp(b.admin); code != 503 {
		t.Fatal(code, msg)
	}
	if b.gh.Branch(b.key) != "" || len(b.shown()) != 0 {
		t.Fatal("not the state meant")
	}
	b.on("contains", down)
	if code, _, _, msg := b.giveUp(b.admin); code != 503 || !strings.Contains(msg, tip1) || !strings.Contains(msg, "again") {
		t.Fatal(code, msg)
	}
	b.gh.OnBranch = nil
	b.rel.open = "other-rr-1" // the branch is gone, so no request matters any more
	code, row, _, msg := b.giveUp(b.admin)
	if code != 200 || str(row, "commit") != tip1 || len(b.shown()) != 1 || len(b.said(b.q)) != 1 {
		t.Fatal(code, row, msg, b.said(b.q))
	}
}

// A git host from before qits-5025 deletes the branch, answers 204 and keeps nothing.
func TestACommitThatIsNotKeptIsSaid(t *testing.T) {
	b := withBranch(t)
	b.gh.KeepsNothing = true
	code, _, name, msg := b.giveUp(b.admin)
	if code != 502 || name != work.BranchNotKept || !strings.Contains(msg, tip1) || !strings.Contains(msg, "git push origin "+tip1+":refs/heads/ticket/alpha-1") {
		t.Fatal(code, name, msg)
	}
	if rows, said := b.shown(), b.said(b.q); len(rows) != 0 || len(said) != 1 || said[0] != msg {
		t.Fatalf("%v %q", rows, said)
	}
	// Nothing is left of the call: the branch is not there.
	if code, _, _, msg := b.giveUp(b.admin); code != 404 {
		t.Fatal(code, msg)
	}
}

func TestARefusalOfTheGitHostChangesNothing(t *testing.T) {
	b := withBranch(t)
	b.on("delete", func() error { b.gh.SetBranch(b.key, tip2); return nil })
	code, _, name, msg := b.giveUp(b.admin)
	if code != 409 || name != work.BranchMoved || !strings.Contains(msg, tip1) {
		t.Fatal(code, name, msg)
	}
	b.gh.SetBranch(b.key, tip1)
	b.untouched("moved")
	for code, want := range map[string]int{"protected-branch": 409, "kept-ref-taken": 409, "bad-request": 503} {
		status := 409
		if want == 503 {
			status = 400
		}
		b.on("delete", func() error { return &githost.StatusError{Status: status, Code: code, Message: code + " why"} })
		if got, _, _, msg := b.giveUp(b.admin); got != want || want == 409 && !strings.Contains(msg, code) {
			t.Fatal(code, got, msg)
		}
		b.untouched(code)
		var rows int
		if err := b.env.Deps.DB.QueryRow(t.Context(), "select count(*) from given_up_branch").Scan(&rows); err != nil || rows != 0 {
			t.Fatal(code, rows, err)
		}
	}
}

// Two calls at once end in one row and one comment, and both answer it.
func TestTwoCallsAtOnce(t *testing.T) {
	b := withBranch(t)
	var both sync.WaitGroup
	both.Add(2)
	var mu sync.Mutex
	met := 0
	b.on("delete", func() error { // both have read the branch before either deletes it
		mu.Lock()
		met++
		first := met <= 2
		mu.Unlock()
		if first {
			both.Done()
			both.Wait()
		}
		return nil
	})
	rows := make([]map[string]any, 2)
	var calls sync.WaitGroup
	for i := range rows {
		calls.Go(func() {
			code, row, _, msg := b.giveUp(b.admin)
			if code != 200 {
				t.Error(code, msg)
			}
			rows[i] = row
		})
	}
	calls.Wait()
	if !mapsEqual(rows[0], rows[1]) || len(b.shown()) != 1 || len(b.said(b.q)) != 1 {
		t.Fatalf("%v, thread %q", rows, b.said(b.q))
	}
}

// The release side: the row reaches it, the ticket goes to DONE, and a branch
// that is pushed again loses its row, with a line on the thread.
func TestAGivenUpBranchAndTheWayToDone(t *testing.T) {
	b := withBranch(t)
	svc := work.Service{D: b.env.Deps}
	b.set(b.id, "status", "VERIFIED")
	b.rel.released = app.Released{Held: []string{"Something is held."}}
	if code, _, _, msg := b.giveUp(b.admin); code != 200 {
		t.Fatal(code, msg)
	}
	want := []app.ItemBranch{{RepositoryID: "repo-a", Branch: "ticket/alpha-1"}}
	svc.ReconcileVerified(t.Context())
	if last := b.rel.verified[len(b.rel.verified)-1]; !slices.Equal(last.GivenUp, want) || len(b.shown()) != 1 {
		t.Fatalf("%+v", last)
	}
	said := len(b.said(b.q))

	// The git host does not say: nothing changes.
	b.gh.SetBranch(b.key, tip2)
	b.on("head", func() error { return errors.New("down") })
	svc.ReconcileVerified(t.Context())
	if len(b.shown()) != 1 || len(b.said(b.q)) != said {
		t.Fatal("an unread branch was taken for one that is there")
	}
	b.gh.OnBranch = nil
	svc.ReconcileVerified(t.Context())
	thread := b.said(b.q)
	if len(b.shown()) != 0 || len(thread) != said+1 || !strings.Contains(thread[said], tip2) || !strings.Contains(thread[said], "open work") {
		t.Fatalf("%v %q", b.shown(), thread)
	}
	if last := b.rel.verified[len(b.rel.verified)-1]; len(last.GivenUp) != 0 {
		t.Fatalf("%+v", last)
	}
	svc.ReconcileVerified(t.Context())
	if len(b.said(b.q)) != said+1 {
		t.Fatalf("said twice: %q", b.said(b.q))
	}

	if code, _, _, msg := b.giveUp(b.admin); code != 200 {
		t.Fatal(code, msg)
	}
	b.rel.released = app.Released{NothingToRelease: true}
	if n := svc.ReconcileVerified(t.Context()); n != 1 || b.status(b.q) != "DONE" || len(b.shown()) != 1 {
		t.Fatalf("closed %d, %s", n, b.status(b.q))
	}
	// The row of an item that is over stays, whatever happens to the branch.
	b.gh.SetBranch(b.key, tip2)
	svc.ReconcileVerified(t.Context())
	if len(b.shown()) != 1 {
		t.Fatal("the row of a DONE item is gone")
	}
}

// A withdrawn wrapper branch that was given up closes its ticket.
func TestAGivenUpWrapperBranchCloses(t *testing.T) {
	b := withBranch(t)
	b.set(b.id, "status", "VERIFIED")
	qid := "alpha-alpha-rr-1"
	b.rel.rows = map[string]*app.WrapperRow{"ticket/alpha-1": {Step: "WITHDRAWN", QualifiedID: &qid,
		Request: &app.WrapperRequest{QualifiedID: qid, State: "WITHDRAWN"}}}
	verdict := func() string {
		return str(b.must(200, "GET", "/projects/alpha/wrapper-closings", b.admin, nil)["closings"].([]any)[0].(map[string]any), "verdict")
	}
	if code, _, _, msg := b.giveUp(b.admin); code != 200 || verdict() != "UNPROVEN" { // the one of repo-a only
		t.Fatal(code, msg, verdict())
	}
	b.gh.SetBranch(testkit.BranchKey("alpha", "alpha-alpha", "ticket/alpha-1"), tip1)
	b.request["repository"] = "alpha-alpha"
	if code, _, _, msg := b.giveUp(b.admin); code != 200 || verdict() != "CLOSING" {
		t.Fatal(code, msg, verdict())
	}
}
