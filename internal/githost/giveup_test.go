package githost

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const giveUpSha = "00000000000000000000000000000000000000aa"

// The three calls of giving up a branch (qits-5025), as the git host takes them.
func TestGivingUpABranchSendsWhatTheGithostExpects(t *testing.T) {
	ctx := context.Background()
	c, seen := server(t, 200, `{"ref":"refs/heads/ticket/qits-1","sha":"`+giveUpSha+`","contains":true}`)
	if sha, err := c.BranchHead(ctx, "qits", "repo", "ticket/qits-1"); err != nil || sha != giveUpSha {
		t.Fatal(sha, err)
	}
	if kept, err := c.Keeps(ctx, "qits", "repo", "ticket/qits-1", giveUpSha); err != nil || !kept {
		t.Fatal(kept, err)
	}
	gone, deletes := server(t, 204, "")
	if err := gone.GiveUpBranch(ctx, "qits", "repo", "ticket/qits-1", giveUpSha); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(append(*seen, *deletes...), "\n")
	want := "GET /githost/api/repositories/repo/branches/ticket/qits-1?project=qits\n" +
		"GET /githost/api/repositories/repo/contains?commit=" + giveUpSha + "&in=refs%2Fqits%2Fgiven-up%2Fticket%2Fqits-1%2F" + giveUpSha + "&project=qits\n" +
		"DELETE /githost/api/repositories/repo/branches/ticket/qits-1?expectedSha=" + giveUpSha + "&keep=true&project=qits&projectId=qits&repoName=repo"
	if got != want {
		t.Fatalf("%s\nwant\n%s", got, want)
	}
}

func TestGivingUpABranchTellsTheAnswersApart(t *testing.T) {
	ctx := context.Background()
	del := func(status int, body string) error {
		c, _ := server(t, status, body)
		return c.GiveUpBranch(ctx, "p", "r", "b", giveUpSha)
	}
	var refused *StatusError
	for _, code := range []string{RefMoved, "protected-branch", "kept-ref-taken"} {
		if err := del(409, `{"error":"`+code+`","detail":"why"}`); !errors.As(err, &refused) || refused.Status != 409 || refused.Code != code {
			t.Errorf("%s: %v", code, err)
		}
	}
	if err := del(404, `{"error":"no-such-branch"}`); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	// Nobody knows what these did.
	for name, err := range map[string]error{"a 500": del(500, `{"error":"io"}`), "a gateway's 404": del(404, `<html>`),
		"a gateway's 409": del(409, `<html>`), "a 200": del(200, `{}`)} {
		if err == nil || errors.As(err, &refused) || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	keeps := func(status int, body string) (bool, error) {
		c, _ := server(t, status, body)
		return c.Keeps(ctx, "p", "r", "b", giveUpSha)
	}
	for name, body := range map[int]string{404: `{"error":"no-such-commit"}`, 200: `{"contains":false}`} {
		if kept, err := keeps(name, body); kept || err != nil {
			t.Errorf("%d: %v %v", name, kept, err)
		}
	}
	for name, a := range map[string]struct {
		status int
		body   string
	}{"a 500": {500, `x`}, "another 404": {404, `{"error":"no-such-repository"}`}, "no JSON": {200, `{`}, "no answer in it": {200, `{}`}} {
		if kept, err := keeps(a.status, a.body); kept || err == nil {
			t.Errorf("%s: %v %v", name, kept, err)
		}
	}
	for name, a := range map[string]struct {
		status int
		body   string
	}{"a 500": {500, `x`}, "another 404": {404, `{"error":"no-such-repository"}`}, "no JSON": {200, `{`}, "no commit": {200, `{}`}} {
		c, _ := server(t, a.status, a.body)
		if _, err := c.BranchHead(ctx, "p", "r", "b"); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("head, %s: %v", name, err)
		}
	}
	c, _ := server(t, 404, `{"error":"no-such-branch"}`)
	if _, err := c.BranchHead(ctx, "p", "r", "b"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	down := &Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}
	_, headErr := down.BranchHead(ctx, "p", "r", "b")
	_, keepErr := down.Keeps(ctx, "p", "r", "b", giveUpSha)
	if headErr == nil || keepErr == nil || down.GiveUpBranch(ctx, "p", "r", "b", giveUpSha) == nil {
		t.Error("an unreachable git host passed")
	}
	_, headErr = down.BranchHead(ctx, "", "r", "b")
	_, keepErr = down.Keeps(ctx, "", "r", "b", giveUpSha)
	if headErr == nil || keepErr == nil || down.GiveUpBranch(ctx, "", "r", "b", giveUpSha) == nil {
		t.Error("a repository without its project passed")
	}
}

func TestCanKeep(t *testing.T) {
	room := 255 - len(KeptRef("", giveUpSha))
	for branch, want := range map[string]bool{"ticket/qits-1": true, "ticket/qits-1-a_b.c": true, "ticket/qits-1-ü": false, "ticket/qits-1-a+b": false,
		"ticket/qits-1-a..b": false, "": false, strings.Repeat("a", room): true, strings.Repeat("a", room+1): false} {
		if CanKeep(branch, giveUpSha) != want {
			t.Errorf("%q: not %v", branch, want)
		}
	}
}

func TestUnmergedCommits(t *testing.T) {
	ctx := context.Background()
	c, seen := server(t, 200, `{"branch":"x","parent":"main","truncated":false,"commits":[{"hash":"`+giveUpSha+`","date":"2026-11-02T03:04:05+02:00"},{"hash":"b"}]}`)
	got, err := c.UnmergedCommits(ctx, "qits", "repo", giveUpSha)
	if err != nil || len(got) != 2 || got[0].Hash != giveUpSha || !got[0].Date.Equal(time.Date(2026, 11, 2, 1, 4, 5, 0, time.UTC)) || !got[1].Date.IsZero() {
		t.Fatalf("%v %v", got, err)
	}
	if want := "GET /githost/api/repositories/repo/commits?branch=" + giveUpSha + "&project=qits"; (*seen)[0] != want {
		t.Fatalf("asked %s, want %s", (*seen)[0], want)
	}
	// None is an answer; the whole history, no list and no JSON are not.
	for body, ok := range map[string]bool{`{"parent":"main","commits":[]}`: true, `{"parent":null,"commits":[]}`: false, `{"parent":"main"}`: false, `{`: false} {
		c, _ := server(t, 200, body)
		if got, err := c.UnmergedCommits(ctx, "p", "r", "b"); ok != (err == nil) || len(got) != 0 {
			t.Errorf("%s: %v %v", body, got, err)
		}
	}
	c, _ = server(t, 404, `{"error":"no-such-rev"}`)
	if _, err := c.UnmergedCommits(ctx, "p", "r", "b"); err == nil {
		t.Error("a 404 passed")
	}
}
