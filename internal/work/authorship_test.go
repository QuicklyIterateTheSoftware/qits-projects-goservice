package work_test

import "testing"

// Who may edit a comment, and who a block's remark is by, as Java decides
// it. Java's isAuthor (WorkEntityDoors.java:1025-1028) matches the
// comment's author against the caller's comment author (its agent claim
// when that is a UUID, else its principal; EntitiesPrincipal.java:128) OR
// against its principal name. The second arm is a Java gap: any caller of
// a principal edits what that principal wrote without an agent claim, agent
// tokens included. It is mirrored here.
func TestCommentAuthorshipParity(t *testing.T) {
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
	t.Run("a principal's comment is open to its agents (Java gap, :1028)", func(t *testing.T) {
		id := post(botNoAgent, "By bot, no agent claim.")
		patch(200, a, id)
		patch(200, b, id)
	})
	t.Run("an agent versus its person", func(t *testing.T) {
		// The person's comment: author "dev". An agent token of principal
		// "dev" matches by its principal (:1028).
		id := post(person, "By dev.")
		patch(200, devAgent, id)
		// The agent's comment: author its agent id; the person has no agent
		// claim, so its comment author is "dev" (EntitiesPrincipal.java:128).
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

// TestBlockRemarkAuthorParity: Java EntityBlocks.java:175 writes the remark
// with thread.addComment(entity.id, remark, changedBy): the principal, never
// the agent claim, and no author work item.
func TestBlockRemarkAuthorParity(t *testing.T) {
	f := setup(t)
	tq := str(f.ticket("alpha", "Broken"), "qualifiedId")
	f.must(200, "POST", "/work/"+tq+"/blocked", f.agent(f.alpha, agentA), map[string]any{"blocked": true, "reason": "Waiting."})
	list := f.must(200, "GET", "/work/"+tq+"/comments", f.admin, nil)["entries"].([]any)
	remark := list[len(list)-1].(map[string]any)["comment"].(map[string]any)
	if remark["body"] != "Blocked: Waiting." || remark["author"] != "bot" || remark["authorAgentOf"] != nil {
		t.Fatalf("remark: %v", remark)
	}
	// So both agents of the principal may edit it, as in Java (:1028).
	f.must(200, "PATCH", "/work/"+tq+"/comments/"+str(remark, "id"), f.agent(f.alpha, agentB), map[string]any{"body": "Blocked: still."})
}
