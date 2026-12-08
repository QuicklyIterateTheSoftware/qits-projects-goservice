package work_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// told records which entities the desk was told changed.
type told struct {
	app.NoDesk
	mu  sync.Mutex
	ids []string
}

func (d *told) EntityChanged(_ context.Context, _, entityID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ids = append(d.ids, entityID)
}

func (d *told) take() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.ids
	d.ids = nil
	return out
}

// A move, a block, a retitle and a wait that crossed the debounce tell the
// refinement room of an epic or a ticket (Java AgentEntitySignals.tell);
// a retitle tells the item's agent too. A feature, or an edit that keeps
// the title, tells nobody.
func TestTheRoomIsToldItsEntityChanged(t *testing.T) {
	f, ws, _ := dispatching(t)
	desk := &told{}
	f.env.Deps.Desk = desk
	clk := &clock{now: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	f.env.Deps.Now = clk.Now
	tk := f.ticket("alpha", "Fix it")
	id, q := str(tk, "id"), str(tk, "qualifiedId")
	desk.take()

	signals := len(ws.Signals())
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"title": "Fix it all"})
	if got := desk.take(); !slices.Equal(got, []string{id}) || len(ws.Signals()) != signals+1 {
		t.Fatalf("retitled: %v", got)
	}
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"description": "More."})
	if got := desk.take(); len(got) != 0 {
		t.Fatalf("same title: %v", got)
	}
	f.must(200, "POST", "/work/"+q+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "Waiting."})
	if got := desk.take(); !slices.Equal(got, []string{id}) {
		t.Fatalf("blocked: %v", got)
	}
	f.must(200, "POST", "/work/"+q+"/blocked", f.admin, map[string]any{"blocked": false})
	desk.take()
	f.must(200, "POST", "/work/"+q+"/status", f.admin, map[string]any{"target": "DROPPED", "outcome": "OBSOLETE"})
	if got := desk.take(); !slices.Contains(got, id) {
		t.Fatalf("moved: %v", got)
	}
	f.set(id, "status", "IMPLEMENTING")
	f.must(204, "POST", "/work/"+q+"/agent-waiting", f.env.Idp.Mint(t, "qits:system"), map[string]any{"waiting": true, "cause": "x"})
	clk.add(61 * time.Second)
	desk.take()
	if n, _ := (work.Service{D: f.env.Deps}).SweepWaiting(context.Background(), time.Time{}, clk.Now()); n != 1 {
		t.Fatal("no wait crossed")
	}
	if got := desk.take(); !slices.Equal(got, []string{id}) {
		t.Fatalf("waiting: %v", got)
	}

	epic := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "title": "E", "project": "alpha"})
	feature := f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "FEATURE", "title": "F", "parent": str(epic, "qualifiedId")})
	desk.take()
	f.must(200, "PATCH", "/work/"+str(feature, "qualifiedId"), f.admin, map[string]any{"title": "G"})
	if got := desk.take(); len(got) != 0 {
		t.Fatalf("a feature: %v", got)
	}
}
