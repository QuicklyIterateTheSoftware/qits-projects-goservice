package deployments_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
)

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

func TestHeldDeployments(t *testing.T) {
	status, body := 200, `{"deploymentRequests":[
		{"id":"d1","applicationName":"app","variant":null,"version":"2026.1227.1","environmentName":"dev","repositoryName":"app-service","projectSlug":"alpha",
			"releaseRequestQualifiedId":"a-rr-1","createdAt":"2026-12-27T09:00:00Z","autoResolve":{"releaseRequest":"a-rr-2","follows":"a-rr-3","toggle":null,"value":null,"state":"WAITING","detail":null}},
		{"id":"d2","applicationName":"app","variant":"arm","version":"2","environmentName":null,"repositoryName":null,"projectSlug":null,
			"releaseRequestQualifiedId":null,"createdAt":"2026-12-27T09:00:00Z","autoResolve":{"releaseRequest":null,"toggle":"new-login","value":false,"state":"IMPOSSIBLE","detail":"gone"}},
		{"id":"d3","applicationName":"app","version":"3","createdAt":"2026-12-27T09:00:00Z","autoResolve":null}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/deployments/api/deployment-requests?held=true" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := deployments.New(srv.URL+"/", static("tok"))
	nine, no := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC), false
	want := []deployments.Held{
		{ID: "d1", Application: "app", Version: "2026.1227.1", Environment: "dev", Repository: "app-service", Project: "alpha", ReleaseRequest: "a-rr-1",
			CreatedAt: nine, AutoResolve: &deployments.AutoResolve{ReleaseRequest: "a-rr-2", Follows: "a-rr-3", State: "WAITING"}},
		{ID: "d2", Application: "app", Variant: "arm", Version: "2", CreatedAt: nine,
			AutoResolve: &deployments.AutoResolve{Toggle: "new-login", Value: &no, State: "IMPOSSIBLE", Detail: "gone"}},
		{ID: "d3", Application: "app", Version: "3", CreatedAt: nine}}
	if got, err := c.HeldDeployments(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	body = `{"deploymentRequests":[]}`
	if got, err := c.HeldDeployments(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, body = range []string{``, `null`, `{}`, `<html>`, `{"deploymentRequests":[{"id":"d1"}]}`, `{"deploymentRequests":[{"applicationName":"app"}]}`} {
		if got, err := c.HeldDeployments(t.Context()); err == nil {
			t.Error(body, got)
		}
	}
	// A qits-deployments that does not know the parameter yet.
	status, body = 400, `{"message":"no filter`+strings.Repeat("x", 400)+`"}`
	if _, err := c.HeldDeployments(t.Context()); err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "no filter") || len(err.Error()) > 400 {
		t.Error(err)
	}
	for _, base := range []string{"http://127.0.0.1:1", "http://\x7f"} {
		if _, err := deployments.New(base, static("tok")).HeldDeployments(t.Context()); err == nil {
			t.Error(base)
		}
	}
}
