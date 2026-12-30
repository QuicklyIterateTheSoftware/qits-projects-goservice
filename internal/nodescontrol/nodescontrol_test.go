package nodescontrol_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
)

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

// What the control service answers is held by the pact from its golden masters
// (internal/contracts nodesControlPact); this is about the other answers.
func TestSuggestionStates(t *testing.T) {
	status, body := 200, `[{"id":"00000000-0000-4000-8000-00000000000A","caller":{"id":"00000000-0000-4000-8000-000000000002","target":"laptop"},
		"callee":{"id":"00000000-0000-4000-8000-000000000003","target":"nas"},"address":"192.168.1.5","port":27812,"roundTripMicros":850,
		"testedAt":"2026-01-01T00:00:00Z","state":"open","createdAt":"2026-01-01T00:00:00Z","decidedBy":null,"decidedAt":null},
		{"id":"b","state":"dismissed"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/nodes/api/suggestions" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := nodescontrol.New(srv.URL+"/", static("tok"))
	got, err := c.SuggestionStates(t.Context())
	if err != nil || len(got) != 2 || got["00000000-0000-4000-8000-00000000000a"] != "open" || got["b"] != "dismissed" {
		t.Fatal(got, err)
	}
	body = `[]`
	if got, err := c.SuggestionStates(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, body = range []string{``, `null`, `{}`, `<html>`, `[{"id":"a"}]`, `[{"state":"open"}]`} {
		if got, err := c.SuggestionStates(t.Context()); err == nil {
			t.Error(body, got)
		}
	}
	for _, status = range []int{204, 403, 404, 503} {
		body = ``
		if got, err := c.SuggestionStates(t.Context()); err == nil {
			t.Error(status, got)
		}
	}
	for _, base := range []string{"http://127.0.0.1:1", "http://\x7f"} {
		if _, err := nodescontrol.New(base, static("tok")).SuggestionStates(t.Context()); err == nil {
			t.Error(base)
		}
	}
}

// Which nodes are in maintenance (nodes-144).
func TestNodes(t *testing.T) {
	status, body := 200, `[{"id":"a","target":"laptop","maintenance":null},{"id":"b","target":"nas","maintenance":{"since":"2026-01-01T00:00:00Z",
		"until":"2026-01-01T09:00:00Z","reason":"disk"}},{"id":"c","target":"far","maintenance":{"until":null,"reason":null}}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/nodes/api/nodes" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := nodescontrol.New(srv.URL, static("tok"))
	got, err := c.Nodes(t.Context())
	if err != nil || len(got) != 3 || got[0].Name != "laptop" || got[0].Maintenance != nil || got[1].Maintenance == nil ||
		got[1].Maintenance.Until.Hour() != 9 || got[1].Maintenance.Reason != "disk" || got[2].Maintenance == nil || got[2].Maintenance.Until != nil {
		t.Fatal(got, err)
	}
	for _, body = range []string{``, `null`, `{}`, `[{"target":"a"}]`, `[{"maintenance":null}]`, `[{"target":"a","maintenance":"yes"}]`} {
		if got, err := c.Nodes(t.Context()); err == nil {
			t.Error(body, got)
		}
	}
	status, body = 403, ``
	if got, err := c.Nodes(t.Context()); err == nil {
		t.Error(got)
	}
}
