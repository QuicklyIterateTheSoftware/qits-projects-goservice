package desk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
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
	t     *testing.T
	env   *testkit.Env
	svc   *desk.Service
	q     *store.Queries
	log   *logs
	admin string
	told  *testkit.Told // what an open page hears (follow)
}

// setup runs the service with the platform's project p-qits (slug qits); no Runner runs its
// agents unless a configure says so.
func setup(t *testing.T, configure ...func(f *fixture) func(*app.Deps)) *fixture {
	t.Helper()
	f := &fixture{t: t, log: &logs{}}
	f.env = testkit.StartWith(t, func(d *app.Deps) {
		d.Config.Domain = "example.test"
		d.Log = slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		for _, c := range configure {
			c(f)(d)
		}
	})
	f.svc = f.env.Deps.Desk.(*desk.Service)
	f.q = store.New(f.env.Deps.DB)
	if err := f.q.InsertProject(bg, store.InsertProjectParams{ID: "p-qits", Name: "qits", Slug: "qits"}); err != nil {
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

func (f *fixture) row() store.FrontDesk {
	f.t.Helper()
	row, err := f.q.GetFrontDesk(bg, "p-qits")
	if err != nil {
		f.t.Fatal(err)
	}
	return row
}

// deskToken is a delivery desk's token bound to project.
func (f *fixture) deskToken(project string) string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"sub": "tok-desk-" + project, "project": project}, "qits:desk", "qits:desk-admin")
}

// ensure asks for the desk through its named agent's door.
func (f *fixture) ensure() {
	f.t.Helper()
	f.must(200, "POST", "/projects/p-qits/agents/desk/start", f.admin, nil)
}

// desired is the desk's desired state; "" for a project without a desk.
func (f *fixture) desired() string {
	f.t.Helper()
	row, err := f.q.GetFrontDesk(bg, "p-qits")
	if errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return row.Desired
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

func TestARefinementRoomWantsTheDesk(t *testing.T) {
	f := setup(t)
	for _, project := range []string{"p-qits", "p-nope"} {
		f.env.Deps.Desks().RoomsChanged(bg, project)
		if row, err := f.q.GetFrontDesk(bg, project); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("no room and no project makes a desk", project, row, err)
		}
	}
	// A room's demand wants the desk up, once the room has an item to be named by.
	f.sql("insert into refinement (project_id, entity_id, repository_id, label, created_at, last_demand_at) values ('p-qits', 'e', 'r', 'l', now(), now())")
	f.env.Deps.Desks().RoomsChanged(bg, "p-qits")
	if got := f.desired(); got != "" {
		t.Fatal("a room without its item wants nothing", got)
	}
	f.sql("delete from refinement")
	f.roomIn("qits", 1)
	f.env.Deps.Desks().RoomsChanged(bg, "p-qits")
	if f.row().Desired != desk.Running {
		t.Fatal("a room in use wants the desk")
	}
}

func TestADeskAbsentWantedStoppedRemoved(t *testing.T) {
	f := setup(t)
	if got := f.desired(); got != "" {
		t.Fatal(got)
	}
	// Told to nobody yet, a wanted desk waits.
	f.ensure()
	if row := f.row(); row.Desired != desk.Running || row.OnWorkspaces {
		t.Fatal(row)
	}
	f.sql("update front_desk set last_demand_at = null")
	f.env.Deps.Desks().RoomsChanged(bg, "p-qits")
	if got := f.desired(); got != desk.Stopped {
		t.Fatal(got)
	}
	// The project goes: its desk goes.
	f.env.Deps.Desks().ProjectDeleting(bg, "p-qits")
	if got := f.desired(); got != "" {
		t.Fatal(got)
	}
	// Removing what is gone is quiet.
	f.env.Deps.Desks().ProjectDeleting(bg, "p-qits")
}

func TestDeletingAProjectRemovesItsDesk(t *testing.T) {
	f := setup(t)
	f.ensure()
	f.must(200, "DELETE", "/projects/p-qits", f.admin, nil)
	if _, err := f.q.GetFrontDesk(bg, "p-qits"); err == nil {
		t.Fatal("the desk went with its project")
	}
}

// A project without a slug has no wrapper repository, and needs none for the one desk.
func TestAProjectWithoutASlugReachesTheDesk(t *testing.T) {
	f := setup(t)
	f.sql("insert into project (id, name, slug) values ('p-noslug', 'noslug', '')")
	f.must(200, "POST", "/projects/p-noslug/agents/desk/start", f.admin, nil)
	if f.row().Desired != desk.Running || f.left("p-noslug") != 0 {
		t.Fatal(f.row())
	}
}

// Without a Runner the keeper does nothing at all; with one it makes a pass at
// once and then every interval, until its context ends.
func TestTheKeeperKeepsTheDesks(t *testing.T) {
	off := setup(t)
	off.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-qits'")
	off.svc.Keep(bg, time.Millisecond) // returns at once
	off.svc.Pass(bg)
	if _, err := off.q.GetFrontDesk(bg, "p-qits"); err == nil {
		t.Fatal("no pass makes a desk nobody runs")
	}

	r := &runner{}
	on := setup(t, elsewhere(r))
	on.sql("update project set front_desk_lifecycle = 'ALWAYS_ON' where id = 'p-qits'")
	on.sql("insert into project (id, name, slug) values ('p-noslug', 'noslug', '')")
	ctx, cancel := context.WithCancel(bg)
	stopped := make(chan struct{})
	go func() { on.svc.Keep(ctx, time.Millisecond); close(stopped) }()
	waitFor(t, "the keeper states the always-on desk again and again", func() bool { _, n := r.last(); return n > 2 })
	cancel()
	<-stopped
	if _, err := on.q.GetFrontDesk(bg, "p-noslug"); err == nil {
		t.Fatal("a project without a slug has no desk")
	}
	if !strings.Contains(on.log.String(), "the desk keeper runs") {
		t.Fatal("the keeper says it runs")
	}
}
