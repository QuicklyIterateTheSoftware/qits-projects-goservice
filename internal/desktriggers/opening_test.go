package desktriggers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// platform is a fake of qits-release, qits-deployments and the nodes control service for the
// opening message. An error fails its reads.
type platform struct {
	requests
	open     map[string][]app.OpenRequest
	openErr  map[string]error
	needed   map[string]*app.NeededRequest
	comments map[string][]app.RequestComment
	// commentErr fails the comments; heldErr and targetErr their lists.
	commentErr, heldErr, targetErr error
	held                           []deployments.Held
	targets                        []nodescontrol.Node
	// hangs: the held deployments do not answer in time.
	hangs bool
	// branches is the delivery ledger; ledgerErr fails it.
	branches  []app.ListedBranch
	ledgerErr error
}

func (p *platform) ItemBranches(_ context.Context, branch string) ([]app.ListedBranch, error) {
	var out []app.ListedBranch
	for _, b := range p.branches {
		if app.BranchOfItem(branch, b.Branch) {
			out = append(out, b)
		}
	}
	return out, p.ledgerErr
}

func (p *platform) RequestState(_ context.Context, _, ref string) (*app.RequestState, error) {
	return p.known[ref], p.err
}

func (p *platform) OpenRequests(_ context.Context, project string) ([]app.OpenRequest, error) {
	return p.open[project], p.openErr[project]
}

func (p *platform) NeededRequest(_ context.Context, ref string) (*app.NeededRequest, error) {
	if ref == "qits-ci-rr-9" {
		return nil, errBoom
	}
	return p.needed[ref], nil
}

func (p *platform) RequestComments(_ context.Context, ref string) ([]app.RequestComment, error) {
	return p.comments[ref], p.commentErr
}

func (p *platform) HeldDeployments(ctx context.Context) ([]deployments.Held, error) {
	if p.hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return p.held, p.heldErr
}

func (p *platform) Nodes(context.Context) ([]nodescontrol.Node, error) {
	return p.targets, p.targetErr
}

// opened is a fixture with the desk's project and another one, and a platform
// where nothing is open.
func opened(t *testing.T) (*fixture, *platform, *testkit.Workspaces) {
	f := setup(t)
	f.project("p1", "qits")
	f.project("p2", "shop")
	p := &platform{requests: requests{known: map[string]*app.RequestState{}}, open: map[string][]app.OpenRequest{},
		openErr: map[string]error{}, needed: map[string]*app.NeededRequest{}, comments: map[string][]app.RequestComment{}}
	f.env.Deps.Releases, f.env.Deps.Deployments, f.env.Deps.Nodes = p, p, p
	ws := f.env.Deps.Workspaces.(*testkit.Workspaces)
	return f, p, ws
}

func (f *fixture) opening() string {
	f.t.Helper()
	m, err := f.s.Opening(bg, "p1")
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// has checks that the message holds each text.
func has(t *testing.T, msg string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(msg, s) {
			t.Errorf("no %q in:\n%s", s, msg)
		}
	}
}

func hasNot(t *testing.T, msg string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(msg, s) {
			t.Errorf("%q in:\n%s", s, msg)
		}
	}
}

// work makes an item of the project.
func (f *fixture) work(id, project string, number int, archetype, status, title string) {
	f.t.Helper()
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, blocked, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $1, $2, $6, false, now(), now())`, id, project, archetype, number, title, status)
}

func (f *fixture) comment(entity, author, body string, at time.Time) {
	f.t.Helper()
	f.exec(`insert into entity_comment (id, entity_id, author, body, created_at, updated_at) values (gen_random_uuid()::text, $1, $2, $3, $4, $4)`,
		entity, author, body, at)
}

// stored is a line of the desk's window in this state.
func (f *fixture) stored(window, state, id, source, ref, label, cause string, at time.Time, dropped any) {
	f.t.Helper()
	window, id = desktriggers.NameUUID(window), desktriggers.NameUUID(id)
	f.exec(`insert into desk_trigger_window (id, project_id, opened_at, closed_at, state, attempts) values ($1, 'p1', $2, $2, $3, 1)
		on conflict do nothing`, window, at, state)
	f.exec(`insert into desk_trigger_event (id, window_id, source, item_ref, label, cause, event_id, occurred_at, admitted_at, project_id, dropped_reason)
		values ($1, $2, $3, $4, $5, $6, $9, $7, $7, 'p1', $8)`, id, window, source, ref, label, cause, at, dropped, id)
}

const openingIntro = "Your conversation is new. Run qits help guide first: your brief is there. This is everything that is open for you."

const nothingOpen = `Held deployments: none.

Held release requests that are not released yet: none.

Needs your approval: none.

Release requests that failed, with no active agent told: none.

Release requests that stopped moving: none.

Comments to @desk without an answer: none.

Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read): none.

Your open waits: none.

Blocked items: none.

Open issues you filed: none.

Agents without a turn for 30 minutes or more: none.

Items in work without a holder: none.

Nodes in maintenance: none.`

// A section with nothing says so, so that the desk sees it was looked at.
func TestTheOpeningWithNothingOpen(t *testing.T) {
	f, _, _ := opened(t)
	f.exec("update project set delivery_enabled = false")
	got := f.opening()
	has(t, got, "What a new conversation of the delivery desk is told · guide "+guide.RenderHash(bg, f.env.Deps, "desk")+"\n"+openingIntro+"\n\n"+
		nothingOpen+"\n\nRead the ticket behind a line before you act on it. A hold stays until its ticket says that it may go. Then do one whole pass of the delivery loop.")
	hasNot(t, got, "Desk trigger ")
}

// everything fills every section.
func everything(t *testing.T) (*fixture, *platform) {
	f, p, ws := opened(t)
	ago := func(d time.Duration) time.Time { return f.now.Add(-d) }
	yes := true

	people := testkit.NewHolders("dana")
	people.AddAgent(workspaces.LiveAgent{Name: "Release runner"})
	f.env.Deps.Assignees = people.Directory()
	runner := testkit.HolderID("Release runner")

	hold := func(by, agent, reason string) *app.DeployHold {
		return &app.DeployHold{By: by, ByAgentID: agent, Reason: reason}
	}
	p.held = []deployments.Held{
		{ID: "dep-1", Application: "qits-ci", Version: "2026.1208.1", Environment: "dev", Project: "qits", ReleaseRequest: "qits-ci-rr-1",
			AutoResolve: &deployments.AutoResolve{ReleaseRequest: "qits-idp-rr-3", State: "WAITING"}},
		{ID: "dep-2", Application: "qits-ci", Variant: "runner", Version: "2026.1208.1", Environment: "dev", Project: "qits", ReleaseRequest: "qits-ci-rr-1",
			AutoResolve: &deployments.AutoResolve{ReleaseRequest: "qits-idp-rr-3", Follows: "qits-idp-rr-4", State: "WAITING"}},
		{ID: "dep-3", Application: "shop-app", Version: "7", Environment: "dev", Project: "shop", ReleaseRequest: "shop-app-rr-2",
			AutoResolve: &deployments.AutoResolve{Toggle: "shop.new-cart", Value: &yes, State: "WAITING"}},
		{ID: "dep-4", Application: "qits-dns", Version: "8", Environment: "dev", Project: "qits", ReleaseRequest: "qits-ci-rr-9",
			AutoResolve: &deployments.AutoResolve{ReleaseRequest: "qits-x-rr-1", State: "IMPOSSIBLE", Detail: "it was withdrawn"}},
		{ID: "dep-5", Application: "qits-old", Version: "9", Environment: "dev", Project: "qits"},
	}
	p.needed["qits-ci-rr-1"] = &app.NeededRequest{Hold: hold("dana", "", "the idp must be\nlive first.")}
	p.needed["shop-app-rr-2"] = &app.NeededRequest{Hold: hold("tok-agent-77", runner, "")}
	p.open["qits"] = []app.OpenRequest{
		{QualifiedID: "qits-dns-rr-5", State: "PENDING", Hold: hold(testkit.HolderID("dana"), "", "wait for the window")},
		{QualifiedID: "qits-dns-rr-4", State: "RELEASED", Hold: hold("dana", "", "started long ago")},
		{QualifiedID: "qits-dns-rr-3", State: "OBSOLETE", Hold: hold("dana", "", "superseded")},
		{QualifiedID: "qits-dns-rr-2", State: "FINALIZED", Hold: hold("dana", "", "done")},
		{QualifiedID: "qits-dns-rr-6", State: "FAILED"},
		{QualifiedID: "qits-dns-rr-7", State: "PENDING"},
	}
	p.open["shop"] = []app.OpenRequest{{QualifiedID: "shop-app-rr-3", State: "PENDING"}}
	open := []app.RequirementState{{ID: "manual-review"}, {ID: "agent-review", Satisfied: true}}
	p.known["shop-app-rr-3"] = &app.RequestState{State: "PENDING", MergedSha: "5eed5eedabc", Requirements: open}
	p.known["qits-dns-rr-5"] = &app.RequestState{State: "PENDING", MergedSha: "0ddba11abcd", Requirements: open}
	p.known["qits-dns-rr-6"] = &app.RequestState{State: "FAILED", MergedSha: "5eed5eedabc"}
	p.known["qits-dns-rr-7"] = &app.RequestState{State: "PENDING", MergedSha: "5eed5eedabc"}

	f.stored("w-told", "DELIVERED", "l1", "approval-needed", "shop-app-rr-3", `waits on manual-review: "a person approves"`, "fold 5eed5eed", ago(5*time.Hour), nil)
	f.stored("w-new", "OPEN", "l9", "approval-needed", "shop-app-rr-3", "waits on manual-review: found over", "fold 5eed5eed", ago(time.Hour), "resolved")
	f.stored("w-told", "DELIVERED", "l2", "approval-needed", "shop-app-rr-3", "waits on agent-review", "fold 5eed5eed", ago(5*time.Hour), nil)
	f.stored("w-told", "DELIVERED", "l3", "approval-needed", "qits-dns-rr-5", "waits on manual-review: moved on", "fold 5eed5eed", ago(5*time.Hour), nil)
	f.stored("w-told", "DELIVERED", "l4", "approval-needed", "qits-gone-rr-1", "waits on manual-review: closed", "fold 5eed5eed", ago(5*time.Hour), nil)
	f.stored("w-told", "DELIVERED", "l5", "request-failed", "qits-dns-rr-6", "FAILED: the older failure", "fold 5eed5eed", ago(6*time.Hour), nil)
	f.stored("w-new", "OPEN", "l6", "request-failed", "qits-dns-rr-6", `FAILED: "the build failed"`, "fold 5eed5eed", ago(time.Hour), nil)
	f.stored("w-told", "DELIVERED", "l7", "request-stalled", "qits-dns-rr-7", "PENDING for 3 h", "fold 5eed5eed", ago(3*time.Hour), nil)
	f.stored("w-told", "DELIVERED", "l8", "review-mentioned", "qits-dns-rr-7", "x", "", ago(3*time.Hour), nil)

	f.work("e-asked", "p2", 4, "TICKET", "IMPLEMENTING", "Sell more")
	f.comment("e-asked", "dana", "@desk first?", ago(4*time.Hour))
	f.comment("e-asked", "tok-desk-1", "answered", ago(3*time.Hour))
	f.comment("e-asked", "dana", "and now, @desk?", ago(2*time.Hour))
	f.work("e-answered", "p1", 5, "TICKET", "IMPLEMENTING", "Answered")
	f.comment("e-answered", "dana", "@desk?", ago(4*time.Hour))
	f.comment("e-answered", "tok-agent-container-1", "yes", ago(3*time.Hour))
	f.work("e-over", "p1", 6, "TICKET", "DONE", "Over")
	f.comment("e-over", "dana", "@desk?", ago(4*time.Hour))
	f.work("e-mail", "p1", 7, "TICKET", "IMPLEMENTING", "No mention")
	f.comment("e-mail", "dana", "write to me@desktop.example", ago(4*time.Hour))
	f.work("e-self", "p1", 8, "TICKET", "IMPLEMENTING", "Its own words")
	f.comment("e-self", "tok-desk-1", "@desk notes this", ago(4*time.Hour))
	f.exec(`insert into runner_agent (project_id, name, agent_id, token_subject) values ('p1', 'desk', 'agent-desk', 'tok-agent-desk')`)
	f.work("e-elsewhere", "p1", 9, "TICKET", "IMPLEMENTING", "Answered by the runner agent")
	f.comment("e-elsewhere", "dana", "@desk?", ago(4*time.Hour))
	f.comment("e-elsewhere", "tok-agent-desk", "yes", ago(3*time.Hour))

	thread := func(id string, resolved bool, author, agent, body string, d time.Duration) app.RequestComment {
		return app.RequestComment{ThreadID: id, Resolved: resolved, Author: author, AuthorAgentID: agent, Body: body, CreatedAt: ago(d)}
	}
	p.comments["qits-dns-rr-7"] = []app.RequestComment{
		thread("thread-asked", false, "dana", "", "@desk is this safe?", 3*time.Hour),
		thread("answered-1", false, "dana", "", "@desk?", 3*time.Hour),
		thread("answered-1", false, "tok-x", "agent-desk", "it is", 2*time.Hour),
		thread("resolved-1", true, "dana", "", "@desk?", 3*time.Hour),
		thread("nobody-1", false, "dana", "", "fine", 3*time.Hour),
	}

	until := f.now.Add(24 * time.Hour)
	ws.Waits = []workspaces.DeskWait{
		{Label: "the idp release", SubjectKind: "RELEASE_REQUEST", Subject: "qits-idp-rr-3", TargetStates: []string{"FINALIZED", "FAILED"}, ExpiresAt: &until},
		{Event: "SCMRelease"}}
	long, short := ago(31*time.Minute), ago(29*time.Minute)
	ws.Live = []workspaces.LiveAgent{
		{AgentID: "a1", State: "ACTIVE", RunState: "RUNNING", Kind: "WORK", WaitingSince: &long},
		{AgentID: "a2", State: "ACTIVE", RunState: "RUNNING", Kind: "WORK", WaitingSince: &short},
		{AgentID: "a3", State: "ACTIVE", RunState: "RUNNING", Kind: "PROJECT", WaitingSince: &long},
		{AgentID: "a4", State: "ACTIVE", RunState: "STOPPED", Kind: "WORK", WaitingSince: &long},
		{AgentID: "a5", State: "ACTIVE", RunState: "RUNNING", Kind: "WORK"}}

	f.work("e-blocked", "p2", 10, "TICKET", "REFINED", "Stuck")
	f.exec(`update entity set blocked = true, blocked_reason = 'needs a decision' where id = 'e-blocked'`)
	f.work("e-blocked-over", "p1", 11, "TICKET", "DROPPED", "Stuck no more")
	f.exec(`update entity set blocked = true, blocked_reason = 'was never decided' where id = 'e-blocked-over'`)
	f.work("i-desk", "p1", 12, "ISSUE", "OPEN", "Found by the desk")
	f.work("i-dana", "p1", 13, "ISSUE", "OPEN", "Found by dana")
	f.work("i-done", "p1", 14, "ISSUE", "DONE", "Fixed")
	f.exec(`update entity set created_by = case id when 'i-dana' then 'dana' else 'tok-agent-desk' end, created_at = $1 where archetype = 'ISSUE'`, ago(time.Hour))

	busy := nodescontrol.Node{Name: "node-7"}
	busy.Maintenance = &nodescontrol.Maintenance{}
	p.targets = []nodescontrol.Node{{Name: "node-1"}, busy}
	return f, p
}

const everythingOpen = `Held deployments:
- qits-ci 2026.1208.1 (qits-ci-rr-1): "the idp must be live first."; held by dana; starts by itself when qits-idp-rr-3 is FINALIZED; start it with qits deployments requests approve --request dep-1
- qits-ci (variant runner) 2026.1208.1 (qits-ci-rr-1): "the idp must be live first."; held by dana; starts by itself when qits-idp-rr-4, which took the place of qits-idp-rr-3, is FINALIZED; start it with qits deployments requests approve --request dep-2
- shop-app 7 (shop-app-rr-2) [project shop]: no reason given; held by "Release runner"; starts by itself when toggle shop.new-cart = true; start it with qits deployments requests approve --request dep-3
- qits-dns 8 (qits-ci-rr-9): its release request could not be read, so why and by whom is not known: boom; does not start by itself any more, as it waits for what cannot be met (qits-x-rr-1 is FINALIZED): it was withdrawn; start it with qits deployments requests approve --request dep-4
- qits-old 9: its release request is not known; does not start by itself; start it with qits deployments requests approve --request dep-5

Held release requests that are not released yet:
- qits-dns-rr-5 (PENDING, not released yet): "wait for the window"; held by dana

Needs your approval:
- shop-app-rr-3 [project shop] (waits on manual-review: "a person approves"), fold 5eed5eed

Release requests that failed, with no active agent told:
- qits-dns-rr-6 (FAILED: "the build failed")

Release requests that stopped moving:
- qits-dns-rr-7 (PENDING for 3 h)

Comments to @desk without an answer:
- shop-4 [project shop] ("Sell more"; from dana, 2026-12-08T08:00:00Z)

Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read):
- qits-dns-rr-7 (review thread thread-a; from dana, 2026-12-08T07:00:00Z)

Your open waits:
- "the idp release" (waits on release request qits-idp-rr-3 for FINALIZED or FAILED, until 2026-12-09T10:00:00Z)
- a wait without a label (waits on event SCMRelease, without an end)

Blocked items:
- shop-10 [project shop] ("Stuck"): "needs a decision"

Open issues you filed:
- qits-12 ("Found by the desk"; since 2026-12-08T09:00:00Z)

Agents without a turn for 30 minutes or more: 1. List them with: qits agents list --state ACTIVE
`

func TestTheOpeningWithEverythingOpen(t *testing.T) {
	f, _ := everything(t)
	got := f.opening()
	t.Log(got)
	has(t, got, everythingOpen, "Nodes in maintenance: 1 (node-7). List them with: qits nodes list", "Read the ticket behind a line")
	if strings.Index(got, "\n\nSlots") > strings.Index(got, "Read the ticket behind") {
		t.Error("the closing sentence is last")
	}
}

// What cannot be read is said, and never looks like nothing.
func TestTheOpeningWithNothingReadable(t *testing.T) {
	f, p := everything(t)
	ws := f.env.Deps.Workspaces.(*testkit.Workspaces)
	p.heldErr, p.targetErr, ws.AgentsErr = errBoom, errBoom, errBoom
	p.openErr["qits"], p.openErr["shop"] = errBoom, errBoom
	got := f.opening()
	incomplete := "none found.\n(Incomplete, this could not be read: the release requests of qits (boom); the release requests of shop (boom). Look with: qits "
	has(t, got, "Held deployments: could not be read: boom. Look with: qits release-request list",
		"not released yet: "+incomplete, "Needs your approval: "+incomplete, "no active agent told: "+incomplete, "stopped moving: "+incomplete,
		"Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read): "+incomplete,
		"Your open waits: could not be read: boom. Look with: qits wait list --desk qits --state OPEN",
		"minutes or more: could not be read: boom.", "Nodes in maintenance: could not be read: boom.")

	// One project's requests: the other's lines stay.
	delete(p.openErr, "shop")
	has(t, f.opening(), "- shop-app-rr-3 [project shop] (waits on manual-review: \"a person approves\"), fold 5eed5eed\n(Incomplete, this could not be read: the release requests of qits (boom).")

	// The comments of a request.
	delete(p.openErr, "qits")
	p.commentErr = errBoom
	has(t, f.opening(), "Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read): none found.\n(Incomplete, this could not be read: the comments of qits-dns-rr-7 (boom).")

	// The own database, a part each time.
	for table, title := range map[string]string{"entity_comment": "Comments to @desk without an answer", "desk_trigger_event": "Needs your approval",
		"entity": "Blocked items", "runner_agent": "Open issues you filed"} {
		f.exec("alter table " + table + " rename to away")
		msg := f.opening()
		f.exec("alter table away rename to " + table)
		has(t, msg, title+": could not be read: the database of qits-projects does not answer. Look with: qits ")
		hasNot(t, msg, title+": none")
	}
}

// A service that does not answer costs its section, not the message.
func TestTheOpeningIsBoundedInTime(t *testing.T) {
	f, p := everything(t)
	desktriggers.OpeningWithin(t, 2*time.Second)
	p.hangs = true
	began := time.Now()
	has(t, f.opening(), "Held deployments: could not be read: it took too long.", `- shop-10 [project shop] ("Stuck")`)
	if took := time.Since(began); took > 10*time.Second {
		t.Fatal(took)
	}
}

// Every section is capped, says what is left out, and the whole stays far below
// the 1 MiB that qits-workspaces takes for a prompt.
func TestTheOpeningIsCapped(t *testing.T) {
	f, p, ws := opened(t)
	wide := strings.Repeat("<", 5000)
	const n = desktriggers.OpeningCap + 5
	hold := &app.DeployHold{By: wide, Reason: wide}
	for i := range n {
		ref := fmt.Sprintf("qits-a-rr-%d", i+1)
		p.held = append(p.held, deployments.Held{ID: wide, Application: wide, Variant: wide, Version: wide, Environment: fmt.Sprint(i, wide), Project: wide,
			ReleaseRequest: ref, AutoResolve: &deployments.AutoResolve{ReleaseRequest: wide, Follows: wide, State: "IMPOSSIBLE", Detail: wide}})
		p.needed[ref] = &app.NeededRequest{Hold: hold}
		p.open["shop"] = append(p.open["shop"], app.OpenRequest{QualifiedID: ref, State: "PENDING", Hold: hold})
		p.comments[ref] = []app.RequestComment{{ThreadID: wide, Author: wide, Body: "@desk?", CreatedAt: f.now}}
		p.known[ref] = &app.RequestState{State: "PENDING", MergedSha: "5eed5eed", Requirements: []app.RequirementState{{ID: wide}}}
		for _, source := range []string{"approval-needed", "review-mentioned"} {
			f.stored("w", "DELIVERED", source+ref, source, ref, "waits on "+wide, "fold 5eed5eed", f.now, nil)
		}
		ws.Waits = append(ws.Waits, workspaces.DeskWait{Label: wide, SubjectKind: wide, Subject: wide, TargetStates: []string{wide, wide}})
		target := nodescontrol.Node{Name: wide}
		target.Maintenance = &nodescontrol.Maintenance{}
		p.targets = append(p.targets, target)
		id := fmt.Sprintf("e-%d", i)
		f.work(id, "p1", i+1, "TICKET", "IMPLEMENTING", strings.Repeat("<", 250))
		f.exec("update entity set blocked = true, blocked_reason = $2 where id = $1", id, strings.Repeat("<", 1000))
		f.comment(id, "dana", "@desk?", f.now)
		f.work("i"+id, "p1", 100+i, "ISSUE", "OPEN", strings.Repeat("<", 250))
		f.exec("update entity set created_by = 'tok-desk-1' where id = $1", "i"+id)
	}
	got := f.opening()
	for _, section := range []string{"Held deployments", "Held release requests that are not released yet", "Needs your approval", "Comments to @desk without an answer",
		"Review comments to @desk without an answer (read them with qits release-request comments --request <id> --include-read)", "Your open waits", "Blocked items", "Open issues you filed"} {
		_, rest, _ := strings.Cut(got, "\n\n"+section+":")
		rest, _, _ = strings.Cut(rest, "\n\n")
		if lines := strings.Count(rest, "\n- "); lines != desktriggers.OpeningCap || !strings.Contains(rest, "\n(5 more left out. All: qits ") {
			t.Errorf("%s: %d lines, %q", section, lines, rest[max(0, len(rest)-200):])
		}
	}
	has(t, got, " and 5 more). List them with: qits nodes list")
	body, _ := json.Marshal(map[string]string{"text": got})
	t.Log("bytes:", len(got), "as JSON:", len(body))
	if len(body) > 1<<20 {
		t.Fatal("qits-workspaces refuses it")
	}
}

// An agent that wrote is named by the item it works on.
func TestTheOpeningNamesTheAgentThatAsks(t *testing.T) {
	f, p, ws := opened(t)
	f.work("e-1", "p1", 1, "TICKET", "IMPLEMENTING", "Asked")
	f.work("e-2", "p1", 2, "TICKET", "IMPLEMENTING", "Asks")
	f.comment("e-1", "tok-workspace-agent-x", "@desk?", f.now)
	f.exec("update entity_comment set author_work_id = 'e-2'")
	agent, nobody := testkit.HolderID("gone"), testkit.HolderID("nobody")
	ws.Works = map[string]string{agent: "e-2"}
	p.open["qits"] = []app.OpenRequest{{QualifiedID: "qits-a-rr-1", State: "PENDING", Hold: &app.DeployHold{By: "tok-x", ByAgentID: agent}},
		{QualifiedID: "qits-a-rr-2", State: "PENDING", Hold: &app.DeployHold{By: nobody}}}
	has(t, f.opening(), "- qits-1 (\"Asked\"; from qits-2's agent, ", "qits-a-rr-1 (PENDING, not released yet): no reason given; held by qits-2's agent\n",
		"qits-a-rr-2 (PENDING, not released yet): no reason given; held by somebody")
}

// Reading the message sends nothing and writes nothing.
func TestReadingTheOpeningChangesNothing(t *testing.T) {
	f, _ := everything(t)
	rows := func() string {
		var out string
		if err := f.env.Deps.DB.QueryRow(bg, `select (select json_agg(w order by id) from desk_trigger_window w)::text ||
			(select json_agg(e order by id) from desk_trigger_event e)::text || (select count(*) from audit_entry)::text`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := rows()
	f.opening()
	if rows() != before || len(f.p.prompts) != 0 || f.s.Woken() {
		t.Fatal("something changed", f.p.prompts)
	}
	if m, err := f.s.Opening(bg, "p2"); m != "" || err != nil {
		t.Fatal("another project has no desk", m, err)
	}
	if _, err := f.s.Opening(bg, "nope"); err == nil {
		t.Fatal("an unknown project")
	}
}

func (f *fixture) owe(project, session string) bool {
	f.t.Helper()
	owed, err := desktriggers.OweOpening(bg, f.q(), project, session, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return owed
}

// One conversation gets one opening message, and one that nobody took serves
// the next conversation too.
func TestAnOpeningIsOwedOnce(t *testing.T) {
	f, _, _ := opened(t)
	if !f.owe("p1", "s-1") || f.owe("p1", "s-1") || f.owe("p1", "s-2") || f.owe("p2", "s-3") {
		t.Fatal("s-1 alone is owed one")
	}
	f.p.busy = true
	f.pass(0)
	if w := f.only("p1"); w.State != "OWED" || len(f.p.prompts) != 0 {
		t.Fatal("a desk that is not up is not told", w.State)
	}
	f.p.busy = false
	f.p.reading.TakenAt = &f.now
	f.pass(0)
	w := f.only("p1")
	if w.State != "DELIVERED" || len(f.p.prompts) != 1 || *w.Message != f.p.prompts[0] {
		t.Fatal(w.State, f.p.prompts)
	}
	if !strings.HasPrefix(f.p.prompts[0], "<q.n>\nDesk trigger "+w.ID+" · guide "+guide.RenderHash(bg, f.env.Deps, "desk")+"\n"+openingIntro+"\n\nHeld deployments: none.") ||
		!strings.HasSuffix(f.p.prompts[0], "\n</q.n>") {
		t.Fatal(f.p.prompts[0])
	}
	if f.owe("p1", "s-1") || len(f.windows("p1")) != 1 {
		t.Fatal("s-1 got it before")
	}
	if !f.owe("p1", "s-4") {
		t.Fatal("the next conversation is owed one")
	}
	f.exec("delete from desk_trigger_window")
	f.exec("update project set delivery_enabled = false where id = 'p1'")
	if f.owe("p1", "s-5") {
		t.Fatal("delivery is off")
	}
}

// The opening goes first, composed when it is sent; what waited follows.
func TestTheOpeningGoesFirst(t *testing.T) {
	f, p, _ := opened(t)
	f.stored("w-old", "OWED", "l1", "work-verified", "qits-3", "Older", "", f.now.Add(-time.Hour), nil)
	f.on("EntityTransitioned", verified("p1", 5, "Newer", "dana"))
	f.owe("p1", "s-1")
	p.targets = []nodescontrol.Node{{Name: "node-7"}}
	p.targets[0].Maintenance = &nodescontrol.Maintenance{} // after it was owed
	f.p.reading.TakenAt = &f.now                           // it takes each at once
	for range 6 {
		f.pass(2 * time.Minute)
	}
	if len(f.p.prompts) != 3 {
		t.Fatal(len(f.p.prompts), f.p.prompts)
	}
	has(t, f.p.prompts[0], "Your conversation is new.", "Nodes in maintenance: 1 (node-7)")
	has(t, f.p.prompts[1], `qits-3 ("Older")`)
	has(t, f.p.prompts[2], `qits-5 ("Newer"`)
}

// A message that did not get through is composed anew for the next attempt.
func TestTheOpeningIsComposedForEveryAttempt(t *testing.T) {
	f, p, _ := opened(t)
	f.owe("p1", "s-1")
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: "no"}
	f.pass(0)
	if w := f.only("p1"); w.State != "OWED" {
		t.Fatal(w.State)
	}
	p.heldErr = errors.New("qits-deployments is away")
	f.pass(5 * time.Minute)
	if len(f.p.prompts) != 2 {
		t.Fatal(f.p.prompts)
	}
	has(t, f.p.prompts[1], "Held deployments: could not be read: qits-deployments is away.")
}

// section is the section of the message that starts with the title.
func section(t *testing.T, msg, title string) string {
	t.Helper()
	_, rest, ok := strings.Cut(msg, "\n\n"+title+":")
	if !ok {
		t.Fatalf("no section %q in:\n%s", title, msg)
	}
	rest, _, _ = strings.Cut(rest, "\n\n")
	return title + ":" + rest
}

func is(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// An item's title is cut at 80 characters.
func TestTheOpeningCutsTitles(t *testing.T) {
	f, _, _ := opened(t)
	f.work("e-1", "p1", 1, "TICKET", "IMPLEMENTING", strings.Repeat("ä", 81))
	f.comment("e-1", "dana", "@desk?", f.now.Add(-time.Hour))
	f.exec("update entity set blocked = true, blocked_reason = 'stuck'")
	title := strings.Repeat("ä", 79) + "…"
	got := f.opening()
	has(t, got, `- qits-1 ("`+title+`"; from dana, `, `- qits-1 ("`+title+`"): "stuck"`)
}

// A comment to @desk is listed for 24 hours; the older ones are counted.
func TestTheOpeningListsOnlyNewComments(t *testing.T) {
	const title = "Comments to @desk without an answer"
	f, _, _ := opened(t)
	n := 0
	asked := func(status string, ago time.Duration) {
		n++
		id := fmt.Sprintf("e-%d", n)
		f.work(id, "p1", n, "TICKET", status, "Asked")
		f.comment(id, "dana", "@desk?", f.now.Add(-ago))
	}
	asked("VERIFIED", time.Hour)
	asked("VERIFIED", 48*time.Hour)
	is(t, section(t, f.opening(), title), title+": none.")

	asked("IMPLEMENTING", 24*time.Hour+time.Second)
	is(t, section(t, f.opening(), title), title+": none of the last 24 hours.\n"+
		"(1 older than 24 hours is not listed; most only report something. All messages: qits projects desk triggers --limit 100)")

	asked("IMPLEMENTING", 24*time.Hour) // the edge is listed
	asked("REPORTED", 72*time.Hour)
	got := section(t, f.opening(), title)
	t.Log(got)
	is(t, got, title+":\n- qits-4 (\"Asked\"; from dana, 2026-12-07T10:00:00Z)\n"+
		"(2 older than 24 hours are not listed; most only report something. All messages: qits projects desk triggers --limit 100)")

	// The cap is for the listed ones.
	for range desktriggers.OpeningCap {
		asked("IMPLEMENTING", time.Hour)
	}
	got = section(t, f.opening(), title)
	if strings.Count(got, "\n- ") != desktriggers.OpeningCap {
		t.Error(got)
	}
	has(t, got, "\n(1 more left out. All: qits projects desk triggers --limit 100)\n(2 older than 24 hours are not listed;")
}

// Items that others work on have a line of their own.
func TestTheOpeningTellsWhoseItemsAreWithoutAHolder(t *testing.T) {
	const title = "Items in work without a holder"
	const commands = ". List them with: qits work orphaned --project <slug> (their holder is gone), and qits work list --project <slug> " +
		"--status IMPLEMENTING, also IMPLEMENTED and VERIFYING (epics and tickets that are not blocked and whose ASSIGNEE is -)"
	f, p, _ := opened(t)
	for i := range 4 {
		f.work(fmt.Sprintf("e-%d", i+1), "p1", i+1, "TICKET", "IMPLEMENTING", "Unheld")
	}
	at := func(branch, step string) {
		p.branches = append(p.branches, app.ListedBranch{ProjectSlug: "p", Repository: "r", Branch: branch, Row: app.WrapperRow{Step: step}})
	}
	at("external/qits-3", "WITHDRAWN")
	is(t, section(t, f.opening(), title), title+": 4 (qits-1, qits-2, qits-3, qits-4)"+commands)
	at("external/qits-1-api", "LIVE")
	at("external/qits-2", "PUSHED")
	got := section(t, f.opening(), title)
	t.Log(got)
	is(t, got, title+": 2 (qits-3, qits-4)"+commands+"\n"+
		title+" that others work on, on an external/ branch: 2 (qits-1, qits-2). Start nothing on them and ask nobody to resume them.")
	at("external/qits-3", "LIVE")
	at("external/qits-4", "LIVE")
	is(t, section(t, f.opening(), title), title+": none.\n"+
		title+" that others work on, on an external/ branch: 4 (qits-1, qits-2, qits-3, qits-4). Start nothing on them and ask nobody to resume them.")

	p.ledgerErr = errBoom
	got = section(t, f.opening(), title)
	has(t, got, title+": could not be read: qits-release does not answer. Look with: qits work orphaned")
	hasNot(t, got, "none", "others work on")
}
