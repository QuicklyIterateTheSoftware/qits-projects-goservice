package releases

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

var nine = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

func TestOpenRequests(t *testing.T) {
	const at = "GET /release/api/projects/alpha/release-requests"
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(200, `{"requests":[
		{"qualifiedId":"a-rr-3","state":"PENDING","repoName":"app","detail":"waits","approvalState":"WAITING","deployHold":true,
			"deployHoldBy":"desk","deployHoldByAgentId":null,"deployHoldAt":"2026-12-27T09:00:00Z","deployHoldReason":"qits-1"},
		{"qualifiedId":"a-rr-2","state":"RELEASED","repoName":null,"detail":null,"approvalState":null,"deployHold":false,"deployHoldBy":"ann"},
		{"qualifiedId":"a-rr-1","state":"FINALIZED","repoName":"app"}]}`)})
	got, err := c.OpenRequests(t.Context(), "alpha")
	want := []app.OpenRequest{{QualifiedID: "a-rr-3", State: "PENDING", Repository: "app", Detail: "waits", ApprovalState: "WAITING",
		Hold: &app.DeployHold{By: "desk", At: &nine, Reason: "qits-1"}}, {QualifiedID: "a-rr-2", State: "RELEASED"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(rec.seen) != 1 || rec.seen[0] != at {
		t.Fatalf("%+v, %v, asked %v", got, err, rec.seen)
	}
	for body, status := range map[string]int{`{}`: 200, `{"requests":null}`: 200, `<html>`: 200, `{"requests":[{"state":"PENDING"}]}`: 200,
		`{"requests":[{"qualifiedId":"a-rr-1"}]}`: 200, `down`: 503} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(status, body)})
		if got, err := c.OpenRequests(t.Context(), "alpha"); err == nil {
			t.Errorf("%d %s reads %+v", status, body, got)
		}
	}
	_, c = newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(200, `{"requests":[]}`)})
	if got, err := c.OpenRequests(t.Context(), "alpha"); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := (&Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}).OpenRequests(t.Context(), "alpha"); err == nil {
		t.Fatal("no answer is no error")
	}
}

func TestRequestComments(t *testing.T) {
	const at = "GET /release/api/repositories/-/release-requests/a-rr-1/threads"
	rec, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(200, `{"threads":[
		{"id":"t1","resolved":false,"comments":[
			{"id":"c1","author":"ann","authorAgentId":null,"body":"@desk look","createdAt":"2026-12-27T09:00:00Z"},
			{"id":"c2","author":"desk","authorAgentId":"a1","body":"Done.","createdAt":"2026-12-27T09:00:00Z"}]},
		{"id":"t2","resolved":true,"comments":[]}]}`)})
	got, err := c.RequestComments(t.Context(), "a-rr-1")
	want := []app.RequestComment{{ThreadID: "t1", ID: "c1", Author: "ann", Body: "@desk look", CreatedAt: nine},
		{ThreadID: "t1", ID: "c2", Author: "desk", AuthorAgentID: "a1", Body: "Done.", CreatedAt: nine}}
	if err != nil || !reflect.DeepEqual(got, want) || len(rec.seen) != 1 || rec.seen[0] != at+"?includeRead=true" {
		t.Fatalf("%+v, %v, asked %v", got, err, rec.seen)
	}
	for body, status := range map[string]int{`{}`: 200, `<html>`: 200, `{"threads":[{"id":"t1"}]}`: 200, `{"threads":[{"comments":[]}]}`: 200,
		`{"threads":[{"id":"t1","comments":[{"id":"c1"}]}]}`: 200, `{"code":"NO_SUCH_RELEASE_REQUEST"}`: 404} {
		_, c := newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(status, body)})
		if got, err := c.RequestComments(t.Context(), "a-rr-1"); err == nil {
			t.Errorf("%d %s reads %+v", status, body, got)
		}
	}
	if _, err := (&Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}).RequestComments(t.Context(), "a-rr-1"); err == nil {
		t.Fatal("no answer is no error")
	}
}
