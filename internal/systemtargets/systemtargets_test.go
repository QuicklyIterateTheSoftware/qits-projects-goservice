package systemtargets_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemtargets"
)

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

func TestTargets(t *testing.T) {
	status, body := 200, `[{"name":"lab","maintenance":{"active":true,"until":"2026-12-27T09:00:00Z","reason":"disk","startedBy":"ann"}},
		{"name":"nas","maintenance":{"active":false,"until":null,"reason":null,"startedBy":null}}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/system/api/targets" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := systemtargets.New(srv.URL+"/", static("tok"))
	nine := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	want := []systemtargets.Target{{Name: "lab", Maintenance: systemtargets.Maintenance{Active: true, Until: &nine, Reason: "disk", StartedBy: "ann"}}, {Name: "nas"}}
	if got, err := c.Targets(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	body = `[]`
	if got, err := c.Targets(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, body = range []string{``, `null`, `{}`, `<html>`, `[{"name":"lab"}]`, `[{"name":"lab","maintenance":{}}]`, `[{"maintenance":{"active":true}}]`} {
		if got, err := c.Targets(t.Context()); err == nil {
			t.Error(body, got)
		}
	}
	status, body = 503, strings.Repeat("down", 200)
	if _, err := c.Targets(t.Context()); err == nil || !strings.Contains(err.Error(), "503") || len(err.Error()) > 400 {
		t.Error(err)
	}
	for _, base := range []string{"http://127.0.0.1:1", "http://\x7f"} {
		if _, err := systemtargets.New(base, static("tok")).Targets(t.Context()); err == nil {
			t.Error(base)
		}
	}
}
