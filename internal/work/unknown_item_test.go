package work_test

import "testing"

// Every door on one work item answers 404 "Entity not found" for an id that
// names none (Java WorkReadApiTest, WorkSubresourcesApiTest,
// WorkCommentApiTest, EntityBlockApiTest, WorkPriorityApiTest: the unknown-id
// cases), after the body's own shape is judged where the Java door judges it
// first.
func TestEveryItemDoorRefusesAnUnknownItem(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Known")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/work/alpha-9", nil},
		{"PATCH", "/work/alpha-9", map[string]any{"title": "x"}},
		{"DELETE", "/work/alpha-9", nil},
		{"PUT", "/work/alpha-9", map[string]any{"title": "x"}},
		{"PUT", "/work/alpha-9/priority", map[string]any{"above": "alpha-1"}},
		{"GET", "/work/alpha-9/children", nil},
		{"POST", "/work/alpha-9/children", map[string]any{"title": "x"}},
		{"POST", "/work/alpha-9/status", target("REFINED")},
		{"GET", "/work/alpha-9/comments", nil},
		{"PATCH", "/work/alpha-9/comments/c", map[string]any{"body": "x"}},
		{"DELETE", "/work/alpha-9/comments/c", nil},
		{"POST", "/work/alpha-9/blocked", map[string]any{"blocked": true}},
		{"GET", "/work/alpha-9/workspaces", nil},
		{"GET", "/work/alpha-9/dispatch", nil},
		{"POST", "/work/alpha-9/dispatch", map[string]any{"mode": "FLOW"}},
		{"GET", "/work/no-such-id", nil},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			want := "Entity not found: alpha-9"
			if c.path == "/work/no-such-id" {
				want = "Entity not found: no-such-id"
			}
			f.refused(404, want, c.method, c.path, f.admin, c.body)
		})
	}
}
