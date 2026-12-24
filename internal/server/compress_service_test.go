package server_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// Through the service: a small answer and the project's event stream go
// uncompressed to a caller that accepts gzip.
func TestSmallAnswersAndStreamsAreNotCompressed(t *testing.T) {
	env := testkit.Start(t)
	if err := store.New(env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "p-alpha", Name: "alpha", Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	bearer := env.Idp.Person(t, api.Admin)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	get := func(ctx context.Context, path string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, "GET", env.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Accept-Encoding", "gzip")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := get(context.Background(), "/projects/api/projects/alpha/work")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || !strings.HasPrefix(string(body), `{"entities":`) {
		t.Errorf("%d %v %s", res.StatusCode, res.Header, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res = get(ctx, "/projects/api/projects/alpha/events")
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("%d %v", res.StatusCode, res.Header)
	}
}
