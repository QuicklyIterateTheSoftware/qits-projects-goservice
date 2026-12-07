package store_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func room(entity, project string, created int) store.InsertRefinementParams {
	return store.InsertRefinementParams{EntityID: entity, ProjectID: project, RepositoryID: "wrapper", Label: "refining-" + entity,
		CreatedAt: at(created)}
}

func TestRefinementRooms(t *testing.T) {
	q := store.New(testkit.Database(t))
	a, err := q.InsertRefinement(bg, room("e1", "p", 2))
	if err != nil || a.ID == 0 || a.LastDemandAt == nil || !a.LastDemandAt.Equal(at(2)) || a.TokenID != nil {
		t.Fatal("a new room is asked for at its creation", a, err)
	}
	if _, err := q.InsertRefinement(bg, room("e1", "p", 3)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("one room per entity: a second insert inserts nothing", err)
	}
	b, _ := q.InsertRefinement(bg, room("e2", "p", 1))
	other, _ := q.InsertRefinement(bg, room("e3", "q", 0))

	if got, err := q.GetRefinement(bg, a.ID); err != nil || got.EntityID != "e1" {
		t.Fatal(got, err)
	}
	if got, err := q.GetRefinementByEntity(bg, "e2"); err != nil || got.ID != b.ID {
		t.Fatal(got, err)
	}
	if _, err := q.GetRefinementByEntity(bg, "none"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if l, _ := q.ListProjectRefinements(bg, "p"); len(l) != 2 || l[0].ID != b.ID || l[1].ID != a.ID {
		t.Fatal("a project's rooms, oldest first", l)
	}
	// The desk daemon's report of a room's session.
	if err := q.SetRefinementSession(bg, store.SetRefinementSessionParams{ID: a.ID, SessionState: ptr("FAILED"),
		SessionDetail: ptr("no clone"), SessionCommandID: ptr("c"), SessionID: ptr("s")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRefinement(bg, a.ID); *got.SessionState != "FAILED" || *got.SessionDetail != "no clone" ||
		*got.SessionCommandID != "c" || *got.SessionID != "s" {
		t.Fatal(got)
	}
	if got, _ := q.GetRefinement(bg, b.ID); got.SessionState != nil {
		t.Fatal("only the room named", got.SessionState)
	}
	if l, _ := q.ListRefinements(bg); len(l) != 3 || l[0].ID != a.ID || l[2].ID != other.ID {
		t.Fatal("every room, by id", l)
	}

	if err := q.SetRefinementDemand(bg, store.SetRefinementDemandParams{ID: a.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRefinement(bg, a.ID); got.LastDemandAt != nil {
		t.Fatal("the stop clears the demand", got.LastDemandAt)
	}
	if err := q.SetRefinementDemand(bg, store.SetRefinementDemandParams{ID: a.ID, LastDemandAt: ptr(at(9))}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRefinement(bg, a.ID); !got.LastDemandAt.Equal(at(9)) {
		t.Fatal(got.LastDemandAt)
	}

	if l, _ := q.ListRefinementTokenIDs(bg); len(l) != 0 {
		t.Fatal(l)
	}
	token := store.StoreRefinementTokenParams{ID: a.ID, TokenID: ptr("t1"), TokenValue: ptr("v1"), TokenSubject: ptr("s1")}
	if n, err := q.StoreRefinementToken(bg, token); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	token.TokenID = ptr("t2")
	if n, _ := q.StoreRefinementToken(bg, token); n != 0 {
		t.Fatal("a room holding a token keeps it", n)
	}
	if l, _ := q.ListRefinementTokenIDs(bg); len(l) != 1 || l[0] != "t1" {
		t.Fatal(l)
	}
	if l, _ := q.ListRefinementsWithoutToken(bg); len(l) != 2 || l[0].ID != b.ID || l[1].ID != other.ID {
		t.Fatal(l)
	}

	if has, err := q.ProjectHasEntities(bg, "p"); err != nil || has {
		t.Fatal("a project without work items", has, err)
	}
	if err := q.InsertProject(bg, project("p", "p")); err != nil {
		t.Fatal(err)
	}
	put(t, q, item("t1", 1, 0))
	if has, _ := q.ProjectHasEntities(bg, "p"); !has {
		t.Fatal("a project with a work item")
	}

	if n, _ := q.DeleteRefinement(bg, other.ID); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.DeleteRefinement(bg, other.ID); n != 0 {
		t.Fatal(n)
	}
}

func TestRefinementPromptDraft(t *testing.T) {
	q := store.New(testkit.Database(t))
	if _, err := q.UpsertPromptDraft(bg, store.UpsertPromptDraftParams{RefinementIDFk: 99, Content: "{}", UpdatedAt: at(0)}); code(err) != foreignKeyViolation {
		t.Fatal("a draft needs its room", err)
	}
	r, _ := q.InsertRefinement(bg, room("e1", "p", 0))
	if _, err := q.GetPromptDraft(bg, r.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	d, err := q.UpsertPromptDraft(bg, store.UpsertPromptDraftParams{RefinementIDFk: r.ID, Content: "{}", SerializedPrompt: ptr("x"), UpdatedAt: at(1)})
	if err != nil || d.PromptVersion != 1 || *d.SerializedPrompt != "x" || !d.UpdatedAt.Equal(at(1)) {
		t.Fatal("the first save is version 1", d, err)
	}
	d, _ = q.UpsertPromptDraft(bg, store.UpsertPromptDraftParams{RefinementIDFk: r.ID, Content: "[]", UpdatedAt: at(2)})
	if d.PromptVersion != 2 || d.Content != "[]" || d.SerializedPrompt != nil || !d.UpdatedAt.Equal(at(2)) {
		t.Fatal("a save overwrites and bumps the version", d)
	}
	if got, _ := q.GetPromptDraft(bg, r.ID); got.PromptVersion != 2 {
		t.Fatal(got)
	}
	if err := q.DeletePromptDraft(bg, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetPromptDraft(bg, r.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	_, _ = q.UpsertPromptDraft(bg, store.UpsertPromptDraftParams{RefinementIDFk: r.ID, Content: "{}", UpdatedAt: at(3)})
	if _, err := q.DeleteRefinement(bg, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetPromptDraft(bg, r.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("the draft goes with its room", err)
	}
}

func TestRefinementPromptAttachments(t *testing.T) {
	q := store.New(testkit.Database(t))
	r, _ := q.InsertRefinement(bg, room("e1", "p", 0))
	r2, _ := q.InsertRefinement(bg, room("e2", "p", 0))
	add := func(id string, refinement int64, created int) {
		t.Helper()
		if err := q.InsertPromptAttachment(bg, store.InsertPromptAttachmentParams{ID: id, RefinementIDFk: refinement, MimeType: "image/png",
			Label: "l " + id, Source: "SKETCH", Bytes: []byte{1, 2}, CreatedAt: at(created)}); err != nil {
			t.Fatal(err)
		}
	}
	add("b", r.ID, 1)
	add("a", r.ID, 1)
	add("c", r.ID, 0)
	add("z", r2.ID, 0)
	l, _ := q.ListPromptAttachments(bg, r.ID)
	if len(l) != 3 || l[0].ID != "c" || l[1].ID != "a" || l[2].ID != "b" {
		t.Fatal("oldest first, then by id", l)
	}
	if _, err := q.GetPromptAttachment(bg, store.GetPromptAttachmentParams{RefinementIDFk: r.ID, ID: "z"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("another room's image is not this room's", err)
	}
	got, err := q.ReplacePromptAttachment(bg, store.ReplacePromptAttachmentParams{RefinementIDFk: r.ID, ID: "a", MimeType: "image/jpeg",
		Label: "new", Source: "PASTE", Bytes: []byte{9}})
	if err != nil || got.MimeType != "image/jpeg" || got.Label != "new" || got.Source != "PASTE" || got.Bytes[0] != 9 || !got.CreatedAt.Equal(at(1)) {
		t.Fatal("a replace keeps the id and the creation time", got, err)
	}
	if _, err := q.ReplacePromptAttachment(bg, store.ReplacePromptAttachmentParams{RefinementIDFk: r.ID, ID: "z", Bytes: []byte{1}}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if got, _ := q.GetPromptAttachment(bg, store.GetPromptAttachmentParams{RefinementIDFk: r.ID, ID: "a"}); got.Label != "new" {
		t.Fatal(got)
	}
	if n, _ := q.DeletePromptAttachment(bg, store.DeletePromptAttachmentParams{RefinementIDFk: r.ID, ID: "z"}); n != 0 {
		t.Fatal("a delete reaches only the room's own images", n)
	}
	if n, _ := q.DeletePromptAttachment(bg, store.DeletePromptAttachmentParams{RefinementIDFk: r.ID, ID: "a"}); n != 1 {
		t.Fatal(n)
	}
	if _, err := q.DeleteRefinement(bg, r.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListPromptAttachments(bg, r.ID); len(l) != 0 {
		t.Fatal("the images go with their room", l)
	}
}

func TestRefinementDesigns(t *testing.T) {
	q := store.New(testkit.Database(t))
	r, _ := q.InsertRefinement(bg, room("e1", "p", 0))
	r2, _ := q.InsertRefinement(bg, room("e2", "p", 0))
	add := func(id string, refinement int64, created int) {
		t.Helper()
		if err := q.InsertDesign(bg, store.InsertDesignParams{ID: id, RefinementIDFk: refinement, Title: "t " + id, Html: "<p>",
			HtmlBytes: 3, CreatedBy: "dev", CreatedAt: at(created)}); err != nil {
			t.Fatal(err)
		}
	}
	add("b", r.ID, 1)
	add("a", r.ID, 1)
	add("c", r.ID, 0)
	add("z", r2.ID, 0)
	l, _ := q.ListDesigns(bg, r.ID)
	if len(l) != 3 || l[0].ID != "c" || l[1].ID != "a" || l[0].Version != 0 || !l[0].UpdatedAt.Equal(at(0)) {
		t.Fatal("oldest first, then by id, at version 0", l)
	}
	if _, err := q.GetDesign(bg, store.GetDesignParams{RefinementIDFk: r.ID, ID: "z"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.GetDesignForUpdate(bg, store.GetDesignForUpdateParams{RefinementIDFk: r.ID, ID: "z"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	locked, err := q.GetDesignForUpdate(bg, store.GetDesignForUpdateParams{RefinementIDFk: r.ID, ID: "a"})
	if err != nil || locked.Title != "t a" {
		t.Fatal(locked, err)
	}
	saved, err := q.SaveDesign(bg, store.SaveDesignParams{ID: "a", Title: "new", SourceRoute: ptr("/x"), Html: "<b>", HtmlBytes: 3,
		Truncated: true, Version: 1, UpdatedAt: at(5)})
	if err != nil || saved.Title != "new" || *saved.SourceRoute != "/x" || !saved.Truncated || saved.Version != 1 ||
		!saved.UpdatedAt.Equal(at(5)) || !saved.CreatedAt.Equal(at(1)) || saved.CreatedBy != "dev" {
		t.Fatal(saved, err)
	}
	if got, _ := q.GetDesign(bg, store.GetDesignParams{RefinementIDFk: r.ID, ID: "a"}); got.Html != "<b>" {
		t.Fatal(got)
	}
	if n, _ := q.DeleteDesign(bg, store.DeleteDesignParams{RefinementIDFk: r.ID, ID: "z"}); n != 0 {
		t.Fatal(n)
	}
	if n, _ := q.DeleteDesign(bg, store.DeleteDesignParams{RefinementIDFk: r.ID, ID: "a"}); n != 1 {
		t.Fatal(n)
	}
	if _, err := q.DeleteRefinement(bg, r.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListDesigns(bg, r.ID); len(l) != 0 {
		t.Fatal("the designs go with their room", l)
	}
}
