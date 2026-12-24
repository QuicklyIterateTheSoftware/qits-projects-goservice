package desk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

var bg = context.Background()

// logs is a log that keeps every line.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type fixture struct {
	t      *testing.T
	env    *testkit.Env
	svc    *desk.Service
	q      *store.Queries
	tokens *testkit.Tokens
	leases *testkit.Leases
	log    *logs
	admin  string
}

// owned configures the desks as owned: a lease client, a domain, an image.
func owned(f *fixture) func(*app.Deps) {
	return func(d *app.Deps) {
		d.Config.Domain = "example.test"
		d.Config.Desk.AgentImageRepo = "registry.qits.example.test/qits/workspace"
		d.Config.Desk.AgentImageVersion = "2026.1207.1"
		d.Config.Desk.DaemonAPIToken = "qits-projects-daemon"
		d.Config.Desk.DaemonAPIPort = 13338
		d.Config.Desk.HooksPort = 13337
		d.Config.Desk.User = "1000"
		d.Config.Desk.Memory = "2g"
		d.Config.Desk.OomScoreAdj = 800
		d.Config.Desk.ConfigurationPath = "/tmp/qits/agent-configuration.json"
		d.Config.Desk.TrustAnchors = "-----BEGIN CERTIFICATE-----"
		d.Desk.(*desk.Service).Leases = f.leases
	}
}

// setup runs the service with project p-alpha (slug alpha); the desks are
// not owned unless a configure says so.
func setup(t *testing.T, configure ...func(f *fixture) func(*app.Deps)) *fixture {
	t.Helper()
	f := &fixture{t: t, tokens: &testkit.Tokens{}, leases: &testkit.Leases{}, log: &logs{}}
	f.env = testkit.StartWith(t, func(d *app.Deps) {
		d.Config.Domain = "example.test"
		d.Tokens = f.tokens
		d.Log = slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		for _, c := range configure {
			c(f)(d)
		}
	})
	f.svc = f.env.Deps.Desk.(*desk.Service)
	f.svc.SetPoll(time.Millisecond)
	f.svc.SetStarted(time.Time{}) // a process long up; a new one is its own test's
	f.q = store.New(f.env.Deps.DB)
	if err := f.q.InsertProject(bg, store.InsertProjectParams{ID: "p-alpha", Name: "alpha", Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	f.admin = f.env.Idp.Person(t, "qits:admin")
	return f
}

func (f *fixture) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(bg, query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) call(method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return code, out
}

func (f *fixture) must(want int, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	if code != want {
		f.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, code, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// container is the agent-container answer's container.
func (f *fixture) container(method, path string) map[string]any {
	f.t.Helper()
	return f.must(200, method, "/projects/p-alpha/agent-container"+path, f.admin, nil)["container"].(map[string]any)
}

func (f *fixture) row() store.FrontDesk {
	f.t.Helper()
	row, err := f.q.GetFrontDesk(bg, "p-alpha")
	if err != nil {
		f.t.Fatal(err)
	}
	return row
}

// deskToken is a delivery desk's token bound to project.
func (f *fixture) deskToken(project string) string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"sub": "tok-desk-" + project, "project": project}, "qits:desk", "qits:desk-admin")
}

// only one lease is ever live per desk.
func (f *fixture) lease() string {
	f.t.Helper()
	row := f.row()
	if row.LeaseID == nil {
		f.t.Fatal("the desk holds no lease")
	}
	return *row.LeaseID
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestAContainerAbsentQueuedStoppedRemoved(t *testing.T) {
	f := setup(t)
	want := map[string]any{"runtimeStatus": "ABSENT", "daemonConnected": false, "daemonVersion": nil,
		"pinnedDaemonVersion": nil, "daemonVersionStale": false, "failureDetail": nil, "targetId": nil, "targetName": nil,
		"lifecycle": "ON_DEMAND", "queuedAt": nil}
	if got := f.container("GET", ""); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("an absent desk: %v", got)
	}
	// No desk to stop: still absent.
	if got := f.container("POST", "/stop"); got["runtimeStatus"] != "ABSENT" {
		t.Fatal(got)
	}
	// Not owned: a wanted desk waits, and nothing is leased.
	ensured := f.container("POST", "/ensure")
	if ensured["runtimeStatus"] != "QUEUED" || ensured["failureDetail"] != "no qits-system is configured to grant a desk slot" ||
		ensured["queuedAt"] == nil {
		t.Fatal(ensured)
	}
	if f.leases.Created != 0 {
		t.Fatal("a desk this service does not own was leased")
	}
	if !slices.Contains(f.tokens.Minted, desk.KindSession) {
		t.Fatal("the session token is minted with the row", f.tokens.Minted)
	}
	if got := f.container("POST", "/stop"); got["runtimeStatus"] != "STOPPED" || got["queuedAt"] != nil || got["failureDetail"] != nil {
		t.Fatal("a stopped desk forgets its wait", got)
	}
	session := *f.row().SessionTokenID
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if got := f.container("GET", ""); got["runtimeStatus"] != "ABSENT" {
		t.Fatal(got)
	}
	if !slices.Contains(f.tokens.Deleted, session) {
		t.Fatal("removing the desk revokes its tokens", f.tokens.Deleted)
	}
	// Removing what is gone is quiet.
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
}

// The container answers the name of its target beside the id (qits-4930); a
// name that cannot be read is null, and the desk is answered all the same.
func TestAContainerNamesItsTarget(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	const lab = "0194c0de-0000-7000-8000-0000000000aa"
	is := func(got map[string]any, name any) {
		t.Helper()
		if v, has := got["targetName"]; got["targetId"] != lab || v != name || !has {
			t.Fatal(got)
		}
	}
	f.leases.Machines = []systemleases.Target{{ID: "another", Name: "far"}, {ID: lab, Name: "lab"}}
	f.sql("update front_desk set target_id = $1", lab)
	is(f.container("GET", ""), "lab")
	is(f.container("POST", "/ensure"), "lab")
	f.leases.Machines = f.leases.Machines[:1]
	is(f.container("GET", ""), nil)
	f.leases.Err = errors.New("down")
	is(f.container("GET", ""), nil)
}

func TestAContainerRefusals(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"", "/ensure", "/stop"} {
		method := "POST"
		if path == "" {
			method = "GET"
		}
		if code, body := f.call(method, "/projects/p-nope/agent-container"+path, f.admin, nil); code != 404 ||
			body["message"] != "Project not found: p-nope" {
			t.Fatal(method, path, code, body)
		}
	}
	if code, _ := f.call("DELETE", "/projects/p-nope/agent-container", f.admin, nil); code != 404 {
		t.Fatal(code)
	}
	f.sql("insert into project (id, name, slug) values ('p-noslug', 'noslug', '')")
	if code, body := f.call("GET", "/projects/p-noslug/agent-container", f.admin, nil); code != 409 ||
		!strings.Contains(body["message"].(string), "has no slug") {
		t.Fatal(code, body)
	}
	f.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-alpha'")
	code, body := f.call("POST", "/projects/p-alpha/agent-container/stop", f.admin, nil)
	if code != 409 || body["error"] != "FRONT_DESK_ALWAYS_ON" {
		t.Fatal(code, body)
	}
}

// The delivery desk acts only in its own project (Java AgentAccess.requireDeskProject) on
// ensure, stop and remove.
func TestTheDeskIsBoundToItsProject(t *testing.T) {
	f := setup(t)
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	other := f.deskToken("p-beta")
	for _, c := range []struct{ method, path string }{{"POST", "/ensure"}, {"POST", "/stop"}, {"DELETE", ""}} {
		if code, body := f.call(c.method, "/projects/p-alpha/agent-container"+c.path, other, nil); code != 403 ||
			body["message"] != "The delivery desk may act only in its own project, and this belongs to another." {
			t.Fatal(c, code, body)
		}
	}
	f.must(200, "POST", "/projects/p-beta/agent-container/ensure", other, nil)
	// The project is read before the binding (Java AgentContainerController.requireDeskProject):
	// another project's unknown id is a 404.
	if code, _ := f.call("POST", "/projects/p-nope/agent-container/ensure", other, nil); code != 404 {
		t.Fatal(code)
	}
}

// The read binds the desk and an agent to their project too, and every door binds a
// qits:desk-admin token without qits:desk (Java AgentAccess.requireCallerProject, qits-3454).
func TestTheContainerDoorsBindEveryCallerButThePlatformWide(t *testing.T) {
	f := setup(t)
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	if code, body := f.call("GET", "/projects/p-alpha/agent-container", f.deskToken("p-beta"), nil); code != 403 ||
		body["message"] != "The delivery desk may act only in its own project, and this belongs to another." {
		t.Fatal(code, body)
	}
	agent := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-agent", "project": "p-beta"}, "qits:agent")
	if code, body := f.call("GET", "/projects/p-alpha/agent-container", agent, nil); code != 403 ||
		body["message"] != "This token may act only in its own project, and this belongs to another." {
		t.Fatal(code, body)
	}
	f.must(200, "GET", "/projects/p-beta/agent-container", agent, nil)
	deskAdmin := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-da", "project": "p-beta"}, "qits:agent", "qits:desk-admin")
	for _, c := range []struct{ method, path string }{{"GET", ""}, {"POST", "/ensure"}, {"POST", "/stop"}, {"DELETE", ""}} {
		if code, _ := f.call(c.method, "/projects/p-alpha/agent-container"+c.path, deskAdmin, nil); code != 403 {
			t.Fatal(c, code)
		}
	}
	f.must(200, "GET", "/projects/p-beta/agent-container", deskAdmin, nil)
}

func TestAnOwnedDeskIsLeased(t *testing.T) {
	f := setup(t, owned)
	ensured := f.container("POST", "/ensure")
	if ensured["runtimeStatus"] != "QUEUED" || ensured["pinnedDaemonVersion"] != "2026.1207.1" || ensured["failureDetail"] != nil {
		t.Fatal(ensured)
	}
	id := f.lease()
	spec := f.leases.Spec(id)
	if spec.Image != "registry.qits.example.test/qits/workspace:2026.1207.1" || spec.User != "1000" ||
		spec.Limits == nil || spec.Limits.Memory != "2g" || *spec.Limits.OomScoreAdj != 800 {
		t.Fatalf("the spec: %v %+v", spec, spec.Limits)
	}
	row := f.row()
	if spec.Env["QITS_TOKEN"] != *row.TokenValue || spec.Env["QITS_TOKEN_SUBJECT"] != *row.TokenSubject ||
		spec.Env["QITS_PROJECTS_DAEMON_URL"] != "wss://projects.qits.example.test/projects/daemon/p-alpha" ||
		spec.Env["QITS_TRUST_ANCHORS"] != "-----BEGIN CERTIFICATE-----" || spec.Env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION"] == "" {
		t.Fatalf("the spec's env: %v", spec.Env)
	}
	if strings.Contains(string(row.SpecJson), "BEGIN CERTIFICATE") || row.SpecHash == nil {
		t.Fatal("the trust anchors stay out of the hashed spec")
	}
	// A second ensure leases nothing more.
	f.container("POST", "/ensure")
	if f.leases.Created != 1 {
		t.Fatal(f.leases.Created)
	}
	// The lease runs: the keeper reads it.
	f.leases.Set(id, systemleases.Running, "")
	f.svc.Pass(bg)
	got := f.container("GET", "")
	if got["runtimeStatus"] != "RUNNING" || got["queuedAt"] != nil {
		t.Fatal(got)
	}
	// Stopping ends the lease and forgets the desk token.
	token := *f.row().TokenID
	if got := f.container("POST", "/stop"); got["runtimeStatus"] != "STOPPED" {
		t.Fatal(got)
	}
	if !slices.Contains(f.leases.Ended, id) || !slices.Contains(f.tokens.Deleted, token) || f.row().LeaseID != nil {
		t.Fatal("stopping ends the lease", f.leases.Ended, f.tokens.Deleted)
	}
	// A lease qits-system will not end stays, and the keeper asks again.
	f.container("POST", "/ensure")
	f.leases.Err = errors.New("down")
	f.container("POST", "/stop")
	if f.row().LeaseID == nil || !strings.Contains(f.log.String(), "could not end the desk's lease") {
		t.Fatal("the lease stays")
	}
	// One qits-system no longer knows has ended.
	f.leases.Err = nil
	delete(f.leases.Leases, f.lease())
	f.container("POST", "/stop")
	if f.row().LeaseID != nil {
		t.Fatal("a lease qits-system does not know is ended")
	}
}

func TestTheLeaseStatesReachTheDesk(t *testing.T) {
	f := setup(t, owned)
	f.leases.Detail = "no target has a free DESK slot"
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || got["failureDetail"] != "no target has a free DESK slot" {
		t.Fatal(got)
	}
	id := f.lease()
	f.leases.Set(id, systemleases.Granted, "")
	f.svc.Pass(bg)
	if got := f.container("GET", ""); got["runtimeStatus"] != "PROVISIONING" {
		t.Fatal(got)
	}
	f.leases.Set(id, systemleases.Ending, "")
	f.svc.Pass(bg)
	if got := f.container("GET", ""); got["runtimeStatus"] != "PROVISIONING" {
		t.Fatal("an ending lease of a wanted desk", got)
	}
	// A failed lease fails the desk, ends the lease and gives back the token; nothing is leased
	// again until the failure is cleared.
	token := *f.row().TokenID
	f.leases.Set(id, systemleases.Failed, "")
	f.svc.Pass(bg)
	got := f.container("GET", "")
	if got["runtimeStatus"] != "FAILED" || got["failureDetail"] != "The target could not start the desk." {
		t.Fatal(got)
	}
	if !slices.Contains(f.tokens.Deleted, token) || !slices.Contains(f.leases.Ended, id) {
		t.Fatal("the failed lease is ended and its token revoked")
	}
	// The keeper clears a lease's failure, then leases again.
	f.svc.Pass(bg)
	if f.leases.Created != 2 {
		t.Fatal("a cleared failure leases again", f.leases.Created)
	}
	// An exited lease is ended; a wanted desk is leased again at once.
	id = f.lease()
	f.leases.Set(id, systemleases.Exited, "")
	f.svc.Pass(bg) // ends it
	f.svc.Pass(bg) // reads it ended
	if f.leases.Created != 3 {
		t.Fatal("an exited lease is replaced", f.leases.Created)
	}
	// A lease qits-system no longer knows has ended.
	id = f.lease()
	delete(f.leases.Leases, id)
	f.svc.Pass(bg)
	if f.leases.Created != 4 || f.lease() == id {
		t.Fatal("a vanished lease is replaced", f.leases.Created)
	}
	// A lease of no desk changes nothing.
	if f.svc.Observe(systemleases.Lease{ID: "1ea5e000-0000-4000-8000-0000000000ff", State: systemleases.Running}) {
		t.Fatal("no desk holds that lease")
	}
	if f.svc.Observe(systemleases.Lease{}) {
		t.Fatal("no lease")
	}
}

func TestALeaseThatFailsToStart(t *testing.T) {
	f := setup(t, owned)
	// qits-system refuses for good: the desk fails.
	f.leases.Err = &systemleases.Refused{Status: 400, Message: "no such slot type"}
	got := f.container("POST", "/ensure")
	if got["runtimeStatus"] != "FAILED" || got["failureDetail"] != "TARGET_REFUSED: no such slot type" {
		t.Fatal(got)
	}
	if f.row().TokenID != nil {
		t.Fatal("the unused desk token is given back")
	}
	// Not for good: the desk waits.
	f.leases.Err = &systemleases.Refused{Status: 503, Message: "qits-system is restarting"}
	got = f.container("POST", "/ensure")
	if got["runtimeStatus"] != "QUEUED" || got["failureDetail"] != "qits-system has not granted a desk slot yet: qits-system is restarting" {
		t.Fatal(got)
	}
	// No desk token: the failure says so, and the next ensure retries.
	f.leases.Err = nil
	f.tokens.Fail = true
	got = f.container("POST", "/ensure")
	if got["runtimeStatus"] != "FAILED" || got["failureDetail"] != "TOKEN_UNAVAILABLE: refused" {
		t.Fatal(got)
	}
	f.tokens.Fail = false
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || f.leases.Created != 1 {
		t.Fatal(got, f.leases.Created)
	}
}

func TestAnUnconfiguredEdge(t *testing.T) {
	f := setup(t, owned, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) { d.Config.Domain = "localhost" }
	})
	got := f.container("POST", "/ensure")
	if got["runtimeStatus"] != "FAILED" || got["failureDetail"] != desk.EdgePlaneUnconfigured || f.leases.Created != 0 {
		t.Fatal(got)
	}
	f.env.Deps.Config.Domain = "example.test"
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || f.leases.Created != 1 {
		t.Fatal("a configured edge clears the failure", got)
	}
}

func TestRemovingRetiresTheLease(t *testing.T) {
	f := setup(t, owned)
	f.svc.SetPoll(time.Millisecond)
	f.container("POST", "/ensure")
	id := f.lease()
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if !slices.Contains(f.leases.Ended, id) || !slices.Equal(f.leases.Purged, []string{"desk-p-alpha"}) {
		t.Fatal("the lease ends, then its work volume goes", f.leases.Ended, f.leases.Purged)
	}
	// A lease that will not end keeps its volume.
	f.container("POST", "/ensure")
	f.leases.Err = errors.New("down")
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if len(f.leases.Purged) != 1 {
		t.Fatal("no purge without an ended lease")
	}
	// A lease that stays ENDING past the deadline keeps its volume too.
	f.leases.Err = nil
	f.container("POST", "/ensure")
	f.leases.Linger = true
	desk.SetEndingDeadline(20 * time.Millisecond)
	t.Cleanup(func() { desk.SetEndingDeadline(time.Minute) })
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if len(f.leases.Purged) != 1 || !strings.Contains(f.log.String(), "did not end in time") {
		t.Fatal("no purge while the lease is ending")
	}
}

func TestTheSpecRollsWhenItsSettingsMove(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	id := f.lease()
	before := *f.row().SpecHash
	f.svc.Roll("p-alpha")
	if *f.row().SpecHash != before {
		t.Fatal("an unchanged spec does not roll")
	}
	f.env.Deps.Config.Desk.Memory = "4g"
	f.svc.Pass(bg)
	if f.leases.Spec(id).Limits.Memory != "4g" || *f.row().SpecHash == before {
		t.Fatal("the keeper rolls the desk onto its new spec")
	}
	f.env.Deps.Config.Desk.Memory = "8g"
	f.leases.Err = errors.New("down")
	f.svc.Roll("p-alpha")
	if f.leases.Spec(id).Limits.Memory != "4g" {
		t.Fatal("a refused roll changes nothing")
	}
}

// Without a lease client wired the keeper does nothing at all; with one
// wired, it runs a pass at once and then every interval, until its context ends.
func TestTheKeeperRunsOnlyWhenTheDesksAreOwned(t *testing.T) {
	off := setup(t)
	off.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-alpha'")
	done := make(chan struct{})
	go func() { off.svc.Keep(bg, time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the keeper of desks this service does not own returns at once")
	}
	off.svc.Pass(bg)
	if _, err := off.q.GetFrontDesk(bg, "p-alpha"); err == nil {
		t.Fatal("not owned: no pass makes a desk")
	}

	on := setup(t, owned)
	on.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-alpha'")
	on.sql("insert into project (id, name, slug) values ('p-noslug', 'noslug', '')")
	ctx, cancel := context.WithCancel(bg)
	stopped := make(chan struct{})
	go func() { on.svc.Keep(ctx, time.Millisecond); close(stopped) }()
	waitFor(t, "the keeper leases the always-on desk", func() bool {
		row, err := on.q.GetFrontDesk(bg, "p-alpha")
		return err == nil && row.LeaseID != nil
	})
	cancel()
	<-stopped
	if _, err := on.q.GetFrontDesk(bg, "p-noslug"); err == nil {
		t.Fatal("a project without a slug has no desk")
	}
	if !strings.Contains(on.log.String(), "the desk keeper runs") {
		t.Fatal("the keeper says it runs")
	}
}

func TestTheKeeperSurvivesALeaseOutage(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	f.leases.Err = errors.New("down")
	f.svc.Pass(bg)
	if !strings.Contains(f.log.String(), "could not list the leases") {
		t.Fatal(f.log.String())
	}
}

func TestDeliveryHoldsItsOwnToken(t *testing.T) {
	f := setup(t)
	f.sql("update project set delivery_enabled = true where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	row := f.row()
	if row.DeliveryTokenID == nil || row.Desired != desk.Running {
		t.Fatal("delivery wants the desk and holds a delivery token", row.Desired)
	}
	f.sql("update project set delivery_enabled = false where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	if f.row().DeliveryTokenID != nil || !slices.Contains(f.tokens.Deleted, *row.DeliveryTokenID) {
		t.Fatal("delivery off revokes the delivery token")
	}
	// No such project: nothing.
	f.env.Deps.Desks().ProjectChanged(bg, "p-nope")
}

func TestATokenThatCannotBeMinted(t *testing.T) {
	f := setup(t)
	f.tokens.Fail = true
	f.sql("update project set delivery_enabled = true where id = 'p-alpha'")
	f.env.Deps.Desks().ProjectChanged(bg, "p-alpha")
	row := f.row()
	if row.SessionTokenID != nil || row.DeliveryTokenID != nil {
		t.Fatal("no token was minted")
	}
	if !strings.Contains(f.log.String(), "could not mint the desk's session token") ||
		!strings.Contains(f.log.String(), "could not mint the desk's delivery token") {
		t.Fatal(f.log.String())
	}
}

func TestDeletingAProjectRemovesItsDesk(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	f.must(200, "DELETE", "/projects/p-alpha", f.admin, nil)
	if _, err := f.q.GetFrontDesk(bg, "p-alpha"); err == nil {
		t.Fatal("the desk went with its project")
	}
}

func TestARefinementRoomReadsTheDesk(t *testing.T) {
	f := setup(t)
	status, detail, ok := f.env.Deps.Desks().Status(bg, "p-alpha")
	if !ok || *status != "ABSENT" || detail != nil {
		t.Fatal(status, detail, ok)
	}
	if _, _, ok := f.env.Deps.Desks().Status(bg, "p-nope"); ok {
		t.Fatal("no project, no desk")
	}
	// A room's demand wants the desk up.
	f.sql("insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at) values ('p-alpha', 'e', 'r', 'l', now(), now())")
	f.env.Deps.Desks().RoomsChanged(bg, "p-alpha")
	if f.row().Desired != desk.Running {
		t.Fatal("a room in use wants the desk")
	}
}

// The spec carries the desk's token and the agent configuration document with its MCP
// credential values: it is never logged, never published and never in an error.
func TestTheSpecNeverLeaks(t *testing.T) {
	f := setup(t, owned)
	f.must(200, "PUT", "/agent-mcp-catalog/credentials/env.LEAKY_KEY", f.admin, map[string]any{"value": "mcp-credential-value-xyz"})
	f.must(200, "PUT", "/agent-mcp-catalog/weather", f.admin, map[string]any{"displayName": "Weather",
		"url": "https://mcp.weather.example.test/sse", "headerName": "Authorization", "credentialKey": "env.LEAKY_KEY",
		"allowedTools": []any{"forecast"}})
	f.must(200, "PUT", "/agent-surfaces/project.work", f.admin, map[string]any{"harness": "CLAUDE", "model": "", "effort": "",
		"remoteControl": true, "permissionMode": "SKIP_PERMISSIONS", "activityTracking": true, "systemPrompt": "",
		"initialPrompt": "", "mcpServers": []any{map[string]any{"server": "qits"}}, "externalMcpServers": []any{"weather"}})
	f.container("POST", "/ensure")
	spec := f.leases.Spec(f.lease())
	if !strings.Contains(spec.Env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION"], "mcp-credential-value-xyz") {
		t.Fatalf("the document carries the credential: %s", spec.Env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION"])
	}
	// Failures along the way, logged.
	f.leases.Err = &systemleases.Refused{Status: 503, Message: "busy"}
	f.env.Deps.Config.Desk.Memory = "3g"
	f.svc.Roll("p-alpha")
	f.leases.Err = nil
	f.leases.Set(f.lease(), systemleases.Failed, "")
	f.svc.Pass(bg)
	secrets := []string{"mcp-credential-value-xyz", spec.Env["QITS_TOKEN"], "BEGIN CERTIFICATE"}
	published, _ := json.Marshal(f.env.Bus.Snapshot())
	for _, s := range secrets {
		if strings.Contains(f.log.String(), s) {
			t.Errorf("the log holds %q:\n%s", s, f.log.String())
		}
		if strings.Contains(string(published), s) {
			t.Errorf("an event holds %q", s)
		}
		if strings.Contains(fmt.Sprint(spec), s) || strings.Contains(fmt.Sprintf("%#v", spec), s) {
			t.Errorf("the spec prints %q", s)
		}
	}
	if got := f.container("GET", ""); strings.Contains(fmt.Sprint(got), "mcp-credential") {
		t.Fatal(got)
	}
}

// The image a desk is launched from is the qits/project-agent version
// docker/Dockerfile pins, the line qits-maintenance bumps when
// qits-projects-daemon releases, and a deployment setting cannot move it
// (qits-3926). The desk settings come from config.Load, as in production.
func TestADeskLaunchesThePinnedImage(t *testing.T) {
	raw, err := os.ReadFile("../../docker/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ARG WORKSPACE_IMAGE=\S+/qits/workspace:(\S+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("docker/Dockerfile pins no qits/workspace")
	}
	pin := string(m[1])
	for _, n := range config.Required {
		t.Setenv(n, "x")
	}
	t.Setenv("QITS_DOMAIN", "example.test")
	t.Setenv("QITS_PROJECTS_AGENT_IMAGE_REPO", "")
	t.Setenv("QITS_PROJECTS_AGENT_IMAGE_VERSION", "2026.1211.100247")
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, owned, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) {
			d.Config.Desk.AgentImageRepo = loaded.Desk.AgentImageRepo
			d.Config.Desk.AgentImageVersion = loaded.Desk.AgentImageVersion
		}
	})
	if ensured := f.container("POST", "/ensure"); ensured["pinnedDaemonVersion"] != pin {
		t.Fatal(ensured)
	}
	if spec := f.leases.Spec(f.lease()); spec.Image != "registry.qits.example.test/qits/workspace:"+pin {
		t.Fatalf("the desk is launched from %q, the pin is %q", spec.Image, pin)
	}
	if got := fmt.Sprint(f.must(200, "GET", "/pins", f.admin, nil)["pins"]); !strings.Contains(got, "version:"+pin) {
		t.Fatalf("the pins: %s", got)
	}
}
