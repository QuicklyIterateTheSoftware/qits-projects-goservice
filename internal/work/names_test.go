package work_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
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
			if turns := ws.WaitTurns(1); len(turns) == 0 || !strings.HasPrefix(turns[0].Text, "<q.n>("+who+" just commented on alpha-1") || !strings.HasSuffix(turns[0].Text, ")</q.n>") {
				t.Error(turns)
			}
		})
	}
}

// The desk's token, a worker's and an ad-hoc agent's have a technical name; the
// event and the thread say the agent's own, also when it has ended (qits-5135, qits-5552).
func TestEventsNameTheDeskAndAnAdhocAgent(t *testing.T) {
	f := setup(t)
	const fox, worker, ended = "01a2a4d6-0000-7000-8000-000000000001", "01a2a4d6-0000-7000-8000-000000000003", "01a2a4d6-0000-7000-8000-000000000004"
	h := f.holders()
	h.AddAgent(workspaces.LiveAgent{AgentID: fox, Name: "adhoc-fox", Kind: "ADHOC", ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{AgentID: worker, Name: "worker-1", Kind: workspaces.KindWorker})
	h.AddAgent(workspaces.LiveAgent{AgentID: ended, Name: "worker-2", Kind: workspaces.KindWorker, State: "REMOVED"})
	f.ticket("alpha", "One")
	for name, claims := range map[string]map[string]any{
		"desk":                                   {"sub": "tok-desk-delivery-8273c743-Z5u0"},
		"adhoc-fox":                              {"sub": "tok-workspace-agent-01a2a4d6-0000-5LMG", "agent": fox},
		"worker-1":                               {"sub": "tok-workspace-agent-01a2a4d6-0000-7ABC", "agent": worker},
		"worker-2":                               {"sub": "tok-workspace-agent-01a2a4d6-0000-7DEF", "agent": ended},
		"tok-workspace-agent-01a2a4d6-0000-9XYZ": {"sub": "tok-workspace-agent-01a2a4d6-0000-9XYZ", "agent": "01a2a4d6-0000-7000-8000-000000000002"},
	} {
		claims["project"] = f.alpha
		bearer := f.env.Idp.MintClaims(t, claims, "qits:agent")
		got := comment(f.must(200, "POST", "/work/alpha-1/comments", bearer, map[string]any{"body": "Hello."}))
		if p := f.payload(len(f.env.Bus.Snapshot()) - 1); p["authorName"] != name {
			t.Errorf("%s: the event names %v", name, p["authorName"])
		}
		if n := got["authorName"]; n != name && claims["agent"] != "01a2a4d6-0000-7000-8000-000000000002" {
			t.Errorf("%s: the thread names %v", name, n)
		}
	}
}

// deskOfQits knows the token of one agent, in the platform's project alone.
type deskOfQits struct{}

func (deskOfQits) Resolve(_ context.Context, project, subject string) (string, bool) {
	return "the desk", project == "p-qits" && subject == "tok-renewed-1"
}

// The platform's desk is named by the platform's project, with a project claim
// and without one (qits-5426).
func TestEventsNameThePlatformsDesk(t *testing.T) {
	for name, claims := range map[string]map[string]any{
		"with the claim": {"project": "p-qits"}, "without the claim": {"context_kind": "desk-delivery"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.workspaces()
			f.platformProject()
			f.env.Deps.NamedAgents = deskOfQits{}
			f.ticket("alpha", "One")
			claims["sub"] = "tok-renewed-1"
			f.must(200, "POST", "/work/alpha-1/comments", f.env.Idp.MintClaims(t, claims, "qits:agent", "qits:desk"), map[string]any{"body": "Hello."})
			if p := f.payload(len(f.env.Bus.Snapshot()) - 1); p["authorName"] != "the desk" {
				t.Errorf("the event names %v", p["authorName"])
			}
		})
	}
}

// The work events name the root item and the items that need theirs by their
// qualified ids too (qits-4970).
func TestEventsHaveTheReadableIDs(t *testing.T) {
	f := setup(t)
	f.workspaces()
	epic := f.epic("alpha", "Big")
	feat := f.child("alpha-1", "Part", nil)
	task := f.child("alpha-2", "Do", map[string]any{"repositoryId": f.repoA})
	f.ticket("alpha", "Needed") // alpha-4
	f.ticket("alpha", "Waits")  // alpha-5
	created := 0
	for i, e := range f.env.Bus.Snapshot() {
		if e.Name != "EntityCreated" {
			continue
		}
		created++
		p := f.payload(i)
		want := "alpha-1"
		if created > 3 {
			want = str(p, "qualifiedId")
		}
		if p["rootQualifiedId"] != want {
			t.Errorf("EntityCreated of %v: root %v, want %s", p["qualifiedId"], p["rootQualifiedId"], want)
		}
		if created <= 3 && p["rootEntityId"] != f.idOf(epic) {
			t.Errorf("EntityCreated of %v: root %v", p["qualifiedId"], p["rootEntityId"])
		}
	}
	if created != 5 {
		t.Fatalf("%d EntityCreated", created)
	}

	// A comment names the root of its item, nobody needs the item.
	for _, item := range []string{str(task, "qualifiedId"), str(feat, "qualifiedId"), "alpha-1"} {
		f.env.Bus.Reset()
		f.must(200, "POST", "/work/"+item+"/comments", f.admin, map[string]any{"body": "Hello."})
		if p := f.payload(0); p["qualifiedId"] != item || p["rootQualifiedId"] != "alpha-1" || fmt.Sprint(p["neededByQualifiedIds"]) != "[]" {
			t.Errorf("EntityCommented on %s: %v", item, p)
		}
	}

	// alpha-4 is needed by alpha-5 and by the epic.
	needs := map[string]any{"needs": []any{map[string]any{"item": "alpha-4", "status": "DONE"}}}
	f.must(200, "PATCH", "/work/alpha-5", f.admin, needs)
	f.must(200, "PATCH", "/work/alpha-1", f.admin, needs)
	f.must(200, "PATCH", "/work/alpha-4", f.admin, map[string]any{"acceptanceCriteria": []string{"Fine."}})
	f.env.Bus.Reset()
	f.must(200, "PATCH", "/work/alpha-4", f.admin, map[string]any{"assignee": "someone"})
	f.must(200, "POST", "/work/alpha-4/comments", f.admin, map[string]any{"body": "Hello."})
	f.must(200, "POST", "/work/alpha-4/blocked", f.admin, map[string]any{"blocked": true, "reason": "stuck"})
	f.must(200, "POST", "/work/alpha-4/blocked", f.admin, map[string]any{"blocked": false})
	f.must(200, "POST", "/work/alpha-4/status", f.admin, map[string]any{"target": "REFINED"})
	seen := map[string]bool{}
	for i, e := range f.env.Bus.Snapshot() {
		p := f.payload(i)
		if rows, ok := p["entities"].([]any); ok {
			p = rows[0].(map[string]any)
		}
		if p["qualifiedId"] != "alpha-4" {
			continue
		}
		seen[e.Name] = true
		if len(p["neededBy"].([]any)) != 2 || fmt.Sprint(p["neededByQualifiedIds"]) != "[alpha-5 alpha-1]" {
			t.Errorf("%s: needed by %v, %v", e.Name, p["neededBy"], p["neededByQualifiedIds"])
		}
	}
	for _, n := range []string{"EntityAssigned", "EntityCommented", "EntityBlockChanged", "EntityTransitioned"} {
		if !seen[n] {
			t.Errorf("no %s", n)
		}
	}
}

// An item says who created it by name, and leaves the name out when nobody knows it.
func TestAnItemNamesItsCreator(t *testing.T) {
	for _, down := range []error{nil, errors.New("down")} {
		f := setup(t)
		f.holders().Fail(down, nil)
		dana := testkit.HolderID("dana")
		person := f.env.Idp.MintClaims(t, map[string]any{"credential_type": "cli", "sub": dana}, "qits:admin")
		f.must(201, "POST", "/work", person, map[string]any{"archetype": "TICKET", "project": "alpha", "title": "One",
			"ticketType": "BUG", "impetus": "x", "acceptanceCriteria": []string{"It works"}})
		var want any = "dana"
		if down != nil {
			want = nil
		}
		if it := f.must(200, "GET", "/work/alpha-1", f.admin, nil); it["createdBy"] != dana || it["createdByName"] != want {
			t.Errorf("qits-idp %v: created by %v, named %v", down, it["createdBy"], it["createdByName"])
		}
	}
}

// An item an agent made names that agent as a comment does, never by the name
// of its token (qits-5164). created_by itself stays the token's.
func TestAnItemNamesTheAgentThatCreatedIt(t *testing.T) {
	const fox, gone = "01a2a4d6-0000-7000-8000-000000000001", "01a2a4d6-0000-7000-8000-000000000002"
	const token = "tok-workspace-agent-01a2a4d6-0000-7000-5LMG"
	f := setup(t)
	ws := f.workspaces()
	home := f.ticket("alpha", "The agent's own") // alpha-1
	ws.Works = map[string]string{agentA: f.idOf(home)}
	h := f.holders()
	h.AddAgent(workspaces.LiveAgent{AgentID: fox, Name: "adhoc-fox", Kind: "ADHOC", ProjectSlug: "alpha"})
	made := func(claims map[string]any) string {
		t.Helper()
		claims["project"] = f.alpha
		return str(f.must(201, "POST", "/work", f.env.Idp.MintClaims(t, claims, "qits:agent", "qits:desk"), map[string]any{"archetype": "TICKET",
			"project": "alpha", "title": "One", "ticketType": "BUG", "impetus": "x", "acceptanceCriteria": []string{"It works"}}), "qualifiedId")
	}
	named := func(q, by string, want any) {
		t.Helper()
		if it := f.must(200, "GET", "/work/"+q, f.admin, nil); it["createdBy"] != by || it["createdByName"] != want {
			t.Errorf("%s: created by %v, named %v, want %v", q, it["createdBy"], it["createdByName"], want)
		}
	}
	dispatched := made(map[string]any{"sub": token, "agent": agentA})
	adhoc := made(map[string]any{"sub": "tok-workspace-admin-agent-01a2a4d6-0000-7000-9XYZ", "agent": fox})
	named(dispatched, token, "alpha-1's agent")
	named(adhoc, "tok-workspace-admin-agent-01a2a4d6-0000-7000-9XYZ", "adhoc-fox")
	named(made(map[string]any{"sub": "tok-desk-delivery-8273c743-Z5u0"}), "tok-desk-delivery-8273c743-Z5u0", "desk")
	named(made(map[string]any{"sub": "tok-desk-delivery-8273c743-Z5u0", "agent": gone}), "tok-desk-delivery-8273c743-Z5u0", "desk")
	named("alpha-1", "dev", "dev")

	// Nobody knows these: an agent that is gone, a token without an agent, and one with a whole id in it.
	named(made(map[string]any{"sub": token, "agent": gone}), token, "an agent")
	named(made(map[string]any{"sub": token}), token, "an agent")
	named(made(map[string]any{"sub": "tok-x-" + gone}), "tok-x-"+gone, "an agent")

	// qits-workspaces does not answer: the read goes through.
	h.Fail(nil, errors.New("down"))
	named(adhoc, "tok-workspace-admin-agent-01a2a4d6-0000-7000-9XYZ", "an agent")

	// A write of the whole row keeps the agent, and an epic has no creator.
	item := f.must(200, "GET", "/work/"+dispatched, f.admin, nil)
	id := f.idOf(item)
	f.must(200, "PATCH", "/work/"+dispatched, f.admin, map[string]any{"title": "Two"})
	f.move(200, dispatched, f.admin, target("REFINED"))
	named(dispatched, token, "alpha-1's agent")
	reshape := func(archetype string) {
		t.Helper()
		e := map[string]any{"archetype": archetype, "title": "Two", "status": "REFINED", "acceptanceCriteria": []string{"It works"}}
		if archetype == "TICKET" {
			e["ticketType"], e["impetus"] = "MAINTENANCE", "x"
		}
		f.must(200, "POST", "/work/transition", f.admin, map[string]any{dispatched: e})
	}
	reshape("TICKET")
	named(dispatched, token, "alpha-1's agent")
	reshape("EPIC")
	for _, column := range []string{"created_by", "created_by_agent_id", "created_by_work_id"} {
		if v := f.row(id, column); v != nil {
			t.Errorf("an epic has %s %v", column, v)
		}
	}
}
