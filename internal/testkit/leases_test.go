package testkit_test

import (
	"errors"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestTheFakeLeases(t *testing.T) {
	l := &testkit.Leases{}
	ctx := t.Context()
	if _, err := l.Capacity(ctx, "WORKSPACE"); err == nil {
		t.Fatal("no room set")
	}
	l.Room = &systemleases.Capacity{Grantable: 2}
	if c, err := l.Capacity(ctx, "WORKSPACE"); err != nil || c.Grantable != 2 {
		t.Fatal(c, err)
	}
	l.Err = errors.New("down")
	if _, err := l.Capacity(ctx, "WORKSPACE"); err == nil {
		t.Fatal("down")
	}
}

func TestTheFakeTokens(t *testing.T) {
	k := &testkit.Tokens{}
	ctx := t.Context()
	if !k.Delete(ctx, "a") || k.Deleted[0] != "a" {
		t.Fatal(k.Deleted)
	}
	k.Keep = true
	if k.Delete(ctx, "x") {
		t.Fatal("kept")
	}
	if live, ok := k.List(ctx); live != nil || !ok {
		t.Fatal(live, ok)
	}
	k.ListFails = true
	if _, ok := k.List(ctx); ok {
		t.Fatal("fails")
	}
}
