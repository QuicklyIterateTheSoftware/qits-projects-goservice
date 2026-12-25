package caller_test

import (
	"context"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

func with(t *testing.T, extra jwt.MapClaims, credType string, groups ...string) caller.Caller {
	t.Helper()
	claims := jwt.MapClaims{"sub": "s1"}
	for k, v := range extra {
		claims[k] = v
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	c := &auth.Claims{Groups: groups, CredentialType: credType, Raw: raw}
	c.Subject = "s1"
	return caller.From(auth.WithClaims(context.Background(), c))
}

func TestAnonymous(t *testing.T) {
	c := caller.From(context.Background())
	if !c.Anonymous() || c.Has(caller.Admin) || c.Name() != "" || c.Subject() != "" || c.IsPerson() || c.Claim("x") != "" {
		t.Fatal("anonymous")
	}
}

func TestNamesAndClaims(t *testing.T) {
	if n := with(t, jwt.MapClaims{"upn": "u", "preferred_username": "p"}, "").Name(); n != "u" {
		t.Fatal(n)
	}
	if n := with(t, jwt.MapClaims{"preferred_username": " p "}, "").Name(); n != "p" {
		t.Fatal(n)
	}
	c := with(t, nil, "")
	if c.Name() != "s1" || c.Subject() != "s1" || c.Anonymous() {
		t.Fatal(c.Name())
	}
	if !with(t, jwt.MapClaims{"project": "*"}, "").CoversProject("p") || with(t, nil, "").CoversProject("p") ||
		!with(t, jwt.MapClaims{"project": "p"}, "").CoversProject("p") || with(t, jwt.MapClaims{"project": "q"}, "").CoversProject("p") {
		t.Fatal("covers")
	}
	if !with(t, jwt.MapClaims{"context_kind": "project-agent"}, "").IsProjectAgent() {
		t.Fatal("project agent")
	}
}

func TestRoles(t *testing.T) {
	desk := with(t, nil, "", caller.Desk)
	if !desk.IsDesk() || !desk.IsDeskMover() || with(t, nil, "", caller.Desk, caller.System).IsDesk() ||
		with(t, nil, "", caller.Desk, caller.Admin).IsDeskMover() {
		t.Fatal("desk")
	}
	if !with(t, nil, "", caller.Agent).IsBoundAgent(caller.Admin) || with(t, nil, "", caller.Agent, caller.Admin).IsBoundAgent(caller.Admin) {
		t.Fatal("bound agent")
	}
	if !with(t, nil, "", caller.Agent, caller.Admin).HasAny(caller.System, caller.Admin) {
		t.Fatal("any")
	}
}

func TestIsPerson(t *testing.T) {
	for _, c := range []struct {
		name string
		c    caller.Caller
		want bool
	}{
		{"cli admin", with(t, nil, "cli", caller.Admin), true},
		{"cli admin agent", with(t, nil, "cli", caller.AdminAgent), true},
		{"not cli", with(t, nil, "agent", caller.Admin), false},
		{"context", with(t, jwt.MapClaims{"context_kind": "workspace"}, "cli", caller.Admin), false},
		{"client", with(t, nil, "cli", caller.Admin, "clients/x"), false},
		{"no admin", with(t, nil, "cli", caller.Agent), false},
	} {
		if got := c.c.IsPerson(); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestBoundEntity(t *testing.T) {
	cases := []struct {
		claims jwt.MapClaims
		want   string
		bound  bool
	}{
		{jwt.MapClaims{}, "", false},
		{jwt.MapClaims{"entity": nil}, "", false},
		{jwt.MapClaims{"entity": " e1\t"}, "e1", true},
		// a blank claim binds to nothing, as an absent one does (qits-3441).
		{jwt.MapClaims{"entity": ""}, "", false},
		{jwt.MapClaims{"entity": " \t"}, "", false},
		{jwt.MapClaims{"entity": 7}, "7", true},
	}
	for _, c := range cases {
		if got, ok := with(t, c.claims, "").BoundEntity(); got != c.want || ok != c.bound {
			t.Errorf("%v: %q %v", c.claims, got, ok)
		}
	}
	if _, ok := caller.From(context.Background()).BoundEntity(); ok {
		t.Fatal("anonymous")
	}
}

// Self is this service in process: qits:system under its own name, no
// project, not a person.
func TestSelf(t *testing.T) {
	c := caller.Self("qits-projects")
	if c.Anonymous() || !c.Has(caller.System) || c.Name() != "qits-projects" || c.Subject() != "qits-projects" ||
		c.IsPerson() || c.IsDesk() || c.CoversProject("p") {
		t.Fatalf("%+v", c)
	}
}

// A caller's author name is its agent id when that is a UUID, else its
// principal's name; an anonymous caller has none.
func TestAuthor(t *testing.T) {
	const agent = "0194f3c2-0000-7000-8000-00000000000a"
	for want, c := range map[string]caller.Caller{
		agent: with(t, jwt.MapClaims{"agent": agent, "preferred_username": "p"}, ""),
		"p":   with(t, jwt.MapClaims{"agent": "not-a-uuid", "preferred_username": "p"}, ""),
		"s1":  with(t, nil, ""),
		"":    caller.From(context.Background()),
	} {
		if got := c.Author(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
