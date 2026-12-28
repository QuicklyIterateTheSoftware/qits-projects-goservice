package work_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const day = 24 * time.Hour

// stale is alpha-1, DONE and a hundred days old, whose branch in repo-a got its
// last commit 15 days ago.
type stale struct {
	*branches
	system string
	now    time.Time
}

func withStale(t *testing.T) *stale {
	t.Helper()
	s := &stale{branches: withBranch(t), now: time.Now()}
	s.system = s.env.Idp.Mint(t, "qits:system")
	s.over(s.id, "DONE")
	s.commits(tip1, 15*day)
	s.env.Bus.Events = nil
	return s
}

// over puts the item, a hundred days old, in that status.
func (s *stale) over(id, status string) {
	s.t.Helper()
	s.set(id, "status", status)
	s.set(id, "created_at", s.now.Add(-100*day))
}

// commits are those that main lacks, up to tip, by their ages.
func (s *stale) commits(tip string, ages ...time.Duration) {
	if s.gh.Commits == nil {
		s.gh.Commits = map[string][]githost.Commit{}
	}
	s.gh.Commits[tip] = nil
	for i, age := range ages {
		hash := tip
		if i > 0 {
			hash = fmt.Sprintf("%040x", 0xf000+i)
		}
		s.gh.Commits[tip] = append(s.gh.Commits[tip], githost.Commit{Hash: hash, Date: s.now.Add(-age)})
	}
}

// The platform's clean-up and an admin sweep, an admin agent as a person.
func TestWhoSweeps(t *testing.T) {
	s := withStale(t)
	idp := s.env.Idp
	for name, c := range map[string]struct {
		bearer string
		want   int
	}{
		"a person":         {s.admin, 200},
		"an admin agent":   {idp.Mint(t, "qits:agent", "qits:admin-agent"), 200},
		"the platform":     {s.system, 200},
		"an agent":         {idp.Mint(t, "qits:agent"), 403},
		"the desk":         {idp.Mint(t, "qits:agent", "qits:desk", "qits:desk-admin"), 403},
		"the desk's admin": {idp.Mint(t, "qits:desk-admin"), 403},
	} {
		if code, answer := s.call("POST", "/work/stale-branches/sweep", c.bearer, m{"dryRun": true}); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, answer, c.want)
		}
	}
}

// The log of a sweep says who asked for it: an admin agent by its id.
func TestASweepLogsItsCaller(t *testing.T) {
	s := withStale(t)
	var said lockedText
	s.env.Deps.Log = slog.New(slog.NewTextHandler(&said, nil))
	const fox = "01a2a244-8fc2-7585-aee6-2c7d6b450b3e"
	for by, bearer := range map[string]string{
		fox:   s.env.Idp.MintClaims(t, m{"agent": fox, "sub": "tok-workspace-admin-agent-x"}, "qits:agent", "qits:admin-agent"),
		"dev": s.admin,
	} {
		if code, answer := s.call("POST", "/work/stale-branches/sweep", bearer, m{"dryRun": true}); code != 200 {
			t.Fatal(code, answer)
		}
		if got := said.String(); !strings.Contains(got, `msg="looked for stale branches of finished items" by=`+by+" ") {
			t.Errorf("no %s in %s", by, got)
		}
	}
}

// lockedText is a log that the service writes while the test reads it.
type lockedText struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (s *stale) sweep(body m) (int, map[string]any) {
	s.t.Helper()
	return s.call("POST", "/work/stale-branches/sweep", s.system, body)
}

// swept is a sweep that answers 200: the branches it removed, why the others
// stay as "REASON count", and the answer.
func (s *stale) swept(body m) (removed, kept []string, answer map[string]any) {
	s.t.Helper()
	code, answer := s.sweep(body)
	if code != 200 {
		s.t.Fatalf("%d %v", code, answer)
	}
	total := 0
	for _, r := range answer["removed"].([]any) {
		r := r.(map[string]any)
		removed = append(removed, str(r, "project")+"/"+str(r, "repository")+" "+str(r, "branch"))
	}
	for _, k := range answer["kept"].([]any) {
		k := k.(map[string]any)
		n := int(k["count"].(float64))
		total += n
		kept = append(kept, fmt.Sprintf("%s %d", k["reason"], n))
	}
	if total+len(removed) < int(answer["branchesExamined"].(float64)) {
		s.t.Fatalf("a branch is neither removed nor counted: %v", answer)
	}
	return removed, kept, answer
}

// stays: a sweep keeps the one branch there is, for that reason, and changes nothing.
func (s *stale) stays(why string) map[string]any {
	s.t.Helper()
	at := s.gh.Branch(s.key)
	removed, kept, answer := s.swept(m{"dryRun": false})
	if len(removed) != 0 || !slices.Equal(kept, []string{why + " 1"}) || s.gh.Branch(s.key) != at || len(s.gh.Deletes()) != 0 || len(s.said(s.q)) != 0 {
		s.t.Fatalf("want %s: removed %v kept %v, branch at %q, answer %v", why, removed, kept, s.gh.Branch(s.key), answer)
	}
	return answer
}

func TestAStaleBranchIsRemoved(t *testing.T) {
	for _, status := range []string{"DONE", "DROPPED"} {
		s := withStale(t)
		s.over(s.id, status)
		kept := "refs/qits/given-up/ticket/alpha-1/" + tip1

		// The dry run names it, and changes nothing.
		_, _, dry := s.swept(m{"dryRun": true})
		if s.gh.Branch(s.key) != tip1 || len(s.shown()) != 0 || len(s.said(s.q)) != 0 || dry["dryRun"] != true {
			t.Fatalf("a dry run changed something: %v", dry)
		}
		_, _, answer := s.swept(m{"dryRun": false})
		for _, a := range []map[string]any{dry, answer} {
			row := a["removed"].([]any)[0].(map[string]any)
			at, err := time.Parse(time.RFC3339Nano, str(row, "lastCommitAt"))
			if err != nil || at.Sub(s.now.Add(-15*day)).Abs() > time.Second || str(row, "project") != "alpha" || str(row, "repository") != "repo-a" ||
				str(row, "branch") != "ticket/alpha-1" || str(row, "item") != "alpha-1" || str(row, "commit") != tip1 || str(row, "keptRef") != kept {
				t.Fatalf("%v %v", row, err)
			}
			if a["more"] != false || a["repositoriesExamined"] != 3.0 || a["branchesExamined"] != 1.0 || len(a["kept"].([]any)) != 0 || len(a["errors"].([]any)) != 0 {
				t.Fatalf("%v", a)
			}
		}
		if s.gh.Branch(s.key) != "" || s.gh.Kept[s.key+" "+tip1] != tip1 {
			t.Fatalf("branch at %q, kept %v", s.gh.Branch(s.key), s.gh.Kept)
		}
		rows, said := s.shown(), s.said(s.q)
		if len(rows) != 1 || len(said) != 1 {
			t.Fatalf("%v %q", rows, said)
		}
		row := rows[0].(map[string]any)
		if str(row, "by") != "qits-projects" || str(row, "repository") != "repo-a" || !strings.Contains(str(row, "reason"), "this ticket is "+status) ||
			!strings.Contains(str(row, "reason"), "14 days") {
			t.Fatalf("%v", row)
		}
		if !strings.Contains(said[0], "git fetch origin "+kept) {
			t.Fatalf("the thread lacks the way back: %s", said[0])
		}
		// Nobody is woken: no event, and no turn of an agent.
		if len(s.env.Bus.Events) != 0 || len(s.ws.Turns()) != 0 {
			t.Fatalf("events %v, turns %v", s.env.Bus.Events, s.ws.Turns())
		}
		if removed, keeps, _ := s.swept(m{"dryRun": false}); len(removed)+len(keeps) != 0 {
			t.Fatalf("a second sweep: %v %v", removed, keeps)
		}
	}
}

// Every reason for which the one branch stays.
func TestABranchThatIsNotStaleStays(t *testing.T) {
	word := func(s string) *string { return &s }
	for name, c := range map[string]struct {
		why     string
		arrange func(s *stale)
	}{
		"of 13 days":             {"YOUNG", func(s *stale) { s.commits(tip1, 13*day) }},
		"dated ahead":            {"YOUNG", func(s *stale) { s.commits(tip1, -30*day) }},
		"dated back at its end":  {"YOUNG", func(s *stale) { s.commits(tip1, 60*day, 3*day) }},
		"merged":                 {"MERGED", func(s *stale) { s.commits(tip1) }},
		"from before the item":   {"OLDER_THAN_ITEM", func(s *stale) { s.commits(tip1, 101*day) }},
		"in an open request":     {"IN_RELEASE", func(s *stale) { s.rel.open = "alpha-rr-1" }},
		"of an unknown release":  {"UNREADABLE", func(s *stale) { s.rel.err = errors.New("down") }},
		"of a deleted item":      {"NO_ITEM", func(s *stale) { s.exec("delete from entity where id = $1", s.id) }},
		"of another archetype":   {"NO_ITEM", func(s *stale) { s.set(s.id, "archetype", "EPIC") }},
		"whose commits are hid":  {"UNREADABLE", func(s *stale) { s.gh.CommitsErr = map[string]error{tip1: errors.New("down")} }},
		"whose log is another's": {"UNREADABLE", func(s *stale) { s.commits(tip1, 15*day); s.gh.Commits[tip1][0].Hash = tip2 }},
		"with an undated commit": {"UNREADABLE", func(s *stale) { s.gh.Commits[tip1][0].Date = time.Time{} }},
		"an active agent is on": {"AGENT", func(s *stale) {
			s.ws.Agents = []workspaces.Agent{{AgentID: "a", Item: "beta-9", State: word("ACTIVE"), WrapperBranch: word("ticket/alpha-1")}}
		}},
		"an active agent pushed": {"AGENT", func(s *stale) {
			s.ws.Agents = []workspaces.Agent{{AgentID: "a", Item: "beta-9", State: word("ACTIVE"), Branches: []workspaces.Branch{{Branch: "ticket/alpha-1"}}}}
		}},
		"whose agent is active": {"AGENT", func(s *stale) { s.ws.Agents = []workspaces.Agent{{AgentID: "a", Item: s.id, State: word("ACTIVE")}} }},
		"whose agent still works": {"AGENT", func(s *stale) {
			s.ws.Agents = []workspaces.Agent{{AgentID: "a", Item: s.id, State: word("OBSOLETE"), Activity: word("BUSY")}}
		}},
		"the git host protects": {"REFUSED", func(s *stale) {
			s.on("delete", func() error { return &githost.StatusError{Status: 409, Code: "protected-branch"} })
		}},
		"that moves meanwhile": {"MOVED", func(s *stale) { s.on("head", func() error { s.gh.SetBranch(s.key, tip2); return nil }) }},
		"that goes meanwhile":  {"MOVED", func(s *stale) { s.on("head", func() error { s.gh.SetBranch(s.key, ""); return nil }) }},
		"of an item reopened":  {"ITEM_OPEN", func(s *stale) { s.on("head", func() error { s.set(s.id, "status", "IMPLEMENTING"); return nil }) }},
		"whose head is not said": {"UNREADABLE", func(s *stale) {
			s.on("head", func() error { return errors.New("down") })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := withStale(t)
			c.arrange(s)
			deleted := name == "of a deleted item"
			before := s.gh.Branch(s.key)
			removed, kept, answer := s.swept(m{"dryRun": false})
			if len(removed) != 0 || !slices.Equal(kept, []string{c.why + " 1"}) {
				t.Fatalf("removed %v kept %v", removed, kept)
			}
			if name != "that goes meanwhile" && s.gh.Branch(s.key) == "" || before == "" || len(s.gh.Kept) != 0 {
				t.Fatal("the branch is gone")
			}
			if !deleted && len(s.shown())+len(s.said(s.q)) != 0 {
				t.Fatalf("on the item: %v %q", s.shown(), s.said(s.q))
			}
			if loud := c.why == "UNREADABLE" || c.why == "REFUSED"; loud != (len(answer["errors"].([]any)) == 1) {
				t.Fatalf("errors %v", answer["errors"])
			}
		})
	}
	for _, status := range []string{"REPORTED", "REFINED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED"} {
		s := withStale(t)
		s.over(s.id, status)
		s.stays("ITEM_OPEN")
	}
}

// An agent with a name lives on for months: what it pushed long ago is not its work any more.
func TestABranchThatAnActiveAgentPushedLongAgoGoes(t *testing.T) {
	s := withStale(t)
	pushed, active := s.now.Add(-13*day), "ACTIVE"
	s.ws.Agents = []workspaces.Agent{{AgentID: "a", Item: "beta-9", State: &active, Branches: []workspaces.Branch{{Branch: "ticket/alpha-1", PushedAt: &pushed}}}}
	s.stays("AGENT")
	pushed = s.now.Add(-15 * day)
	if removed, kept, _ := s.swept(m{"dryRun": false}); len(removed) != 1 || len(kept) != 0 {
		t.Fatalf("removed %v kept %v", removed, kept)
	}
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

// Only a name that is one ticket's or one epic's, whatever repository has it.
func TestWhoseBranchItIs(t *testing.T) {
	s := withStale(t)
	// A project whose slug ends like an item of alpha: ticket/alpha-1-5 is
	// either alpha-1's with a suffix, or that of alpha-1-5.
	s.exec("insert into project (id, name, slug) values ('p-a1', 'alpha one', 'alpha-1')")
	want := []string{"alpha/repo-a ticket/alpha-1", "alpha/repo-a ticket/alpha-1-fix", "beta/repo-b ticket/alpha-1"}
	for i, key := range []string{"alpha/repo-a ticket/alpha-1-fix", "beta/repo-b ticket/alpha-1",
		"alpha/repo-a ticket/alpha-1-5", "alpha/repo-a release/alpha-1", "alpha/repo-a external/alpha-1", "alpha/repo-a rel/x", "alpha/repo-a wip",
		"alpha/repo-a epic/alpha-1", "alpha/repo-a Ticket/alpha-1", "alpha/repo-a ticket/alpha-01", "alpha/repo-a ticket/alpha-1x",
		"alpha/repo-a ticket/alpha-1/x", "alpha/repo-a ticket/alpha-99", "alpha/repo-a ticket/gamma-1", "alpha/repo-a ticket/alpha", "alpha/repo-a feature/alpha-1"} {
		tip := fmt.Sprintf("%040x", 0xb000+i)
		s.gh.SetBranch(key, tip)
		s.commits(tip, 20*day)
	}
	removed, kept, _ := s.swept(m{"dryRun": false})
	if slices.Sort(removed); !slices.Equal(removed, want) || !slices.Equal(kept, []string{"NO_ITEM 13", "AMBIGUOUS_NAME 1"}) {
		t.Fatalf("%v %v", removed, kept)
	}
	// The row of another project's repository names the project.
	var in []string
	for _, r := range s.shown() {
		in = append(in, str(r.(map[string]any), "repository"))
	}
	if slices.Sort(in); !slices.Equal(in, []string{"beta/repo-b", "repo-a", "repo-a"}) {
		t.Fatalf("%v", in)
	}
}

func TestAnEpicWithAnOpenChildKeepsItsBranch(t *testing.T) {
	s := withStale(t)
	epic := s.epic("alpha", "All of it")
	child := s.child(str(epic, "qualifiedId"), "A part", nil)
	s.over(s.idOf(epic), "DONE")
	s.gh.SetBranch(s.key, "")
	s.key = testkit.BranchKey("alpha", "repo-a", "epic/"+str(epic, "qualifiedId"))
	s.gh.SetBranch(s.key, tip1)
	s.over(s.idOf(child), "VERIFIED")
	s.stays("ITEM_OPEN")
	// Reopened between the reading and the deletion.
	s.over(s.idOf(child), "DROPPED")
	s.on("head", func() error { s.set(s.idOf(child), "status", "IMPLEMENTING"); return nil })
	s.stays("ITEM_OPEN")
	s.gh.OnBranch = nil
	s.over(s.idOf(child), "DROPPED")
	if removed, _, _ := s.swept(m{"dryRun": false}); len(removed) != 1 || len(s.said(str(epic, "qualifiedId"))) != 1 {
		t.Fatal(removed)
	}
}

// Who takes the branch back keeps it, though its commits are as old as before.
func TestABranchThatWasTakenBackStays(t *testing.T) {
	s := withStale(t)
	s.swept(m{"dryRun": false})
	s.gh.SetBranch(s.key, tip1)
	stays := func(when string) {
		t.Helper()
		if removed, kept, _ := s.swept(m{"dryRun": false}); len(removed) != 0 || !slices.Equal(kept, []string{"TAKEN_BACK 1"}) {
			t.Fatal(when, removed, kept)
		}
	}
	stays("not noticed yet")
	svc := work.Service{D: s.env.Deps}
	svc.SweepGivenUp(t.Context())
	if len(s.shown()) != 0 {
		t.Fatal("still shown as given up")
	}
	stays("marked as returned")
	// Somebody begins to give it up again and is refused, or breaks off.
	s.on("delete", func() error { return &githost.StatusError{Status: 409, Code: "protected-branch"} })
	if code, _, _, msg := s.giveUp(s.admin); code != 409 {
		t.Fatal(code, msg)
	}
	s.gh.OnBranch = nil
	stays("a refused second giving up")
	s.on("delete", func() error { return errors.New("no answer") })
	if code, _, _, msg := s.giveUp(s.admin); code != 503 {
		t.Fatal(code, msg)
	}
	s.gh.OnBranch = nil
	stays("a second giving up that broke off")
	s.exec("update given_up_branch set given_up_at = $1", s.now.Add(-10*time.Minute))
	said := len(s.said(s.q))
	svc.SweepGivenUp(t.Context())
	stays("that one put right")
	if len(s.shown()) != 0 || len(s.said(s.q)) != said || s.gh.Branch(s.key) != tip1 {
		t.Fatalf("%v %q", s.shown(), s.said(s.q))
	}
	// New work on it that became stale goes again.
	s.exec("update given_up_branch set kept_at = $1", s.now.Add(-60*day))
	if removed, _, _ := s.swept(m{"dryRun": false}); len(removed) != 1 {
		t.Fatal(removed)
	}
}

func TestASweepRemovesNoMoreThanItsLimit(t *testing.T) {
	s := withStale(t)
	for i := range 4 {
		key := fmt.Sprintf("%s-%d", s.key, i)
		tip := fmt.Sprintf("%040x", 0xb000+i)
		s.gh.SetBranch(key, tip)
		s.commits(tip, 20*day)
	}
	if removed, _, answer := s.swept(m{"dryRun": true, "limit": 2}); len(removed) != 5 || answer["more"] != false {
		t.Fatalf("a dry run names them all: %v", answer)
	}
	for _, want := range []struct {
		removed int
		more    bool
	}{{2, true}, {2, true}, {1, false}} {
		if removed, _, answer := s.swept(m{"dryRun": false, "limit": 2}); len(removed) != want.removed || answer["more"] != want.more {
			t.Fatalf("want %v: %v", want, answer)
		}
	}
	for name, body := range map[string]m{"no dryRun": {}, "limit 0": {"dryRun": false, "limit": 0}, "limit 201": {"dryRun": false, "limit": 201},
		"dryRun null": {"dryRun": nil}} {
		if code, got := s.sweep(body); code != 400 {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
}

func TestASweepEndsAtItsTime(t *testing.T) {
	s := withStale(t)
	defer work.SweepFor(50 * time.Millisecond)()
	s.on("commits", func() error { time.Sleep(100 * time.Millisecond); return nil })
	for _, dry := range []bool{true, false} {
		_, _, answer := s.swept(m{"dryRun": dry})
		if answer["more"] != true {
			t.Fatalf("%v", answer)
		}
	}
	// A removal that had begun is ended, and named.
	s.commits(tip1, 15*day)
	s.on("delete", func() error { time.Sleep(100 * time.Millisecond); return nil })
	defer work.SweepFor(80 * time.Millisecond)()
	if removed, _, _ := s.swept(m{"dryRun": false}); len(removed) == 1 && len(s.shown()) != 1 {
		t.Fatal(removed, s.shown())
	}
}

// The git host keeps nothing: the first such branch ends the sweep.
func TestACommitThatIsNotKeptEndsTheSweep(t *testing.T) {
	s := withStale(t)
	s.gh.SetBranch(s.key+"-b", tip2)
	s.commits(tip2, 20*day)
	s.gh.SetBranch(s.key+"-c", strings.Repeat("c", 40))
	s.commits(strings.Repeat("c", 40), 20*day)
	n := 0
	s.on("delete", func() error {
		n++
		s.gh.KeepsNothing = n > 1
		return nil
	})
	code, got := s.sweep(m{"dryRun": false})
	if code != 502 || str(got, "error") != work.BranchNotKept || len(s.gh.Deletes()) != 2 || s.gh.Branch(s.key+"-c") == "" {
		t.Fatalf("%d %v, deletes %v", code, got, s.gh.Deletes())
	}
	for _, part := range []string{"ticket/alpha-1-b", tip2, "git push origin", "ended here", "removed 1 before", "alpha/repo-a ticket/alpha-1."} {
		if !strings.Contains(str(got, "message"), part) {
			t.Errorf("the refusal lacks %q: %s", part, str(got, "message"))
		}
	}
	if len(s.shown()) != 1 || len(s.said(s.q)) != 2 || len(s.env.Bus.Events) != 0 {
		t.Fatalf("%v %q %v", s.shown(), s.said(s.q), s.env.Bus.Events)
	}
}

// What cannot be read keeps what depends on it, and nothing else.
func TestWhatCannotBeReadKeepsItsBranches(t *testing.T) {
	s := withStale(t)
	other := testkit.BranchKey("beta", "repo-b", "ticket/alpha-1")
	s.gh.SetBranch(other, tip2)
	s.commits(tip2, 20*day)
	s.gh.ListErr = map[string]error{"alpha/repo-a": errors.New("down")}
	removed, kept, answer := s.swept(m{"dryRun": false})
	errs := answer["errors"].([]any)
	if !slices.Equal(removed, []string{"beta/repo-b ticket/alpha-1"}) || len(kept) != 0 || len(errs) != 1 ||
		str(errs[0].(map[string]any), "repository") != "repo-a" || errs[0].(map[string]any)["branch"] != nil || answer["repositoriesExamined"] != 2.0 {
		t.Fatalf("%v", answer)
	}
	// Without the agents nothing is known of any branch.
	s.gh.ListErr = nil
	s.ws.AgentsErr = errors.New("down")
	for _, dry := range []bool{true, false} {
		if code, got := s.sweep(m{"dryRun": dry}); code != 503 || s.gh.Branch(s.key) != tip1 {
			t.Fatalf("%d %v", code, got)
		}
	}
}

// A removal without an answer ends the sweep, and a later one completes it:
// whether the git host deleted the branch or not.
func TestASweepThatBrokeOffIsCompleted(t *testing.T) {
	silent := errors.New("no answer")
	for name, c := range map[string]struct {
		operation string
		deleted   bool // though it did not answer
		again     string
	}{"before the deletion": {"delete", false, ""}, "in the deletion": {"delete", true, ""}, "at the question": {"contains", true, ""},
		"and the branch is pushed anew": {"contains", true, tip2}} {
		t.Run(name, func(t *testing.T) {
			s := withStale(t)
			s.gh.SetBranch(s.key+"-b", strings.Repeat("b", 40))
			s.commits(strings.Repeat("b", 40), 20*day)
			s.on(c.operation, func() error {
				if c.operation == "delete" && c.deleted {
					s.gh.SetBranch(s.key, "")
					s.gh.Kept = map[string]string{s.key + " " + tip1: tip1}
				}
				return silent
			})
			removed, _, answer := s.swept(m{"dryRun": false})
			if len(removed) != 0 || answer["more"] != true || len(answer["errors"].([]any)) != 1 || len(s.shown()) != 0 || s.gh.Branch(s.key+"-b") == "" {
				t.Fatalf("%v", answer)
			}
			s.gh.OnBranch = nil
			s.gh.SetBranch(s.key+"-b", "")
			if c.again != "" {
				s.gh.SetBranch(s.key, c.again)
				s.commits(c.again, day)
			}
			// Not yet: it could be at work still.
			if c.deleted && c.again == "" {
				if removed, _, _ := s.swept(m{"dryRun": false}); len(removed) != 0 {
					t.Fatal(removed)
				}
			}
			s.exec("update given_up_branch set given_up_at = $1", s.now.Add(-10*time.Minute))
			if removed, _, _ := s.swept(m{"dryRun": true}); len(s.shown()) != 0 || c.deleted == (len(removed) == 1) {
				t.Fatalf("a dry run: %v", removed)
			}
			// Reopened since: what is deleted is still written down.
			if c.deleted {
				s.set(s.id, "status", "IMPLEMENTING")
			}
			removed, kept, _ := s.swept(m{"dryRun": false})
			want := []string{"alpha/repo-a ticket/alpha-1"}
			if c.again != "" {
				want = nil
			}
			comments := 1
			if c.again != "" {
				comments = 2 // and that the branch is there again
			}
			if !slices.Equal(removed, want) || s.gh.Branch(s.key) != c.again || len(s.said(s.q)) != comments || !strings.Contains(s.said(s.q)[0], tip1) {
				t.Fatalf("removed %v kept %v, thread %q", removed, kept, s.said(s.q))
			}
			if rows := s.shown(); c.again != "" && len(rows) != 0 || c.again == "" && (len(rows) != 1 || str(rows[0].(map[string]any), "commit") != tip1) {
				t.Fatalf("%v", rows)
			}
		})
	}
	// Deleted and not kept: said loudly by the sweep that finds it.
	s := withStale(t)
	s.on("contains", func() error { return silent })
	s.gh.KeepsNothing = true
	s.swept(m{"dryRun": false})
	s.gh.OnBranch = nil
	s.exec("update given_up_branch set given_up_at = $1", s.now.Add(-10*time.Minute))
	if code, got := s.sweep(m{"dryRun": false}); code != 502 || !strings.Contains(str(got, "message"), tip1) {
		t.Fatalf("%d %v", code, got)
	}
}

// One sweep at a time; a dry run beside it is none.
func TestTwoSweepsAtOnce(t *testing.T) {
	s := withStale(t)
	inside, done := make(chan struct{}), make(chan struct{})
	first := true
	s.on("delete", func() error {
		if first {
			first = false
			close(inside)
			<-done
		}
		return nil
	})
	answers := make(chan int)
	go func() {
		code, _ := s.sweep(m{"dryRun": false})
		answers <- code
	}()
	<-inside
	code, got := s.sweep(m{"dryRun": false})
	dry, _ := s.sweep(m{"dryRun": true})
	close(done)
	if one := <-answers; one != 200 || code != 409 || str(got, "error") != work.SweepRunning || dry != 200 {
		t.Fatalf("%d, %d %v, dry run %d", one, code, got, dry)
	}
	if len(s.gh.Deletes()) != 1 || len(s.shown()) != 1 || len(s.said(s.q)) != 1 {
		t.Fatalf("%v %v %q", s.gh.Deletes(), s.shown(), s.said(s.q))
	}
	if code, _ := s.sweep(m{"dryRun": false}); code != 200 {
		t.Fatal("the lock outlives its sweep:", code)
	}
}
