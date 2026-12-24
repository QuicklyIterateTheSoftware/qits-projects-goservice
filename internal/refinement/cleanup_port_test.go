package refinement_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
)

// statusBody is a move to target; a move into DROPPED states WONT_DO (Java
// WorkRequests.statusBody).
func statusBody(target string) map[string]any {
	if target == "DROPPED" {
		return map[string]any{"target": target, "outcome": "WONT_DO"}
	}
	return map[string]any{"target": target}
}

// An epic that resolves loses its room; the freeze is no resolution, and a
// refused move tears nothing down (Java EpicResolutionCleanupTest).
func TestEpicResolutionDiscardsTheRoom(t *testing.T) {
	f := setup(t)
	room := func(id string) string { return roomID(f.open(id)) }
	epic := func(title string) string {
		return f.must(201, "POST", "/work", f.admin, map[string]any{"archetype": "EPIC", "project": "p-alpha", "title": title,
			"acceptanceCriteria": []string{"it works"}})["qualifiedId"].(string)
	}
	move := func(qid, target string, want int) map[string]any {
		return f.must(want, "POST", "/work/"+qid+"/status", f.admin, statusBody(target))
	}

	// abandoning
	{
		qid := epic("Abandoned")
		id := room(qid)
		if got := move(qid, "DROPPED", 200); got["status"] != "DROPPED" {
			t.Fatal(got)
		}
		f.refused(404, "No refinement "+id, "GET", "/refinements/"+id, f.admin, nil)
	}

	// implemented, through the freeze
	{
		qid := epic("Implemented")
		id := room(qid)
		move(qid, "REFINED", 200)
		move(qid, "READY_FOR_DEV", 200)
		f.must(200, "GET", "/refinements/"+id, f.admin, nil)
		if got := move(qid, "IMPLEMENTED", 200); got["status"] != "IMPLEMENTED" {
			t.Fatal(got)
		}
		f.refused(404, "No refinement "+id, "GET", "/refinements/"+id, f.admin, nil)
	}

	// superseded
	{
		qid := epic("Superseded")
		id := room(qid)
		move(qid, "REFINED", 200)
		got := move(qid, "SUPERSEDED", 200)
		successor, _ := got["supersededBy"].(string)
		if got["status"] != "DROPPED" || successor == "" {
			t.Fatal(got)
		}
		f.refused(404, "No refinement "+id, "GET", "/refinements/"+id, f.admin, nil)
		for _, r := range f.must(200, "GET", "/projects/p-alpha/refinements", f.admin, nil)["refinements"].([]any) {
			if r.(map[string]any)["entityId"] == successor {
				t.Fatal("the successor has no room of its own", r)
			}
		}
	}

	// a refused move
	{
		qid := epic("Refused")
		id := room(qid)
		move(qid, "IMPLEMENTED", 409)
		move(qid, "NOT_A_STATUS", 409)
		f.must(200, "GET", "/refinements/"+id, f.admin, nil)
	}

	// no room
	{
		qid := epic("Bare")
		if got := move(qid, "DROPPED", 200); got["status"] != "DROPPED" {
			t.Fatal(got)
		}
	}
}

// A delete that is refused leaves the room and the item; the project's desk
// deleting its ticket discards the room (Java
// EntityDeleteRefinementCleanupTest).
func TestDeleteDiscardsOnlyWhenItDeletes(t *testing.T) {
	f := setup(t)
	epic := f.item("alpha", "EPIC", "e", "REPORTED")
	id := roomID(f.open(epic))
	otherDesk := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:desk")
	if code, _ := f.call("DELETE", "/work/"+epic, otherDesk, nil); code != 403 {
		t.Fatal("another project's desk may not delete", code)
	}
	f.must(200, "GET", "/refinements/"+id, f.admin, nil)
	f.must(200, "GET", "/work/"+epic, f.admin, nil)
	if gone := f.tokens.gone(); len(gone) != 0 {
		t.Fatal("a refused delete revokes nothing", gone)
	}

	ticket := f.item("alpha", "TICKET", "t", "REPORTED")
	tid := roomID(f.open(ticket))
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha"}, "qits:desk")
	f.must(200, "DELETE", "/work/"+ticket, desk, nil)
	f.refused(404, "No refinement "+tid, "GET", "/refinements/"+tid, f.admin, nil)
	if gone := f.tokens.gone(); len(gone) != 1 || gone[0] != "tok-2" {
		t.Fatal("the deleted ticket's room token is revoked", gone)
	}
}

// Resolving the item revokes its room's token (Java
// RefinementTokenTest.resolvingTheEntityRevokesItsRoomsToken); a room opened
// for an item is bound to it (openingARoomMintsItsTokenBoundToItsEntity).
func TestResolvingRevokesTheRoomsToken(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	if len(f.tokens.claims) != 1 || f.tokens.claims[0]["entity"] != "t" || f.tokens.claims[0]["project"] != "p-alpha" ||
		f.tokens.minted[0] != "1" {
		t.Fatal(f.tokens.claims, f.tokens.minted)
	}
	f.must(200, "POST", "/work/"+qid+"/status", f.admin, statusBody("DROPPED"))
	if gone := f.tokens.gone(); len(gone) != 1 || gone[0] != "tok-1" {
		t.Fatal(gone)
	}
}

// An image replaced without a label is refused and the stored one kept
// (Java RefinementPromptAttachmentLabelTest).
func TestAReplaceWithoutALabelKeepsTheImage(t *testing.T) {
	f := setup(t)
	f.open(f.item("alpha", "EPIC", "e", "REPORTED"))
	base := "/refinements/1/prompt-attachments"
	id := f.must(201, "POST", base, f.admin, map[string]any{"label": "Flow", "source": "SKETCH", "dataBase64": b64(png)})["id"].(string)
	f.refused(400, "The attachment carries no label.", "PUT", base+"/"+id, f.admin,
		map[string]any{"source": "PASTE", "dataBase64": b64(jpeg)})
	list := f.must(200, "GET", base, f.admin, nil)["attachments"].([]any)
	if a := list[0].(map[string]any); len(list) != 1 || a["label"] != "Flow" || a["mimeType"] != "image/png" || a["source"] != "SKETCH" {
		t.Fatal(list)
	}
}

// Attach gives the deps a hint hub when they have none, and answers the
// figures and the refinements through the rooms.
func TestAttach(t *testing.T) {
	d := &app.Deps{}
	refinement.Attach(d)
	if d.RoomHints == nil || d.RoomHints.OnEmit == nil || d.Figures == nil || d.Refinements == nil {
		t.Fatal(d)
	}
}

// refuse installs a trigger that makes the store refuse op on table.
func (f *fixture) refuse(table, op string) {
	f.t.Helper()
	if _, err := f.env.Deps.DB.Exec(bg, `create or replace function refuse() returns trigger language plpgsql as
		$$ begin raise exception 'refused'; end $$`); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.env.Deps.DB.Exec(bg, "create trigger refuse_"+table+"_"+op+" before "+op+" on "+table+
		" for each row execute function refuse()"); err != nil {
		f.t.Fatal(err)
	}
}

// A store that refuses a room's write answers 500, tells nothing of why, and
// leaves the room, its token and its parts as they were.
func TestAStoreThatRefusesTheWrite(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "TICKET", "t", "REPORTED")
	f.open(qid)
	design := f.must(201, "POST", "/refinements/1/designs", f.admin, map[string]any{"title": "Page", "html": "<p>"})["id"].(string)
	image := f.must(201, "POST", "/refinements/1/prompt-attachments", f.admin,
		map[string]any{"label": "Flow", "source": "SKETCH", "dataBase64": b64(png)})["id"].(string)
	f.must(200, "PUT", "/refinements/1/prompt-draft", f.admin, map[string]any{"content": "{}"})
	broken := func(method, path string, body any) {
		t.Helper()
		f.refused(500, "Internal Server Error", method, path, f.admin, body)
	}

	f.refuse("refinement", "update")
	broken("POST", "/refinements/1/ensure", nil)
	broken("POST", "/refinements/1/stop", nil)
	f.refuse("refinement", "delete")
	broken("POST", "/refinements/1/discard", nil)
	f.env.Deps.RoomsOf().DiscardOf(bg, "t") // logs, never fails
	if gone := f.tokens.gone(); len(gone) != 0 {
		t.Fatal("a room that is not deleted keeps its token", gone)
	}
	f.must(200, "GET", "/refinements/1", f.admin, nil)
	f.refuse("refinement", "insert")
	broken("POST", "/work/"+f.item("alpha", "TICKET", "u", "REPORTED")+"/refinement", nil)

	f.refuse("refinement_design", "insert")
	broken("POST", "/refinements/1/designs", map[string]any{"title": "t", "html": "<p>"})
	f.refuse("refinement_design", "update")
	broken("PUT", "/refinements/1/designs/"+design, map[string]any{"title": "t", "html": "<b>", "version": 0})
	f.refuse("refinement_design", "delete")
	broken("DELETE", "/refinements/1/designs/"+design, nil)

	f.refuse("refinement_prompt_draft", "update")
	broken("PUT", "/refinements/1/prompt-draft", map[string]any{"content": `{"a":1}`})
	f.refuse("refinement_prompt_draft", "delete")
	broken("DELETE", "/refinements/1/prompt-draft", nil)

	f.refuse("refinement_prompt_attachment", "insert")
	broken("POST", "/refinements/1/prompt-attachments", map[string]any{"label": "x", "source": "PASTE", "dataBase64": b64(png)})
	f.refuse("refinement_prompt_attachment", "update")
	broken("PUT", "/refinements/1/prompt-attachments/"+image, map[string]any{"label": "x", "source": "PASTE", "dataBase64": b64(jpeg)})
	f.refuse("refinement_prompt_attachment", "delete")
	broken("DELETE", "/refinements/1/prompt-attachments/"+image, nil)

	if d := f.must(200, "GET", "/refinements/1/designs/"+design, f.admin, nil); d["html"] != "<p>" || d["version"] != 0.0 {
		t.Fatal("the design is as it was", d)
	}
	if got := f.must(200, "GET", "/refinements/1/prompt-draft", f.admin, nil)["draft"].(map[string]any); got["content"] != "{}" {
		t.Fatal("the draft is as it was", got)
	}
	if list := f.must(200, "GET", "/refinements/1/prompt-attachments", f.admin, nil)["attachments"].([]any); len(list) != 1 ||
		list[0].(map[string]any)["label"] != "Flow" {
		t.Fatal("the image is as it was", list)
	}
}

// A store that cannot read a room's parts answers 500.
func TestAStoreThatCannotReadTheParts(t *testing.T) {
	f := setup(t)
	f.open(f.item("alpha", "TICKET", "t", "REPORTED"))
	for _, table := range []string{"refinement_design", "refinement_prompt_draft", "refinement_prompt_attachment"} {
		if _, err := f.env.Deps.DB.Exec(bg, "alter table "+table+" rename to "+table+"_away"); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/refinements/1/designs", "/refinements/1/designs/d", "/refinements/1/prompt-draft",
		"/refinements/1/prompt-attachments", "/refinements/1/prompt-attachments/a/content"} {
		f.refused(500, "Internal Server Error", "GET", path, f.admin, nil)
	}
	f.must(200, "GET", "/refinements/1", f.admin, nil)
}
