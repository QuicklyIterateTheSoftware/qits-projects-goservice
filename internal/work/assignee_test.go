package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// holders gives f its own users and agents: the users dana and both, and of
// alpha the agents red-fox and both, of beta the agents far and gone, which is OBSOLETE.
func (f *fixture) holders() *testkit.Holders {
	h := testkit.NewHolders("dana", "both")
	h.AddAgent(workspaces.LiveAgent{Name: "red-fox", ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "both", AgentID: testkit.HolderID("agent both"), ProjectSlug: "alpha"})
	h.AddAgent(workspaces.LiveAgent{Name: "far", ProjectSlug: "beta"})
	h.AddAgent(workspaces.LiveAgent{Name: "gone", ProjectSlug: "beta", State: "OBSOLETE"})
	f.env.Deps.Assignees = h.Directory()
	return h
}

// holds checks who has the item: the name, the type and the id; "" for null.
func (f *fixture) holds(got map[string]any, name, typ, id string) {
	f.t.Helper()
	if str(got, "assignee") != name || str(got, "assigneeType") != typ || str(got, "assigneeId") != id {
		f.t.Fatalf("held by %v %v %v, want %q %q %q", got["assignee"], got["assigneeType"], got["assigneeId"], name, typ, id)
	}
	for _, k := range []string{"assignee", "assigneeType", "assigneeId"} {
		if _, there := got[k]; !there {
			f.t.Fatalf("no %s: %v", k, got)
		}
	}
}

// assigned are the EntityAssigned payloads since the last Reset.
func (f *fixture) assigned() []map[string]any {
	f.t.Helper()
	var out []map[string]any
	for _, e := range f.env.Bus.Snapshot() {
		if e.Name != "EntityAssigned" {
			continue
		}
		raw, err := json.Marshal(e.Payload)
		if err != nil {
			f.t.Fatal(err)
		}
		if s, ok := e.Payload.(string); ok {
			raw = []byte(s)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			f.t.Fatalf("%s: %v", raw, err)
		}
		out = append(out, m)
	}
	return out
}

const (
	userNames  = "Users: both, dana"
	agentNames = "Live agents of alpha: both, red-fox"
	askAgain   = " does not answer, so the assignee could not be checked. Nothing was written; try again."
)

// door is one way to write an item's assignee.
type door struct {
	name string
	// write sends the assignee's members and answers the item.
	write func(f *fixture, want int, members map[string]any) map[string]any
}

func with(body, members map[string]any) map[string]any {
	for k, v := range members {
		body[k] = v
	}
	return body
}

// overwrite says that a write means to take the item from its holder
// (qits-5133).
const overwrite = "?overwriteAssignee=true"

// heldRefusal is the 409 of a write that does not say so.
func heldRefusal(item, holder string) string {
	return item + " is assigned to " + holder + ", so nothing was changed. Ask the holder first. To hand it over on purpose, " +
		"send the same update with ?overwriteAssignee=true (qits work update: --overwrite-assignee). " +
		`An older qits without that option takes "expectedAssignee": "` + holder + `" in the JSON.`
}

var doors = []door{
	{"create", func(f *fixture, want int, m map[string]any) map[string]any {
		return f.must(want, "POST", "/work", f.admin, with(map[string]any{"archetype": "TICKET", "title": "New", "project": "alpha",
			"ticketType": "BUG", "impetus": "x"}, m))
	}},
	{"patch", func(f *fixture, want int, m map[string]any) map[string]any {
		return f.must(want, "PATCH", "/work/alpha-1"+overwrite, f.admin, m)
	}},
	{"put", func(f *fixture, want int, m map[string]any) map[string]any {
		return f.must(want, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", m))
	}},
	{"transition", func(f *fixture, want int, m map[string]any) map[string]any {
		got := f.must(want, "POST", "/work/transition"+overwrite, f.admin, map[string]any{"alpha-1": ticketState("REPORTED", m)})
		if row, ok := got["alpha-1"].(map[string]any); ok {
			return row
		}
		return got
	}},
}

// Every door takes a name, a prefixed name, or a type with an id, and stores
// all three; it refuses what names nobody and writes nothing then.
func TestEveryDoorChecksTheAssignee(t *testing.T) {
	dana, fox := testkit.HolderID("dana"), testkit.HolderID("red-fox")
	for _, d := range doors {
		t.Run(d.name, func(t *testing.T) {
			f := setup(t)
			f.ticket("alpha", "Bug")
			h := f.holders()
			good := func(want int) int {
				if d.name == "create" {
					return 201
				}
				return want
			}
			set := func(m map[string]any, name, typ, id string) {
				t.Helper()
				f.holds(d.write(f, good(200), m), name, typ, id)
			}
			set(map[string]any{"assignee": "dana"}, "dana", "USER", dana)
			set(map[string]any{"assignee": "red-fox"}, "red-fox", "AGENT", fox)
			set(map[string]any{"assignee": "user:both"}, "both", "USER", testkit.HolderID("both"))
			// The same name, another holder.
			set(map[string]any{"assignee": "agent:both"}, "both", "AGENT", testkit.HolderID("agent both"))
			set(map[string]any{"assigneeType": "USER", "assigneeId": dana}, "dana", "USER", dana)
			set(map[string]any{"assigneeType": "AGENT", "assigneeId": fox, "assignee": "agent:red-fox"}, "red-fox", "AGENT", fox)
			// An agent of another project, by its name and by its id (qits-5428).
			far := testkit.HolderID("far")
			set(map[string]any{"assignee": "far"}, "far", "AGENT", far)
			set(map[string]any{"assignee": "dana"}, "dana", "USER", dana)
			set(map[string]any{"assigneeType": "AGENT", "assigneeId": far}, "far", "AGENT", far)
			set(map[string]any{"assignee": nil}, "", "", "")
			set(map[string]any{"assignee": "dana"}, "dana", "USER", dana)
			set(map[string]any{"assignee": " "}, "", "", "")
			set(map[string]any{"assignee": "dana"}, "dana", "USER", dana)
			set(map[string]any{"assigneeType": nil, "assigneeId": nil}, "", "", "")

			rows := f.count("select count(*) from entity")
			set1 := func() {
				if d.name != "create" {
					set(map[string]any{"assignee": "dana"}, "dana", "USER", dana)
				}
			}
			set1()
			f.env.Bus.Reset()
			no := func(status int, message string, m map[string]any) {
				t.Helper()
				if got := d.write(f, status, m); got["message"] != message {
					t.Fatalf("%v: %v\nwant %s", m, got["message"], message)
				}
			}
			pair := "assigneeType and assigneeId go together: state both or neither"
			no(400, "assignee nobody is neither a user nor a live agent of alpha. "+userNames+". "+agentNames, map[string]any{"assignee": "nobody"})
			no(400, "assignee gone is no live agent of alpha. "+agentNames, map[string]any{"assignee": "agent:gone"})
			no(400, "assignee both is both a user and an agent: write user:both or agent:both", map[string]any{"assignee": "both"})
			no(400, "assignee names nobody: user:", map[string]any{"assignee": "user:"})
			no(400, pair, map[string]any{"assigneeType": "USER"})
			no(400, pair, map[string]any{"assigneeId": fox})
			no(400, "assigneeType must be one of [USER, AGENT]: ROBOT", map[string]any{"assigneeType": "ROBOT", "assigneeId": fox})
			no(400, "assigneeId must be the id of a user or an agent (a UUID). To assign by name, write assignee",
				map[string]any{"assigneeType": "USER", "assigneeId": "red-fox"})
			no(400, "assigneeId names no user. "+userNames, map[string]any{"assigneeType": "USER", "assigneeId": fox})
			no(400, "assigneeId names no agent of alpha that still exists. "+agentNames,
				map[string]any{"assigneeType": "AGENT", "assigneeId": testkit.HolderID("gone")})
			no(400, "assignee dora and assigneeId name two different holders: state one of them",
				map[string]any{"assignee": "dora", "assigneeType": "AGENT", "assigneeId": fox})
			h.Fail(errors.New("down"), nil)
			no(503, "qits-idp"+askAgain, map[string]any{"assignee": "user:unknown"})
			h.Fail(nil, errors.New("down"))
			no(503, "qits-workspaces"+askAgain, map[string]any{"assigneeType": "AGENT", "assigneeId": fox})
			if got := f.count("select count(*) from entity"); got != rows {
				t.Fatalf("%d rows were written", got-rows)
			}
			if len(f.env.Bus.Names()) != 0 {
				t.Fatalf("a refused write announced %v", f.env.Bus.Names())
			}
			if d.name != "create" {
				f.holds(f.must(200, "GET", "/work/alpha-1", f.admin, nil), "dana", "USER", dana)
			}
		})
	}
}

// The present assignee restated is taken when nobody can be asked, also a
// name without an id, and a body read from the service goes back whole.
func TestTheSameAssigneeStaysWhenNobodyAnswers(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	h := f.holders()
	h.Fail(errors.New("down"), errors.New("down"))
	stored := func(name string, typ, holder any) {
		t.Helper()
		if _, err := f.env.Deps.DB.Exec(context.Background(),
			"update entity set assignee = $2, assignee_type = $3, assignee_id = $4, assignee_claimed = true where id = $1", id, name, typ, holder); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, typ, id string
		more          []map[string]any
	}{
		{"old name", "", "", []map[string]any{{"assignee": "old name"}, {"assignee": "old name", "assigneeType": nil, "assigneeId": nil}}},
		{"dana", "USER", testkit.HolderID("dana"), []map[string]any{{"assignee": "dana"}, {"assignee": "user:dana"},
			{"assigneeType": "USER", "assigneeId": testkit.HolderID("dana")},
			{"assignee": "dana", "assigneeType": "USER", "assigneeId": testkit.HolderID("dana")}}},
	} {
		if c.typ == "" {
			stored(c.name, nil, nil)
		} else {
			stored(c.name, c.typ, c.id)
		}
		f.env.Bus.Reset()
		for _, m := range c.more {
			for _, d := range doors[1:] {
				f.holds(d.write(f, 200, m), c.name, c.typ, c.id)
			}
		}
		// What GET answers, less what a PUT does not take, is a valid PUT.
		read := f.must(200, "GET", "/work/alpha-1", f.admin, nil)
		f.holds(f.must(200, "PUT", "/work/alpha-1", f.admin, ticketState("REPORTED", map[string]any{"assignee": read["assignee"],
			"assigneeType": read["assigneeType"], "assigneeId": read["assigneeId"]})), c.name, c.typ, c.id)
		if got := f.assigned(); len(got) != 0 || f.row(id, "assignee_claimed") != true {
			t.Fatalf("announced %v", got)
		}
	}
	// Any other field of the item is written without a lookup.
	users, agents := h.Reads()
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"title": "Other"})
	if u, a := h.Reads(); u != users || len(a) != len(agents) {
		t.Fatalf("asked %d %v", u, a)
	}

	// One member of the read body changed is a change.
	h.Fail(nil, nil)
	pair := map[string]any{"assigneeType": "USER", "assigneeId": testkit.HolderID("dana")}
	f.holds(f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", with(map[string]any{"assignee": "red-fox"}, pair))),
		"red-fox", "AGENT", testkit.HolderID("red-fox"))
	f.holds(f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", with(map[string]any{"assignee": "red-fox"}, pair))),
		"dana", "USER", testkit.HolderID("dana"))
	f.holds(f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, with(map[string]any{"assignee": nil}, pair)), "", "", "")
	// PUT clears what it does not state.
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "dana"})
	f.refused(409, heldRefusal("alpha-1", "dana"), "PUT", "/work/alpha-1", f.admin, ticketState("REPORTED", nil))
	f.holds(f.must(200, "PUT", "/work/alpha-1"+overwrite, f.admin, ticketState("REPORTED", nil)), "", "", "")
}

// EntityAssigned names both holders by type and id, null for nobody.
func TestEntityAssignedCarriesTheIds(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	f.holders()
	expect := func(want ...any) {
		t.Helper()
		got := f.assigned()
		if len(got) != 1 {
			t.Fatalf("announced %v", got)
		}
		for i, k := range []string{"assignee", "assigneeType", "assigneeId", "previousAssignee", "previousAssigneeType", "previousAssigneeId"} {
			if v, there := got[0][k]; !there || v != want[i] {
				t.Errorf("%s: %v, want %v", k, v, want[i])
			}
		}
		f.env.Bus.Reset()
	}
	user, agent := testkit.HolderID("both"), testkit.HolderID("agent both")
	f.set(id, "assignee", "old name")
	f.env.Bus.Reset()
	f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, map[string]any{"assignee": "user:both"})
	expect("both", "USER", user, "old name", nil, nil)
	// The name stays, the holder changes.
	f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, map[string]any{"assignee": "agent:both"})
	expect("both", "AGENT", agent, "both", "USER", user)
	f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, map[string]any{"assignee": nil})
	expect(nil, nil, nil, "both", "AGENT", agent)
}

// A dispatch over a holder of the same name but another id is a change.
func TestDispatchToANewAgentIsAnnounced(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.set(id, "status", "IMPLEMENTING")
	f.press(200, q, "PHASE", f.admin)
	second := testkit.HolderID("second")
	ws.Made = workspaces.Dispatched{AgentID: second}
	f.env.Bus.Reset()
	f.press(200, q, "PHASE", f.admin)
	got := f.assigned()
	if len(got) != 1 || got[0]["assigneeId"] != second || got[0]["previousAssigneeId"] != testkit.AgentID ||
		got[0]["assignee"] != q || got[0]["previousAssignee"] != q || got[0]["assigneeType"] != "AGENT" {
		t.Fatalf("announced %v", got)
	}
	f.holds(f.must(200, "GET", "/work/"+q, f.admin, nil), q, "AGENT", second)
}

// The list finds an item by its holder's name and by the id.
func TestListByAssigneeID(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "One")
	f.ticket("alpha", "Two")
	f.ticket("alpha", "Three")
	f.holders()
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "user:both"})
	f.must(200, "PATCH", "/work/alpha-2", f.admin, map[string]any{"assignee": "agent:both"})
	list := func(query string) []any {
		t.Helper()
		return f.must(200, "GET", "/projects/alpha/work?"+query, f.admin, nil)["entities"].([]any)
	}
	if got := list("assignee=both"); len(got) != 2 {
		t.Fatalf("by name: %v", got)
	}
	got := list("assigneeId=" + testkit.HolderID("agent both"))
	if len(got) != 1 || str(got[0].(map[string]any), "qualifiedId") != "alpha-2" {
		t.Fatalf("by id: %v", got)
	}
	f.holds(got[0].(map[string]any), "both", "AGENT", testkit.HolderID("agent both"))
	if got := list("assigneeId=" + testkit.HolderID("dana")); len(got) != 0 {
		t.Fatalf("nobody's: %v", got)
	}
	f.refused(400, "assigneeId must be the id of a user or an agent (a UUID); by name, use assignee", "GET", "/projects/alpha/work?assigneeId=both", f.admin, nil)
	f.refused(400, "assigneeId and unassigned exclude each other", "GET",
		"/projects/alpha/work?unassigned=true&assigneeId="+testkit.HolderID("dana"), f.admin, nil)
}

// Restated, the holder stays, whoever writes it; the holder itself says too
// that it gives its item away.
func TestOnlyARestatedHolderNeedsNothing(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	f.holders()
	as := func(agent string) string {
		claims := map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-both"}
		if agent != "" {
			claims["agent"] = agent
		}
		return f.env.Idp.MintClaims(t, claims, "qits:agent")
	}
	mine, namesake, old := as(testkit.HolderID("agent both")), as(testkit.HolderID("another")), as("")
	held := heldRefusal("alpha-1", "both")
	restate := map[string]any{"assignee": "agent:both"}

	f.must(200, "PATCH", "/work/alpha-1", f.admin, restate)
	f.must(200, "PATCH", "/work/alpha-1", mine, restate)
	f.must(200, "PATCH", "/work/alpha-1", old, restate)
	f.holds(f.must(200, "PATCH", "/work/alpha-1", namesake, restate), "both", "AGENT", testkit.HolderID("agent both"))
	f.refused(409, held, "PATCH", "/work/alpha-1", namesake, map[string]any{"assignee": "red-fox"})
	// The pair alone is a write of the assignee too.
	f.refused(409, held, "PATCH", "/work/alpha-1", namesake, map[string]any{"assigneeType": nil, "assigneeId": nil})
	f.refused(409, held, "PATCH", "/work/alpha-1", mine, map[string]any{"assignee": "red-fox"})
	f.must(200, "PATCH", "/work/alpha-1"+overwrite, mine, map[string]any{"assignee": "red-fox"})
	f.must(200, "PATCH", "/work/alpha-1"+overwrite, f.admin, map[string]any{"assignee": "user:both"})
	f.refused(409, held, "PATCH", "/work/alpha-1", mine, restate)
	f.refused(409, held, "PATCH", "/work/alpha-1", old, restate)

	if _, err := f.env.Deps.DB.Exec(context.Background(),
		"update entity set assignee_type = null, assignee_id = null where id = $1", id); err != nil {
		t.Fatal(err)
	}
	f.must(200, "PATCH", "/work/alpha-1", namesake, map[string]any{"assignee": "both"})
}

// After the start, the names from before the ids get their id: no event, no
// new updatedAt, and a second run changes nothing.
func TestIdentifyHolders(t *testing.T) {
	f := setup(t)
	h := f.holders()
	ids := map[string]string{}
	add := func(title, assignee string, claimed bool, status string) {
		t.Helper()
		id := f.idOf(f.ticket("alpha", title))
		ids[title] = id
		f.set(id, "assignee", assignee)
		f.set(id, "assignee_claimed", claimed)
		f.set(id, "status", status)
	}
	add("user", "dana", true, "REPORTED")
	add("agent", "red-fox", true, "IMPLEMENTING")
	add("ambiguous", "both", true, "REPORTED")
	add("unknown", "old name", true, "REPORTED")
	add("dispatched", "tok-workspace-agent-9", false, "IMPLEMENTING")
	add("finished", "dana", true, "VERIFIED")
	add("done", "dana", true, "DONE")
	h.AddAgent(workspaces.LiveAgent{AgentID: testkit.AgentID, EntityID: "alpha-5"})
	stamps := map[string]any{}
	for title, id := range ids {
		stamps[title] = f.row(id, "updated_at")
	}
	audits := f.count("select count(*) from audit_entry")
	f.env.Bus.Reset()

	// Down at first, it asks again.
	f.env.Deps.Assignees = h.Directory() // no answer known yet
	s := work.Service{D: f.env.Deps}
	h.Fail(errors.New("down"), nil)
	waiting, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	s.IdentifyHolders(waiting, time.Millisecond)
	if f.row(ids["user"], "assignee_id") != nil {
		t.Fatal("written without an answer")
	}
	h.Fail(nil, nil)

	for range 2 {
		s.IdentifyHolders(t.Context(), time.Hour)
		for title, want := range map[string][3]any{
			"user":       {"dana", "USER", testkit.HolderID("dana")},
			"agent":      {"red-fox", "AGENT", testkit.HolderID("red-fox")},
			"dispatched": {"alpha-5", "AGENT", testkit.AgentID},
			"finished":   {"dana", "USER", testkit.HolderID("dana")},
			"ambiguous":  {"both", nil, nil},
			"unknown":    {"old name", nil, nil},
			"done":       {"dana", nil, nil},
		} {
			id := ids[title]
			if got := [3]any{f.row(id, "assignee"), f.row(id, "assignee_type"), f.row(id, "assignee_id::text")}; got != want {
				t.Errorf("%s: %v, want %v", title, got, want)
			}
			if got := f.row(id, "updated_at"); !got.(time.Time).Equal(stamps[title].(time.Time)) {
				t.Errorf("%s: updatedAt moved", title)
			}
		}
	}
	if names := f.env.Bus.Names(); len(names) != 0 || f.count("select count(*) from audit_entry") != audits {
		t.Fatalf("announced %v", names)
	}
	if f.row(ids["dispatched"], "assignee_claimed") != false {
		t.Fatal("a dispatched agent is no claim")
	}

	// The database down is another try, not a crash.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	s.IdentifyHolders(gone, time.Hour)
}

// The table refuses half an identity, and an id without a name.
func TestTheAssigneeConstraints(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	h := testkit.HolderID("dana")
	for _, v := range [][3]any{{"dana", "USER", nil}, {"dana", nil, h}, {"dana", "ROBOT", h}, {nil, "USER", h}, {" ", "USER", h}} {
		if _, err := f.env.Deps.DB.Exec(context.Background(),
			"update entity set assignee = $2, assignee_type = $3, assignee_id = $4 where id = $1", id, v[0], v[1], v[2]); err == nil {
			t.Errorf("%v was written", v)
		}
	}
}

// An agent that is gone can have a successor of the same name. Its name alone,
// stated again, means the successor; with the old id beside it, or while there
// is no successor, the item stays with the old one.
func TestTheSameNameOfANewAgent(t *testing.T) {
	f := setup(t)
	f.ticket("alpha", "Bug")
	h := testkit.NewHolders()
	f.env.Deps.Assignees = h.Directory()
	first, second := testkit.HolderID("first"), testkit.HolderID("second")
	h.AddAgent(workspaces.LiveAgent{Name: "developer", AgentID: first, ProjectSlug: "alpha"})
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "developer"})

	f.env.Deps.Assignees = testkit.NewHolders().Directory()
	f.holds(f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"assignee": "developer"}), "developer", "AGENT", first)

	h = testkit.NewHolders()
	h.AddAgent(workspaces.LiveAgent{Name: "developer", AgentID: second, ProjectSlug: "alpha"})
	f.env.Deps.Assignees = h.Directory()
	f.holds(f.must(200, "PUT", "/work/alpha-1", f.admin, ticketState("REPORTED", map[string]any{"assignee": "developer",
		"assigneeType": "AGENT", "assigneeId": first})), "developer", "AGENT", first)
	for _, d := range doors[1:] {
		if _, err := f.env.Deps.DB.Exec(t.Context(), "update entity set assignee_id = $1", first); err != nil {
			t.Fatal(err)
		}
		f.env.Bus.Reset()
		f.holds(d.write(f, 200, map[string]any{"assignee": "developer"}), "developer", "AGENT", second)
		if got := f.assigned(); len(got) != 1 || got[0]["previousAssigneeId"] != first {
			t.Errorf("%s announced %v", d.name, got)
		}
	}
}
