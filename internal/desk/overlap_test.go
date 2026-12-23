package desk_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

const (
	promptCall = "POST /projects/container/p-alpha/named-agents/ui-builder/prompt"
	listCall   = "GET /projects/container/p-alpha/named-agents"
)

// gate is a daemon's API that holds its answers to call back while it is on:
// it did what was asked, and answers once the test closes the channel.
type gate struct {
	*daemontest.Routes
	call string
	on   atomic.Bool
	held chan chan struct{}
}

func newGate(call string) *gate {
	g := &gate{Routes: &daemontest.Routes{}, call: call, held: make(chan chan struct{}, 16)}
	g.Set("POST named-agents/ui-builder/prompt", 200, agentPrompted)
	g.Set("GET named-agents", 200, agentsListed)
	return g
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.on.Load() || r.Method+" "+r.URL.Path != g.call {
		g.Routes.ServeHTTP(w, r)
		return
	}
	answer := httptest.NewRecorder()
	g.Routes.ServeHTTP(answer, r)
	release := make(chan struct{})
	g.held <- release
	select {
	case <-release:
	case <-r.Context().Done():
	}
	w.WriteHeader(answer.Code)
	_, _ = w.Write(answer.Body.Bytes())
}

// next is the next answer held back.
func (g *gate) next(t *testing.T) chan struct{} {
	t.Helper()
	select {
	case release := <-g.held:
		return release
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon was not called")
		return nil
	}
}

// typed is how often the daemon was given the held prompt.
func (g *gate) typed() int {
	n := 0
	for _, r := range g.Requests() {
		if r.Method+" "+r.Path == promptCall {
			n++
		}
	}
	return n
}

// holding is a project whose ui-builder was asked for and holds a prompt.
func holding(t *testing.T) *fixture {
	f := setup(t)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	waitFor(t, "the start is announced", func() bool { return len(f.announced()) == 1 })
	f.hold()
	return f
}

func (f *fixture) hold() {
	f.sql("update named_agent set pending_prompt = 'Pitch.' where name = 'ui-builder'")
}

func (f *fixture) held() bool { return f.named("ui-builder").PendingPrompt != nil }

// second is another process of the service on the same database, with the
// project's daemon connected to it.
func (f *fixture) second(api http.Handler) *desk.Service {
	f.t.Helper()
	env := testkit.StartWith(f.t, func(d *app.Deps) {
		d.DB = f.env.Deps.DB
		d.Tokens = f.tokens
		d.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	})
	d := &daemontest.Daemon{Base: env.URL, ProjectID: "p-alpha", Bearer: env.Idp.Mint(f.t, "qits:system"),
		Capability: daemon.NamedAgentsCapability, API: api}
	if code := d.Connect(f.t); code != 101 {
		f.t.Fatal(code)
	}
	return env.Deps.Desk.(*desk.Service)
}

// locks counts the deliveries that have the prompt's lock, or wait for it.
func (f *fixture) locks(granted bool) int {
	f.t.Helper()
	var n int
	if err := f.env.Deps.DB.QueryRow(bg, `select count(*) from pg_locks where locktype = 'advisory' and granted = $1
		and database = (select oid from pg_database where datname = current_database())`, granted).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) killLockHolder() {
	f.sql(`select pg_terminate_backend(pid) from pg_locks where locktype = 'advisory' and granted
		and database = (select oid from pg_database where datname = current_database())`)
}

func background(fn func()) chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	return done
}

func closed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestTwoDeliveriesTypeAHeldPromptOnce(t *testing.T) {
	f := holding(t)
	f.sql("update named_agent set pending_prompt = null")
	g := newGate(promptCall)
	f.connect(daemon.NamedAgentsCapability, g)
	waitFor(t, "the hello is done", func() bool { return len(f.announced()) == 2 })
	g.on.Store(true)
	f.hold()
	first := background(func() { f.svc.DeliverPending("p-alpha") })
	release := g.next(t)
	second := background(func() { f.svc.DeliverPending("p-alpha") })
	waitFor(t, "the second delivery waits, or typed too", func() bool {
		return f.svc.DeliveryWaits("p-alpha") || g.typed() > 1
	})
	// While one waits, a third leaves it to that one.
	f.svc.DeliverPending("p-alpha")
	close(release)
	<-first
	<-second
	if n := g.typed(); n != 1 || f.held() {
		t.Fatal("typed", n, "still held", f.held())
	}
}

func TestTwoProcessesTypeAHeldPromptOnce(t *testing.T) {
	f := holding(t)
	g := newGate(promptCall)
	g.on.Store(true)
	f.connect(daemon.NamedAgentsCapability, g)
	release := g.next(t)
	f.second(g)
	waitFor(t, "the other process waits, or typed too", func() bool { return f.locks(false) == 1 || g.typed() > 1 })
	close(release)
	waitFor(t, "both deliveries ended", func() bool { return f.locks(true)+f.locks(false) == 0 })
	if g.typed() != 1 || f.held() {
		t.Fatal("typed", g.typed(), "still held", f.held())
	}
}

// The process that types ends before the daemon answers: its lock goes with
// its connection, and the other process types the prompt, since nobody knows
// whether the daemon took it.
func TestAHeldPromptOutlivesItsDelivery(t *testing.T) {
	f := holding(t)
	g := newGate(promptCall)
	g.on.Store(true)
	f.connect(daemon.NamedAgentsCapability, g)
	dead := g.next(t)
	f.second(g)
	waitFor(t, "the other process waits", func() bool { return f.locks(false) == 1 })
	f.killLockHolder()
	release := g.next(t)
	if !f.held() {
		t.Fatal("a prompt no answer came for stays held")
	}
	close(release)
	waitFor(t, "the other process delivered it", func() bool { return !f.held() })
	close(dead)
	if g.typed() != 2 {
		t.Fatal("typed", g.typed())
	}
}

// Only the lock's connection went: the daemon's answer still counts.
func TestADeliveryWhoseConnectionWent(t *testing.T) {
	f := holding(t)
	g := newGate(promptCall)
	g.on.Store(true)
	f.connect(daemon.NamedAgentsCapability, g)
	release := g.next(t)
	f.killLockHolder()
	close(release)
	waitFor(t, "the prompt is cleared", func() bool { return !f.held() })
	f.svc.DeliverPending("p-alpha")
	if g.typed() != 1 {
		t.Fatal("typed", g.typed())
	}
}

func TestAHeldPromptTheDaemonDoesNotAnswer(t *testing.T) {
	f := holding(t)
	f.svc.Host.Timeout = time.Second
	g := newGate(promptCall)
	g.on.Store(true)
	f.connect(daemon.NamedAgentsCapability, g)
	g.next(t) // never answered
	waitFor(t, "the delivery gave up", func() bool { return f.locks(true) == 0 })
	if !f.held() {
		t.Fatal("a prompt no answer came for stays held")
	}
	g.on.Store(false)
	f.svc.DeliverPending("p-alpha")
	if f.held() || g.typed() != 2 {
		t.Fatal("typed", g.typed(), "still held", f.held())
	}
}

func TestAnOlderReadingIsNotAnnouncedAfterANewer(t *testing.T) {
	f := setup(t)
	f.must(200, "POST", "/projects/p-alpha/agents/ui-builder/start", f.admin, nil)
	waitFor(t, "the start is announced", func() bool { return len(f.announced()) == 1 })
	g := newGate(listCall)
	f.connect(daemon.NamedAgentsCapability, g)
	waitFor(t, "the hello's look is announced", func() bool { return len(f.announced()) == 2 })

	// The first look read FAILED; its answer is on the way when the agent runs again.
	g.on.Store(true)
	g.Set("GET named-agents", 200, strings.Replace(agentsListed, `"RUNNING"`, `"FAILED"`, 1))
	first := background(func() { f.svc.ObserveAgents("p-alpha") })
	release := g.next(t)
	g.on.Store(false)
	g.Set("GET named-agents", 200, strings.ReplaceAll(agentsListed, "ui-command-1", "ui-command-2"))
	second := background(func() { f.svc.ObserveAgents("p-alpha") })
	waitFor(t, "the second look waits, or is over", func() bool { return f.svc.ObserveWaits("p-alpha") || closed(second) })
	// While one waits, a third leaves it to that one.
	f.svc.ObserveAgents("p-alpha")
	close(release)
	<-first
	<-second
	var states []string
	for _, e := range f.announced() {
		command, _ := e["commandId"].(string)
		states = append(states, e["state"].(string)+" "+command)
	}
	if want := []string{"STARTING ", "IDLE ui-command-1", "FAILED ui-command-1", "IDLE ui-command-2"}; !slices.Equal(states, want) {
		t.Fatal(states)
	}
}
