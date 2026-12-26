package work_test

import (
	"context"
	"strings"
	"testing"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// removed offers the AgentRemoved of the agent with that name.
func (o *orphanage) removed(name, reason string) {
	o.t.Helper()
	o.h.SetAgentState(name, "REMOVED")
	o.offerTo(work.EndedAgentsConsumer, "AgentRemoved", map[string]any{
		"agentId": strings.ToUpper(testkit.HolderID(name)), "reason": reason, "discardedBy": "erin"})
}

func (o *orphanage) holderOf(q string) string {
	o.t.Helper()
	name, _ := o.must(200, "GET", "/work/"+q, o.admin, nil)["assignee"].(string)
	return name
}

// An agent that somebody ended on purpose is taken off its open items in every
// project; nothing is orphaned (qits-5394).
func TestAnAgentEndedOnPurposeLetsGoOfItsItems(t *testing.T) {
	o := orphans(t)
	o.h.AddAgents("bot", "other")
	one, two := o.item("alpha", "One", "bot"), o.item("beta", "Two", "bot")
	verified, taken := o.item("alpha", "Verified", "bot"), o.item("alpha", "Taken", "other")
	o.set(o.idOf(o.must(200, "GET", "/work/"+verified, o.admin, nil)), "status", "VERIFIED")
	o.env.Bus.Reset()

	o.removed("bot", "DISCARDED")
	want(t, o.holderOf(one)+o.holderOf(two), "")
	want(t, o.status(one), "REPORTED")
	want(t, o.holderOf(verified), "bot")
	want(t, o.holderOf(taken), "other")
	want(t, o.listed("alpha")+o.listed("beta"), "")
	o.sweep(0)
	o.sweep(time.Hour)
	want(t, len(o.issues("alpha")), 0)

	got := o.assigned()
	want(t, len(got), 2)
	for _, e := range got {
		if e["assignee"] != nil || e["previousAssignee"] != "bot" || e["previousAssigneeId"] != testkit.HolderID("bot") || e["changedBy"] != "erin" {
			t.Fatal(e)
		}
	}
	// Offered again, or after a new holder came: nothing changes.
	o.h.AddAgents("next")
	o.give(one, "next")
	o.env.Bus.Reset()
	o.removed("bot", "DISCARDED")
	want(t, o.holderOf(one), "next")
	want(t, len(o.assigned()), 0)
}

// An agent that was lost stays the holder, so its item is orphaned.
func TestALostAgentStaysTheHolder(t *testing.T) {
	o := orphans(t)
	o.h.AddAgents("bot")
	q := o.item("alpha", "One", "bot")
	o.removed("bot", "UNKNOWN_TO_DAEMON")
	want(t, o.holderOf(q), "bot")
	want(t, o.listed("alpha"), q+" -")
}

// What cannot be read is skipped; a database that does not answer has the
// event offered again.
func TestEndedAgentsEventsThatFail(t *testing.T) {
	o := orphans(t)
	l := work.Listeners(o.env.Deps)[4]
	handle := func(payload string) error {
		return l.Handle(context.Background(), nil, eventstream.Frame{ID: "e", Name: "AgentRemoved", Payload: payload})
	}
	for _, p := range []string{"nope", `{"reason":"DISCARDED"}`} {
		if err := handle(p); err != nil {
			t.Fatal(p, err)
		}
	}
	o.env.Deps.DB.Close()
	if err := handle(`{"reason":"DISCARDED","agentId":"a"}`); err == nil {
		t.Fatal("no database, no error")
	}
}
