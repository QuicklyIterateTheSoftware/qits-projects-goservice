package work

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// BlockSource is EntityBlockState.of for the other parts of the service
// (Java EntityBlockStateTest): blocked or not, and by what.
func TestBlockSourceForOthers(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	long := now.Add(-2 * time.Minute)
	for _, c := range []struct {
		e       store.Entity
		blocked bool
		source  string
	}{
		{store.Entity{}, false, ""},
		{store.Entity{Blocked: true}, true, "EXPLICIT"},
		{store.Entity{AgentWaitingSince: &long}, true, "AGENT_WAITING"},
		{store.Entity{Blocked: true, AgentWaitingSince: &long}, true, "BOTH"},
	} {
		if blocked, source := BlockSource(c.e, now); blocked != c.blocked || deref(source) != c.source {
			t.Errorf("%+v: %v %v", c.e, blocked, deref(source))
		}
	}
}

// The names an event, a text or a refusal gives a caller: the token's own
// name first, then the username of the principal, a name that is no id,
// "someone" for nobody, "an anonymous caller" for a mover without a name.
func TestTheNamesOfACaller(t *testing.T) {
	ctx := context.Background()
	s := Service{D: &app.Deps{Assignees: &assignees.Directory{Users: users{{Subject: "ab9c11c9-0000-4000-8000-000000000001", Username: "dana"}}}}}
	id, stranger, dana, ghost := "ab9c11c9-0000-4000-8000-000000000001", "ab9c11c9-0000-4000-8000-000000000002", "dana", "ghost"
	token := "tok-workspace-agent-" + stranger
	for principal, want := range map[*string]string{&id: "dana", &dana: "dana", &stranger: "", &ghost: "", &token: "", nil: ""} {
		if got := deref(s.userName(ctx, principal)); got != want {
			t.Errorf("userName of %q: %q", deref(principal), got)
		}
	}
	for principal, want := range map[string]string{id: "dana", dana: "dana", stranger: "", ghost: "ghost", token: ""} {
		if got := deref(s.assignerName(ctx, caller.Self(principal), &principal)); got != want {
			t.Errorf("assignerName of %q: %q", principal, got)
		}
	}
	for principal, want := range map[string]string{id: "dana", dana: "dana", stranger: "A person", ghost: "ghost"} {
		if got := deref(s.withApprover(ctx, store.Entity{PreApprovedBy: &principal}).PreApprovedBy); got != want {
			t.Errorf("the approver %q reads %q", principal, got)
		}
	}
	const start, whole = "01a2a4d6-0000-7000", "01a2a4d6-0000-7000-8000-000000000001"
	for name, c := range map[string]struct {
		agents    agents
		principal string
		want      string
	}{
		"live":            {agents{{AgentID: whole, Name: "fox"}, {AgentID: stranger, Name: "hen"}}, "tok-workspace-admin-agent-" + start + "-9XYZ", "An admin agent (fox)"},
		"gone":            {nil, "tok-workspace-admin-agent-" + start + "-9XYZ", "An admin agent (" + start + ")"},
		"two of that id":  {agents{{AgentID: whole, Name: "fox"}, {AgentID: start + "-8000-000000000002", Name: "hen"}}, "tok-workspace-admin-agent-" + start + "-9XYZ", "An admin agent (" + start + ")"},
		"no id in record": {agents{{AgentID: whole, Name: "fox"}}, "tok-workspace-admin-agent-x", "An admin agent"},
	} {
		s := Service{D: &app.Deps{Assignees: &assignees.Directory{Agents: c.agents}}}
		if got := s.approverShown(ctx, c.principal); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if s.withApprover(ctx, store.Entity{}).PreApprovedBy != nil {
		t.Error("nobody approved it")
	}
	var nobody caller.Caller
	if displayName(nobody) != "someone" || changedBy(nobody) != nil {
		t.Errorf("nobody: %q %v", displayName(nobody), changedBy(nobody))
	}
	blank := " "
	if (mover{}).described() != "an anonymous caller" || (mover{name: &blank}).described() != "an anonymous caller" ||
		(mover{name: &dana}).described() != "dana" || (mover{name: &token}).described() != "this caller" {
		t.Error("described")
	}
}

// Small wire rules: a nullable enum schema admits null among its words,
// Java String.lines().count(), Jackson's type words, a qualified id only
// with a slug, the list's 2000-character lead, a refusal's own text.
func TestSmallWireRules(t *testing.T) {
	enum := nullable(oneOfSchema("d", []string{"A", "B"}))
	if got := fmt.Sprint(enum.Get("enum")); !strings.Contains(got, "[A B <nil>]") {
		t.Errorf("nullable enum: %s", got)
	}
	for in, want := range map[string]int{"": 0, "a": 1, "a\n": 1, "a\r\nb": 2, "a\rb\n\n": 3} {
		if got := lineCount(in); got != want {
			t.Errorf("lineCount(%q) = %d, want %d", in, got, want)
		}
	}
	for kind, want := range map[string]string{"object": "Object", "array": "Array", "string": "String", "bool": "Boolean", "number": "Number"} {
		if got := jsonWord(kind); got != want {
			t.Errorf("jsonWord(%s) = %s", kind, got)
		}
	}
	if qualify("", 3) != nil || deref(qualify("alpha", 3)) != "alpha-3" {
		t.Error("qualify")
	}
	long := strings.Repeat("é", 2500)
	if got := lead(&long); len([]rune(got)) != 2000 || lead(nil) != "" {
		t.Errorf("lead: %d", len([]rune(got)))
	}
	if deref2(nil) != "null" || deref2(&long) != long {
		t.Error("deref2")
	}
	if (violation{field: "f", message: "must not be blank"}).Error() != "must not be blank" {
		t.Error("violation")
	}
	var he *app.HTTPError
	if err := notFound("x"); !errors.As(err, &he) || he.Status != 404 || he.Message != "Entity not found: x" {
		t.Errorf("notFound: %v", err)
	}
}

// users are the users of qits-idp.
type users []assignees.Person

func (u users) Users(context.Context) ([]assignees.Person, error) { return u, nil }

// agents are the live agents of qits-workspaces.
type agents []workspaces.LiveAgent

func (a agents) LiveAgents(context.Context, string) ([]workspaces.LiveAgent, error) { return a, nil }

func (a agents) AgentByID(context.Context, string) (*workspaces.LiveAgent, error) { return nil, nil }

// A reader sees a name, never an id (qits-5075).
func TestAuthorName(t *testing.T) {
	const person, agent = "ab9c11c9-0000-4000-8000-000000000001", "01a2a4d6-0000-7000-8000-000000000001"
	s := Service{D: &app.Deps{Assignees: &assignees.Directory{Users: users{{Subject: person, Username: "dana"}}, Agents: foxOnly{id: agent}}}}
	for author, want := range map[string]string{
		person: "dana", "dana": "dana", agent: "adhoc-fox", "qits-projects": "qits-projects",
		"tok-desk-delivery-8273c743-e0bb-4d93-90d4-Z5u0": "desk", "01a2a4d6-0000-7000-8000-000000000002": "",
		"tok-agent-container-01a2-Z5u0": "desk", "tok-named-agent-01a2-Z5u0": "ui-builder",
		"tok-workspace-agent-01a2a338-dcad-72ca-8649-d6a18e069b78": "",
	} {
		if got := s.authorName(t.Context(), "", author); (got == nil) != (want == "") || got != nil && *got != want {
			t.Errorf("%s: %v, want %q", author, got, want)
		}
	}
}

// foxOnly knows one agent by a name, and every other as the agent of an item.
type foxOnly struct {
	assignees.Agents
	id string
}

func (a foxOnly) AgentByID(_ context.Context, id string) (*workspaces.LiveAgent, error) {
	if id != a.id {
		return &workspaces.LiveAgent{AgentID: id, EntityID: "alpha-7"}, nil
	}
	return &workspaces.LiveAgent{AgentID: id, Name: "adhoc-fox"}, nil
}

// A refusal names a needed item by its qualified id, or by its id while the
// project's slug cannot be read. An answer never has the id.
func TestANeedIsNamedWithoutASlugToo(t *testing.T) {
	for slug, want := range map[string]string{"alpha": "alpha-7 at DONE (now REPORTED)", "": "n-id at DONE (now REPORTED)"} {
		needs := []need{needRef("n-id", "DONE", "Needed", "TICKET", "REPORTED", 7, slug)}
		if got := describeNeeds(needs); got != want {
			t.Errorf("slug %q: %q, want %q", slug, got, want)
		}
		if raw, _ := needsJSON(needs); strings.Contains(string(raw), "n-id") || !strings.Contains(string(raw), `"title":"Needed"`) {
			t.Errorf("slug %q: %s", slug, raw)
		}
	}
}
