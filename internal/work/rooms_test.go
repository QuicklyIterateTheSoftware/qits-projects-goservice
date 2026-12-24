package work_test

import "testing"

// A retitle tells the item's agent; an edit that keeps the title tells nobody.
func TestTheAgentIsToldItsItemsNewTitle(t *testing.T) {
	f, ws, _ := dispatching(t)
	q := str(f.ticket("alpha", "Fix it"), "qualifiedId")
	signals := len(ws.Signals())
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"title": "Fix it all"})
	if len(ws.Signals()) != signals+1 {
		t.Fatalf("retitled: %v", ws.Signals())
	}
	f.must(200, "PATCH", "/work/"+q, f.admin, map[string]any{"description": "More."})
	if len(ws.Signals()) != signals+1 {
		t.Fatalf("same title: %v", ws.Signals())
	}
}
