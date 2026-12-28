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
	nameless := f.env.Idp.MintClaims(t, m{"context_kind": "workspace-admin", "sub": "tok-workspace-admin-agent-nameless"},
		"qits:agent", "qits:admin-agent")
	for _, c := range []struct {
		name, bearer, who, bare string
		admin                   bool
		more                    bool // the item waits for something else too
	}{
		{"by its name", as(fox), "an admin agent (grey-fox)", "grey-fox", true, false},
		{"by the start of its id", as(gone), "an admin agent (01a2a4d6-0000-7000)", "01a2a4d6-0000-7000", true, false},
		{"nameless", nameless, "an admin agent", "", true, false},
		{"while another need is open", as(fox), "an admin agent (grey-fox)", "grey-fox", true, true},
		{"a person", f.admin, "", "", false, false},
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
			var movedAdmin, commentedAdmin any
			var hasMovedAdmin, hasCommentedAdmin bool
			met := false
			for i, e := range f.env.Bus.Snapshot() {
				p := f.payload(i)
				switch e.Name {
				case "EntityTransitioned":
					ent := p["entities"].([]any)[0].(map[string]any)
					moved = ent["changedByName"]
					movedAdmin, hasMovedAdmin = ent["changedByAdminAgent"]
				case "EntityCommented":
					if p["qualifiedId"] == issue {
						commented = p["authorName"]
						commentedAdmin, hasCommentedAdmin = p["authorAdminAgent"]
					}
				case "WorkNeedMet":
					met = p["qualifiedId"] == q
				}
			}
			if !met {
				t.Error("the need is not met")
			}
			said := strings.Join(f.said(id), "\n")
			if !c.admin {
				if strings.Contains(said, "admin agent") || strings.Contains(str(m{"n": moved}, "n"), "admin agent") {
					t.Errorf("a person reads as an agent: %v %q", moved, said)
				}
				if hasMovedAdmin || hasCommentedAdmin {
					t.Errorf("a person must not carry admin-agent fields: moved=%v (%v) commented=%v (%v)", movedAdmin, hasMovedAdmin, commentedAdmin, hasCommentedAdmin)
				}
				return
			}
			if moved != c.who || commented != c.who {
				t.Errorf("the events name %v and %v, want %s", moved, commented, c.who)
			}
			if !hasMovedAdmin || movedAdmin != c.bare || !hasCommentedAdmin || commentedAdmin != c.bare {
				t.Errorf("admin-agent fields: moved=%v (%v) commented=%v (%v), want %q", movedAdmin, hasMovedAdmin, commentedAdmin, hasCommentedAdmin, c.bare)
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
