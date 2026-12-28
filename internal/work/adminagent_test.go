package work_test

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// An issue that an admin agent resolves meets the need on it, and who waits is
// told that it was an admin agent, by its name, and no person (qits-5558).
func TestAnIssueResolvedByAnAdminAgentSaysSo(t *testing.T) {
	const fox, gone = "01a2a4d6-0000-7000-8000-000000000001", "01a2a4d6-0000-7000-8000-000000000002"
	f := setup(t)
	h := f.holders()
	h.AddAgent(workspaces.LiveAgent{AgentID: fox, Name: "grey-fox", Kind: "ADHOC", ProjectSlug: "alpha"})
	desk := f.env.Idp.MintClaims(t, m{"project": f.alpha}, "qits:desk")
	as := func(id string) string {
		return f.env.Idp.MintClaims(t, m{"agent": id, "context_kind": "workspace-admin", "sub": "tok-workspace-admin-agent-01a2a4d6-0000-7000-9XYZ"},
			"qits:agent", "qits:admin-agent")
	}
	for _, c := range []struct {
		name, bearer, who string
		more              bool // the item waits for something else too
	}{
		{"by its name", as(fox), "an admin agent (grey-fox)", false},
		{"by the start of its id", as(gone), "an admin agent (01a2a4d6-0000-7000)", false},
		{"while another need is open", as(fox), "an admin agent (grey-fox)", true},
		{"a person", f.admin, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			issue := str(f.must(201, "POST", "/work", desk, m{"archetype": "ISSUE", "title": "Which?", "description": "d", "project": "alpha"}), "qualifiedId")
			waits := f.ticket("alpha", "Waits")
			q, id := str(waits, "qualifiedId"), f.idOf(waits)
			needs := []any{m{"item": issue, "status": "RESOLVED"}}
			if c.more {
				needs = append(needs, m{"item": str(f.ticket("alpha", "Later"), "qualifiedId"), "status": "VERIFIED"})
			}
			f.must(200, "PATCH", "/work/"+q, f.admin, m{"needs": needs, "assignee": "agent:grey-fox"})
			f.env.Bus.Reset()
			f.move(200, issue, c.bearer, m{"target": "RESOLVED", "reason": "Take the first."})

			var moved, commented any
			met := false
			for i, e := range f.env.Bus.Snapshot() {
				p := f.payload(i)
				switch e.Name {
				case "EntityTransitioned":
					moved = p["entities"].([]any)[0].(map[string]any)["changedByName"]
				case "EntityCommented":
					if p["qualifiedId"] == issue {
						commented = p["authorName"]
					}
				case "WorkNeedMet":
					met = p["qualifiedId"] == q
				}
			}
			if !met {
				t.Error("the need is not met")
			}
			said := strings.Join(f.said(id), "\n")
			if c.who == "" {
				if strings.Contains(said, "admin agent") || strings.Contains(str(m{"n": moved}, "n"), "admin agent") {
					t.Errorf("a person reads as an agent: %v %q", moved, said)
				}
				return
			}
			if moved != c.who || commented != c.who {
				t.Errorf("the events name %v and %v, want %s", moved, commented, c.who)
			}
			want := issue + " was resolved by " + c.who + ", not by a person. The reason is on its thread."
			if !c.more {
				want = "All that this ticket waits for is met now. " + want
			}
			if said != "@grey-fox "+want {
				t.Errorf("the holder reads %q, want %q", said, want)
			}
		})
	}
}
