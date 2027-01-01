package work_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Giving an item back, and needing an issue (qits-5419).

// bots are the agents bot and other, and what bot's token is.
func bots(t *testing.T) (o *orphanage, bot string) {
	t.Helper()
	o = orphans(t)
	o.h.AddAgents("bot", "other")
	id := testkit.HolderID("bot")
	return o, o.free("workspace", m{"agent": id, "agent_id": id})
}

func (o *orphanage) read(q string) m {
	o.t.Helper()
	return o.must(200, "GET", "/work/"+q, o.admin, nil)
}

// isReturned: q waits for a new holder.
func (o *orphanage) isReturned(q string) bool {
	o.t.Helper()
	return str(o.read(q), "returnedAt") != ""
}

func issueAbout(q string) m {
	return m{"archetype": "ISSUE", "title": "Press the button", "description": "d", "project": "alpha", "relatedTo": q}
}

const (
	issueRefused = "Only the delivery desk, a platform service (qits:system) or the agent that holds the item it is about creates an issue." +
		" An agent names that item in relatedTo; for anything else, ask the desk with an @desk comment."
	waitsForNothing = " waits for nothing, so its holder does not give it back; nothing was changed. If it cannot go on, first state in its needs" +
		" what it waits for: an item, a release request, a branch or a date. When a person has to act, file an issue about it (archetype ISSUE," +
		" relatedTo alpha-1) and need that issue at RESOLVED. Write where the work stands as a comment, then send this again."
)

var toNobody = m{"assignee": nil}

// The whole way: the issue, the need, the return, and the answer.
func TestAnAgentGivesItsItemBackForAnIssue(t *testing.T) {
	o, bot := bots(t)
	q := o.item("alpha", "One", "bot")
	o.refused(409, q+waitsForNothing, "PATCH", "/work/"+q+overwrite, bot, toNobody)
	want(t, o.holderOf(q), "bot")

	issue := str(o.must(201, "POST", "/work", bot, issueAbout(q)), "qualifiedId")
	o.must(200, "PATCH", "/work/"+q, bot, needing(item(issue, "RESOLVED")))
	o.need(q, "OPEN", "")
	o.must(200, "POST", "/work/"+q+"/comments", bot, m{"body": "Half of it is on ticket/alpha-1."})
	got := o.must(200, "PATCH", "/work/"+q+overwrite, bot, toNobody)
	if got["assignee"] != nil || str(got, "returnedAt") != "2026-12-23T09:00:00Z" {
		t.Fatal(got)
	}
	if said := o.said(o.idOf(o.read(q))); len(said) != 1 || said[0] != "Half of it is on ticket/alpha-1." {
		t.Fatal("the thread changed", said)
	}
	for _, e := range o.must(200, "GET", "/projects/alpha/work", o.admin, nil)["entities"].([]any) {
		if s := e.(m); str(s, "qualifiedId") == q && str(s, "returnedAt") == "" {
			t.Fatal("the list does not show it", s)
		}
	}
	// The agent holds it no more.
	o.refused(403, holdsNone+q+" is held by nobody. Take it first.", "PATCH", "/work/"+q, bot, m{"title": "x"})

	o.env.Bus.Reset()
	o.must(200, "POST", "/work/"+issue+"/status", o.admin, target("RESOLVED"))
	o.need(q, "MET", "")
	want(t, len(o.metEvents()), 1)
	if s := newest(o.said(o.idOf(o.read(q)))); !strings.Contains(s, "@desk") || !strings.Contains(s, "Nobody holds this ticket") {
		t.Fatal(s)
	}
	want(t, o.isReturned(q), true)
	// Who takes it takes the mark away.
	o.must(200, "PATCH", "/work/"+q, bot, m{"assignee": "bot"})
	want(t, o.isReturned(q), false)
}

// An issue that nobody will answer brings the item back to nobody: the desk
// hears of it, once.
func TestAnObsoleteIssueTellsTheDesk(t *testing.T) {
	o, bot := bots(t)
	q, done := o.item("alpha", "One", "bot"), o.item("alpha", "Done", "")
	issue := str(o.must(201, "POST", "/work", bot, issueAbout(q)), "qualifiedId")
	for _, w := range []string{q, done} {
		o.must(200, "PATCH", "/work/"+w, o.admin, needing(item(issue, "RESOLVED")))
	}
	o.set(o.idOf(o.read(done)), "status", "DONE")
	o.must(200, "PATCH", "/work/"+q+overwrite, bot, toNobody)
	o.must(200, "POST", "/work/"+issue+"/status", o.admin, m{"target": "OBSOLETE", "reason": "Not needed."})
	o.need(q, "IMPOSSIBLE", "the issue was made obsolete")
	said := o.said(o.idOf(o.read(q)))
	if len(said) != 1 || !strings.Contains(said[0], "@desk") || !strings.Contains(said[0], "issue "+issue+" (it was made obsolete)") ||
		!strings.Contains(said[0], "no longer holds the ticket out of the queue") {
		t.Fatal(said)
	}
	want(t, len(o.said(o.idOf(o.read(done)))), 0)

	// Restated it stays; nobody needs it anew, and it is no reason to give back.
	o.must(200, "PATCH", "/work/"+q, o.admin, needing(item(issue, "RESOLVED")))
	other := o.item("alpha", "Other", "")
	o.refused(400, "needs[0].item "+issue+" is an OBSOLETE issue, which nobody resolves any more", "PATCH", "/work/"+other, o.admin,
		needing(item(issue, "RESOLVED")))
	o.give(q, "bot")
	o.refused(409, q+waitsForNothing, "PATCH", "/work/"+q+overwrite, bot, toNobody)
}

// What counts as waiting: a need that is open, stored or in the same write.
func TestWhatLetsAnAgentGiveBack(t *testing.T) {
	date := m{"at": "2026-12-24T09:00:00Z"}
	past := m{"at": "2026-12-22T09:00:00Z"}
	for name, c := range map[string]struct {
		stored, stated []any
		ok             bool
	}{
		"an open item":            {stored: []any{item("alpha-2", "DONE")}, ok: true},
		"a met item":              {stored: []any{item("alpha-2", "REPORTED")}},
		"a date to come":          {stored: []any{date}, ok: true},
		"in the same patch":       {stated: []any{date}, ok: true},
		"an item, same patch":     {stated: []any{item("alpha-2", "DONE")}, ok: true},
		"met, same patch":         {stated: []any{item("alpha-2", "REPORTED")}},
		"past, same patch":        {stated: []any{past}},
		"the last need goes away": {stored: []any{date}, stated: []any{}},
	} {
		t.Run(name, func(t *testing.T) {
			o, bot := bots(t)
			q := o.item("alpha", "One", "bot")
			o.item("alpha", "Two", "")
			if c.stored != nil {
				o.must(200, "PATCH", "/work/"+q, bot, needing(c.stored...))
			}
			body := m{"assignee": nil}
			if c.stated != nil {
				body["needs"] = c.stated
			}
			if !c.ok {
				o.refused(409, q+waitsForNothing, "PATCH", "/work/"+q+overwrite, bot, body)
				want(t, o.isReturned(q), false)
				return
			}
			o.must(200, "PATCH", "/work/"+q+overwrite, bot, body)
			want(t, o.isReturned(q), true)
		})
	}
}

// The whole state is no way around it, nor is a token that names a project.
func TestEveryWriteThatGivesBackIsAsked(t *testing.T) {
	o, bot := bots(t)
	q := o.item("alpha", "One", "bot")
	nobody := ticketState("REPORTED", m{"assignee": nil})
	o.refused(409, q+waitsForNothing, "PUT", "/work/"+q+overwrite, bot, nobody)
	o.refused(409, q+waitsForNothing, "POST", "/work/transition"+overwrite, bot, m{q: nobody})
	bound := o.env.Idp.MintClaims(t, m{"project": o.alpha, "context_kind": "workspace", "agent": testkit.HolderID("bot")}, "qits:agent")
	o.refused(409, q+waitsForNothing, "PATCH", "/work/"+q+overwrite, bound, toNobody)
	// An admin agent gives back at any time, as a person does (qits-5558).
	held := o.item("alpha", "Two", "bot")
	o.must(200, "PATCH", "/work/"+held+overwrite, o.free("workspace-admin", m{"agent": testkit.HolderID("bot")}, "qits:admin-agent"), toNobody)
	want(t, o.holderOf(q), "bot")
	// Handing it to somebody is not giving it back.
	o.must(200, "PATCH", "/work/"+q+overwrite, bot, m{"assignee": "other"})
	want(t, o.isReturned(q), false)
}

// The desk and people always can, and so can an ad-hoc agent, which a person
// leads. The item is marked when an agent held it.
func TestWhoGivesBackWithoutANeed(t *testing.T) {
	o, bot := bots(t)
	desk := o.env.Idp.MintClaims(t, m{"project": o.alpha}, "qits:desk-admin")
	for _, bearer := range []string{o.admin, desk} {
		q := o.item("alpha", "Any", "bot")
		o.must(200, "PATCH", "/work/"+q+overwrite, bearer, toNobody)
		want(t, o.isReturned(q), true)
	}
	persons := o.item("alpha", "A person's", "dana")
	o.give(persons, nil)
	want(t, o.isReturned(persons), false)
	verified := o.item("alpha", "Verified", "bot")
	o.set(o.idOf(o.read(verified)), "status", "VERIFIED")
	o.must(200, "PATCH", "/work/"+verified+overwrite, bot, toNobody)
	want(t, o.isReturned(verified), false)

	ws := o.workspaces()
	ws.Adhoc = map[string]workspaces.AdhocAgent{testkit.HolderID("bot"): {Name: "bot", ProjectSlug: "alpha"}}
	q := o.item("alpha", "Ad-hoc", "bot")
	ws.AdhocErr = errors.New("down")
	o.refused(503, "qits-workspaces did not say whether this is an ad-hoc agent, which may give an item back at any time. Nothing was changed; try again.",
		"PATCH", "/work/"+q+overwrite, bot, toNobody)
	ws.AdhocErr = nil
	o.must(200, "PATCH", "/work/"+q+overwrite, bot, toNobody)
	want(t, o.isReturned(q), true)
}

// An agent that was ended returns its items, and what it reports afterwards
// does not block them.
func TestAnEndedAgentReturnsItsItems(t *testing.T) {
	o, _ := bots(t)
	q := o.item("alpha", "One", "bot")
	id := o.idOf(o.read(q))
	o.set(id, "status", "IMPLEMENTING")
	o.set(id, "agent_waiting_cause", "Stop")
	o.removed("bot", "DISCARDED")
	want(t, o.isReturned(q), true)
	want(t, o.row(id, "agent_waiting_cause"), nil)
	o.must(204, "POST", "/work/"+q+"/agent-waiting", o.env.Idp.MintClaims(t, nil, "qits:system"), m{"waiting": true, "cause": "Stop", "sessionId": "s"})
	o.after(time.Hour)
	want(t, o.row(id, "agent_waiting_since"), nil)
	want(t, o.read(q)["blocked"], any(false))
}

// An agent files an issue about what it holds and nothing else, and an item
// with an open need still gets none (qits-4018).
func TestWhoFilesAnIssue(t *testing.T) {
	o, bot := bots(t)
	q, not := o.item("alpha", "One", "bot"), o.item("alpha", "Two", "other")
	for _, about := range []any{nil, not, "alpha-99"} {
		body := issueAbout(q)
		if body["relatedTo"] = about; about == nil {
			delete(body, "relatedTo")
		}
		o.refused(403, issueRefused, "POST", "/work", bot, body)
	}
	epic := o.epic("alpha", "Epic")
	eq := str(epic, "qualifiedId")
	feature := str(o.child(eq, "F", nil), "qualifiedId")
	o.refused(403, issueRefused, "POST", "/work", bot, issueAbout(feature))
	o.give(eq, "bot")
	o.must(201, "POST", "/work", bot, issueAbout(feature))

	o.must(200, "PATCH", "/work/"+q, bot, needing(item(not, "DONE")))
	code, got := o.call("POST", "/work", bot, issueAbout(q))
	if code != 409 && code != 400 || !strings.Contains(str(got, "message"), not) {
		t.Fatal(code, got)
	}
}

// An item at an end waits for no holder; one that is taken up again does
// (qits-5549).
func TestAnItemAtAnEndIsNotReturned(t *testing.T) {
	o, _ := bots(t)
	q := o.item("alpha", "One", "bot")
	id := o.idOf(o.read(q))
	o.exec("update entity set assignee = null, assignee_type = null, assignee_id = null, returned_at = now() where id = $1", id)
	for status, returned := range map[string]bool{"IMPLEMENTING": true, "DONE": false, "DROPPED": false} {
		o.set(id, "status", status)
		if o.isReturned(q) != returned {
			t.Errorf("%s: %v", status, !returned)
		}
		for _, e := range o.must(200, "GET", "/projects/alpha/work", o.admin, nil)["entities"].([]any) {
			if s := e.(m); str(s, "qualifiedId") == q && (str(s, "returnedAt") != "") != returned {
				t.Errorf("%s in the list: %v", status, s["returnedAt"])
			}
		}
	}
}

// A DROPPED item needed at a non-DROPPED status becomes IMPOSSIBLE: needers are
// told, pre-approved REFINED items resume, items needing it at DROPPED stay MET,
// reopening makes it OPEN again, and giving back on any impossible need is refused.
func TestDroppedItemNeedBecomesImpossible(t *testing.T) {
	o, bot := bots(t)
	needed := o.item("alpha", "Needed", "")
	waitsDone := o.item("alpha", "WaitsDone", "bot")
	wantsDrop := o.item("alpha", "WantsDrop", "")
	closedOne := o.item("alpha", "ClosedOne", "")
	preApproved := o.item("alpha", "PreApproved", "")

	o.must(200, "PATCH", "/work/"+waitsDone, o.admin, needing(item(needed, "DONE")))
	o.must(200, "PATCH", "/work/"+wantsDrop, o.admin, needing(item(needed, "DROPPED")))
	o.must(200, "PATCH", "/work/"+closedOne, o.admin, needing(item(needed, "DONE")))
	o.must(200, "PATCH", "/work/"+preApproved, o.admin, m{"acceptanceCriteria": []string{"Done."}, "needs": []any{item(needed, "DONE")}})
	o.set(o.idOf(o.read(closedOne)), "status", "DONE")
	preID := o.idOf(o.read(preApproved))
	o.set(preID, "status", "REFINED")
	o.set(preID, "pre_approved_by", "dev")

	o.must(200, "POST", "/work/"+needed+"/status", o.admin, m{"target": "DROPPED", "outcome": "WONT_DO"})

	o.need(waitsDone, "IMPOSSIBLE", "the ticket was dropped")
	want(t, o.read(waitsDone)["unmetNeeds"], any(float64(1)))
	said := o.said(o.idOf(o.read(waitsDone)))
	if len(said) != 1 || !strings.Contains(said[0], "@desk") || !strings.Contains(said[0], "ticket "+needed+" (it was dropped)") ||
		!strings.Contains(said[0], "no longer holds the ticket out of the queue") {
		t.Fatal(said)
	}
	o.need(wantsDrop, "MET", "")
	want(t, len(o.said(o.idOf(o.read(closedOne)))), 0)
	want(t, str(o.read(preApproved), "status"), "READY_FOR_DEV")

	// Restating the need on waitsDone works; needing the dropped item anew at DONE is refused; at DROPPED is allowed.
	o.must(200, "PATCH", "/work/"+waitsDone, o.admin, needing(item(needed, "DONE")))
	other := o.item("alpha", "Other", "")
	o.refused(400, "needs[0].item "+needed+" is a DROPPED ticket, which cannot reach DONE", "PATCH", "/work/"+other, o.admin,
		needing(item(needed, "DONE")))
	o.must(200, "PATCH", "/work/"+other, o.admin, needing(item(needed, "DROPPED")))
	o.need(other, "MET", "")

	// Giving back on the dropped-item impossible need is refused (409), both stored and restated in the same patch.
	refusal := waitsDone + strings.Replace(waitsForNothing, "alpha-1", waitsDone, 1)
	o.refused(409, refusal, "PATCH", "/work/"+waitsDone+overwrite, bot, toNobody)
	o.refused(409, refusal, "PATCH", "/work/"+waitsDone+overwrite, bot, m{"assignee": nil, "needs": []any{item(needed, "DONE")}})

	// Editing the already-DROPPED item via PUT does not repeat the in-vain comment.
	o.must(200, "PUT", "/work/"+needed, o.admin, ticketState("DROPPED", m{"title": "Still dropped", "outcome": "WONT_DO"}))
	want(t, len(o.said(o.idOf(o.read(waitsDone)))), 1)

	// Reopening the dropped item makes the need OPEN again, and giving back works again.
	o.must(200, "POST", "/work/"+needed+"/status", o.admin, target("REPORTED"))
	o.need(waitsDone, "OPEN", "")
	o.must(200, "PATCH", "/work/"+waitsDone+overwrite, bot, toNobody)
	want(t, o.isReturned(waitsDone), true)

	// Dropping via PUT /work/{id} also notifies needers and resumes pre-approved items.
	viaPut := o.item("alpha", "ViaPut", "")
	waiter2 := o.item("alpha", "Waiter2", "")
	o.must(200, "PATCH", "/work/"+waiter2, o.admin, m{"acceptanceCriteria": []string{"Done."}, "needs": []any{item(viaPut, "VERIFIED")}})
	w2ID := o.idOf(o.read(waiter2))
	o.set(w2ID, "status", "REFINED")
	o.set(w2ID, "pre_approved_by", "dev")
	o.must(200, "PUT", "/work/"+viaPut, o.admin, ticketState("DROPPED", m{"outcome": "WONT_DO"}))
	o.need(waiter2, "IMPOSSIBLE", "the ticket was dropped")
	if got := newest(o.said(w2ID)); !strings.Contains(got, "ticket "+viaPut+" (it was dropped)") {
		t.Fatal(got)
	}
	want(t, str(o.read(waiter2), "status"), "READY_FOR_DEV")
}

// Giving an item back on a withdrawn release request or a withdrawn/dropped
// branch is refused (409), whether stored or stated in the same write.
func TestGivingBackRefusedOnImpossibleOutsideNeeds(t *testing.T) {
	o, bot := bots(t)
	rel := &releases{}
	o.env.Deps.Releases = rel
	repoA := "repo-a"
	gh := o.env.Deps.Githost.(*testkit.Githost)
	gh.Repos[0].Name = &repoA

	rel.stands("a-rr-1", app.NeededRequest{State: "WITHDRAWN"})
	rel.branch("repo-a", "ticket/dead", app.BranchStanding{Step: "WITHDRAWN", Request: "a-rr-2"})
	rel.branch("repo-a", "ticket/dropped", app.BranchStanding{Step: "FAILED", Dropped: true})

	for name, need := range map[string]m{
		"withdrawn release request": {"releaseRequest": "a-rr-1"},
		"withdrawn branch":          {"repository": "repo-a", "branch": "ticket/dead"},
		"dropped branch":            {"repository": "repo-a", "branch": "ticket/dropped"},
	} {
		t.Run(name, func(t *testing.T) {
			q := o.item("alpha", name, "bot")
			// Stated in the same write: refused.
			o.refused(409, q+strings.Replace(waitsForNothing, "alpha-1", q, 1), "PATCH", "/work/"+q+overwrite, bot, m{"assignee": nil, "needs": []any{need}})
			// Stored first (becomes IMPOSSIBLE), then give back: refused.
			o.must(200, "PATCH", "/work/"+q, bot, needing(need))
			o.need(q, "IMPOSSIBLE", str(o.needsOf(q)[0], "reason"))
			o.refused(409, q+strings.Replace(waitsForNothing, "alpha-1", q, 1), "PATCH", "/work/"+q+overwrite, bot, toNobody)
		})
	}
}
