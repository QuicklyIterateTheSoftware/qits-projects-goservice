package idptokens_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

var bg = context.Background()

// idp answers every call with status and body, recording the last request.
type idp struct {
	status int
	body   string
	method string
	path   string
	auth   string
}

func (f *idp) start(t *testing.T) *idptokens.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.method, f.path, f.auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}))
	t.Cleanup(srv.Close)
	return idptokens.New(srv.URL+"/idp/", "qits", "s3cret")
}

func TestDelete(t *testing.T) {
	f := &idp{}
	c := f.start(t)
	for _, a := range []struct {
		status int
		body   string
		gone   bool
	}{
		{204, ``, true}, {200, ``, true}, {500, ``, false}, {403, ``, false},
		{404, `{"error":"not_found","error_description":"no such token"}`, true},
		// Any other 404 is not qits-idp's word on the token (qits-4626).
		{404, ``, false}, {404, `<html>404 Not Found</html>`, false}, {404, "404 page not found\n", false},
		{404, `{"error":"no_route"}`, false}, {404, `{"message":"not_found"}`, false},
		{500, `{"error":"not_found"}`, false},
	} {
		f.status, f.body = a.status, a.body
		if got := c.Delete(bg, "a b"); got != a.gone {
			t.Fatal(a, got)
		}
	}
	if f.method != http.MethodDelete || f.path != "/idp/api/tokens/a b" || f.auth != "Basic cWl0czpzM2NyZXQ=" {
		t.Fatal(f.method, f.path, f.auth)
	}
	if c.Delete(bg, " ") || idptokens.New("http://x", "q", "").Delete(bg, "t") || idptokens.New("http://127.0.0.1:1", "q", "s").Delete(bg, "t") {
		t.Fatal("a blank id, no secret or no idp deletes nothing")
	}
}

func TestList(t *testing.T) {
	f := &idp{status: 200, body: `[{"tokenId":"t1","contextKind":"refinement","contextId":"7","createdAt":"2026-01-01T00:00:00Z"},
		{"tokenId":"","contextKind":"x"},{"tokenId":"t2","contextKind":"desk","createdAt":"never"}]`}
	c := f.start(t)
	live, ok := c.List(bg)
	if !ok || len(live) != 2 || live[0] != (idptokens.Live{TokenID: "t1", ContextKind: "refinement", ContextID: "7",
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}) || !live[1].CreatedAt.IsZero() {
		t.Fatal(live, ok)
	}
	f.body = `[]`
	if live, ok := c.List(bg); !ok || live == nil || len(live) != 0 {
		t.Fatal("an empty listing is a listing", live, ok)
	}
	for _, answer := range []struct {
		status int
		body   string
	}{{500, `[]`}, {200, `{}`}} {
		f.status, f.body = answer.status, answer.body
		if _, ok := c.List(bg); ok {
			t.Fatal("a failed listing is no listing:", answer)
		}
	}
	if _, ok := idptokens.New("http://x", "q", "").List(bg); ok {
		t.Fatal()
	}
	if _, ok := idptokens.New("http://127.0.0.1:1", "q", "s").List(bg); ok {
		t.Fatal()
	}
}
