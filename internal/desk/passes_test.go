package desk_test

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// slow is a live runner that takes a statement only when it is let through:
// it says that it was asked, then waits.
type slow struct {
	*live
	asked, through chan struct{}
}

func (s *slow) WantProjectAgents(ctx context.Context, project string, want workspaces.ProjectAgents) ([]workspaces.RunningAgent, error) {
	s.asked <- struct{}{}
	<-s.through
	return s.live.WantProjectAgents(ctx, project, want)
}

// Callers that wait for a pass share the next one, and each is answered once a
// statement that knows of its call arrived (qits-5413).
func TestWaitingCallersShareOnePass(t *testing.T) {
	r := &slow{live: &live{}, asked: make(chan struct{}, 10), through: make(chan struct{})}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	first := make(chan struct{})
	go func() { f.svc.Pass(bg); close(first) }()
	<-r.asked

	// While the first statement is on its way, five ask for the UI builder.
	answered := make(chan error, 5)
	for range 5 {
		go func() { answered <- f.svc.StartAgent(bg, "p-alpha", desk.UIBuilder) }()
	}
	waitFor(t, "all five wait", func() bool { return f.svc.PassWaiters("p-alpha") == 5 })
	r.through <- struct{}{}
	<-first
	<-r.asked
	select {
	case err := <-answered:
		t.Fatal("answered before its statement arrived", err)
	case <-time.After(20 * time.Millisecond):
	}
	r.through <- struct{}{}
	for range 5 {
		if err := <-answered; err != nil {
			t.Fatal(err)
		}
	}
	if got, n := r.last(); n != 2 || got["ui-builder"].State != desk.Running {
		t.Fatalf("stated %d times, last %+v", n, got)
	}
}

// A caller that gives up does not wait on, and what it asked for is done all the same.
func TestACallerThatGivesUpDoesNotWait(t *testing.T) {
	r := &slow{live: &live{}, asked: make(chan struct{}, 10), through: make(chan struct{})}
	f := setup(t, elsewhere(r))
	f.alwaysOn(true)
	for name, call := range map[string]func(context.Context){
		"the keeper":         f.svc.Pass,
		"a room":             func(ctx context.Context) { f.svc.RoomsChanged(ctx, "p-alpha") },
		"a project's change": func(ctx context.Context) { f.svc.ProjectChanged(ctx, "p-alpha") },
	} {
		_, before := r.last()
		ctx, cancel := context.WithCancel(bg)
		done := make(chan struct{})
		go func() { call(ctx); close(done) }()
		<-r.asked
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(name + " waits on")
		}
		r.through <- struct{}{}
		waitFor(t, name+": the statement arrives", func() bool { _, n := r.last(); return n == before+1 })
	}
}
