package desktriggers_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

func TestMain(m *testing.M) { testkit.Main(m) }

var bg = context.Background()

// prompter is a fake desk: what it answers, and what it was asked.
type prompter struct {
	mu      sync.Mutex
	outcome desktriggers.Outcome
	reading desktriggers.Reading
	refuse  string
	// busy: the desk runs a turn or is not up; since is when its last ended.
	busy    bool
	since   *time.Time
	prompts []string
	turns   []string
	submits int
}

func (p *prompter) Rest(context.Context, string) desktriggers.Rest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy {
		return desktriggers.Rest{}
	}
	return desktriggers.Rest{Idle: true, Since: p.since}
}

func (p *prompter) Prompt(_ context.Context, _, text string) desktriggers.Outcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prompts = append(p.prompts, text)
	return p.outcome
}

func (p *prompter) Turn(_ context.Context, _, marker string, _ *string) desktriggers.Reading {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turns = append(p.turns, marker)
	return p.reading
}

func (p *prompter) Submit(context.Context, string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.submits++
	return p.refuse
}

// issues is a fake issue filer that fails as told.
type issues struct {
	openErr, readErr, resolveErr error
	open                         bool
	filed, resolved              int
}

func (i *issues) OpenIssue(context.Context, string, string, string) (string, error) {
	if i.openErr != nil {
		return "", i.openErr
	}
	i.filed++
	i.open = true
	return "p-99", nil
}

func (i *issues) IssueOpen(context.Context, string) (bool, error) { return i.open, i.readErr }

func (i *issues) ResolveIssue(context.Context, string, string) error {
	if i.resolveErr != nil {
		return i.resolveErr
	}
	i.resolved++
	i.open = false
	return nil
}

type fixture struct {
	t   *testing.T
	env *testkit.Env
	s   *desktriggers.Service
	p   *prompter
	now time.Time
	log *logs
}

// logs is what the service logged, at every level.
type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), p: &prompter{}, log: &logs{}}
	f.env = testkit.StartWith(t, func(d *app.Deps) {
		d.Now = func() time.Time { return f.now }
		d.Log = slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f.s = desktriggers.New(f.env.Deps)
	f.s.Prompter = f.p
	f.s.Gather = 0 // waits_test.go is about it
	f.s.Issues = work.Issues{S: work.Service{D: f.env.Deps}}
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(bg, sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) q() *store.Queries { return store.New(f.env.Deps.DB) }

// project makes a project with delivery on.
func (f *fixture) project(id, slug string) {
	f.t.Helper()
	if err := f.q().InsertProject(bg, store.InsertProjectParams{ID: id, Name: slug, Slug: slug}); err != nil {
		f.t.Fatal(err)
	}
	f.exec("update project set delivery_enabled = true where id = $1", id)
}

func (f *fixture) frame(name string, payload any) eventstream.Frame {
	f.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	return eventstream.Frame{ID: ids.New().String(), Name: name, OccurredAt: f.now, Payload: string(raw),
		Publisher: desktriggers.WaitPublishers[0]}
}

func (f *fixture) on(name string, payload any) {
	f.t.Helper()
	if err := f.s.OnFrame(bg, f.frame(name, payload)); err != nil {
		f.t.Fatal(err)
	}
}

// verified is an EntityTransitioned moving one ticket to VERIFIED.
func verified(projectID string, number int64, title, by string) map[string]any {
	return map[string]any{"transitionedAt": "2026-12-08T09:59:00Z", "entities": []map[string]any{{
		"entityId": ids.New().String(), "projectId": projectID, "archetype": "TICKET", "number": number, "title": title,
		"status": "VERIFIED", "statusBefore": "IMPLEMENTING", "changedBy": by}}}
}

func (f *fixture) windows(projectID string) []store.ListDeskTriggerWindowsRow {
	f.t.Helper()
	l, err := f.q().ListDeskTriggerWindows(bg, store.ListDeskTriggerWindowsParams{ProjectID: projectID, Limit: 100})
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

// only is the project's one window.
func (f *fixture) only(projectID string) store.ListDeskTriggerWindowsRow {
	f.t.Helper()
	l := f.windows(projectID)
	if len(l) != 1 {
		f.t.Fatalf("%d windows", len(l))
	}
	return l[0]
}

func (f *fixture) window(id string) store.GetDeskTriggerWindowRow {
	f.t.Helper()
	w, err := f.q().GetDeskTriggerWindow(bg, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

func (f *fixture) lines(windowID string) []store.DeskTriggerEvent {
	f.t.Helper()
	l, err := f.q().ListLiveDeskTriggerLines(bg, windowID)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

// pass runs one sweep at the fixture's time plus d.
func (f *fixture) pass(d time.Duration) {
	f.now = f.now.Add(d)
	f.s.Pass(bg)
}

func text(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

var errBoom = errors.New("boom")
