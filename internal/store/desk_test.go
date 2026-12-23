package store_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

const (
	lease1 = "00000000-0000-4000-8000-0000000000a1"
	lease2 = "00000000-0000-4000-8000-0000000000a2"
)

// save writes the desk back with change applied.
func save(t *testing.T, q *store.Queries, d store.FrontDesk, change func(*store.FrontDesk)) {
	t.Helper()
	change(&d)
	if err := q.SaveFrontDesk(bg, store.SaveFrontDeskParams{ProjectID: d.ProjectID, Desired: d.Desired,
		LastDemandAt: d.LastDemandAt, QueuedAt: d.QueuedAt, PlacedAt: d.PlacedAt, TokenID: d.TokenID,
		TokenValue: d.TokenValue, TokenSubject: d.TokenSubject, SpecJson: d.SpecJson, SpecHash: d.SpecHash,
		ReportedState: d.ReportedState, ReportedSpecHash: d.ReportedSpecHash, ReportedAt: d.ReportedAt,
		FailureDetail: d.FailureDetail, RollRequestedAt: d.RollRequestedAt, LeaseID: d.LeaseID, TargetID: d.TargetID,
		AdoptedVolume: d.AdoptedVolume, LeaseDetail: d.LeaseDetail}); err != nil {
		t.Fatal(err)
	}
}

func TestFrontDesks(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("q", "q"))

	if n, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "p", CreatedAt: at(1)}); err != nil || n != 1 {
		t.Fatal("a new desk", n, err)
	}
	if n, _ := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "p", CreatedAt: at(2)}); n != 0 {
		t.Fatal("one desk per project: a second insert inserts nothing", n)
	}
	if _, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "nope", CreatedAt: at(2)}); code(err) != foreignKeyViolation {
		t.Fatal("a desk belongs to a project", err)
	}
	d, err := q.GetFrontDesk(bg, "p")
	if err != nil || d.Desired != "STOPPED" || !d.CreatedAt.Equal(at(1)) || d.LeaseID != nil {
		t.Fatal("a new desk is STOPPED", d, err)
	}
	if _, err := q.GetFrontDesk(bg, "q"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}

	save(t, q, d, func(d *store.FrontDesk) {
		d.Desired, d.LeaseID, d.TargetID, d.ReportedState = "RUNNING", ptr(lease1), ptr(lease2), ptr("QUEUED")
		d.SpecJson, d.SpecHash, d.TokenID, d.TokenSubject = []byte(`{"image":"i"}`), ptr("h"), ptr("t1"), ptr("tok-1")
	})
	if _, err := q.InsertFrontDesk(bg, store.InsertFrontDeskParams{ProjectID: "q", CreatedAt: at(3)}); err != nil {
		t.Fatal(err)
	}
	if err := q.SaveFrontDesk(bg, store.SaveFrontDeskParams{ProjectID: "q", Desired: "PAUSED"}); code(err) != checkViolation {
		t.Fatal("desired is RUNNING or STOPPED", err)
	}

	tx, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := q.WithTx(tx).LockFrontDeskByLease(bg, ptr(lease1))
	again, err2 := q.WithTx(tx).LockFrontDesk(bg, "q")
	_ = tx.Rollback(bg)
	if err != nil || locked.ProjectID != "p" || string(locked.SpecJson) != `{"image": "i"}` {
		t.Fatal("the desk naming the lease", locked, err)
	}
	if err2 != nil || again.ProjectID != "q" {
		t.Fatal(again, err2)
	}
	if _, err := q.LockFrontDeskByLease(bg, ptr(lease2)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("no desk names the lease", err)
	}

	if l, _ := q.ListFrontDesks(bg); len(l) != 2 || l[0].ProjectID != "p" {
		t.Fatal(l)
	}
	if l, _ := q.ListFrontDesksWithLease(bg); len(l) != 1 || l[0].ProjectID != "p" {
		t.Fatal("only the leased desk", l)
	}

	// Demand: stamped, cleared, and stamped by evidence only on a wanted desk.
	_ = q.SetFrontDeskDemand(bg, store.SetFrontDeskDemandParams{ProjectID: "q", LastDemandAt: ptr(at(4))})
	_ = q.StampFrontDeskEvidence(bg, store.StampFrontDeskEvidenceParams{ProjectID: "q", UsedAt: at(9)})
	if got, _ := q.GetFrontDesk(bg, "q"); !got.LastDemandAt.Equal(at(4)) {
		t.Fatal("evidence does not stamp a STOPPED desk", got.LastDemandAt)
	}
	_ = q.StampFrontDeskEvidence(bg, store.StampFrontDeskEvidenceParams{ProjectID: "p", UsedAt: at(9)})
	if got, _ := q.GetFrontDesk(bg, "p"); !got.LastDemandAt.Equal(at(9)) {
		t.Fatal("evidence stamps a wanted desk", got.LastDemandAt)
	}
	_ = q.StampFrontDeskEvidence(bg, store.StampFrontDeskEvidenceParams{ProjectID: "p", UsedAt: at(8)})
	if got, _ := q.GetFrontDesk(bg, "p"); !got.LastDemandAt.Equal(at(9)) {
		t.Fatal("an older use does not move the stamp back", got.LastDemandAt)
	}
	_ = q.SetFrontDeskDemand(bg, store.SetFrontDeskDemandParams{ProjectID: "q"})
	if got, _ := q.GetFrontDesk(bg, "q"); got.LastDemandAt != nil {
		t.Fatal(got.LastDemandAt)
	}

	// The session and delivery tokens are stored once, and the delivery token cleared by its id.
	if n, _ := q.StoreFrontDeskSessionToken(bg, store.StoreFrontDeskSessionTokenParams{ProjectID: "q",
		SessionTokenID: ptr("s1"), SessionTokenValue: ptr("v"), SessionTokenSubject: ptr("tok-s1")}); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.StoreFrontDeskSessionToken(bg, store.StoreFrontDeskSessionTokenParams{ProjectID: "q",
		SessionTokenID: ptr("s2")}); n != 0 {
		t.Fatal("a desk holding a session token keeps it", n)
	}
	if n, _ := q.StoreFrontDeskDeliveryToken(bg, store.StoreFrontDeskDeliveryTokenParams{ProjectID: "q",
		DeliveryTokenID: ptr("d1"), DeliveryTokenValue: ptr("v"), DeliveryTokenSubject: ptr("tok-d1")}); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.StoreFrontDeskDeliveryToken(bg, store.StoreFrontDeskDeliveryTokenParams{ProjectID: "q",
		DeliveryTokenID: ptr("d2")}); n != 0 {
		t.Fatal(n)
	}
	ids, _ := q.ListFrontDeskTokenIDs(bg)
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"d1", "s1", "t1"}) {
		t.Fatal("every token a desk holds", ids)
	}
	if n, _ := q.ClearFrontDeskDeliveryToken(bg, store.ClearFrontDeskDeliveryTokenParams{ProjectID: "q", DeliveryTokenID: ptr("other")}); n != 0 {
		t.Fatal("another token is not cleared", n)
	}
	if n, _ := q.ClearFrontDeskDeliveryToken(bg, store.ClearFrontDeskDeliveryTokenParams{ProjectID: "q", DeliveryTokenID: ptr("d1")}); n != 1 {
		t.Fatal(n)
	}

	// Failures: a lease's is cleared, this service's stay until their own check.
	for _, c := range []struct {
		detail string
		stays  bool
	}{{"TARGET_REFUSED: no", false}, {"EDGE_PLANE_UNCONFIGURED", true}, {"TOKEN_UNAVAILABLE: idp", true}} {
		_ = q.SetFrontDeskFailure(bg, store.SetFrontDeskFailureParams{ProjectID: "q", FailureDetail: ptr(c.detail)})
		_ = q.ClearFrontDeskLeaseFailure(bg, "q")
		if got, _ := q.GetFrontDesk(bg, "q"); (got.FailureDetail != nil) != c.stays {
			t.Fatal(c.detail, got.FailureDetail)
		}
	}
	_ = q.ClearFrontDeskFailure(bg, store.ClearFrontDeskFailureParams{ProjectID: "q", Prefix: "EDGE"})
	if got, _ := q.GetFrontDesk(bg, "q"); got.FailureDetail == nil {
		t.Fatal("another prefix stays", got.FailureDetail)
	}
	_ = q.ClearFrontDeskFailure(bg, store.ClearFrontDeskFailureParams{ProjectID: "q", Prefix: "TOKEN_UNAVAILABLE"})
	if got, _ := q.GetFrontDesk(bg, "q"); got.FailureDetail != nil {
		t.Fatal(got.FailureDetail)
	}

	_ = q.SetFrontDeskSessionID(bg, store.SetFrontDeskSessionIDParams{ProjectID: "q", SessionID: ptr("sess")})
	if got, _ := q.GetFrontDesk(bg, "q"); *got.SessionID != "sess" {
		t.Fatal(got.SessionID)
	}

	gone, err := q.DeleteFrontDesk(bg, "q")
	if err != nil || *gone.SessionTokenID != "s1" {
		t.Fatal("the delete answers the row, its tokens to revoke", gone, err)
	}
	if _, err := q.DeleteFrontDesk(bg, "q"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.DeleteProject(bg, "p"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListFrontDesks(bg); len(l) != 0 {
		t.Fatal("a desk goes with its project", l)
	}
}

func TestLegacyPlacements(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	if err := q.InsertLegacyPlacement(bg, store.InsertLegacyPlacementParams{ProjectID: "p", OldRunnerID: lease1,
		EngineID: ptr("e"), RunnerName: ptr("lab")}); err != nil {
		t.Fatal(err)
	}
	if got, err := q.GetLegacyPlacement(bg, "p"); err != nil || *got.EngineID != "e" || got.Hostname != nil {
		t.Fatal(got, err)
	}
	if n, _ := q.DeleteLegacyPlacement(bg, "p"); n != 1 {
		t.Fatal(n)
	}
	if _, err := q.GetLegacyPlacement(bg, "p"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestNamedAgents(t *testing.T) {
	pool := testkit.Database(t)
	q := store.New(pool)
	putProject(t, q, project("p", "p"))
	putProject(t, q, project("q", "q"))
	agent := func(project, name string) store.InsertNamedAgentParams {
		return store.InsertNamedAgentParams{ProjectID: project, Name: name, Surface: "project." + name, CreatedAt: at(1)}
	}
	if n, err := q.InsertNamedAgent(bg, agent("p", "ui-builder")); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, _ := q.InsertNamedAgent(bg, agent("p", "ui-builder")); n != 0 {
		t.Fatal("one row per name", n)
	}
	_, _ = q.InsertNamedAgent(bg, agent("p", "another"))
	_, _ = q.InsertNamedAgent(bg, agent("q", "ui-builder"))
	if l, _ := q.ListNamedAgents(bg, "p"); len(l) != 2 || l[0].Name != "another" {
		t.Fatal("by name", l)
	}
	if _, err := q.GetNamedAgent(bg, store.GetNamedAgentParams{ProjectID: "p", Name: "none"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}

	if n, _ := q.StoreNamedAgentToken(bg, store.StoreNamedAgentTokenParams{ProjectID: "p", Name: "ui-builder",
		TokenID: ptr("n1"), TokenValue: ptr("v"), TokenSubject: ptr("tok-n1")}); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.StoreNamedAgentToken(bg, store.StoreNamedAgentTokenParams{ProjectID: "p", Name: "ui-builder",
		TokenID: ptr("n2")}); n != 0 {
		t.Fatal(n)
	}
	if got, err := q.FindNamedAgentBySubject(bg, store.FindNamedAgentBySubjectParams{ProjectID: "p", TokenSubject: ptr("tok-n1")}); err != nil || got.Name != "ui-builder" {
		t.Fatal(got, err)
	}
	if _, err := q.FindNamedAgentBySubject(bg, store.FindNamedAgentBySubjectParams{ProjectID: "q", TokenSubject: ptr("tok-n1")}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("a subject of another project", err)
	}
	if ids, _ := q.ListNamedAgentTokenIDs(bg); !slices.Equal(ids, []string{"n1"}) {
		t.Fatal(ids)
	}

	key := store.GetNamedAgentParams{ProjectID: "p", Name: "ui-builder"}
	_ = q.SetNamedAgentDemand(bg, store.SetNamedAgentDemandParams{ProjectID: "p", Name: "ui-builder", LastDemandAt: ptr(at(5))})
	_ = q.StampNamedAgentEvidence(bg, store.StampNamedAgentEvidenceParams{ProjectID: "p", Name: "ui-builder", UsedAt: at(9), Floor: at(6)})
	if got, _ := q.GetNamedAgent(bg, key); !got.LastDemandAt.Equal(at(5)) {
		t.Fatal("evidence outside the window stamps nothing", got.LastDemandAt)
	}
	_ = q.StampNamedAgentEvidence(bg, store.StampNamedAgentEvidenceParams{ProjectID: "p", Name: "ui-builder", UsedAt: at(9), Floor: at(4)})
	if got, _ := q.GetNamedAgent(bg, key); !got.LastDemandAt.Equal(at(9)) {
		t.Fatal(got.LastDemandAt)
	}

	if n, _ := q.HoldNamedAgentPrompt(bg, store.HoldNamedAgentPromptParams{ProjectID: "p", Name: "ui-builder", PendingPrompt: ptr("one")}); n != 1 {
		t.Fatal(n)
	}
	if n, _ := q.HoldNamedAgentPrompt(bg, store.HoldNamedAgentPromptParams{ProjectID: "p", Name: "ui-builder", PendingPrompt: ptr("two")}); n != 0 {
		t.Fatal("one prompt waits at a time", n)
	}
	// The prompt's lock ends with its transaction, or once its process has been silent too long.
	tx, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.WithTx(tx).LockNamedAgentPrompt(bg, store.LockNamedAgentPromptParams{ProjectID: "p", Name: "ui-builder"}); err != nil {
		t.Fatal(err)
	}
	var idle string
	if err := tx.QueryRow(bg, "show idle_in_transaction_session_timeout").Scan(&idle); err != nil || idle != "30s" {
		t.Fatal(idle, err)
	}
	_ = tx.Rollback(bg)
	if l, _ := q.ListProjectsWithPendingPrompts(bg); !slices.Equal(l, []string{"p"}) {
		t.Fatal(l)
	}
	_ = q.ClearNamedAgentPrompt(bg, store.ClearNamedAgentPromptParams{ProjectID: "p", Name: "ui-builder", PendingPrompt: ptr("two")})
	if got, _ := q.GetNamedAgent(bg, key); *got.PendingPrompt != "one" {
		t.Fatal("only the prompt delivered is cleared", got.PendingPrompt)
	}
	_ = q.ClearNamedAgentPrompt(bg, store.ClearNamedAgentPromptParams{ProjectID: "p", Name: "ui-builder", PendingPrompt: ptr("one")})
	if got, _ := q.GetNamedAgent(bg, key); got.PendingPrompt != nil {
		t.Fatal(got.PendingPrompt)
	}

	_ = q.SetNamedAgentSessionID(bg, store.SetNamedAgentSessionIDParams{ProjectID: "p", Name: "ui-builder", SessionID: ptr("s")})
	if got, _ := q.GetNamedAgent(bg, key); *got.SessionID != "s" {
		t.Fatal(got.SessionID)
	}
	gone, err := q.DeleteNamedAgents(bg, "p")
	if err != nil || len(gone) != 2 {
		t.Fatal(gone, err)
	}
	if l, _ := q.ListNamedAgents(bg, "q"); len(l) != 1 {
		t.Fatal("another project's agents stay", l)
	}
}

func TestDeskTriggerWindows(t *testing.T) {
	q := store.New(testkit.Database(t))
	putProject(t, q, project("p", "p"))
	window := func(id string, opened int, state string) store.InsertDeskTriggerWindowParams {
		return store.InsertDeskTriggerWindowParams{ID: id, ProjectID: "p", OpenedAt: at(opened), ClosesAt: at(opened + 60), State: state}
	}
	w1, w2, w3 := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	for _, w := range []store.InsertDeskTriggerWindowParams{window(w1, 1, "DELIVERED"), window(w2, 2, "OPEN"), window(w3, 2, "OWED")} {
		if err := q.InsertDeskTriggerWindow(bg, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDeskTriggerWindow(bg, window("00000000-0000-4000-8000-000000000004", 3, "OPEN")); code(err) != uniqueViolation {
		t.Fatal("one OPEN window per project", err)
	}
	l, err := q.ListDeskTriggerWindows(bg, store.ListDeskTriggerWindowsParams{ProjectID: "p", Limit: 2})
	if err != nil || len(l) != 2 || l[0].ID != w3 || l[1].ID != w2 {
		t.Fatal("newest first, the id breaking a tie, limited", l, err)
	}
	line := func(id, window, ref string, admitted int) store.InsertDeskTriggerEventParams {
		return store.InsertDeskTriggerEventParams{ID: id, WindowID: window, Source: "work-verified", ItemRef: ref, Label: ptr("l"),
			EventID: id, OccurredAt: at(0), AdmittedAt: at(admitted)}
	}
	for _, e := range []store.InsertDeskTriggerEventParams{
		line("00000000-0000-4000-8000-0000000000e1", w1, "b", 5), line("00000000-0000-4000-8000-0000000000e2", w1, "a", 5),
		line("00000000-0000-4000-8000-0000000000e3", w2, "c", 1),
	} {
		if err := q.InsertDeskTriggerEvent(bg, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertDeskTriggerEvent(bg, line("00000000-0000-4000-8000-0000000000e4", w1, "a", 6)); code(err) != uniqueViolation {
		t.Fatal("one line per item in a window", err)
	}
	events, err := q.ListDeskTriggerEvents(bg, []string{w1})
	if err != nil || len(events) != 2 || events[0].ItemRef != "a" || events[1].ItemRef != "b" {
		t.Fatal("by admittedAt, then itemRef", events, err)
	}
}
