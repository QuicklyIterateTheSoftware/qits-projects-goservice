package work_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

const agentA, agentB = "0b5e2d1c-8f3a-4c1e-9a7b-1d2e3f4a5b6c", "1c6f3e2d-9a4b-4d2f-8b8c-2e3f4a5b6c7d"

func (f *fixture) workspaces() *testkit.Workspaces {
	return f.env.Deps.Workspaces.(*testkit.Workspaces)
}

// agent is an agent's bearer on project, with an agent claim.
func (f *fixture) agent(project, agentID string) string {
	return f.env.Idp.MintClaims(f.t, map[string]any{"project": project, "agent": agentID, "preferred_username": "bot"}, "qits:agent")
}

func comment(m map[string]any) map[string]any { c, _ := m["comment"].(map[string]any); return c }

// The project's own agents go by their names (qits-5075).
func TestAProjectAgentIsNamedOnItsComment(t *testing.T) {
	f := setup(t)
	f.workspaces()
	q := str(f.ticket("alpha", "Broken invoice"), "qualifiedId")
	bob := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "context_kind": "project-agent", "sub": "tok-project-agent-alpha-bob"}, "qits:agent")
	if c := comment(f.must(200, "POST", "/work/"+q+"/comments", bob, map[string]any{"body": "Mine."})); c["authorName"] != "bob" {
		t.Fatalf("comment: %v", c)
	}
}

func TestComments(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	tk := f.ticket("alpha", "Broken invoice")
	tq, tid := str(tk, "qualifiedId"), str(tk, "id")
	ep := f.epic("alpha", "Billing")
	feat := f.child(str(ep, "qualifiedId"), "Ranges", nil)
	ws.Works = map[string]string{agentA: tid}
	agent, stranger := f.agent(f.alpha, agentA), f.agent(f.alpha, agentB)

	if got := f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil); len(got["entries"].([]any)) != 0 {
		t.Fatalf("empty thread: %v", got)
	}

	// A person's comment: authored by the principal, the item's agent told.
	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "POST", api+"/work/"+tq+"/comments", f.admin, map[string]any{"body": "Ask @Desk and @dana.w, not a@b.c.", "x": 1})
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	var answer map[string]json.RawMessage
	_ = json.Unmarshal(raw, &answer)
	if k := strings.Join(keys(answer["comment"]), ","); k != "id,author,authorName,authorAgentOf,body,createdAt,updatedAt,editable" {
		t.Fatalf("shape: %s", k)
	}
	mine := comment(f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil)["entries"].([]any)[0].(map[string]any))
	if mine["author"] != "dev" || mine["authorName"] != "dev" || mine["editable"] != true || mine["authorAgentOf"] != nil {
		t.Fatalf("comment: %v", mine)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityCommented" {
		t.Fatalf("events: %s", names)
	}
	p := f.payload(0)
	if _, has := p["body"]; has || p["author"] != "dev" || p["authorName"] != "dev" || p["rootEntityId"] != tid ||
		p["projectId"] != "alpha" || p["qualifiedId"] != tq || strings.Join(strs(p["mentions"]), ",") != "desk,dana.w" {
		t.Fatalf("event: %v", p)
	}
	if turns := ws.WaitTurns(1); len(turns) != 1 || turns[0].WorkID != tid || turns[0].Text != "(dev just commented on "+tq+")" {
		t.Fatalf("turns: %v", turns)
	}

	// An agent's comment on its own item tells nobody and names its item.
	f.env.Bus.Reset()
	own := comment(f.must(200, "POST", "/work/"+tq+"/comments", agent, map[string]any{"body": "On it."}))
	if own["author"] != agentA || own["authorAgentOf"] != tq || own["editable"] != true {
		t.Fatalf("agent comment: %v", own)
	}
	if p := f.payload(0); p["authorAgentOf"] != tq || p["author"] != agentA {
		t.Fatalf("agent event: %v", p)
	}
	// On another root, the agent is named by its item; the root is the epic.
	f.must(200, "POST", "/work/"+str(feat, "qualifiedId")+"/comments", agent, map[string]any{"body": "Seen."})
	if turns := ws.WaitTurns(2); len(turns) != 2 || turns[1].WorkID != str(ep, "id") ||
		turns[1].Text != "("+tq+"'s agent just commented on "+str(feat, "qualifiedId")+")" {
		t.Fatalf("turns: %v", turns)
	}
	// An agent whose item is not known tells nobody.
	f.must(200, "POST", "/work/"+str(ep, "qualifiedId")+"/comments", stranger, map[string]any{"body": "Hm."})
	time.Sleep(50 * time.Millisecond)
	if turns := ws.Turns(); len(turns) != 2 {
		t.Fatalf("a stranger's turn: %v", turns)
	}
	// A platform service comments too, unbound.
	f.must(200, "POST", "/work/"+tq+"/comments", f.env.Idp.Mint(t, "qits:system"), map[string]any{"body": "Deployed."})

	// Refusals: the body's shape first, then the entity, the binding, the body.
	code, raw = f.env.Call(t, "POST", api+"/work/"+tq+"/comments", f.admin, map[string]any{"body": "  "})
	if code != 400 || !strings.Contains(string(raw), `"violations":[{"field":"add.request.body","message":"must not be blank"}]`) {
		t.Fatalf("blank: %d %s", code, raw)
	}
	if code, raw := f.env.Call(t, "POST", api+"/work/nope-1/comments", f.admin, map[string]any{}); code != 400 {
		t.Fatalf("no body member: %d %s", code, raw)
	}
	f.refused(400, "body must be a string", "POST", "/work/"+tq+"/comments", f.admin, map[string]any{"body": []int{1}})
	f.refused(400, "The request body is not a JSON object.", "POST", "/work/"+tq+"/comments", f.admin, "[1]")
	f.refused(404, "Entity not found: nope-1", "POST", "/work/nope-1/comments", f.admin, map[string]any{"body": "x"})
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/work/"+tq+"/comments", f.agent(f.beta, agentA), map[string]any{"body": "x"})
	f.refused(400, "body is required", "POST", "/work/"+tq+"/comments", f.admin, nil)
	f.refused(400, "body is required", "POST", "/work/"+tq+"/comments", f.admin, "null")
	if c := comment(f.must(200, "POST", "/work/"+tq+"/comments", f.admin, `{"body": 42}`)); c["body"] != "42" {
		t.Fatalf("a number: %v", c)
	}

	// The thread as each caller reads it.
	thread := f.must(200, "GET", "/work/"+tq+"/comments", agent, nil)["entries"].([]any)
	if len(thread) != 4 || comment(thread[0].(map[string]any))["editable"] != false || comment(thread[1].(map[string]any))["editable"] != true {
		t.Fatalf("thread: %v", thread)
	}
	f.must(404, "GET", "/work/nope-1/comments", f.admin, nil)
}

func strs(v any) []string {
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func TestCommentEditAndDelete(t *testing.T) {
	f := setup(t)
	tq := str(f.ticket("alpha", "Broken"), "qualifiedId")
	other := str(f.ticket("alpha", "Other"), "qualifiedId")
	agent := f.agent(f.alpha, agentA)
	mine := comment(f.must(200, "POST", "/work/"+tq+"/comments", agent, map[string]any{"body": "First."}))
	id := str(mine, "id")
	path := "/work/" + tq + "/comments/" + id

	f.refused(404, "Entity not found: nope-1", "PATCH", "/work/nope-1/comments/"+id, agent, map[string]any{"body": "x"})
	f.refused(404, "Comment not found: zzz", "PATCH", "/work/"+tq+"/comments/zzz", agent, map[string]any{"body": "x"})
	f.refused(404, "Comment not found on this entity: "+id, "PATCH", "/work/"+other+"/comments/"+id, agent, map[string]any{"body": "x"})
	f.refused(403, "An agent may write only the entities of its own project.", "PATCH", path, f.agent(f.beta, agentA), map[string]any{"body": "x"})
	f.refused(403, "Only the comment's author may edit it.", "PATCH", path, f.admin, map[string]any{"body": "x"})
	f.refused(400, "The request body is not valid JSON.", "PATCH", path, agent, "{")
	f.refused(400, "a merge patch must be a JSON object", "PATCH", path, agent, "[]")
	f.refused(400, "a merge patch must be a JSON object", "PATCH", path, agent, nil)
	f.refused(400, "a merge patch must name at least one property", "PATCH", path, agent, "{}")
	f.refused(400, "body cannot be cleared — delete the comment instead; id is server-owned and never written; unknown property: x",
		"PATCH", path, agent, `{"body": null, "id": "1", "x": 2}`)
	f.refused(400, "body must be a string", "PATCH", path, agent, `{"body": 1}`)
	f.refused(400, "body must not be blank", "PATCH", path, agent, `{"body": " "}`)

	f.env.Bus.Reset()
	time.Sleep(2 * time.Millisecond)
	edited := comment(f.must(200, "PATCH", path, agent, map[string]any{"body": "Second."}))
	if edited["body"] != "Second." || edited["updatedAt"] == mine["updatedAt"] || edited["createdAt"] != mine["createdAt"] || edited["editable"] != true {
		t.Fatalf("edited: %v", edited)
	}
	if n := len(f.env.Bus.Names()); n != 0 {
		t.Fatalf("an edit announced: %v", f.env.Bus.Names())
	}

	// Delete: never a plain agent; the desk only in its own project.
	if code, _ := f.env.Call(t, "DELETE", api+path, agent, nil); code != 403 {
		t.Fatalf("an agent deleted: %d", code)
	}
	f.refused(404, "Comment not found: zzz", "DELETE", "/work/"+tq+"/comments/zzz", f.admin, nil)
	f.refused(404, "Entity not found: nope-1", "DELETE", "/work/nope-1/comments/"+id, f.admin, nil)
	f.refused(403, "The delivery desk may write only the entities of its own project.", "DELETE", path,
		f.env.Idp.MintClaims(t, map[string]any{"project": f.beta}, "qits:desk"), nil)
	if got := f.must(200, "DELETE", path, f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk"), nil); got["success"] != true {
		t.Fatalf("delete: %v", got)
	}
	f.refused(404, "Comment not found: "+id, "DELETE", path, f.admin, nil)

	// Each write left its audit entry, newest first.
	entries := f.must(200, "GET", "/work/"+tq+"/audit", f.admin, nil)["entries"].([]any)
	var ops []string
	for _, e := range entries {
		m := e.(map[string]any)
		ops = append(ops, str(m, "entityType")+" "+str(m, "operation"))
	}
	if strings.Join(ops, ",") != "COMMENT DELETE,COMMENT UPDATE,COMMENT CREATE,TICKET CREATE" {
		t.Fatalf("audit: %v", ops)
	}
	if s := str(entries[1].(map[string]any), "snapshot"); !strings.Contains(s, `"body":"Second."`) || !strings.HasPrefix(s, `{"id":"`+id+`","causationId":null,"entityId":`) {
		t.Fatalf("snapshot: %s", s)
	}
}

func TestBlocked(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	tk := f.ticket("alpha", "Limits")
	tq, tid := str(tk, "qualifiedId"), str(tk, "id")
	block := func(bearer string, body any) map[string]any {
		t.Helper()
		got := f.must(200, "POST", "/work/"+tq+"/blocked", bearer, body)
		b, _ := got["block"].(map[string]any)
		return b
	}

	f.refused(400, "A blocked ticket needs a stated blocker: say what is in the way, so somebody can clear it.", "POST", "/work/"+tq+"/blocked", f.admin, map[string]any{"blocked": true, "reason": " "})
	f.refused(404, "Entity not found: nope-1", "POST", "/work/nope-1/blocked", f.admin, map[string]any{"blocked": true})
	f.refused(403, "An agent may write only the entities of its own project.", "POST", "/work/"+tq+"/blocked", f.agent(f.beta, agentA), map[string]any{"blocked": true, "reason": "x"})
	f.refused(400, "The request body is not valid JSON: invalid character 'n' looking for beginning of object key string", "POST", "/work/"+tq+"/blocked", f.admin, "{nope}")

	f.env.Bus.Reset()
	code, raw := f.env.Call(t, "POST", api+"/work/"+tq+"/blocked", f.admin, map[string]any{"blocked": true, "reason": " Waiting for the database team. "})
	if code != 200 || string(raw) != `{"block":{"qualifiedId":"`+tq+`","archetype":"TICKET","status":"REPORTED","blocked":true,"blockSource":"EXPLICIT","blockReason":"Waiting for the database team.","blockedBy":"dev"}}`+"\n" {
		t.Fatalf("block: %d %s", code, raw)
	}
	if names := strings.Join(f.env.Bus.Names(), ","); names != "EntityBlockChanged" {
		t.Fatalf("events: %s", names)
	}
	if p := f.payload(0); p["blocked"] != true || p["reason"] != "Waiting for the database team." || p["qualifiedId"] != tq || p["changedBy"] != "dev" {
		t.Fatalf("event: %v", p)
	}
	sig := ws.Signals()
	if len(sig) != 1 || !sig[0].Blocked || *sig[0].BlockSource != "EXPLICIT" || *sig[0].BlockedBy != "dev" || sig[0].WorkID != tid {
		t.Fatalf("signals: %+v", sig)
	}
	// A re-block is told to nobody; the thread still gets its remark.
	f.env.Bus.Reset()
	block(f.admin, map[string]any{"blocked": true, "reason": "Still waiting."})
	if len(f.env.Bus.Names()) != 0 || len(ws.Signals()) != 1 {
		t.Fatalf("a re-block was told: %v %d", f.env.Bus.Names(), len(ws.Signals()))
	}
	// An unblock: no reason is fine; the agent's wait goes too.
	f.set(tid, "agent_waiting_since", time.Now().Add(-time.Hour))
	f.env.Bus.Reset()
	if b := block(f.admin, nil); b["blocked"] != false || b["blockSource"] != nil || b["status"] != "REPORTED" {
		t.Fatalf("unblock: %v", b)
	}
	if p := f.payload(0); p["blocked"] != false || p["reason"] != nil {
		t.Fatalf("unblock event: %v", p)
	}
	if sig := ws.Signals(); len(sig) != 2 || sig[1].Blocked || sig[1].BlockSource != nil {
		t.Fatalf("unblock signal: %+v", sig)
	}
	// A derived block alone: the flag did not move, so no event, but the agent hears.
	f.set(tid, "agent_waiting_since", time.Now().Add(-time.Hour))
	f.env.Bus.Reset()
	block(f.admin, map[string]any{"blocked": false, "reason": "Answered."})
	if len(f.env.Bus.Names()) != 0 || len(ws.Signals()) != 3 {
		t.Fatalf("derived unblock: %v %d", f.env.Bus.Names(), len(ws.Signals()))
	}
	got := f.must(200, "GET", "/work/"+tq, f.admin, nil)
	if got["blocked"] != false {
		t.Fatalf("still waiting: %v", got)
	}
	var bodies []string
	for _, e := range f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil)["entries"].([]any) {
		c := comment(e.(map[string]any))
		bodies = append(bodies, str(c, "body")+"|"+str(c, "author"))
	}
	if strings.Join(bodies, ",") != "Blocked: Waiting for the database team.|dev,Blocked: Still waiting.|dev,Unblocked.|dev,Unblocked: Answered.|dev" {
		t.Fatalf("thread: %v", bodies)
	}

	// What takes no block.
	issue := f.must(201, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	f.refused(409, "Issue "+f.name(str(issue, "id"))+" runs no phase, so there is nothing to block.", "POST", "/work/"+str(issue, "qualifiedId")+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "x"})
	ep := f.epic("alpha", "Plan")
	feat := f.child(str(ep, "qualifiedId"), "Piece", nil)
	f.refused(409, "Feature "+f.name(str(feat, "id"))+" runs no phase of its own, so there is nothing to block — its phase is its epic's; block the epic instead.",
		"POST", "/work/"+str(feat, "qualifiedId")+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "x"})
	f.set(tid, "status", "VERIFIED")
	f.refused(409, "Ticket "+f.name(tid)+" is VERIFIED, so no phase is running and there is nothing to block — a block says the work that runs now cannot finish, and no work runs while this status holds.",
		"POST", "/work/"+tq+"/blocked", f.admin, map[string]any{"blocked": true, "reason": "x"})
	block(f.admin, map[string]any{"blocked": false})
	// A feature's unblock is never refused, and no agent hears of a feature.
	before := len(ws.Signals())
	f.must(200, "POST", "/work/"+str(feat, "qualifiedId")+"/blocked", f.agent(f.alpha, agentA), map[string]any{"blocked": false})
	if len(ws.Signals()) != before {
		t.Fatal("a feature's agent was told")
	}
	// A platform service blocks an epic.
	f.must(200, "POST", "/work/"+str(ep, "qualifiedId")+"/blocked", f.env.Idp.Mint(t, "qits:system"), map[string]any{"blocked": true, "reason": "Provisioning fails."})
}

func TestAudit(t *testing.T) {
	f := setup(t)
	tk := f.ticket("alpha", "Audited")
	tq := str(tk, "qualifiedId")
	code, raw := f.env.Call(t, "GET", api+"/work/"+tq+"/audit", f.admin, nil)
	var got struct{ Entries []json.RawMessage }
	_ = json.Unmarshal(raw, &got)
	if code != 200 || len(got.Entries) != 1 || strings.Join(keys(got.Entries[0]), ",") != "id,entityType,operation,changedBy,changedAt,snapshot" {
		t.Fatalf("%d %s", code, raw)
	}
	ep := f.epic("alpha", "Plan")
	feat := f.child(str(ep, "qualifiedId"), "Piece", nil)
	f.must(200, "POST", "/work/"+str(feat, "qualifiedId")+"/comments", f.admin, map[string]any{"body": "Note."})
	// The epic answers its subtree; the feature only itself, not its thread.
	if n := len(f.must(200, "GET", "/work/"+str(ep, "qualifiedId")+"/audit", f.admin, nil)["entries"].([]any)); n != 3 {
		t.Fatalf("epic: %d", n)
	}
	fe := f.must(200, "GET", "/work/"+str(feat, "id")+"/audit", f.admin, nil)["entries"].([]any)
	if len(fe) != 1 || str(fe[0].(map[string]any), "entityType") != "FEATURE" || !strings.HasPrefix(str(fe[0].(map[string]any), "snapshot"), `{"id":"`+str(feat, "id")+`"`) {
		t.Fatalf("feature: %v", fe)
	}
	// History outlives a delete; a qualified id naming nothing is a 404.
	f.must(200, "DELETE", "/work/"+str(ep, "qualifiedId"), f.admin, nil)
	if n := len(f.must(200, "GET", "/work/"+str(ep, "id")+"/audit", f.admin, nil)["entries"].([]any)); n != 6 {
		t.Fatalf("after the delete: %d", n)
	}
	f.refused(404, "Entity not found: "+str(ep, "qualifiedId"), "GET", "/work/"+str(ep, "qualifiedId")+"/audit", f.admin, nil)
	f.refused(404, "Entity not found:  ", "GET", "/work/%20/audit", f.admin, nil)
	if n := len(f.must(200, "GET", "/work/no_such_key/audit", f.admin, nil)["entries"].([]any)); n != 0 {
		t.Fatalf("unknown key: %d", n)
	}
	if code, _ := f.env.Call(t, "GET", api+"/work/"+tq+"/audit", f.env.Idp.Mint(t, "qits:desk"), nil); code != 403 {
		t.Fatalf("the desk read the audit: %d", code)
	}
}

func TestWorkspaces(t *testing.T) {
	f := setup(t)
	f.namedRepos()
	ws := f.workspaces()
	ep := f.epic("alpha", "Plan")
	feat := f.child(str(ep, "qualifiedId"), "Piece", nil)
	tk := f.ticket("alpha", "Fix")
	f.ticket("alpha", "Idle")
	eid, tid := str(ep, "id"), str(tk, "id")
	row, label, branch, active, obsolete := int64(4), str(tk, "qualifiedId"), "ticket/x", "ACTIVE", "OBSOLETE"
	ws.Agents = []workspaces.Agent{
		{AgentID: "a1", Repository: testkit.Repo(f.repoA), Item: tid, WorkspaceRowID: &row, EntityID: &label, WrapperBranch: &branch, State: &active},
		{AgentID: "a2", Repository: testkit.Repo(f.repoA), Item: tid, State: &obsolete},
		{AgentID: "a3", Repository: testkit.Repo(f.repoA), Item: eid, State: &active},
		{AgentID: "a4", Repository: testkit.Repo(f.repoA)}, // names no work item: never a link
	}
	code, raw := f.env.Call(t, "GET", api+"/work/"+str(tk, "qualifiedId")+"/workspaces", f.admin, nil)
	want := `{"workspaces":[{"agentId":"a1","workspaceRowId":4,"repositoryId":"repo-a","repositoryName":"alpha-service","workspaceId":"` + label + `","branch":"ticket/x","status":"ACTIVE"},` +
		`{"agentId":"a2","workspaceRowId":null,"repositoryId":"repo-a","repositoryName":"alpha-service","workspaceId":null,"branch":null,"status":"OBSOLETE"}]}` + "\n"
	if code != 200 || string(raw) != want {
		t.Fatalf("%d %s", code, raw)
	}
	if got := f.must(200, "GET", "/work/"+str(feat, "qualifiedId")+"/workspaces", f.admin, nil); len(got["workspaces"].([]any)) != 0 {
		t.Fatalf("feature: %v", got)
	}
	f.refused(404, "Entity not found: nope-1", "GET", "/work/nope-1/workspaces", f.admin, nil)

	ws.Asked = nil
	got := f.must(200, "GET", "/projects/alpha/work/workspaces", f.admin, nil)["workspaces"].([]any)
	if len(got) != 2 || str(got[0].(map[string]any), "qualifiedId") != str(ep, "qualifiedId") || str(got[1].(map[string]any), "qualifiedId") != label ||
		len(got[1].(map[string]any)["workspaces"].([]any)) != 2 {
		t.Fatalf("project: %v", got)
	}
	if len(ws.Asked) != 1 || len(ws.Asked[0]) != 3 {
		t.Fatalf("asked: %v", ws.Asked)
	}
	f.refused(404, "Project not found: nope", "GET", "/projects/nope/work/workspaces", f.admin, nil)
	ws.Asked = nil
	if got := f.must(200, "GET", "/projects/beta/work/workspaces", f.admin, nil); len(got["workspaces"].([]any)) != 0 || len(ws.Asked) != 0 {
		t.Fatalf("beta: %v %v", got, ws.Asked)
	}
}

// Each new API that reads a body reads at most the cap.
func TestThreadBodyCaps(t *testing.T) {
	f := setup(t)
	tq := str(f.ticket("alpha", "Capped"), "qualifiedId")
	c := comment(f.must(200, "POST", "/work/"+tq+"/comments", f.admin, map[string]any{"body": "x"}))
	for _, call := range []struct{ method, path, body string }{
		{"POST", "/work/" + tq + "/comments", `{"body":"y"}`},
		{"PATCH", "/work/" + tq + "/comments/" + str(c, "id"), `{"body":"y"}`},
		{"POST", "/work/" + tq + "/blocked", `{}`},
	} {
		code, _ := f.env.Call(t, call.method, api+call.path, f.admin, testkit.PaddedJSON(call.body, app.MaxBody))
		if code == http.StatusRequestEntityTooLarge || code >= 500 {
			t.Fatalf("%s %s at the cap: %d", call.method, call.path, code)
		}
		if code, _ := f.env.Call(t, call.method, api+call.path, f.admin, testkit.PaddedJSON(call.body, app.MaxBody+1)); code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s %s over the cap: %d", call.method, call.path, code)
		}
	}
}

// An issue's reason is a comment like any: its author's work item is
// named, and the issue's agent hears of it.
func TestIssueReasonIsAComment(t *testing.T) {
	f := setup(t)
	ws := f.workspaces()
	tk := f.ticket("alpha", "Holder")
	ws.Works = map[string]string{agentA: str(tk, "id")}
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "agent": agentA}, "qits:desk")
	issue := f.must(201, "POST", "/work", f.env.Idp.Mint(t, "qits:system"), map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"})
	iq := str(issue, "qualifiedId")
	f.must(200, "POST", "/work/"+iq+"/status", desk, map[string]any{"target": "RESOLVED", "reason": "Fixed in the holder."})
	c := comment(f.must(200, "GET", "/work/"+iq+"/comments", f.admin, nil)["entries"].([]any)[0].(map[string]any))
	if c["author"] != agentA || c["authorAgentOf"] != str(tk, "qualifiedId") {
		t.Fatalf("reason: %v", c)
	}
	if turns := ws.WaitTurns(1); len(turns) != 1 || turns[0].WorkID != str(issue, "id") || turns[0].Text != "("+str(tk, "qualifiedId")+"'s agent just commented on "+iq+")" {
		t.Fatalf("turns: %v", turns)
	}
}
