package access_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// with is a caller holding groups, bound to project when it is not "".
func with(t *testing.T, project string, groups ...string) caller.Caller {
	t.Helper()
	claims := jwt.MapClaims{"sub": "s1"}
	if project != "" {
		claims["project"] = project
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	c := &auth.Claims{Groups: groups, Raw: raw}
	c.Subject = "s1"
	return caller.From(auth.WithClaims(context.Background(), c))
}

// refusal is err's status and message; 0 and "" for nil.
func refusal(err error) (int, string) {
	var he *app.HTTPError
	if errors.As(err, &he) {
		return he.Status, he.Message
	}
	return 0, ""
}

func TestRequireProject(t *testing.T) {
	cases := []struct {
		name   string
		c      caller.Caller
		status int
		msg    string
	}{
		{"an admin anywhere", with(t, "", caller.Admin), 0, ""},
		{"an agent in its project", with(t, "p", caller.Agent), 0, ""},
		{"an agent of every project", with(t, "*", caller.Agent), 0, ""},
		{"an agent with system", with(t, "q", caller.Agent, caller.System), 0, ""},
		{"an agent elsewhere", with(t, "q", caller.Agent), http.StatusForbidden, "An agent may write only the entities of its own project."},
		{"an agent with no project", with(t, "", caller.Agent), http.StatusForbidden, "An agent may write only the entities of its own project."},
		{"the desk elsewhere", with(t, "q", caller.Desk), http.StatusForbidden, "The delivery desk may write only the entities of its own project."},
		{"the desk at home", with(t, "p", caller.Desk), 0, ""},
		{"a desk admin", with(t, "", caller.DeskAdmin), 0, ""},
	}
	for _, c := range cases {
		status, msg := refusal(access.RequireProject(c.c, "p"))
		if status != c.status || msg != c.msg {
			t.Errorf("%s: %d %q", c.name, status, msg)
		}
	}
}

func TestRequireIdeaWriter(t *testing.T) {
	if status, _ := refusal(access.RequireIdeaWriter(with(t, "p", caller.Agent))); status != http.StatusForbidden {
		t.Fatal("a plain agent writes no idea")
	}
	for _, c := range []caller.Caller{
		with(t, "p", caller.Agent, caller.Desk), with(t, "p", caller.Agent, caller.DeskAdmin),
		with(t, "", caller.Agent, caller.Admin), with(t, "", caller.Desk), with(t, "", caller.Admin),
	} {
		if err := access.RequireIdeaWriter(c); err != nil {
			t.Fatal(err)
		}
	}
}

// bound is a caller whose token carries the entity claim (any JSON value).
func bound(t *testing.T, entity any, groups ...string) caller.Caller {
	t.Helper()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "s1", "entity": entity}).SignedString([]byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	c := &auth.Claims{Groups: groups, Raw: raw}
	return caller.From(auth.WithClaims(context.Background(), c))
}

func TestRequireEntity(t *testing.T) {
	refused := "This credential is bound to entity %s and may not reach the refinement of entity e1."
	cases := []struct {
		name string
		c    caller.Caller
		msg  string
	}{
		{"no claim", with(t, "p", caller.Agent), ""},
		{"its own entity", bound(t, " e1 ", caller.Agent), ""},
		{"its own entity by its qualified id", bound(t, " Alpha-1 ", caller.Agent), ""},
		{"another entity", bound(t, "e2", caller.Agent), "e2"},
		{"another entity by its qualified id", bound(t, "alpha-10", caller.Agent), "alpha-10"},
		{"another entity, whatever the roles", bound(t, "e2", caller.Admin, caller.System), "e2"},
		// Java EntitiesPrincipal.entityOf: a blank claim binds to nothing,
		// as an absent one does (qits-3441).
		{"a blank claim binds to nothing", bound(t, "  ", caller.Agent), ""},
		{"an empty claim binds to nothing", bound(t, "", caller.Agent), ""},
		{"a claim that is no string is read as text", bound(t, 7, caller.Agent), "7"},
	}
	for _, c := range cases {
		status, msg := refusal(access.RequireEntity(c.c, "e1", "alpha-1"))
		want := ""
		if c.msg != "" {
			want = fmt.Sprintf(refused, c.msg)
		}
		if msg != want || (want != "" && status != http.StatusForbidden) {
			t.Errorf("%s: %d %q, want %q", c.name, status, msg, want)
		}
		if access.SeesEntity(c.c, "e1", "alpha-1") != (want == "") {
			t.Errorf("%s: sees %v", c.name, !(want == ""))
		}
	}
	// An item without a qualified id is reached by its id alone, whatever the claim.
	if access.SeesEntity(bound(t, "alpha-1", caller.Agent), "e1", "") || !access.SeesEntity(bound(t, "", caller.Agent), "e1", "") {
		t.Error("an item without a qualified id")
	}
}

func TestRequireDeskProject(t *testing.T) {
	for _, c := range []struct {
		name   string
		c      caller.Caller
		status int
	}{
		{"the desk at home", with(t, "p", caller.Desk, caller.DeskAdmin), 0},
		{"the desk elsewhere", with(t, "q", caller.Desk, caller.DeskAdmin), http.StatusForbidden},
		// A desk-admin token without qits:desk is not judged as the desk here;
		// the desk's own doors bind it with RequireCallerProject (qits-3454).
		{"a desk admin without the desk role elsewhere", with(t, "q", caller.DeskAdmin), 0},
		{"an admin", with(t, "", caller.Admin), 0},
	} {
		status, msg := refusal(access.RequireDeskProject(c.c, "p"))
		if status != c.status || (status != 0 && msg != "The delivery desk may act only in its own project, and this belongs to another.") {
			t.Errorf("%s: %d %q", c.name, status, msg)
		}
	}
}

func TestRequireCallerProject(t *testing.T) {
	const notOwn = "This token may act only in its own project, and this belongs to another."
	const desk = "The delivery desk may act only in its own project, and this belongs to another."
	for _, c := range []struct {
		name   string
		c      caller.Caller
		status int
		msg    string
	}{
		{"an admin anywhere", with(t, "", caller.Admin), 0, ""},
		{"a platform service anywhere", with(t, "", caller.System), 0, ""},
		{"an admin agent anywhere", with(t, "q", caller.AdminAgent, caller.DeskAdmin), 0, ""},
		{"an agent at home", with(t, "p", caller.Agent), 0, ""},
		{"an agent elsewhere", with(t, "q", caller.Agent), http.StatusForbidden, notOwn},
		{"an agent with no project", with(t, "", caller.Agent), http.StatusForbidden, notOwn},
		{"the desk elsewhere", with(t, "q", caller.Agent, caller.Desk, caller.DeskAdmin), http.StatusForbidden, desk},
		{"a desk admin without the desk role elsewhere", with(t, "q", caller.Agent, caller.DeskAdmin), http.StatusForbidden, notOwn},
		{"a desk admin without the desk role at home", with(t, "p", caller.Agent, caller.DeskAdmin), 0, ""},
	} {
		status, msg := refusal(access.RequireCallerProject(c.c, "p"))
		if status != c.status || msg != c.msg {
			t.Errorf("%s: %d %q", c.name, status, msg)
		}
	}
}

// The platform's one desk serves every project (qits-5058): only a desk's
// token bound to the platform's project is it, and only once that project
// was read, or one of the kind desk-delivery without a project (qits-5426).
func TestThePlatformsDesk(t *testing.T) {
	const platform = "platform"
	mint := func(platformID string, claims jwt.MapClaims, groups ...string) caller.Caller {
		t.Helper()
		raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("k"))
		if err != nil {
			t.Fatal(err)
		}
		return caller.From(caller.WithPlatformProject(auth.WithClaims(context.Background(), &auth.Claims{Groups: groups, Raw: raw}), platformID))
	}
	as := func(platformID, project string, groups ...string) caller.Caller {
		t.Helper()
		return mint(platformID, jwt.MapClaims{"sub": "s1", "project": project}, groups...)
	}
	desk := []string{caller.Agent, caller.Desk, caller.DeskAdmin}
	delivery := jwt.MapClaims{"sub": "s1", "context_kind": "desk-delivery"}
	for _, c := range []struct {
		name   string
		c      caller.Caller
		served bool
	}{
		{"the platform's desk", as(platform, platform, desk...), true},
		{"the platform's desk, its project unread", as("", platform, desk...), false},
		{"a desk without a project, the platform's unread", as("", "", desk...), false},
		{"another project's desk", as(platform, "q", desk...), false},
		{"the desk without a claim", mint(platform, delivery, desk...), true},
		{"the desk without a claim, the platform's project unread", mint("", delivery, desk...), true},
		{"a desk of another kind without a claim", mint(platform, jwt.MapClaims{"context_kind": "desk-session"}, desk...), false},
		{"a desk without a claim and a kind", mint(platform, jwt.MapClaims{}, desk...), false},
		{"another project's desk of the kind", mint(platform, jwt.MapClaims{"context_kind": "desk-delivery", "project": "q"}, desk...), false},
		{"a desk whose claim is a list", mint(platform, jwt.MapClaims{"context_kind": "desk-delivery", "project": []string{platform}}, desk...), false},
		{"a desk admin without the desk role and a claim", mint(platform, delivery, caller.Agent, caller.DeskAdmin), false},
		{"a plain agent of the platform's project", as(platform, platform, caller.Agent), false},
		{"a desk admin of it without the desk role", as(platform, platform, caller.Agent, caller.DeskAdmin), false},
	} {
		if c.c.IsPlatformDesk() != c.served {
			t.Errorf("%s: %v", c.name, c.c.IsPlatformDesk())
		}
		for i, err := range []error{access.RequireProject(c.c, "p"), access.RequireCallerProject(c.c, "p")} {
			if status, _ := refusal(err); (status == 0) != c.served {
				t.Errorf("%s, check %d: %d", c.name, i, status)
			}
		}
		if c.c.CoversProject("") {
			t.Errorf("%s covers no project", c.name)
		}
	}
}
