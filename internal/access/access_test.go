package access_test

import (
	"context"
	"errors"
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
