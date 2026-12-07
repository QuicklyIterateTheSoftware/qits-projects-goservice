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
		{"another entity", bound(t, "e2", caller.Agent), "e2"},
		{"another entity, whatever the roles", bound(t, "e2", caller.Admin, caller.System), "e2"},
		// Java EntitiesPrincipal.entityOf (qits-projects-service entities/.../EntitiesPrincipal.java:66-74):
		// a claim present but blank still binds, to the empty entity.
		{"a blank claim binds", bound(t, "  ", caller.Agent), ""},
		{"a claim that is no string is read as text", bound(t, 7, caller.Agent), "7"},
	}
	for _, c := range cases {
		status, msg := refusal(access.RequireEntity(c.c, "e1"))
		want := ""
		if c.msg != "" || c.name == "a blank claim binds" {
			want = fmt.Sprintf(refused, c.msg)
		}
		if msg != want || (want != "" && status != http.StatusForbidden) {
			t.Errorf("%s: %d %q, want %q", c.name, status, msg, want)
		}
		if access.SeesEntity(c.c, "e1") != (want == "") {
			t.Errorf("%s: sees %v", c.name, !(want == ""))
		}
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
		// Java gap (AgentAccess.isDesk): a desk-admin token without qits:desk is
		// not judged as the desk, so it reaches every project.
		{"a desk admin without the desk role elsewhere", with(t, "q", caller.DeskAdmin), 0},
		{"an admin", with(t, "", caller.Admin), 0},
	} {
		status, msg := refusal(access.RequireDeskProject(c.c, "p"))
		if status != c.status || (status != 0 && msg != "The delivery desk may act only in its own project, and this belongs to another.") {
			t.Errorf("%s: %d %q", c.name, status, msg)
		}
	}
}
