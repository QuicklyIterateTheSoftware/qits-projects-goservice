package eventlog_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/eventlog"
)

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

func TestLast(t *testing.T) {
	status, body, asked := 200, `{"events":[{"id":"e","occurredAt":"2026-12-27T09:00:00.5Z"}],"nextCursor":"x"}`, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RequestURI()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Error("no bearer")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := eventlog.New(srv.URL+"/", static("tok"))
	at := time.Date(2026, 12, 27, 9, 0, 0, 5e8, time.UTC)
	got, err := c.Last(t.Context(), "Used", at, "agentId=a", "b=c")
	if err != nil || got == nil || !got.Equal(at) {
		t.Fatal(got, err)
	}
	if asked != "/events/api/events?attr=agentId%3Da&attr=b%3Dc&limit=50&name=Used&order=desc&since=2026-12-27T09%3A00%3A00.5Z" {
		t.Fatal(asked)
	}
	body = `{"events":[],"nextCursor":null}`
	if got, err := c.Last(t.Context(), "Used", time.Time{}); err != nil || got != nil || asked != "/events/api/events?limit=50&name=Used&order=desc" {
		t.Fatal(got, err, asked)
	}
	for _, body = range []string{``, `{}`, `[]`, `{"events":[{"occurredAt":"soon"}]}`} {
		if got, err := c.Last(t.Context(), "Used", at); err == nil {
			t.Error(body, got)
		}
	}
	status = 503
	if _, err := c.Last(t.Context(), "Used", at); err == nil {
		t.Error("503 is no answer")
	}
	for _, base := range []string{"http://127.0.0.1:1", "http://\x7f"} {
		if _, err := eventlog.New(base, static("tok")).Last(t.Context(), "Used", at); err == nil {
			t.Error(base)
		}
	}
}
