package work_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// Every door that reads a body caps it at the Java service's
// max-body-size: one byte over is a 413 before anything is read or
// written.
func TestEveryWorkDoorCapsItsBody(t *testing.T) {
	f := setup(t)
	f.epic("alpha", "Plan")
	over := testkit.PaddedJSON(`{}`, app.MaxBody+1)
	for _, d := range []struct{ method, path string }{
		{"PATCH", "/work/alpha-1"},
		{"PUT", "/work/alpha-1"},
		{"PUT", "/work/alpha-1/priority"},
		{"POST", "/work/alpha-1/children"},
		{"POST", "/work/alpha-1/status"},
		{"POST", "/work/transition"},
		{"POST", "/work/alpha-1/comments"},
		{"POST", "/work/alpha-1/dispatch"},
	} {
		if code, _ := f.env.Call(t, d.method, api+d.path, f.admin, over); code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s %s over the cap: %d", d.method, d.path, code)
		}
	}
	if got := f.must(200, "GET", "/work/alpha-1", f.admin, nil); str(got, "title") != "Plan" {
		t.Fatalf("an oversized body wrote: %v", got)
	}
}

// The wrapper closings name the wrapper as the git host knows it: a git host
// that cannot be read is a 502 naming it, never a list of guesses (Java
// TicketWrapperDone.closings).
func TestTheClosingsNeedTheGitHost(t *testing.T) {
	f, _, _ := dispatching(t)
	tk := f.ticket("alpha", "One")
	f.set(str(tk, "id"), "status", "VERIFIED")
	gh := f.env.Deps.Githost.(*testkit.Githost)
	gh.Err = errors.New("connection refused")
	code, raw := f.env.Call(t, "GET", api+"/projects/alpha/wrapper-closings", f.admin, nil)
	if code != http.StatusBadGateway || !strings.Contains(string(raw),
		"The project's wrapper repository could not be read from the git host: connection refused") {
		t.Fatalf("%d %s", code, raw)
	}
}
