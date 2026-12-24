package githost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// plain404s are 404s that name nothing of the githost's: a gateway without a
// route, a service that is just starting, another service.
var plain404s = map[string]string{
	"an empty body":               ``,
	"a gateway's page":            `<html><body><h1>404 Not Found</h1></body></html>`,
	"a mux without the route":     "404 page not found\n",
	"another code":                `{"error":"no-such-route"}`,
	"the code in another field":   `{"code":"no-such-repository","message":"no-such-path"}`,
	"the code inside a sentence":  `{"error":"no-such-repository here"}`,
	"a list instead of an object": `["no-such-repository"]`,
}

// A thing is missing only when the githost names it by its code; any other
// 404 is a failure, never ErrNotFound (qits-4626).
func TestOnlyA404ThatNamesTheThingIsMissing(t *testing.T) {
	ctx := context.Background()
	reads := map[string]struct {
		codes []string
		wrong string // a code of the githost that says nothing of this read
		call  func(c *Client) error
	}{
		"Repository": {[]string{"no-such-repository"}, "no-such-path",
			func(c *Client) error { _, err := c.Repository(ctx, "00000000-0000-4000-8000-000000000001"); return err }},
		"File": {[]string{"no-such-rev", "no-such-path"}, "no-such-repository",
			func(c *Client) error { _, err := c.File(ctx, "p", "r", "main", "p"); return err }},
		// A branch list is asked by a name the githost gave: that the name leads
		// nowhere does not say that there is no branch.
		"ListBranches": {nil, "no-such-repository",
			func(c *Client) error { _, err := c.ListBranches(ctx, "p", "r"); return err }},
	}
	for name, read := range reads {
		for _, code := range read.codes {
			c, _ := server(t, 404, `{"error":"`+code+`"}`)
			if err := read.call(c); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s, %s: %v; want ErrNotFound", name, code, err)
			}
			c, _ = server(t, 502, `{"error":"`+code+`"}`)
			if err := read.call(c); err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("%s, %s with a 502: %v; want a failure", name, code, err)
			}
		}
		for what, body := range plain404s {
			c, _ := server(t, 404, body)
			if err := read.call(c); err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "404") {
				t.Errorf("%s, %s: %v; want a failure naming the 404", name, what, err)
			}
		}
		c, _ := server(t, 404, `{"error":"`+read.wrong+`"}`)
		if err := read.call(c); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s, %s: %v; want a failure", name, read.wrong, err)
		}
	}
}

// A project's repositories count as deleted on a 200 or 204, or when the
// githost knows no such project and holds no repository of it. Its caller
// removes the project then, so any other answer is a failure.
func TestDeleteProjectRepositoriesNeedsAConfirmedAnswer(t *testing.T) {
	ctx := context.Background()
	const unknown = `{"error":"no-such-project"}`
	for name, a := range map[string]struct {
		status       int
		body         string
		listed       int
		repositories string
		deleted      bool
	}{
		"deleted":                               {200, `{"deleted":["r"]}`, 500, ``, true},
		"deleted, no body":                      {204, ``, 500, ``, true},
		"no such project, no repository":        {404, unknown, 200, `{"repositories":[]}`, true},
		"no such project, but its repositories": {404, unknown, 200, `{"repositories":[{"id":"r"}]}`, false},
		"no such project, the list fails":       {404, unknown, 503, ``, false},
		"no such project, the list is a 404":    {404, unknown, 404, `<html>`, false},
		"another code":                          {404, `{"error":"no-such-repository"}`, 200, `{"repositories":[]}`, false},
		"a gateway's page":                      {404, `<html>404 Not Found</html>`, 200, `{"repositories":[]}`, false},
		"an empty 404":                          {404, ``, 200, `{"repositories":[]}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				// By the id: a slug the githost does not know leads to no row.
				if r.URL.Path != "/githost/api/projects/p/repositories" {
					_, _ = w.Write([]byte(`{"repositories":[]}`))
					return
				}
				w.WriteHeader(a.listed)
				_, _ = w.Write([]byte(a.repositories))
				return
			}
			if r.URL.Path != "/githost/api/projects/s/repositories" {
				t.Errorf("%s: deleted at %s", name, r.URL.Path)
			}
			w.WriteHeader(a.status)
			_, _ = w.Write([]byte(a.body))
		}))
		err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).DeleteProjectRepositories(ctx, "p", "s")
		srv.Close()
		if (err == nil) != a.deleted {
			t.Errorf("%s: %v; want deleted %v", name, err, a.deleted)
		}
		// No refusal of the githost's: the caller must not hear a 404 about its project.
		var se *StatusError
		if errors.As(err, &se) {
			t.Errorf("%s: a %d refusal: %v", name, se.Status, err)
		}
	}
}

// Insist asks again for a failure only, a pause apart, and gives up.
func TestInsist(t *testing.T) {
	defer func(d time.Duration) { InsistPause = d }(InsistPause)
	InsistPause = time.Millisecond
	down := errors.New("down")
	for name, c := range map[string]struct {
		answers []error
		want    error
		calls   int
	}{
		"an answer":           {[]error{nil}, nil, 1},
		"missing":             {[]error{ErrNotFound}, ErrNotFound, 1},
		"back after two":      {[]error{down, down, nil}, nil, 3},
		"missing after a 404": {[]error{down, ErrNotFound}, ErrNotFound, 2},
		"down":                {[]error{down, down, down, nil}, down, 3},
	} {
		calls := 0
		err := Insist(context.Background(), func() error { calls++; return c.answers[calls-1] })
		if !errors.Is(err, c.want) || calls != c.calls {
			t.Errorf("%s: %v after %d calls", name, err, calls)
		}
	}
	InsistPause = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Insist(ctx, func() error { return down }); !errors.Is(err, down) {
		t.Errorf("a caller that is gone: %v", err)
	}
}
