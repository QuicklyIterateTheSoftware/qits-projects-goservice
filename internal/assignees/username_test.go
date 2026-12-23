package assignees_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// A user is named by the subject or the username; anybody else has no name.
// The answer is used again, and asked anew for an id that is not in it.
func TestUserName(t *testing.T) {
	h := testkit.NewHolders("dana")
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	d := h.Directory()
	d.Now = func() time.Time { return now }
	ctx := context.Background()
	reads := func(want int) {
		t.Helper()
		if n, _ := h.Reads(); n != want {
			t.Fatalf("%d reads, want %d", n, want)
		}
	}
	for principal, want := range map[string]string{testkit.HolderID("dana"): "dana", "dana": "dana", "ghost": "",
		testkit.HolderID("erin"): "", "": ""} {
		if got := d.UserName(ctx, principal); got != want {
			t.Errorf("%q: %q", principal, got)
		}
	}
	reads(1)
	h.AddUser("erin")
	now = now.Add(assignees.TTL)
	d.UserName(ctx, "ghost")
	d.UserName(ctx, testkit.HolderID("dana"))
	reads(1)
	if got := d.UserName(ctx, testkit.HolderID("erin")); got != "erin" {
		t.Fatal(got)
	}
	reads(2)
	// Without an answer the last one serves, and nobody is asked again at once.
	h.Fail(errors.New("down"), nil)
	now = now.Add(assignees.NameKeep)
	for range 3 {
		if got := d.UserName(ctx, "dana"); got != "dana" {
			t.Fatal(got)
		}
	}
	reads(3)
	h.Fail(nil, nil)
	now = now.Add(assignees.NameRetry)
	d.UserName(ctx, "dana")
	reads(4)
	var none *assignees.Directory
	if none.UserName(ctx, "dana") != "" || (&assignees.Directory{}).UserName(ctx, "dana") != "" {
		t.Error("nobody to ask")
	}
}

// slow answers once told to.
type slow struct {
	answer chan struct{}
	asked  atomic.Int32
}

func (s *slow) Users(ctx context.Context) ([]assignees.Person, error) {
	s.asked.Add(1)
	select {
	case <-s.answer:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []assignees.Person{{Subject: testkit.HolderID("dana"), Username: "dana"}}, nil
}

// A slow answer costs one wait in all, and serves later calls, also when the
// caller that asked is gone.
func TestASlowNameIsNoName(t *testing.T) {
	s := &slow{answer: make(chan struct{})}
	d := &assignees.Directory{Users: s}
	ctx, gone := context.WithCancel(context.Background())
	start := time.Now()
	for range 20 {
		if got := d.UserName(ctx, testkit.HolderID("dana")); got != "" {
			t.Fatal(got)
		}
	}
	if took := time.Since(start); took > 5*assignees.NameWait || s.asked.Load() != 1 {
		t.Fatalf("20 names took %v and asked %d times", took, s.asked.Load())
	}
	gone()
	close(s.answer)
	for end := time.Now().Add(20 * time.Second); d.UserName(context.Background(), testkit.HolderID("dana")) != "dana"; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the late answer was lost")
		}
	}
	if s.asked.Load() != 1 {
		t.Fatal(s.asked.Load())
	}
}

func TestHoldsID(t *testing.T) {
	for text, want := range map[string]bool{testkit.HolderID("dana"): true, "tok-workspace-agent-" + testkit.HolderID("x"): true,
		"dana": false, "tok-project-agent-alpha-red-fox": false, "": false} {
		if assignees.HoldsID(text) != want {
			t.Error(text)
		}
	}
}
