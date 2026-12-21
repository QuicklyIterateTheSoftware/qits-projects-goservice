package githost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T, status int, body string) (*Client, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, HTTP: srv.Client()}, &seen
}

// Every write answers a 4xx as a *StatusError carrying the githost's message
// and code (the error name when no code), and any other failure as a plain error.
func TestWritesSurfaceTheGithostsRefusal(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(c *Client) error{
		"CreateWrapper": func(c *Client) error { _, err := c.CreateWrapper(ctx, "p", "s", "https://up/x.git"); return err },
		"EnsureAgentConfig": func(c *Client) error {
			_, _, err := c.EnsureAgentConfig(ctx, "p")
			return err
		},
		"DeleteProjectRepositories": func(c *Client) error { return c.DeleteProjectRepositories(ctx, "p", "s") },
	}
	for name, call := range calls {
		c, _ := server(t, 409, `{"message":"taken","error":"CONFLICT"}`)
		var se *StatusError
		if err := call(c); !errors.As(err, &se) || se.Status != 409 || se.Code != "CONFLICT" || se.Message != "taken" || err.Error() != "taken" {
			t.Errorf("%s 409: %v", name, err)
		}
		c, _ = server(t, 422, `{"message":"bad","code":"C1","error":"E"}`)
		if err := call(c); !errors.As(err, &se) || se.Code != "C1" {
			t.Errorf("%s 422: %v", name, err)
		}
		// A 4xx without the problem shape keeps the body as the message.
		c, _ = server(t, 400, " plain text ")
		if err := call(c); !errors.As(err, &se) || se.Message != "plain text" {
			t.Errorf("%s plain: %v", name, err)
		}
		// A 5xx is no refusal: a plain error naming the status.
		c, _ = server(t, 502, `{"message":"gateway"}`)
		err := call(c)
		if err == nil || errors.As(err, &se) || !strings.Contains(err.Error(), "githost answered 502") {
			t.Errorf("%s 502: %v", name, err)
		}
		// Unreachable.
		down := &Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}
		if err := call(down); err == nil {
			t.Errorf("%s: unreachable passed", name)
		}
	}
	if (&StatusError{Status: 418}).Error() != "githost answered 418" {
		t.Error("a refusal with no message names its status")
	}
}

func TestWritesSendWhatTheGithostExpects(t *testing.T) {
	ctx := context.Background()
	c, seen := server(t, 201, `{"id":"r","name":"n"}`)
	if _, err := c.CreateWrapper(ctx, "p/1", "s", "  "); err != nil {
		t.Fatal(err)
	}
	if got := (*seen)[0]; got != "POST /githost/api/projects/p%2F1/wrapper-repository" {
		t.Fatalf("%s", got)
	}
	rec, created, err := c.EnsureAgentConfig(ctx, "p")
	if err != nil || !created || rec.ID != "r" {
		t.Fatalf("201 is created: %+v %v %v", rec, created, err)
	}
	for _, status := range []int{204, 404} {
		c, _ := server(t, status, ``)
		if err := c.DeleteProjectRepositories(ctx, "p", "s"); err != nil {
			t.Errorf("delete %d: %v", status, err)
		}
	}
}

func TestMalformedAnswersAreErrors(t *testing.T) {
	ctx := context.Background()
	c, _ := server(t, 200, `{`)
	if _, err := c.CreateWrapper(ctx, "p", "s", ""); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("wrapper: %v", err)
	}
	if _, _, err := c.EnsureAgentConfig(ctx, "p"); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("agent-config: %v", err)
	}
	if _, err := c.ListBranches(ctx, "r"); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Errorf("branches: %v", err)
	}
	c, _ = server(t, 404, ``)
	if _, err := c.ListBranches(ctx, "r"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing repository: %v", err)
	}
	c, _ = server(t, 500, `x`)
	if _, err := c.ListBranches(ctx, "r"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("a 500: %v", err)
	}
	down := &Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}
	if _, err := down.ListBranches(ctx, "r"); err == nil {
		t.Error("unreachable branches passed")
	}
	if _, err := down.Repository(ctx, "r"); err == nil {
		t.Error("unreachable repository passed")
	}
}
