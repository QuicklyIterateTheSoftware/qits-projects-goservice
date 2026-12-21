package work

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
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

// The names an event or a refusal gives a caller (Java CallerDisplayName,
// UserNames.displayName, EntityMovers): the token's own name first, the
// idp's name of the principal when the token fell back to it, "someone"
// for nobody, "an anonymous caller" for a mover without a name.
func TestTheNamesOfACaller(t *testing.T) {
	names := Service{Names: func(_ context.Context, principal string) string {
		if principal == "dana" {
			return "Dana Scully"
		}
		return ""
	}}
	dana, ghost := "dana", "ghost"
	if got := deref(names.userName(context.Background(), &dana)); got != "Dana Scully" {
		t.Errorf("userName: %q", got)
	}
	if got := names.userName(context.Background(), &ghost); got != nil {
		t.Errorf("an unknown principal: %q", *got)
	}
	if got := (Service{}).userName(context.Background(), &dana); got != nil {
		t.Errorf("no reader: %q", *got)
	}
	self := caller.Self("dana")
	if got := deref(names.assignerName(context.Background(), self, &dana)); got != "Dana Scully" {
		t.Errorf("assignerName fell back to the principal: %q", got)
	}
	if got := deref(names.assignerName(context.Background(), self, &ghost)); got != "dana" {
		t.Errorf("assignerName keeps the token's name: %q", got)
	}
	var nobody caller.Caller
	if displayName(nobody) != "someone" || changedBy(nobody) != nil {
		t.Errorf("nobody: %q %v", displayName(nobody), changedBy(nobody))
	}
	blank := " "
	if (mover{}).described() != "an anonymous caller" || (mover{name: &blank}).described() != "an anonymous caller" ||
		(mover{name: &dana}).described() != "dana" {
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
