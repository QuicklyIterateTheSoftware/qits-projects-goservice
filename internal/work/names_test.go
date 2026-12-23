package work_test

import (
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// Every event that says who did it, and the turn an agent gets, has the
// username of a person whose bearer names the subject alone (the CLI's). When
// qits-idp does not answer, the write goes through and the name is null.
func TestEventsNameAPersonNotAnID(t *testing.T) {
	for _, c := range []struct {
		name string
		idp  error
		want any
	}{{"known", nil, "dana"}, {"no answer", errors.New("down"), nil}} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			h := f.holders()
			ws := f.workspaces()
			dana := testkit.HolderID("dana")
			person := f.env.Idp.MintClaims(t, map[string]any{"credential_type": "cli", "sub": dana}, "qits:admin")
			h.Fail(c.idp, nil)
			f.must(201, "POST", "/work", person, map[string]any{"archetype": "TICKET", "project": "alpha", "title": "One",
				"ticketType": "BUG", "impetus": "x", "acceptanceCriteria": []string{"It works"}})
			f.must(200, "PATCH", "/work/alpha-1", person, map[string]any{"assignee": "agent:red-fox"})
			f.must(200, "POST", "/work/alpha-1/comments", person, map[string]any{"body": "Hello."})
			f.must(200, "POST", "/work/alpha-1/status", person, map[string]any{"target": "REFINED"})
			f.must(201, "POST", "/ideas", person, map[string]any{"projectId": "alpha", "title": "Later"})
			seen := map[string]bool{}
			for i, e := range f.env.Bus.Snapshot() {
				p := f.payload(i)
				if rows, ok := p["entities"].([]any); ok {
					p = rows[0].(map[string]any)
				}
				name, has := p["changedByName"]
				if !has {
					continue
				}
				seen[e.Name] = true
				if p["changedBy"] != dana || name != c.want {
					t.Errorf("%s: by %v, named %v", e.Name, p["changedBy"], name)
				}
				if author, has := p["authorName"]; has && author != c.want {
					t.Errorf("%s: author %v", e.Name, author)
				}
			}
			for _, n := range []string{"EntityCreated", "EntityAssigned", "EntityCommented", "EntityTransitioned", "IdeaCreated"} {
				if !seen[n] {
					t.Errorf("no %s", n)
				}
			}
			who := "dana"
			if c.want == nil {
				who = "someone"
			}
			if turns := ws.WaitTurns(1); len(turns) == 0 || !strings.HasPrefix(turns[0].Text, "("+who+" just commented on alpha-1") {
				t.Error(turns)
			}
		})
	}
}
