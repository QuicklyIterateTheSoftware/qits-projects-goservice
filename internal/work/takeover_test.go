package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Taking an item over from its holder (qits-5035).

// store writes the holder of the row id past the service.
func (f *fixture) store(id string, name, typ, holder any) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(context.Background(),
		"update entity set assignee = $2, assignee_type = $3, assignee_id = $4, assignee_claimed = true where id = $1", id, name, typ, holder); err != nil {
		f.t.Fatal(err)
	}
}

// projectAgent is the bearer of alpha's long-running agent name.
func (f *fixture) projectAgent(name, id string) string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"project": f.alpha, "context_kind": "project-agent",
		"sub": "tok-project-agent-alpha-" + name, "agent": id}, "qits:agent")
}

// changers are the writes of an existing item's assignee, as bearer. query is
// "" or begins with a question mark.
var changers = []changer{
	{"patch", func(f *fixture, bearer, query string, m map[string]any) (int, map[string]any) {
		return f.send("PATCH", "/work/alpha-1"+query, bearer, m)
	}},
	{"put", func(f *fixture, bearer, query string, m map[string]any) (int, map[string]any) {
		return f.send("PUT", "/work/alpha-1"+query, bearer, ticketState("REPORTED", m))
	}},
	{"transition", func(f *fixture, bearer, query string, m map[string]any) (int, map[string]any) {
		code, got := f.send("POST", "/work/transition"+query, bearer, map[string]any{"alpha-1": ticketState("REPORTED", m)})
		if row, ok := got["alpha-1"].(map[string]any); ok {
			return code, row
		}
		return code, got
	}},
}

type changer struct {
	name string
	ask  func(f *fixture, bearer, query string, members map[string]any) (int, map[string]any)
}

func (d changer) write(f *fixture, bearer string, members map[string]any) (int, map[string]any) {
	return d.ask(f, bearer, "", members)
}

// overwrite is a write that says it means to take the item from its holder.
func (d changer) overwrite(f *fixture, bearer string, members map[string]any) (int, map[string]any) {
	return d.ask(f, bearer, overwrite, members)
}

func (f *fixture) send(method, path, bearer string, body any) (int, map[string]any) {
	code, raw := f.env.Call(f.t, method, api+path, bearer, body)
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	return code, got
}

// wayOut is how the refusal of a wrong statement ends.
func wayOut(isHeld bool, stated map[string]any) string {
	var names []string
	for _, name := range []string{"expectedAssignee", "expectedAssigneeId"} {
		if _, ok := stated[name]; ok {
			names = append(names, name)
		}
	}
	without := "send the same update without " + strings.Join(names, " and ")
	if !isHeld {
		return ", so nothing was changed. To assign it, " + without + "."
	}
	return ", so nothing was changed. Ask the holder first. To hand it over on purpose, " + without +
		" and with ?overwriteAssignee=true (qits work update: --overwrite-assignee)."
}

func TestTheExpectedHolder(t *testing.T) {
	dana, fox, agentBoth := testkit.HolderID("dana"), testkit.HolderID("red-fox"), testkit.HolderID("agent both")
	const theID = "the holder that expectedAssigneeId names"
	type m = map[string]any
	for _, d := range changers {
		t.Run(d.name, func(t *testing.T) {
			f := setup(t)
			id := f.idOf(f.ticket("alpha", "Bug"))
			f.holders()
			for _, c := range []struct {
				why           string
				name, typ, id any // the present holder
				expected      m
				refused       string // "" for a write that goes through
				status        int
			}{
				{"the id", "dana", "USER", dana, m{"expectedAssigneeId": dana}, "", 200},
				{"the id in capitals", "dana", "USER", dana, m{"expectedAssigneeId": strings.ToUpper(dana)}, "", 200},
				{"the name", "dana", "USER", dana, m{"expectedAssignee": "dana"}, "", 200},
				{"the name with its prefix", "dana", "USER", dana, m{"expectedAssignee": "user:dana"}, "", 200},
				{"both", "dana", "USER", dana, m{"expectedAssignee": "dana", "expectedAssigneeId": dana}, "", 200},
				{"a holder that is gone, by name", "gone", nil, nil, m{"expectedAssignee": "gone"}, "", 200},
				{"a holder of unknown type, with a prefix", "gone", nil, nil, m{"expectedAssignee": "agent:gone"}, "", 200},
				{"an agent that is gone, by id", "gone", "AGENT", testkit.HolderID("gone"), m{"expectedAssigneeId": testkit.HolderID("gone")}, "", 200},
				{"nobody, by name", nil, nil, nil, m{"expectedAssignee": nil}, "", 200},
				{"nobody, by id", nil, nil, nil, m{"expectedAssigneeId": nil}, "", 200},
				{"nobody, by both", nil, nil, nil, m{"expectedAssignee": nil, "expectedAssigneeId": nil}, "", 200},
				{"nobody, as a blank", nil, nil, nil, m{"expectedAssignee": " "}, "", 200},

				{"another name", "dana", "USER", dana, m{"expectedAssignee": "gone"}, "is assigned to dana now, not to gone", 409},
				{"another id", "dana", "USER", dana, m{"expectedAssigneeId": fox}, "is assigned to dana now, not to " + theID, 409},
				{"nobody, but it is held", "dana", "USER", dana, m{"expectedAssigneeId": nil}, "is assigned to dana now", 409},
				{"somebody, but nobody holds it", nil, nil, nil, m{"expectedAssignee": "dana"}, "is assigned to nobody now, not to dana", 409},
				{"an id, but nobody holds it", nil, nil, nil, m{"expectedAssigneeId": dana}, "is assigned to nobody now, not to " + theID, 409},
				{"an id, but the holder has none", "gone", nil, nil, m{"expectedAssigneeId": dana}, "is assigned to gone now, not to " + theID, 409},
				{"the wrong prefix", "both", "AGENT", agentBoth, m{"expectedAssignee": "user:both"}, "is assigned to agent:both now, not to user:both", 409},
				{"the right name with another id", "dana", "USER", dana, m{"expectedAssignee": "dana", "expectedAssigneeId": fox}, "is assigned to dana now, not to " + theID, 409},
				{"the right id with another name", "dana", "USER", dana, m{"expectedAssignee": "gone", "expectedAssigneeId": dana}, "is assigned to dana now, not to gone", 409},

				{"no id", "dana", "USER", dana, m{"expectedAssigneeId": "dana"},
					"expectedAssigneeId must be the id of a user or an agent (a UUID). To state a name, write expectedAssignee", 400},
				{"a prefix alone", "dana", "USER", dana, m{"expectedAssignee": "user:"}, "expectedAssignee names nobody: user:", 400},
				{"a number", "dana", "USER", dana, m{"expectedAssignee": 1}, "expectedAssignee must be a string, or null for nobody", 400},
				{"somebody and nobody", "dana", "USER", dana, m{"expectedAssignee": "dana", "expectedAssigneeId": nil},
					"expectedAssignee and expectedAssigneeId contradict each other: one says nobody. State one of them", 400},
			} {
				// Everybody's statement is judged, and so is a write that only clears.
				for _, to := range []any{"red-fox", nil} {
					if to == nil && c.name == nil {
						continue // nothing changes
					}
					f.store(id, c.name, c.typ, c.id)
					f.env.Bus.Reset()
					code, got := d.write(f, f.admin, with(m{"assignee": to}, c.expected))
					if code != c.status {
						t.Fatalf("%s, to %v: %d %v", c.why, to, code, got)
					}
					if code == 200 {
						if got["assignee"] != to || len(f.assigned()) != 1 {
							t.Fatalf("%s, to %v: %v", c.why, to, got)
						}
						continue
					}
					want := c.refused
					if code == 409 {
						want = "alpha-1 " + want + wayOut(c.name != nil, c.expected)
						if got["error"] != work.AssigneeChanged || got["holder"] != c.name || got["sendAgainWith"] != nil {
							t.Errorf("%s: %v", c.why, got)
						}
					}
					if got["message"] != want {
						t.Errorf("%s: %v\nwant %s", c.why, got["message"], want)
					}
					if f.row(id, "assignee") != c.name || len(f.assigned()) != 0 {
						t.Fatalf("%s: a refused write wrote", c.why)
					}
				}
			}
		})
	}
}

// A write that leaves the assignee alone is not judged by the statement,
// and an agent that sends its take again is answered as before.
func TestTheExpectedHolderIsIgnoredWithoutAChange(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	f.holders()
	f.store(id, "dana", "USER", testkit.HolderID("dana"))
	wrong := map[string]any{"expectedAssignee": "gone"}
	got := f.must(200, "PATCH", "/work/alpha-1", f.admin, with(map[string]any{"title": "Other"}, wrong))
	if str(got, "title") != "Other" || str(got, "assignee") != "dana" {
		t.Fatalf("%v", got)
	}
	for _, d := range changers {
		if code, got := d.write(f, f.admin, with(map[string]any{"assignee": "dana"}, wrong)); code != 200 || got["assignee"] != "dana" {
			t.Errorf("%s: %d %v", d.name, code, got)
		}
	}
	// Alone it is no change, also not beside needs.
	f.refused(400, "a merge patch must name at least one property", "PATCH", "/work/alpha-1", f.admin, wrong)
	f.must(200, "PATCH", "/work/alpha-1", f.admin, with(map[string]any{"needs": []any{}}, wrong))
	// A create has no holder to state.
	for _, name := range []string{"expectedAssignee", "expectedAssigneeId"} {
		f.refused(400, "unknown property: "+name, "POST", "/work", f.admin, map[string]any{"archetype": "TICKET", "title": "New",
			"project": "alpha", "ticketType": "BUG", "impetus": "x", "assignee": "dana", name: nil})
	}
}

// Whoever writes, a held item is given away only on purpose: people, the
// desk, a service, an agent, and the holder. What the refusal says to send makes
// the same request go through.
func TestAHeldItemIsNotOverwrittenByAccident(t *testing.T) {
	dana, fox := testkit.HolderID("dana"), testkit.HolderID("red-fox")
	for _, d := range changers {
		t.Run(d.name, func(t *testing.T) {
			f := setup(t)
			id := f.idOf(f.ticket("alpha", "Bug"))
			f.must(200, "PATCH", "/work/alpha-1", f.admin, needing(m{"at": "2099-01-01T00:00:00Z"})) // so that its agent may give it back
			f.holders()
			writers := map[string]string{"a person": f.admin, "the desk": f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk-admin"), "the holder": f.projectAgent("red-fox", fox),
				"another agent": f.projectAgent("blue-owl", testkit.HolderID("blue-owl"))}
			if d.name == "patch" {
				writers["a service"] = f.env.Idp.Mint(t, "qits:system")
			}
			for _, now := range []struct {
				why           string
				name, typ, id any
			}{
				{"a user", "dana", "USER", dana}, {"an agent", "red-fox", "AGENT", fox},
				{"an agent that is gone", "gone", "AGENT", testkit.HolderID("gone")}, {"an old name without an id", "gone", nil, nil},
				{"a name of a user and an agent", "both", "AGENT", testkit.HolderID("agent both")}, {"an old name of both", "both", nil, nil},
			} {
				for who, bearer := range writers {
					other := "dana"
					if now.name == other {
						other = "red-fox"
					}
					for _, to := range []any{other, nil} {
						why := fmt.Sprintf("%s takes it from %s, to %v", who, now.why, to)
						f.store(id, now.name, now.typ, now.id)
						f.env.Bus.Reset()
						code, got := d.write(f, bearer, map[string]any{"assignee": to})
						want := heldRefusal("alpha-1", now.name.(string))
						if code != 409 || got["message"] != want || got["error"] != work.AssigneeHeld || got["holder"] != now.name {
							t.Fatalf("%s: %d %v", why, code, got)
						}
						if f.row(id, "assignee") != now.name || len(f.assigned()) != 0 {
							t.Fatalf("%s: a refused write wrote", why)
						}
						if code, got := d.ask(f, bearer, "?"+str(got, "sendAgainWith"), map[string]any{"assignee": to}); code != 200 ||
							got["assignee"] != to || len(f.assigned()) != 1 {
							t.Fatalf("%s, sent again: %d %v", why, code, got)
						}
						f.store(id, now.name, now.typ, now.id)
						if code, got := d.write(f, bearer, map[string]any{"assignee": to, "expectedAssignee": now.name}); code != 200 || got["assignee"] != to {
							t.Fatalf("%s, sent by an older CLI: %d %v", why, code, got)
						}
					}
				}
			}
		})
	}
}

// Nothing is needed for an item nobody holds and for the present holder
// restated. An older CLI states the holder: that is on purpose too.
func TestWhatNeedsNoOverwrite(t *testing.T) {
	dana := testkit.HolderID("dana")
	for _, d := range changers {
		t.Run(d.name, func(t *testing.T) {
			f := setup(t)
			id := f.idOf(f.ticket("alpha", "Bug"))
			f.must(200, "PATCH", "/work/alpha-1", f.admin, needing(m{"at": "2099-01-01T00:00:00Z"})) // so that its agent may give it back
			f.holders()
			fox := f.projectAgent("red-fox", testkit.HolderID("red-fox"))
			ok := func(m map[string]any, holder any) {
				t.Helper()
				if code, got := d.write(f, fox, m); code != 200 || got["assignee"] != holder {
					t.Fatalf("%v: %d %v", m, code, got)
				}
			}
			ok(map[string]any{"assignee": "dana"}, "dana")
			ok(map[string]any{"assignee": "dana"}, "dana") // restated

			// Taken over: the event says who had it and who took it.
			f.env.Bus.Reset()
			ok(map[string]any{"assignee": "red-fox", "expectedAssigneeId": dana}, "red-fox")
			events := f.assigned()
			if len(events) != 1 || events[0]["previousAssigneeId"] != dana || events[0]["assigneeId"] != testkit.HolderID("red-fox") ||
				events[0]["changedBy"] != "tok-project-agent-alpha-red-fox" || str(events[0], "changedByName") != "red-fox" {
				t.Fatalf("announced %v", events)
			}
			ok(map[string]any{"assignee": nil, "expectedAssignee": "red-fox"}, nil)
			ok(map[string]any{"assignee": nil}, nil)

			// The name of a holder that is gone can be a new agent's by now:
			// to restate it gives the item to that one.
			f.store(id, "both", "AGENT", testkit.HolderID("gone"))
			if code, got := d.write(f, fox, map[string]any{"assignee": "agent:both"}); code != 409 || got["error"] != work.AssigneeHeld {
				t.Fatalf("%d %v", code, got)
			}
			ok(map[string]any{"assignee": "agent:both", "expectedAssigneeId": testkit.HolderID("gone")}, "both")
			// An old name that gets its id stays the same holder's.
			f.store(id, "dana", nil, nil)
			ok(map[string]any{"assignee": "dana"}, "dana")
			if f.row(id, "assignee_id::text") != dana {
				t.Fatal("no id")
			}
		})
	}
}

// overwriteAssignee gives an item away on purpose, whoever holds it; a holder
// stated beside it must be the present one all the same.
func TestOverwriteTheHolder(t *testing.T) {
	dana := testkit.HolderID("dana")
	for _, d := range changers {
		t.Run(d.name, func(t *testing.T) {
			f := setup(t)
			id := f.idOf(f.ticket("alpha", "Bug"))
			f.holders()
			fox := f.projectAgent("red-fox", testkit.HolderID("red-fox"))
			for _, bearer := range []string{f.admin, fox} {
				for _, to := range []any{"red-fox", nil} {
					f.store(id, "dana", "USER", dana)
					f.env.Bus.Reset()
					code, got := d.overwrite(f, bearer, map[string]any{"assignee": to})
					events := f.assigned()
					if code != 200 || got["assignee"] != to || len(events) != 1 || events[0]["previousAssigneeId"] != dana {
						t.Fatalf("to %v: %d %v %v", to, code, got, events)
					}
				}
			}
			f.store(id, "gone", nil, nil)
			if code, got := d.overwrite(f, fox, map[string]any{"assignee": "red-fox"}); code != 200 || got["assignee"] != "red-fox" {
				t.Fatalf("from a holder that is gone: %d %v", code, got)
			}
			f.store(id, nil, nil, nil)
			if code, got := d.overwrite(f, fox, map[string]any{"assignee": "red-fox"}); code != 200 || got["assignee"] != "red-fox" {
				t.Fatalf("from nobody: %d %v", code, got)
			}
			if code, got := d.overwrite(f, f.admin, map[string]any{"assignee": nil, "expectedAssignee": "dana"}); code != 409 ||
				got["error"] != work.AssigneeChanged || f.row(id, "assignee") != "red-fox" {
				t.Fatalf("a wrong holder stated: %d %v", code, got)
			}
			// Off, it is as if it were not there; it has no other value.
			f.store(id, "dana", "USER", dana)
			if code, got := d.ask(f, fox, "?overwriteAssignee=false", map[string]any{"assignee": "red-fox"}); code != 409 {
				t.Fatalf("off: %d %v", code, got)
			}
			if code, got := d.ask(f, f.admin, "?overwriteAssignee=perhaps", map[string]any{"assignee": "red-fox"}); code != 400 {
				t.Fatalf("no boolean: %d %v", code, got)
			}
		})
	}
}

// Of many that take the same item at the same time and state the same
// holder, one gets it, and the others are told who has it.
func TestOneOfManyTakersGetsTheItem(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	const takers = 6
	h := testkit.NewHolders("dana")
	bearers := make([]string, takers)
	names := make([]string, takers)
	for i := range takers {
		names[i] = fmt.Sprintf("taker-%d", i)
		h.AddAgent(workspaces.LiveAgent{Name: names[i], ProjectSlug: "alpha"})
		bearers[i] = f.projectAgent(names[i], testkit.HolderID(names[i]))
	}
	f.env.Deps.Assignees = h.Directory()
	for round := range 12 {
		held, code := round%2 == 1, work.AssigneeHeld // what the losers are told
		if held {
			code = work.AssigneeChanged
		}
		members := func(i int) map[string]any {
			m := map[string]any{"assignee": names[i]}
			if held {
				m["expectedAssigneeId"] = testkit.HolderID("dana")
			}
			return m
		}
		if held {
			f.store(id, "dana", "USER", testkit.HolderID("dana"))
		} else {
			f.store(id, nil, nil, nil)
		}
		f.env.Bus.Reset()
		codes, answers := make([]int, takers), make([]map[string]any, takers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range takers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i], answers[i] = changers[(i+round)%len(changers)].write(f, bearers[i], members(i))
			}()
		}
		close(start)
		wg.Wait()
		winner := ""
		for i, status := range codes {
			if status == 200 {
				if winner != "" {
					t.Fatalf("round %d: %s and %s both got it", round, winner, names[i])
				}
				winner = names[i]
			}
		}
		if winner == "" || f.row(id, "assignee") != winner {
			t.Fatalf("round %d: %q won, %v has it: %v", round, winner, f.row(id, "assignee"), answers)
		}
		for i, status := range codes {
			if status != 200 && (status != 409 || answers[i]["error"] != code ||
				!strings.HasPrefix(str(answers[i], "message"), "alpha-1 is assigned to "+winner)) {
				t.Errorf("round %d: %s got %d %v", round, names[i], status, answers[i])
			}
		}
		if got := f.assigned(); len(got) != 1 || got[0]["assignee"] != winner {
			t.Errorf("round %d announced %v", round, got)
		}
	}
}

// overtaken runs write, and gives the item to the user both after write has
// judged it and before it could store anything.
func (f *fixture) overtaken(id string, write func()) {
	f.t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	tx, err := f.env.Deps.DB.Begin(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "update entity set assignee = 'both', assignee_type = 'USER', assignee_id = $2 where id = $1",
		id, testkit.HolderID("both")); err != nil {
		f.t.Fatal(err)
	}
	done := make(chan struct{}) // closed when write has its answer
	go func() { defer close(done); write() }()
	for waiting := 0; waiting == 0; {
		select {
		case <-done:
			f.t.Fatal("the write did not wait for the item")
		case <-ctx.Done():
			f.t.Fatal("the write never came to the item")
		case <-time.After(5 * time.Millisecond):
		}
		if err := f.env.Deps.DB.QueryRow(ctx, "select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'").
			Scan(&waiting); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		f.t.Fatal(err)
	}
	<-done
}

// A write that another take overtakes is judged against the new holder.
func TestAnOvertakenWriteIsJudgedAgain(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	f.must(200, "PATCH", "/work/alpha-1", f.admin, needing(m{"at": "2099-01-01T00:00:00Z"})) // so that its agent may give it back
	f.holders()
	fox := f.projectAgent("red-fox", testkit.HolderID("red-fox"))
	for _, d := range changers {
		var code int
		var got map[string]any
		over := func(bearer string, m map[string]any) {
			t.Helper()
			f.env.Bus.Reset()
			f.overtaken(id, func() { code, got = d.write(f, bearer, m) })
		}
		// The statement was true when it was read.
		f.store(id, "dana", "USER", testkit.HolderID("dana"))
		stated := map[string]any{"assignee": "red-fox", "expectedAssignee": "dana"}
		over(f.admin, stated)
		if code != 409 || got["message"] != "alpha-1 is assigned to both now, not to dana"+wayOut(true, stated) || f.row(id, "assignee") != "both" {
			t.Errorf("%s stated: %d %v", d.name, code, got)
		}
		// The agent's own item is not its own any more.
		f.store(id, "red-fox", "AGENT", testkit.HolderID("red-fox"))
		over(fox, map[string]any{"assignee": nil, "expectedAssignee": "red-fox"})
		if code != 409 || got["error"] != work.AssigneeChanged || f.row(id, "assignee") != "both" {
			t.Errorf("%s of its own: %d %v", d.name, code, got)
		}
		// Nobody held it when the write came: it does not take it from the new holder.
		f.store(id, nil, nil, nil)
		over(f.admin, map[string]any{"assignee": "red-fox"})
		if code != 409 || got["error"] != work.AssigneeHeld || got["holder"] != "both" || f.row(id, "assignee") != "both" {
			t.Errorf("%s unstated: %d %v", d.name, code, got)
		}
		// With overwriteAssignee the last write wins, and names the right holder before it.
		f.store(id, "dana", "USER", testkit.HolderID("dana"))
		f.env.Bus.Reset()
		f.overtaken(id, func() { code, got = d.overwrite(f, f.admin, map[string]any{"assignee": "red-fox"}) })
		if events := f.assigned(); code != 200 || got["assignee"] != "red-fox" || len(events) != 1 || events[0]["previousAssignee"] != "both" {
			t.Errorf("%s overwriting: %d %v %v", d.name, code, got, events)
		}
	}
}

// A write of something else that read the item before the take does not give
// it back to the old holder.
func TestAnotherWriteDoesNotUndoATake(t *testing.T) {
	f := setup(t)
	id := f.idOf(f.ticket("alpha", "Bug"))
	f.holders()
	f.must(200, "PATCH", "/work/alpha-1", f.admin, map[string]any{"acceptanceCriteria": []string{"It works."}})
	for name, write := range map[string]func() (int, map[string]any){
		"patch": func() (int, map[string]any) {
			return f.send("PATCH", "/work/alpha-1", f.admin, map[string]any{"title": "Other " + time.Now().String()})
		},
		"status": func() (int, map[string]any) {
			return f.send("POST", "/work/alpha-1/status", f.admin, map[string]any{"target": "REFINED"})
		},
	} {
		f.set(id, "status", "REPORTED")
		f.store(id, "dana", "USER", testkit.HolderID("dana"))
		var code int
		var got map[string]any
		f.overtaken(id, func() { code, got = write() })
		if code != 200 || f.row(id, "assignee") != "both" || f.row(id, "assignee_id::text") != testkit.HolderID("both") {
			t.Errorf("%s: %d %v, held by %v", name, code, got, f.row(id, "assignee"))
		}
	}
}

// The agent dispatched for an item is not told to go on with it while another
// user or agent holds it. The holder's own moves go through as before.
func TestATakenItemsAgentIsNotSentOn(t *testing.T) {
	f, ws, _ := dispatching(t)
	tk := f.ticket("alpha", "Fix it")
	id, q := f.idOf(tk), str(tk, "qualifiedId")
	f.ready(q)
	f.holders()
	f.set(id, "status", "IMPLEMENTING")
	f.press(200, q, "FLOW", f.admin)
	ws.Agents = []workspaces.Agent{{AgentID: testkit.AgentID, Repository: testkit.Repo("wrap-a"), Item: id}}
	foxID := testkit.HolderID("red-fox")
	fox := f.projectAgent("red-fox", foxID)

	for _, c := range []struct {
		why             string
		name, typ, id   any
		claimed, toldOn bool
		down            error
	}{
		{"the dispatched agent", q, "AGENT", testkit.AgentID, false, true, errors.New("down")}, // needs no lookup
		{"the dispatched agent, assigned by hand", q, "AGENT", testkit.AgentID, true, true, nil},
		{"nobody", nil, nil, nil, false, true, nil},
		{"a name without an id", "old name", nil, nil, true, true, nil},
		{"another agent", "red-fox", "AGENT", foxID, true, false, nil},
		{"a user", "dana", "USER", testkit.HolderID("dana"), true, false, errors.New("down")}, // needs no lookup
	} {
		// hold gives the item to c's holder at status.
		hold := func(status string) (turns, said int) {
			f.store(id, c.name, c.typ, c.id)
			f.set(id, "assignee_claimed", c.claimed)
			f.set(id, "status", status)
			ws.AgentsErr = c.down
			return len(ws.Turns()), len(f.said(q))
		}
		check := func(what, told, left string, turns, said int) {
			t.Helper()
			want, status := 0, left
			if c.toldOn {
				want, status = 1, told
			}
			if n := len(ws.Turns()) - turns; n != want || len(f.said(q))-said != want || f.status(q) != status {
				t.Errorf("%s, %s: %d turns, %s, said %q", c.why, what, n, f.status(q), f.said(q)[said:])
			}
		}
		turns, said := hold("IMPLEMENTING")
		got := f.move(200, q, fox, target("IMPLEMENTED"))
		if str(got, "status") != "IMPLEMENTED" || str(got, "statusBefore") != "IMPLEMENTING" || got["assignee"] != c.name {
			t.Errorf("%s: answered %v", c.why, got)
		}
		check("next phase", "VERIFYING", "IMPLEMENTED", turns, said)

		// The scheduling that a person approved before stands; only the turn is left out.
		turns, said = hold("REPORTED")
		f.set(id, "pre_approved_by", "dana")
		f.move(200, q, fox, target("REFINED"))
		check("pre-approved scheduling", "IMPLEMENTING", "READY_FOR_DEV", turns, said)

		// Everybody's agent is told that the item was dropped.
		turns, _ = hold("IMPLEMENTING")
		f.move(200, q, f.admin, map[string]any{"target": "DROPPED", "outcome": "WONT_DO"})
		if len(ws.Turns()) != turns+1 {
			t.Errorf("%s: the agent was not told to stop", c.why)
		}
	}

	// The new holder moves the item on by itself.
	ws.AgentsErr = nil
	f.store(id, "red-fox", "AGENT", foxID)
	f.set(id, "status", "IMPLEMENTED")
	turns := len(ws.Turns())
	if got := f.move(200, q, fox, target("VERIFYING")); str(got, "status") != "VERIFYING" || len(ws.Turns()) != turns {
		t.Fatalf("%v", got)
	}

	// Not known whether the holder is the item's agent: nobody is told, and the thread says so.
	f.set(id, "status", "IMPLEMENTING")
	ws.AgentsErr = errors.New("down")
	f.move(200, q, fox, target("IMPLEMENTED"))
	if len(ws.Turns()) != turns || f.status(q) != "IMPLEMENTED" || last(f.said(q)) != "Could not start the verify phase: "+
		"qits-workspaces did not say whether the item's agent still holds it. The ticket is IMPLEMENTED and nothing is running on it." {
		t.Fatalf("%s %q", f.status(q), last(f.said(q)))
	}
}
