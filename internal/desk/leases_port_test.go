package desk_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// hooked is the fake qits-system with a say in what some calls answer.
type hooked struct {
	*testkit.Leases
	mu       sync.Mutex
	requests []systemleases.Request
	// create, when set, answers Create instead of the fake.
	create func(r systemleases.Request) (*systemleases.Lease, error)
	// replaced runs before ReplaceSpec answers.
	replaced         func()
	endErr, purgeErr error
}

func (h *hooked) Create(ctx context.Context, r systemleases.Request) (*systemleases.Lease, error) {
	h.mu.Lock()
	h.requests = append(h.requests, r)
	create := h.create
	h.mu.Unlock()
	if create != nil {
		return create(r)
	}
	return h.Leases.Create(ctx, r)
}

func (h *hooked) ReplaceSpec(ctx context.Context, id string, spec systemleases.Spec) (*systemleases.Lease, error) {
	if h.replaced != nil {
		h.replaced()
	}
	return h.Leases.ReplaceSpec(ctx, id, spec)
}

func (h *hooked) End(ctx context.Context, id, reason string) (*systemleases.Lease, error) {
	if h.endErr != nil {
		return nil, h.endErr
	}
	return h.Leases.End(ctx, id, reason)
}

func (h *hooked) PurgeWorkVolume(ctx context.Context, key string) (bool, error) {
	if h.purgeErr != nil {
		return false, h.purgeErr
	}
	return h.Leases.PurgeWorkVolume(ctx, key)
}

// hook puts the hooked fake in front of the fixture's leases.
func (f *fixture) hook() *hooked {
	h := &hooked{Leases: f.leases}
	f.svc.Leases = h
	return h
}

// Java DeskLeases.aGrantIsProvisioningForAsLongAsItTakesThenRunning: a lease
// qits-system grants running at once reads RUNNING at once; one whose state
// it does not say is taken as queued.
func TestALeaseGrantedAtOnce(t *testing.T) {
	f := setup(t, owned)
	f.leases.State = systemleases.Running
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "RUNNING" {
		t.Fatal(got)
	}
	f.container("POST", "/stop")
	f.leases.State = systemleases.Unknown
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || *f.row().ReportedState != systemleases.Queued {
		t.Fatal(got)
	}
}

// Java DeskLeases.aDeskWithNoLeaseNeverReadsRunning, from the other side: a
// desk no longer wanted whose lease is still ending reads STOPPED, and is not
// asked to end again; it is let go once the lease ended.
func TestAnUnwantedDeskWhoseLeaseIsEnding(t *testing.T) {
	f := setup(t, owned)
	f.container("POST", "/ensure")
	id := f.lease()
	f.leases.Set(id, systemleases.Running, "")
	f.svc.Pass(bg)
	f.leases.Linger = true
	if got := f.container("POST", "/stop"); got["runtimeStatus"] != "STOPPED" || *f.row().ReportedState != systemleases.Ending ||
		f.row().LeaseID == nil {
		t.Fatal(got)
	}
	f.container("POST", "/stop")
	if len(f.leases.Ended) != 1 {
		t.Fatal("an ending lease is asked to end once", f.leases.Ended)
	}
	f.leases.Set(id, systemleases.Ended, "")
	f.svc.Pass(bg)
	if got := f.container("GET", ""); got["runtimeStatus"] != "STOPPED" || f.row().LeaseID != nil || f.leases.Created != 1 {
		t.Fatal(got)
	}
}

// Java DeskLeases.aLegacyDeskWaitsForItsTargetThenAdoptsItsVolumePinned: a
// desk carrying an old runner's volume asks for its lease adopting it.
func TestALegacyDeskAdoptsItsVolume(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	f.leases.Err = &systemleases.Refused{Status: 503, Message: "busy"}
	f.container("POST", "/ensure")
	f.sql("update front_desk set adopted_volume = 'qits-runner-alpha'")
	f.leases.Err = nil
	f.container("POST", "/ensure")
	last := h.requests[len(h.requests)-1]
	if last.Adopt == nil || last.Adopt.Container != "qits-runner-alpha" || last.Adopt.Volume != "qits-runner-alpha" ||
		h.requests[0].Adopt != nil {
		t.Fatalf("%+v", h.requests)
	}
}

// An answer that names no lease waits, and the unused desk token goes back.
func TestALeaseAnswerWithNoLease(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	h.create = func(systemleases.Request) (*systemleases.Lease, error) { return &systemleases.Lease{}, nil }
	got := f.container("POST", "/ensure")
	if got["runtimeStatus"] != "QUEUED" || got["failureDetail"] != "qits-system answered a lease request with no lease" {
		t.Fatal(got)
	}
	if f.row().TokenID != nil || len(f.tokens.Deleted) != 1 {
		t.Fatal("the unused token is given back", f.tokens.Deleted)
	}
}

// A desk whose token moved while its lease was asked for ends the lease it
// was granted: the newer token's start owns the desk.
func TestTheDeskChangedWhileItsLeaseWasAskedFor(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	h.create = func(r systemleases.Request) (*systemleases.Lease, error) {
		if _, err := f.env.Deps.DB.Exec(bg, "update front_desk set token_id = 'tok-other'"); err != nil {
			return nil, err
		}
		return f.leases.Create(bg, r)
	}
	f.container("POST", "/ensure")
	row := f.row()
	if row.LeaseID != nil || len(f.leases.Ended) != 1 || *row.TokenID != "tok-other" ||
		!strings.Contains(f.log.String(), "the desk changed while its lease was asked for") {
		t.Fatalf("%v %v", *row.TokenID, f.leases.Ended)
	}
}

// An owned desk with no image version to launch is not leased.
func TestNoImageVersionNoLease(t *testing.T) {
	f := setup(t, owned, func(*fixture) func(*app.Deps) {
		return func(d *app.Deps) { d.Config.Desk.AgentImageVersion = "" }
	})
	if got := f.container("POST", "/ensure"); got["runtimeStatus"] != "QUEUED" || got["pinnedDaemonVersion"] != nil ||
		f.leases.Created != 0 {
		t.Fatal(got)
	}
}

// A failed lease qits-system will not end still fails the desk, and says so.
func TestAFailedLeaseThatWillNotEnd(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	f.container("POST", "/ensure")
	f.leases.Set(f.lease(), systemleases.Failed, "no memory")
	h.endErr = errors.New("down")
	f.svc.Pass(bg)
	if got := f.container("GET", ""); got["runtimeStatus"] != "FAILED" || got["failureDetail"] != "no memory" ||
		!strings.Contains(f.log.String(), "could not end a finished desk lease") {
		t.Fatal(got)
	}
}

// Java FrontDesk.deletingTheDeskEndsItsLeaseAndPurgesItsVolume, the purge
// refused: the removal still goes through, and says so.
func TestARemovedDeskWhoseVolumeWillNotPurge(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	f.svc.SetPoll(0)
	f.container("POST", "/ensure")
	h.purgeErr = errors.New("down")
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if len(f.leases.Ended) != 1 || !strings.Contains(f.log.String(), "could not purge the removed desk's work volume") {
		t.Fatal(f.log.String())
	}
	if code, _ := f.call("GET", "/projects/p-alpha/agent-container", f.admin, nil); code != 200 || f.leases.Purged != nil {
		t.Fatal(code)
	}
}

// A removed desk has no row the keeper could ask again for, so its lease and
// volume are asked for again at once when qits-system fails (qits-4388).
func TestARemovedDeskAsksAgainWhenQitsSystemFails(t *testing.T) {
	f := setup(t, owned)
	f.svc.SetPoll(time.Millisecond)
	f.container("POST", "/ensure")
	fl := &flaky{Leases: f.leases, fail: 2}
	f.leases.Linger = true
	fl.onGet = func(id string) { f.leases.Set(id, systemleases.Ended, "") }
	f.svc.Leases = fl
	f.must(204, "DELETE", "/projects/p-alpha/agent-container", f.admin, nil)
	if len(f.leases.Ended) != 1 || !slices.Equal(f.leases.Purged, []string{"desk-p-alpha"}) {
		t.Fatal("the lease ends and its volume goes", f.leases.Ended, f.leases.Purged, f.log.String())
	}
	if fl.calls["end"] != 3 || fl.calls["get"] != 3 || fl.calls["purge"] != 3 {
		t.Fatal(fl.calls)
	}
}

// flaky fails each kind of call its first times with a 404 that names no
// lease, then answers.
type flaky struct {
	*testkit.Leases
	fail  int
	calls map[string]int
	onGet func(id string)
}

func (l *flaky) refuse(what string) error {
	if l.calls == nil {
		l.calls = map[string]int{}
	}
	if l.calls[what]++; l.calls[what] <= l.fail {
		return &systemleases.Refused{Status: 404, Message: "a wrong path"}
	}
	return nil
}

func (l *flaky) End(ctx context.Context, id, reason string) (*systemleases.Lease, error) {
	if err := l.refuse("end"); err != nil {
		return nil, err
	}
	return l.Leases.End(ctx, id, reason)
}

func (l *flaky) Get(ctx context.Context, id string) (*systemleases.Lease, error) {
	if err := l.refuse("get"); err != nil {
		return nil, err
	}
	l.onGet(id)
	return l.Leases.Get(ctx, id)
}

func (l *flaky) PurgeWorkVolume(ctx context.Context, key string) (bool, error) {
	if err := l.refuse("purge"); err != nil {
		return false, err
	}
	return l.Leases.PurgeWorkVolume(ctx, key)
}

// A lease missing from the listing whose read fails keeps its desk, says so,
// and is read again on the next pass (qits-4388).
func TestAnUnreadLeaseKeepsItsDesk(t *testing.T) {
	f := setup(t, owned)
	f.leases.State = systemleases.Running
	f.container("POST", "/ensure")
	id, token := f.lease(), *f.row().TokenID
	delete(f.leases.Leases, id)
	f.svc.Leases = &flaky{Leases: f.leases, fail: 1, onGet: func(string) {}}
	f.svc.Pass(bg)
	if f.lease() != id || slices.Contains(f.tokens.Deleted, token) || f.leases.Created != 1 {
		t.Fatal("the desk keeps its lease and token", f.lease(), f.tokens.Deleted, f.leases.Created)
	}
	if !strings.Contains(f.log.String(), "could not read a desk's lease") {
		t.Fatal(f.log.String())
	}
	f.svc.Pass(bg)
	if f.leases.Created != 2 || !slices.Contains(f.tokens.Deleted, token) || f.lease() == id {
		t.Fatal("a lease that is gone ends, and the wanted desk is leased again", f.leases.Created)
	}
}

// A desk whose settings cannot be composed now keeps rolling on the spec
// it has; a roll whose lease moved meanwhile leaves the new lease's spec
// alone.
func TestARollThatCannotBeComposed(t *testing.T) {
	f := setup(t, owned)
	h := f.hook()
	f.container("POST", "/ensure")
	id := f.lease()
	before := *f.row().SpecHash
	f.env.Deps.Config.Desk.Memory = "4g"
	f.env.Deps.Config.Domain = "localhost"
	f.svc.Roll("p-alpha")
	if f.leases.Spec(id).Limits.Memory != "2g" || *f.row().SpecHash != before {
		t.Fatal("an edge that cannot be composed rolls nothing")
	}
	f.env.Deps.Config.Domain = "example.test"
	f.env.Deps.Config.Desk.ConfigurationPath = "/tmp/qits/agent-configuration.json"
	f.must(200, "PUT", "/agent-mcp-catalog/credentials/env.KEY", f.admin, map[string]any{"value": "v"})
	f.must(200, "PUT", "/agent-mcp-catalog/weather", f.admin, map[string]any{"displayName": "Weather",
		"url": "https://mcp.weather.example.test/sse", "headerName": "Authorization", "credentialKey": "env.KEY", "allowedTools": []any{}})
	f.must(200, "PUT", "/agent-surfaces/project.work", f.admin, map[string]any{"harness": "CLAUDE", "model": "", "effort": "",
		"remoteControl": true, "permissionMode": "SKIP_PERMISSIONS", "activityTracking": true, "systemPrompt": "",
		"initialPrompt": "", "mcpServers": []any{map[string]any{"server": "qits"}}, "externalMcpServers": []any{"weather"}})
	f.sql("delete from agent_mcp_credential")
	f.svc.Roll("p-alpha")
	if f.leases.Spec(id).Limits.Memory != "2g" {
		t.Fatal("a document that cannot be built rolls nothing")
	}
	f.must(200, "PUT", "/agent-mcp-catalog/credentials/env.KEY", f.admin, map[string]any{"value": "v"})
	h.replaced = func() { f.sql("update front_desk set lease_id = '1ea5e000-0000-4000-8000-0000000000ee'") }
	f.svc.Roll("p-alpha")
	if f.leases.Spec(id).Limits.Memory != "4g" || *f.row().SpecHash != before {
		t.Fatal("the roll reached qits-system, and the row of the moved lease keeps its spec")
	}
}

// A provision the daemon reports failed fails the desk until it provisions.
func TestADaemonThatCannotProvision(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	d := f.connect(daemon.SessionsCapability, &daemontest.Routes{})
	d.Send(t, map[string]any{"type": "provisionFailed", "message": "no clone"})
	waitFor(t, "the failure", func() bool { return f.svc.Host.Registry.ProvisionFailure("p-alpha") != "" })
	if got := f.container("GET", ""); got["runtimeStatus"] != "FAILED" || got["failureDetail"] != "no clone" ||
		got["daemonConnected"] != true {
		t.Fatal(got)
	}
	d.Send(t, map[string]any{"type": "provisioned", "head": "abc"})
	waitFor(t, "cleared", func() bool { return f.svc.Host.Registry.ProvisionFailure("p-alpha") == "" })
	if got := f.container("GET", ""); got["runtimeStatus"] != "QUEUED" {
		t.Fatal(got)
	}
}

// Java FrontDesk.theBoundSubjectIsTheLeasesTokenSubject: a project with no
// desk binds no subject, so no agent token holds its socket.
func TestNoDeskBindsNoSubject(t *testing.T) {
	f := setup(t)
	bearer := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-agent-container-1", "project": "p-alpha"}, "qits:agent")
	d := &daemontest.Daemon{Base: f.env.URL, ProjectID: "p-alpha", Bearer: bearer, Capability: daemon.SessionsCapability}
	if code := d.Connect(t); code == 101 {
		t.Fatal("a desk that does not exist holds no socket")
	}
}

// Java NamedAgentsCompose: an on-demand desk with a session is kept
// stopped to resume; a named agent asked for is kept with its session to
// resume, one never asked for is left out.
func TestTheSessionsAnOnDemandDeskKeeps(t *testing.T) {
	f := setup(t)
	f.container("POST", "/ensure")
	f.sql("update front_desk set session_id = 'desk-s-1'")
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	f.sql("update named_agent set session_id = 'ui-s-1' where name = 'ui-builder'")
	f.sql("insert into named_agent (project_id, name, surface) values ('p-alpha', 'idle', 'project.work')")
	d := f.connect(daemon.NamedAgentsCapability, &daemontest.Routes{})
	frame := d.NextOf(t, daemon.TypeSessions)
	resume := map[string]any{}
	for _, s := range frame["sessions"].([]any) {
		m := s.(map[string]any)
		resume[m["key"].(string)+" "+m["state"].(string)] = m["resumeSessionId"]
	}
	if len(resume) != 2 || resume["front-desk STOPPED"] != "desk-s-1" || resume["agent:ui-builder RUNNING"] != "ui-s-1" {
		t.Fatal(resume)
	}
}

// listing hides its leases from the keeper's listing, and fails a read of
// one when getErr is set.
type listing struct {
	*hooked
	getErr error
}

func (l *listing) List(context.Context) ([]systemleases.Lease, error) { return nil, nil }

func (l *listing) Get(ctx context.Context, id string) (*systemleases.Lease, error) {
	if l.getErr != nil {
		return nil, l.getErr
	}
	return l.hooked.Get(ctx, id)
}

// Java DeskLeases.aLeaseMissingFromTheListingIsAskedForBeforeItIsEnded: a
// lease the listing leaves out is read on its own; one that cannot be read
// is kept, and one that reads is applied.
func TestALeaseMissingFromTheListing(t *testing.T) {
	f := setup(t, owned)
	l := &listing{hooked: f.hook(), getErr: errors.New("down")}
	f.svc.Leases = l
	f.container("POST", "/ensure")
	id := f.lease()
	f.leases.Set(id, systemleases.Running, "")
	f.svc.Pass(bg)
	if f.lease() != id || *f.row().ReportedState != systemleases.Queued {
		t.Fatal("a lease that cannot be read is kept as it was")
	}
	l.getErr = nil
	f.svc.Pass(bg)
	if *f.row().ReportedState != systemleases.Running {
		t.Fatal("a lease read on its own is applied")
	}
}
