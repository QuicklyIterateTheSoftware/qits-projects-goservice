package work_test

import "testing"

// Who may edit a comment. A caller is exactly one comment author: its agent
// id when its agent claim is a UUID, else its principal name. It owns only the
// comments whose author is that name (qits-3423).
func TestCommentAuthorship(t *testing.T) {
	f := setup(t)
	tq := str(f.ticket("alpha", "Broken"), "qualifiedId")
	post := func(bearer, body string) string {
		return str(comment(f.must(200, "POST", "/work/"+tq+"/comments", bearer, map[string]any{"body": body})), "id")
	}
	patch := func(want int, bearer, id string) {
		t.Helper()
		if want == 403 {
			f.refused(403, "Only the comment's author may edit it.", "PATCH", "/work/"+tq+"/comments/"+id, bearer, map[string]any{"body": "Edited."})
			return
		}
		f.must(want, "PATCH", "/work/"+tq+"/comments/"+id, bearer, map[string]any{"body": "Edited."})
	}
	a, b := f.agent(f.alpha, agentA), f.agent(f.alpha, agentB) // two agents on one principal, "bot"
	botNoAgent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "preferred_username": "bot"}, "qits:agent")
	person := f.admin // "dev", no agent claim
	otherPerson := f.env.Idp.MintClaims(t, map[string]any{"credential_type": "cli", "preferred_username": "eve"}, "qits:admin")
	devAgent := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "agent": agentA, "preferred_username": "dev"}, "qits:agent")

	t.Run("two agents on one principal", func(t *testing.T) {
		// :1027: the author is agent A's id, which B's comment author is not,
		// and B's principal "bot" is not that id either.
		id := post(a, "By agent A.")
		patch(403, b, id)
		patch(200, a, id)
		// The principal without an agent claim does not own the agent's comment.
		patch(403, botNoAgent, id)
	})
	t.Run("a principal's comment is closed to its agents", func(t *testing.T) {
		id := post(botNoAgent, "By bot, no agent claim.")
		patch(403, a, id)
		patch(403, b, id)
		for _, bearer := range []string{a, b} {
			list := f.must(200, "GET", "/work/"+tq+"/comments", bearer, nil)["entries"].([]any)
			for _, e := range list {
				if cm := comment(e.(map[string]any)); str(cm, "id") == id && cm["editable"] != false {
					t.Fatalf("an agent may edit its principal's comment: %v", cm)
				}
			}
		}
		patch(200, botNoAgent, id)
	})
	t.Run("an agent versus its person", func(t *testing.T) {
		// The person's comment: author "dev". An agent token of principal
		// "dev" is its agent id, not "dev".
		id := post(person, "By dev.")
		patch(403, devAgent, id)
		patch(200, person, id)
		// The agent's comment: author its agent id; the person has no agent
		// claim, so its comment author is "dev".
		id = post(devAgent, "By dev's agent.")
		patch(403, person, id)
		patch(200, devAgent, id)
	})
	t.Run("a person without an agent claim", func(t *testing.T) {
		id := post(person, "Mine.")
		patch(200, person, id)
		patch(403, otherPerson, id)
		list := f.must(200, "GET", "/work/"+tq+"/comments", otherPerson, nil)["entries"].([]any)
		last := list[len(list)-1].(map[string]any)["comment"].(map[string]any)
		if last["editable"] != false {
			t.Fatalf("another person's comment is editable: %v", last)
		}
	})
}

// TestBlockRemarkAuthor: a block's remark is by the caller's comment author,
// its agent id, with the agent's work item, like any comment. The audit and
// the entity's blockedBy stay the principal.
func TestBlockRemarkAuthor(t *testing.T) {
	f := setup(t)
	tk := f.ticket("alpha", "Broken")
	tq := str(tk, "qualifiedId")
	f.workspaces().Works = map[string]string{agentA: str(tk, "id")}
	blk := f.must(200, "POST", "/work/"+tq+"/blocked", f.agent(f.alpha, agentA), map[string]any{"blocked": true, "reason": "Waiting."})
	if b, _ := blk["block"].(map[string]any); b["blockedBy"] != "bot" {
		t.Fatalf("blockedBy: %v", blk)
	}
	list := f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil)["entries"].([]any)
	remark := comment(list[len(list)-1].(map[string]any))
	if remark["body"] != "Blocked: Waiting." || remark["author"] != agentA || remark["authorAgentOf"] != tq {
		t.Fatalf("remark: %v", remark)
	}
	path := "/work/" + tq + "/comments/" + str(remark, "id")
	f.refused(403, "Only the comment's author may edit it.", "PATCH", path, f.agent(f.alpha, agentB), map[string]any{"body": "Blocked: still."})
	f.must(200, "PATCH", path, f.agent(f.alpha, agentA), map[string]any{"body": "Blocked: still."})
	// The same agent id under another principal name is the same author.
	bot2 := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha, "agent": agentA, "preferred_username": "bot2"}, "qits:agent")
	f.must(200, "PATCH", path, bot2, map[string]any{"body": "Blocked: again."})
}
