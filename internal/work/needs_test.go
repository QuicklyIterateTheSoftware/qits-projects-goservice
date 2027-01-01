package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

type m = map[string]any

func needing(needs ...any) m { return m{"needs": needs} }

// waits makes a ticket of alpha's that needs these, and has it ready to work.
func (f *fixture) waits(needs ...any) string {
	f.t.Helper()
	q := str(f.ticket("alpha", "Waits"), "qualifiedId")
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(needs...))
	return q
}

func (f *fixture) needsOf(q string) []m {
	f.t.Helper()
	var out []m
	for _, n := range f.must(200, "GET", "/work/"+q, f.admin, nil)["needs"].([]any) {
		out = append(out, n.(m))
	}
	return out
}

// outcome of the one need the item has.
func (f *fixture) need(q, state, reason string) m {
	f.t.Helper()
	n := f.needsOf(q)
	if len(n) != 1 || n[0]["state"] != state || str(n[0], "reason") != reason || n[0]["met"] != (state == "MET") {
		f.t.Fatalf("needs %v, want one that is %s (%s)", n, state, reason)
	}
	return n[0]
}

func (f *fixture) offer(name string, payload any) {
	f.t.Helper()
	f.offerTo(work.NeedsConsumer, name, payload)
}

func (f *fixture) offerTo(consumer, name string, payload any) {
	f.t.Helper()
	raw, _ := json.Marshal(payload)
	for _, l := range work.Listeners(f.env.Deps) {
		if l.ConsumerID == consumer {
			if err := l.Handle(context.Background(), nil, eventstream.Frame{ID: "e", Name: name, Payload: string(raw)}); err != nil {
				f.t.Fatal(err)
			}
		}
	}
}

func (f *fixture) requestMoved(q string) {
	f.offer(events.NameReleaseRequestStateChanged, m{"releaseRequestQualifiedId": q, "state": "IGNORED"})
}

func (f *fixture) branchMoved(repo, branch string) {
	f.offer("BranchDeliveryChanged", m{"projectSlug": "beta", "repository": repo, "branch": branch, "step": "IGNORED"})
}

func (f *fixture) sweep() bool { return work.Service{D: f.env.Deps}.SweepNeeds(context.Background()) }

// metEvents are the WorkNeedMet published.
func (f *fixture) metEvents() []m {
	var out []m
	for _, e := range f.env.Bus.Snapshot() {
		if e.Name != events.NameWorkNeedMet {
			continue
		}
		raw, _ := json.Marshal(e.Payload)
		var p m
		_ = json.Unmarshal(raw, &p)
		out = append(out, p)
	}
	return out
}

func newest(all []string) string {
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1]
}

func TestNeedsAReleaseRequest(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("nodes-app-rr-9", app.NeededRequest{State: "PENDING"})
	q := f.waits(m{"releaseRequest": "nodes-app-rr-9"})
	n := f.need(q, "OPEN", "")
	if n["kind"] != "RELEASE_REQUEST" || n["qualifiedId"] != "nodes-app-rr-9" || n["status"] != "FINALIZED" || n["currentStatus"] != "PENDING" ||
		n["title"] != "Release request nodes-app-rr-9" || n["releaseRequest"] != "nodes-app-rr-9" {
		t.Fatal(n)
	}
	// None of these is the end of a request.
	for _, state := range []string{"REJECTED", "CONFLICTED", "FAILED", "READY"} {
		rel.stands("nodes-app-rr-9", app.NeededRequest{State: state})
		f.requestMoved("nodes-app-rr-9")
		if n := f.need(q, "OPEN", ""); n["currentStatus"] != state {
			t.Fatal(state, n)
		}
	}
	if said := f.said(q); len(said) != 0 {
		t.Fatal(said)
	}
	rel.stands("nodes-app-rr-9", app.NeededRequest{State: "FINALIZED"})
	f.requestMoved("nodes-app-rr-9")
	f.need(q, "MET", "")
	want := "@desk All that this ticket waits for is met now: release request nodes-app-rr-9 is FINALIZED. Nobody holds this ticket."
	if said := f.said(q); len(said) != 1 || said[0] != want {
		t.Fatal(said)
	}
	// Told once, whatever comes again.
	f.requestMoved("nodes-app-rr-9")
	f.sweep()
	if said := f.said(q); len(said) != 1 {
		t.Fatal(said)
	}
}

func TestOutsideNeedsCount(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "PENDING"})
	q := f.waits(m{"releaseRequest": "a-rr-1"}, m{"at": "2999-01-02T04:04:05+01:00"})
	f.ready(q)
	f.set(f.idOf(f.must(200, "GET", "/work/"+q, f.admin, nil)), "status", "REFINED")
	for _, e := range f.must(200, "GET", "/projects/alpha/work", f.admin, nil)["entities"].([]any) {
		if e := e.(m); e["qualifiedId"] == q && e["unmetNeeds"] != float64(2) {
			t.Fatal(e)
		}
	}
}

func TestNeedsABranch(t *testing.T) {
	f, _, rel := dispatching(t)
	name := "beta-app"
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Repos = append(gh.Repos, githost.Repository{ID: "r-beta", ProjectSlug: "beta", Name: &name})
	q := f.waits(m{"project": "beta", "repository": "beta-app", "branch": "ticket/beta-4"})
	n := f.need(q, "OPEN", "")
	if n["kind"] != "BRANCH" || n["project"] != "beta" || n["repository"] != "beta-app" || n["branch"] != "ticket/beta-4" ||
		n["status"] != "LIVE" || n["currentStatus"] != "" || n["qualifiedId"] != nil {
		t.Fatal(n)
	}
	// The same branch in another repository says nothing.
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "LIVE"})
	f.branchMoved("beta-other", "ticket/beta-4")
	f.need(q, "OPEN", "")
	// Nor does one of the same name in another project.
	f.offer("BranchDeliveryChanged", m{"projectSlug": "alpha", "repository": "beta-app", "branch": "ticket/beta-4"})
	f.need(q, "OPEN", "")
	// Withdrawn, then joined again, then live.
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "WITHDRAWN", Request: "beta-app-rr-2"})
	f.branchMoved("beta-app", "ticket/beta-4")
	f.need(q, "IMPOSSIBLE", "branch ticket/beta-4 was withdrawn from release request beta-app-rr-2")
	if got := newest(f.said(q)); !strings.HasPrefix(got, "@desk This ticket waits for something that can no longer be met: branch ticket/beta-4 in beta/beta-app") {
		t.Fatal(got)
	}
	f.sweep()
	if said := f.said(q); len(said) != 1 {
		t.Fatal(said)
	}
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "JOINED"})
	f.sweep()
	f.need(q, "OPEN", "")
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "FAILED", Dropped: true})
	f.sweep()
	f.need(q, "IMPOSSIBLE", "branch ticket/beta-4 was deleted before it was released")
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "LIVE"})
	f.branchMoved("beta-app", "ticket/beta-4")
	f.need(q, "MET", "")
	// What is released stays released.
	rel.branch("beta-app", "ticket/beta-4", app.BranchStanding{Step: "PUSHED"})
	f.branchMoved("beta-app", "ticket/beta-4")
	f.sweep()
	f.need(q, "MET", "")
	if said := f.said(q); len(said) != 3 {
		t.Fatal(said)
	}
}

// The need follows the name of its repository, which is all that qits-release's
// events and rows say of it; one stated after the rename means the repository
// that has the old name now.
func TestANeedFollowsARenamedRepository(t *testing.T) {
	f, _, rel := dispatching(t)
	gh := f.env.Deps.Githost.(*testkit.Githost)
	app1, app2 := "beta-app", "beta-new"
	gh.Repos = append(gh.Repos, githost.Repository{ID: "r-beta", ProjectSlug: "beta", Name: &app1})
	need := m{"project": "beta", "repository": "beta-app", "branch": "ticket/beta-4"}
	q := f.waits(need)
	renamedAt := time.Now()
	gh.Repos[len(gh.Repos)-1].Name = &app2
	gh.Repos = append(gh.Repos, githost.Repository{ID: "r-next", ProjectSlug: "beta", Name: &app1})
	later := f.waits(need)
	renamed := func(project string) {
		f.offerTo(work.NeedRenamesConsumer, "RepositoryRenamed",
			m{"projectId": project, "oldName": "beta-app", "newName": "beta-new", "renamedAt": renamedAt.Format(time.RFC3339Nano)})
	}
	renamed("alpha") // another project's repository of that name
	if n := f.need(q, "OPEN", ""); n["repository"] != "beta-app" {
		t.Fatal(n)
	}
	renamed("beta")
	renamed("beta") // a redelivery
	if n, l := f.need(q, "OPEN", ""), f.need(later, "OPEN", ""); n["repository"] != "beta-new" || l["repository"] != "beta-app" {
		t.Fatal(n, l)
	}
	rel.branch("beta-new", "ticket/beta-4", app.BranchStanding{Step: "LIVE"})
	f.branchMoved("beta-new", "ticket/beta-4")
	f.need(q, "MET", "")
	f.need(later, "OPEN", "")
	f.offerTo(work.NeedRenamesConsumer, "RepositoryRenamed", "nope") // settled
}

// An event of before qits-4876 has no projectSlug: its projectId names the project.
func TestANeedHearsOfABranchByTheProjectsID(t *testing.T) {
	f, _, rel := dispatching(t)
	q := f.waits(m{"repository": "repo-a", "branch": "ticket/x"})
	rel.branch("repo-a", "ticket/x", app.BranchStanding{Step: "LIVE"})
	f.offer("BranchDeliveryChanged", m{"projectId": f.alpha, "repository": "repo-a", "branch": "ticket/x"})
	f.need(q, "MET", "")
}

func TestARequestThatEnded(t *testing.T) {
	f, _, rel := dispatching(t)
	set := rel.stands
	set("a-rr-1", app.NeededRequest{State: "WITHDRAWN", Detail: "no longer\nwanted by @ann `x`"})
	set("a-rr-2", app.NeededRequest{State: "OBSOLETE"})
	set("a-rr-3", app.NeededRequest{State: "OBSOLETE", SupersededBy: "a-rr-4", Branches: []string{"main", "ticket/x"}})
	set("a-rr-4", app.NeededRequest{State: "OBSOLETE", SupersededBy: "a-rr-5"})
	set("a-rr-5", app.NeededRequest{State: "PENDING", Branches: []string{"ticket/x"}})
	// Impossible already when it is written: said at once.
	q := f.waits(m{"releaseRequest": "a-rr-1"})
	f.need(q, "IMPOSSIBLE", "release request a-rr-1 was withdrawn (no longer wanted by ann x)")
	if said := f.said(q); len(said) != 1 || !strings.Contains(said[0], "no longer holds the ticket out of the queue — reassess whether it can proceed, or set a new need and give it back.") {
		t.Fatal(said)
	}
	f.need(f.waits(m{"releaseRequest": "a-rr-2"}), "IMPOSSIBLE", "release request a-rr-2 is obsolete, and no other one took its branches over")
	followed := f.waits(m{"releaseRequest": "a-rr-3"})
	if n := f.need(followed, "OPEN", ""); n["title"] != "Release request a-rr-3 (now a-rr-5)" || n["currentStatus"] != "PENDING" {
		t.Fatal(n)
	}
	without := f.waits(m{"releaseRequest": "a-rr-3"})
	set("a-rr-5", app.NeededRequest{State: "FINALIZED", Branches: []string{"ticket/x"}})
	f.requestMoved("a-rr-5")
	f.need(followed, "MET", "")
	f.need(without, "MET", "")
	set("a-rr-5", app.NeededRequest{State: "FINALIZED", Branches: []string{"ticket/y"}})
	f.need(f.waits(m{"releaseRequest": "a-rr-3"}), "IMPOSSIBLE",
		"release request a-rr-3 was replaced by a-rr-5, which was released without its branch ticket/x")
}

func TestMetBeforeItWasStated(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "FINALIZED"})
	q := f.waits(m{"releaseRequest": "A-RR-1"}, m{"at": "2020-01-01T00:00:00Z"})
	for _, n := range f.needsOf(q) {
		if n["state"] != "MET" {
			t.Fatal(n)
		}
	}
	if said := f.said(q); len(said) != 0 {
		t.Fatal("whoever wrote it sees it in the answer", said)
	}
}

func TestRefusedOutsideNeeds(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "PENDING"})
	q := str(f.ticket("alpha", "Waits"), "qualifiedId")
	for want, need := range map[string]m{
		"needs[0].releaseRequest a-rr-77 is not a release request of this platform":                                              {"releaseRequest": "a-rr-77"},
		"needs[0].releaseRequest soon is not a release request's id, such as qits-ci-service-rr-12":                              {"releaseRequest": "soon"},
		"needs[0].repository is missing: a branch of the same name can be in several repositories":                               {"branch": "x"},
		"needs[0].branch is missing: the branch's whole name, like ticket/qits-123":                                              {"repository": "repo-a"},
		"needs[0].branch a b is not the name of a branch":                                                                        {"repository": "repo-a", "branch": "a b"},
		"needs[0].project nope is not a project of this platform":                                                                {"project": "nope", "repository": "repo-a", "branch": "x"},
		"needs[0].repository nope is not a repository of project alpha":                                                          {"repository": "nope", "branch": "x"},
		"needs[0].at 2026-12-25 is not a time with its zone, such as 2026-12-25T11:34:00Z or 2026-12-25T12:34:00+01:00":          {"at": "2026-12-25"},
		"needs[0].at 2026-12-25T11:34:00 is not a time with its zone, such as 2026-12-25T11:34:00Z or 2026-12-25T12:34:00+01:00": {"at": "2026-12-25T11:34:00"},
		"needs[0] names more than one kind of need; state each as an entry of its own":                                           {"at": "2026-12-25T11:34:00Z", "item": q, "status": "DONE"},
	} {
		f.refused(400, want, "PATCH", "/work/"+q, f.admin, needing(need))
	}
	f.refused(400, "needs names release request a-rr-1 twice", "PATCH", "/work/"+q, f.admin, needing(m{"releaseRequest": "a-rr-1"}, m{"releaseRequest": "A-RR-1"}))
	// An old web app sends a release request it read back as an item: refused, so that the need is not lost.
	code, raw := f.env.Call(t, "PATCH", api+"/work/"+q, f.admin, needing(m{"item": "a-rr-1", "status": "FINALIZED"}))
	if code != 400 || !strings.Contains(string(raw), "needs[0].item a-rr-1 is not a work item;") {
		t.Fatal(code, string(raw))
	}
	code, _ = f.call("PATCH", "/work/"+q, f.admin, needing(m{"repository": "repo-a", "branch": "main"}))
	if code != 400 {
		t.Fatal(code)
	}
	// qits-release away: a new need is refused, one the item has is kept.
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(m{"releaseRequest": "a-rr-1"}))
	rel.fails(errors.New("down"))
	f.refused(503, "The release request a-rr-2 could not be read from qits-release, so the need was not checked and nothing was written. Try again.",
		"PATCH", "/work/"+q, f.admin, needing(m{"releaseRequest": "a-rr-2"}))
	f.must(200, "PATCH", "/work/"+q, f.admin, needing(m{"releaseRequest": "a-rr-1"}, m{"at": "2999-01-01T00:00:00Z"}))
	if n := f.needsOf(q); len(n) != 2 || n[0]["currentStatus"] != "PENDING" {
		t.Fatal(n)
	}
	if f.sweep() {
		t.Fatal("a sweep that read nothing says so")
	}
	f.must(200, "PATCH", "/work/"+q, f.admin, needing())
	if n := f.needsOf(q); len(n) != 0 {
		t.Fatal(n)
	}
}

// TestTheHolderIsTold: a person by name, on the thread, whichever need was the
// last one; the event says what it was about.
func TestTheHolderIsTold(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "PENDING"})
	needed := str(f.ticket("alpha", "Needed"), "qualifiedId")
	q := f.waits(m{"item": needed, "status": "DROPPED"}, m{"releaseRequest": "a-rr-1"})
	f.must(200, "PATCH", "/work/"+q, f.admin, m{"assignee": "ann"})
	plain := f.waits(m{"item": needed, "status": "DROPPED"})
	f.must(200, "PATCH", "/work/"+plain, f.admin, m{"assignee": "ann"})
	f.env.Bus.Reset()
	rel.stands("a-rr-1", app.NeededRequest{State: "FINALIZED"})
	f.requestMoved("a-rr-1")
	if got := f.metEvents(); len(got) != 1 || got[0]["allMet"] != false || got[0]["kind"] != "RELEASE_REQUEST" || got[0]["releaseRequest"] != "a-rr-1" ||
		got[0]["qualifiedId"] != q || got[0]["status"] != "FINALIZED" {
		t.Fatal(got)
	}
	if said := f.said(q); len(said) != 0 {
		t.Fatal("one is still open", said)
	}
	f.move(200, needed, f.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	for _, id := range []string{q, plain} {
		if said := f.said(id); len(said) != 1 || said[0] != "@ann All that this ticket waits for is met now." {
			t.Fatal(id, said)
		}
	}
}

func TestDatesAreSettledWhenDue(t *testing.T) {
	f, _, _ := dispatching(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); work.Service{D: f.env.Deps}.KeepNeeds(ctx, time.Hour) }()
	defer func() { stop(); <-done }()
	time.Sleep(50 * time.Millisecond) // it sleeps for an hour now
	at := time.Now().Add(700 * time.Millisecond).In(time.FixedZone("", 3600))
	q := f.waits(m{"at": at.Format(time.RFC3339Nano)})
	if n := f.need(q, "OPEN", ""); !strings.HasSuffix(str(n, "at"), "Z") {
		t.Fatal(n)
	}
	for deadline := time.Now().Add(10 * time.Second); f.needsOf(q)[0]["state"] != "MET"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the date passed and nothing happened")
		}
	}
	if time.Now().Before(at) {
		t.Fatal("settled before it was due")
	}
	if said := f.said(q); len(said) != 1 || !strings.Contains(said[0], "has passed") {
		t.Fatal(said)
	}
}

func TestAClosedItemIsNotTold(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "PENDING"})
	q := f.waits(m{"releaseRequest": "a-rr-1"})
	f.move(200, q, f.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	before := len(f.said(q))
	rel.stands("a-rr-1", app.NeededRequest{State: "FINALIZED"})
	f.requestMoved("a-rr-1")
	f.sweep()
	if said := f.said(q); len(said) != before {
		t.Fatal(said)
	}
}

func TestImpossibleNeedNotificationsAndResume(t *testing.T) {
	f, _, rel := dispatching(t)
	rel.stands("a-rr-1", app.NeededRequest{State: "PENDING"})
	rel.stands("a-rr-2", app.NeededRequest{State: "PENDING"})
	rel.stands("a-rr-3", app.NeededRequest{State: "PENDING"})

	// 1. remainingOpen > 0: comment mentions other open needs still hold; pre-approved REFINED stays REFINED.
	two := f.waits(m{"releaseRequest": "a-rr-1"}, m{"at": "2999-01-01T00:00:00Z"})
	f.ready(two)
	twoID := f.idOf(f.must(200, "GET", "/work/"+two, f.admin, nil))
	f.set(twoID, "status", "REFINED")
	f.set(twoID, "pre_approved_by", "dev")
	rel.stands("a-rr-1", app.NeededRequest{State: "WITHDRAWN"})
	f.requestMoved("a-rr-1")
	if got := newest(f.said(two)); !strings.Contains(got, "no longer holds the ticket out of the queue, though other open needs still do.") {
		t.Fatal(got)
	}
	if s := str(f.must(200, "GET", "/work/"+two, f.admin, nil), "status"); s != "REFINED" {
		t.Fatalf("still held by open date need: got %s", s)
	}

	// 2. remainingOpen == 0 when last open need becomes IMPOSSIBLE: pre-approved REFINED resumes to READY_FOR_DEV.
	one := f.waits(m{"releaseRequest": "a-rr-2"})
	f.ready(one)
	oneID := f.idOf(f.must(200, "GET", "/work/"+one, f.admin, nil))
	f.set(oneID, "status", "REFINED")
	f.set(oneID, "pre_approved_by", "dev")
	rel.stands("a-rr-2", app.NeededRequest{State: "WITHDRAWN"})
	f.requestMoved("a-rr-2")
	if got := newest(f.said(one)); !strings.Contains(got, "no longer holds the ticket out of the queue — reassess whether it can proceed, or set a new need and give it back.") {
		t.Fatal(got)
	}
	if s := str(f.must(200, "GET", "/work/"+one, f.admin, nil), "status"); s != "READY_FOR_DEV" {
		t.Fatalf("expected pre-approved item to resume on impossible need: got %s", s)
	}

	// 3. Last open need met alongside earlier IMPOSSIBLE need: WorkNeedMet.allMet stays false, holder told, pre-approved resumes.
	needed := str(f.ticket("alpha", "Needed"), "qualifiedId")
	mixed := f.waits(m{"releaseRequest": "a-rr-1"}, m{"item": needed, "status": "DROPPED"})
	f.must(200, "PATCH", "/work/"+mixed, f.admin, m{"assignee": "ann"})
	f.ready(mixed)
	mixedID := f.idOf(f.must(200, "GET", "/work/"+mixed, f.admin, nil))
	f.set(mixedID, "status", "REFINED")
	f.set(mixedID, "pre_approved_by", "dev")
	f.env.Bus.Reset()
	f.move(200, needed, f.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})
	if got := f.metEvents(); len(got) != 1 || got[0]["allMet"] != false {
		t.Fatalf("expected allMet=false when an impossible need remains: %v", got)
	}
	if got := newest(f.said(mixed)); !strings.Contains(got, "@ann No open need holds this ticket any more (another need can no longer be met).") {
		t.Fatal(got)
	}
	if s := str(f.must(200, "GET", "/work/"+mixed, f.admin, nil), "status"); s != "READY_FOR_DEV" {
		t.Fatalf("expected mixed item to resume once last open need is met: got %s", s)
	}

	// 4. VERIFIED item: comment explicitly says release stays held until needs are changed.
	ver := f.waits(m{"releaseRequest": "a-rr-3"})
	verID := f.idOf(f.must(200, "GET", "/work/"+ver, f.admin, nil))
	f.set(verID, "status", "VERIFIED")
	rel.stands("a-rr-3", app.NeededRequest{State: "WITHDRAWN"})
	f.requestMoved("a-rr-3")
	if got := newest(f.said(ver)); !strings.Contains(got, "the release of this ticket stays held until its needs are changed.") {
		t.Fatal(got)
	}
}
