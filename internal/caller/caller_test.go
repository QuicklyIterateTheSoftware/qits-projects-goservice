package caller_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

func with(t *testing.T, extra jwt.MapClaims, credType string, groups ...string) caller.Caller {
	t.Helper()
	return caller.From(checked(t, extra, credType, groups...))
}

// withPlatform is with on a request that carries the id of the platform's project.
func withPlatform(t *testing.T, platform string, extra jwt.MapClaims, groups ...string) caller.Caller {
	t.Helper()
	return caller.From(caller.WithPlatformProject(checked(t, extra, "", groups...), platform))
}

func checked(t *testing.T, extra jwt.MapClaims, credType string, groups ...string) context.Context {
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
	return auth.WithClaims(context.Background(), c)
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

// The platform's desk is a desk of the platform's project, or one of the kind
// desk-delivery without a project claim, which no read of that project has to
// tell (qits-5426). HomeProject is the project it acts from.
func TestIsPlatformDesk(t *testing.T) {
	const platform = "p-qits"
	desk := []string{caller.Agent, caller.Desk, caller.DeskAdmin}
	kind := caller.DeskContextKind
	for _, c := range []struct {
		name   string
		claims jwt.MapClaims
		groups []string
		// read and unread: it is the platform's desk with that project's id known, and not.
		read, unread bool
		home         string
	}{
		{"the claim", jwt.MapClaims{"project": platform}, desk, true, false, platform},
		{"the claim and the kind", jwt.MapClaims{"project": platform, "context_kind": kind}, desk, true, false, platform},
		{"the claim and another kind", jwt.MapClaims{"project": platform, "context_kind": "desk-session"}, desk, true, false, platform},
		{"no claim", jwt.MapClaims{"context_kind": kind}, desk, true, true, platform},
		{"a null claim", jwt.MapClaims{"context_kind": kind, "project": nil}, desk, true, true, platform},
		{"an empty claim", jwt.MapClaims{"context_kind": kind, "project": ""}, desk, true, true, platform},
		{"a blank claim", jwt.MapClaims{"context_kind": kind, "project": " \t"}, desk, true, true, platform},
		{"no claim, qits:desk alone", jwt.MapClaims{"context_kind": kind}, []string{caller.Desk}, true, true, platform},
		{"another project", jwt.MapClaims{"context_kind": kind, "project": "q"}, desk, false, false, "q"},
		{"every project", jwt.MapClaims{"context_kind": kind, "project": "*"}, desk, false, false, "*"},
		{"a list", jwt.MapClaims{"context_kind": kind, "project": []string{platform}}, desk, false, false, ""},
		{"an empty list", jwt.MapClaims{"context_kind": kind, "project": []string{}}, desk, false, false, ""},
		{"a number", jwt.MapClaims{"context_kind": kind, "project": 7}, desk, false, false, ""},
		{"no claim, another kind", jwt.MapClaims{"context_kind": "desk-session"}, desk, false, false, ""},
		{"no claim, no kind", nil, desk, false, false, ""},
		{"no claim, no qits:desk", jwt.MapClaims{"context_kind": kind}, []string{caller.Agent, caller.DeskAdmin}, false, false, ""},
		{"no claim, an admin", jwt.MapClaims{"context_kind": kind}, append([]string{caller.Admin}, desk...), false, false, ""},
		{"no claim, an admin agent", jwt.MapClaims{"context_kind": kind}, append([]string{caller.AdminAgent}, desk...), false, false, ""},
		{"no claim, a platform service", jwt.MapClaims{"context_kind": kind}, append([]string{caller.System}, desk...), false, false, ""},
		{"an agent without a claim", jwt.MapClaims{"context_kind": "workspace"}, []string{caller.Agent}, false, false, ""},
	} {
		read, unread := withPlatform(t, platform, c.claims, c.groups...), withPlatform(t, "", c.claims, c.groups...)
		if read.IsPlatformDesk() != c.read || unread.IsPlatformDesk() != c.unread {
			t.Errorf("%s: read %v, unread %v", c.name, read.IsPlatformDesk(), unread.IsPlatformDesk())
		}
		every := c.claims["project"] == "*"
		if read.CoversProject("other") != (c.read || every) || unread.CoversProject("other") != (c.unread || every) ||
			read.CoversProject("") != every {
			t.Errorf("%s: covers", c.name)
		}
		if got := read.HomeProject(); got != c.home {
			t.Errorf("%s: home %q, want %q", c.name, got, c.home)
		}
		if got := unread.HomeProject(); c.unread && got != "" {
			t.Errorf("%s: home %q while the platform's project is unread", c.name, got)
		}
	}
	if c := caller.From(context.Background()); c.IsPlatformDesk() || c.HomeProject() != "" {
		t.Error("nobody")
	}
}

// Who is an agent of no project, and by which id it holds items (qits-5427).
func TestFreeAgent(t *testing.T) {
	const a, b = "0196a000-0000-7000-8000-0000000000aa", "0196a000-0000-7000-8000-0000000000bb"
	for _, c := range []struct {
		name   string
		claims jwt.MapClaims
		roles  []string
		free   bool
		id     string
	}{
		{"a work agent", jwt.MapClaims{"context_kind": "workspace", "agent": a, "agent_id": strings.ToUpper(a)}, nil, true, a},
		{"a blank project", jwt.MapClaims{"context_kind": "workspace", "agent": a, "project": " "}, nil, true, a},
		{"a container", jwt.MapClaims{"context_kind": "workspace", "workspace": "w"}, nil, true, ""},
		{"a work agent's agent_id alone", jwt.MapClaims{"context_kind": "workspace", "agent_id": a}, nil, true, ""},
		{"a project agent", jwt.MapClaims{"context_kind": "project-agent", "agent_id": a}, nil, true, a},
		{"no UUID", jwt.MapClaims{"context_kind": "project-agent", "agent_id": "x"}, nil, true, ""},
		{"a named agent", jwt.MapClaims{"context_kind": "named-agent", "agent_id": a, "agent": a}, nil, true, ""},
		{"a refinement room", jwt.MapClaims{"context_kind": "refinement", "agent_id": a}, nil, true, ""},
		{"a desk session", jwt.MapClaims{"context_kind": "desk-session", "agent_id": a}, nil, true, ""},
		{"two agents", jwt.MapClaims{"context_kind": "workspace", "agent": a, "agent_id": b}, nil, false, ""},
		{"two agents of a project agent", jwt.MapClaims{"context_kind": "project-agent", "agent": a, "agent_id": b}, nil, false, ""},
		{"a project", jwt.MapClaims{"context_kind": "workspace", "agent": a, "project": "p"}, nil, false, ""},
		{"every project", jwt.MapClaims{"context_kind": "workspace", "agent": a, "project": "*"}, nil, false, ""},
		{"a project that is no string", jwt.MapClaims{"context_kind": "workspace", "agent": a, "project": 7}, nil, false, ""},
		{"a CI run", jwt.MapClaims{"context_kind": "ci-run", "agent": a}, nil, false, ""},
		{"no kind", jwt.MapClaims{"agent": a}, nil, false, ""},
		{"the desk", jwt.MapClaims{"context_kind": "desk-delivery", "agent_id": a}, []string{caller.Desk}, false, ""},
		{"an admin agent", jwt.MapClaims{"context_kind": "workspace-admin", "agent": a}, []string{caller.AdminAgent}, false, a},
		{"a service", jwt.MapClaims{"context_kind": "workspace", "agent": a}, []string{caller.System}, false, a},
	} {
		got := with(t, c.claims, "", append(c.roles, caller.Agent)...)
		if got.IsFreeAgent() != c.free || got.HolderID() != c.id {
			t.Errorf("%s: free %v, id %q", c.name, got.IsFreeAgent(), got.HolderID())
		}
	}
	if with(t, jwt.MapClaims{"context_kind": "workspace", "agent": a}, "").IsFreeAgent() {
		t.Error("free without qits:agent")
	}
}
