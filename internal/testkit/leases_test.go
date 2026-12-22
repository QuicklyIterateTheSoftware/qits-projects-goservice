package testkit_test

import (
	"errors"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestTheFakeLeases(t *testing.T) {
	l := &testkit.Leases{Detail: "waiting"}
	ctx := t.Context()
	a, err := l.Create(ctx, systemleases.Request{ProjectID: "p", Spec: systemleases.Spec{Image: "i"}})
	if err != nil || a.State != systemleases.Queued || a.Detail != "waiting" || a.OwnerRef != "p" || l.Spec(a.ID).Image != "i" {
		t.Fatal(a, err)
	}
	if got, _ := l.Get(ctx, a.ID); got.ID != a.ID {
		t.Fatal(got)
	}
	if got, _ := l.Get(ctx, "none"); got != nil {
		t.Fatal(got)
	}
	if got, _ := l.Refresh(ctx, a.ID); got.ID != a.ID || *got.Generation != 1 {
		t.Fatal(got)
	}
	if got, _ := l.Refresh(ctx, a.ID); *got.Generation != 2 || len(l.Refreshed) != 2 {
		t.Fatal(got)
	}
	if got, _ := l.Refresh(ctx, "none"); got != nil {
		t.Fatal(got)
	}
	l.Resolvers(a.ID, true)
	l.Resolvers("none", true)
	if got, _ := l.Get(ctx, a.ID); !*got.ResolversStale {
		t.Fatal(got)
	}
	l.RefreshErr = errors.New("refused")
	if _, err := l.Refresh(ctx, a.ID); err == nil {
		t.Fatal("refused")
	}
	l.RefreshErr = nil
	if _, err := l.Capacity(ctx, "WORKSPACE"); err == nil {
		t.Fatal("no room set")
	}
	l.Room = &systemleases.Capacity{Grantable: 2}
	if c, err := l.Capacity(ctx, "WORKSPACE"); err != nil || c.Grantable != 2 {
		t.Fatal(c, err)
	}
	l.Set(a.ID, systemleases.Running, "")
	if list, _ := l.List(ctx); len(list) != 1 || list[0].State != systemleases.Running {
		t.Fatal(list)
	}
	if _, err := l.ReplaceSpec(ctx, a.ID, systemleases.Spec{Image: "j"}); err != nil || l.Spec(a.ID).Image != "j" {
		t.Fatal(err)
	}
	if _, err := l.ReplaceSpec(ctx, "none", systemleases.Spec{}); err == nil {
		t.Fatal("no such lease")
	}
	l.Linger = true
	if got, _ := l.End(ctx, a.ID, ""); got.State != systemleases.Ending {
		t.Fatal(got)
	}
	l.Linger = false
	if got, _ := l.End(ctx, a.ID, ""); got.State != systemleases.Ended {
		t.Fatal(got)
	}
	if got, _ := l.End(ctx, "none", ""); got != nil {
		t.Fatal(got)
	}
	if ok, _ := l.PurgeWorkVolume(ctx, "desk-p"); !ok || l.Purged[0] != "desk-p" {
		t.Fatal(l.Purged)
	}
	if targets, err := l.Targets(ctx); targets != nil || err != nil {
		t.Fatal(targets, err)
	}
	l.Err = errors.New("down")
	if _, err := l.Create(ctx, systemleases.Request{}); err == nil {
		t.Fatal("down")
	}
	if _, err := l.Get(ctx, a.ID); err == nil {
		t.Fatal("down")
	}
	if _, err := l.Capacity(ctx, "WORKSPACE"); err == nil {
		t.Fatal("down")
	}
	if _, err := l.List(ctx); err == nil {
		t.Fatal("down")
	}
	if _, err := l.ReplaceSpec(ctx, a.ID, systemleases.Spec{}); err == nil {
		t.Fatal("down")
	}
	if _, err := l.End(ctx, a.ID, ""); err == nil {
		t.Fatal("down")
	}
	if _, err := l.PurgeWorkVolume(ctx, "k"); err == nil {
		t.Fatal("down")
	}
}

func TestTheFakeTokens(t *testing.T) {
	k := &testkit.Tokens{}
	ctx := t.Context()
	issued, err := k.Commission(ctx, "desk-session", "p", nil, nil)
	if err != nil || issued.TokenID != "id-desk-session-1" || issued.Subject != "tok-desk-session-1" || k.Minted[0] != "desk-session" {
		t.Fatal(issued, err)
	}
	if !k.Delete(ctx, issued.TokenID) || k.Deleted[0] != issued.TokenID {
		t.Fatal(k.Deleted)
	}
	k.Keep, k.Fail = true, true
	if k.Delete(ctx, "x") {
		t.Fatal("kept")
	}
	if _, err := k.Commission(ctx, "k", "p", nil, nil); err == nil {
		t.Fatal("refused")
	}
	if live, ok := k.List(ctx); live != nil || !ok {
		t.Fatal(live, ok)
	}
	k.ListFails = true
	if _, ok := k.List(ctx); ok {
		t.Fatal("fails")
	}
}
