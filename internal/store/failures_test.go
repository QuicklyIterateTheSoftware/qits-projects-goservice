package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// A database that does not answer is an error for every query, never an
// empty answer.
func TestADatabaseThatDoesNotAnswer(t *testing.T) {
	q := store.New(testkit.Database(t))
	gone, cancel := context.WithCancel(bg)
	cancel()
	one := func(_ any, err error) error { return err }
	calls := map[string]func() error{
		"InsertProject":    func() error { return q.InsertProject(gone, project("p", "p")) },
		"GetProject":       func() error { return one(q.GetProject(gone, "p")) },
		"GetProjectBySlug": func() error { return one(q.GetProjectBySlug(gone, "p")) },
		"ListProjects":     func() error { return one(q.ListProjects(gone)) },
		"ProjectSlugTaken": func() error { return one(q.ProjectSlugTaken(gone, "p")) },
		"UpdateProject":    func() error { return one(q.UpdateProject(gone, store.UpdateProjectParams{})) },
		"DeleteProject":    func() error { return one(q.DeleteProject(gone, "p")) },
		"SetProjectConfig": func() error { return q.SetProjectConfig(gone, store.SetProjectConfigParams{}) },
		"ProjectSlugs":     func() error { return one(q.ProjectSlugs(gone, nil)) },

		"NextEntityNumber": func() error { return one(q.NextEntityNumber(gone, "p")) },
		"AllocateEntityNumbers": func() error {
			return one(q.AllocateEntityNumbers(gone, store.AllocateEntityNumbersParams{ProjectID: "p", Column2: 2}))
		},
		"InsertEntity":       func() error { return q.InsertEntity(gone, item("a", 1, 0)) },
		"GetEntity":          func() error { return one(q.GetEntity(gone, "a")) },
		"GetEntityForUpdate": func() error { return one(q.GetEntityForUpdate(gone, "a")) },
		"GetEntityByNumber":  func() error { return one(q.GetEntityByNumber(gone, store.GetEntityByNumberParams{})) },
		"ListEntities":       func() error { return one(q.ListEntities(gone, nil)) },
		"ListProjectEntities": func() error {
			return one(q.ListProjectEntities(gone, "p"))
		},
		"ListProjectRoots":          func() error { return one(q.ListProjectRoots(gone, "p")) },
		"ListHeldEntities":          func() error { return one(q.ListHeldEntities(gone, "p")) },
		"ListOrphanedWork":          func() error { return one(q.ListOrphanedWork(gone, "p")) },
		"SaveOrphanedWork":          func() error { return q.SaveOrphanedWork(gone, store.SaveOrphanedWorkParams{}) },
		"DeleteOrphanedWork":        func() error { return q.DeleteOrphanedWork(gone, "a") },
		"NameOrphanedWork":          func() error { return one(q.NameOrphanedWork(gone, store.NameOrphanedWorkParams{})) },
		"GetOrphanedWorkIssue":      func() error { return one(q.GetOrphanedWorkIssue(gone, "p")) },
		"InsertOrphanedWorkIssue":   func() error { return q.InsertOrphanedWorkIssue(gone, store.InsertOrphanedWorkIssueParams{}) },
		"SetOrphanedWorkIssueItems": func() error { return q.SetOrphanedWorkIssueItems(gone, store.SetOrphanedWorkIssueItemsParams{}) },
		"DeleteOrphanedWorkIssue":   func() error { return q.DeleteOrphanedWorkIssue(gone, store.DeleteOrphanedWorkIssueParams{}) },
		"TryOrphanedWorkSweep":      func() error { return one(q.TryOrphanedWorkSweep(gone)) },
		"SetHolder":                 func() error { return q.SetHolder(gone, store.SetHolderParams{}) },
		"LockEntities":              func() error { _, err := q.LockEntities(gone, nil); return err },
		"SaveEntity":                func() error { return q.SaveEntity(gone, store.SaveEntityParams{}) },
		"SetEntityPriority":         func() error { return q.SetEntityPriority(gone, store.SetEntityPriorityParams{}) },
		"DeleteEntity":              func() error { return q.DeleteEntity(gone, "a") },
		"SlugsInScope":              func() error { return one(q.SlugsInScope(gone, "p")) },
		"EntityBriefs":              func() error { return one(q.EntityBriefs(gone, store.EntityBriefsParams{})) },
		"ListCriteria":              func() error { return one(q.ListCriteria(gone, nil)) },
		"DeleteCriteria":            func() error { return q.DeleteCriteria(gone, "a") },
		"InsertCriterion":           func() error { return q.InsertCriterion(gone, store.InsertCriterionParams{}) },
		"ListTags":                  func() error { return one(q.ListTags(gone, nil)) },
		"DeleteTags":                func() error { return q.DeleteTags(gone, "a") },
		"InsertTag":                 func() error { return q.InsertTag(gone, store.InsertTagParams{}) },
		"ListNeedsOf":               func() error { return one(q.ListNeedsOf(gone, nil)) },
		"ListProjectNeeds":          func() error { return one(q.ListProjectNeeds(gone, "p")) },
		"NeedersOf":                 func() error { return one(q.NeedersOf(gone, nil)) },
		"DeleteNeeds":               func() error { return q.DeleteNeeds(gone, "a") },
		"InsertNeed":                func() error { return q.InsertNeed(gone, store.InsertNeedParams{}) },
		"GetMembership":             func() error { return one(q.GetMembership(gone, "a")) },
		"ListChildren":              func() error { return one(q.ListChildren(gone, "a")) },
		"ListChildrenOfAll":         func() error { return one(q.ListChildrenOfAll(gone, nil)) },
		"MaxPosition":               func() error { return one(q.MaxPosition(gone, "a")) },
		"InsertMembership":          func() error { return q.InsertMembership(gone, store.InsertMembershipParams{}) },
		"SetMembership":             func() error { return q.SetMembership(gone, store.SetMembershipParams{}) },
		"DeleteMembership":          func() error { return q.DeleteMembership(gone, "a") },
		"CloseGapAfter":             func() error { return q.CloseGapAfter(gone, store.CloseGapAfterParams{}) },
		"InsertComment":             func() error { return q.InsertComment(gone, store.InsertCommentParams{}) },
		"GetComment":                func() error { return one(q.GetComment(gone, "c")) },
		"ListCommentsOf":            func() error { return one(q.ListCommentsOf(gone, nil)) },
		"UpdateCommentBody":         func() error { return q.UpdateCommentBody(gone, store.UpdateCommentBodyParams{}) },
		"DeleteComment":             func() error { return q.DeleteComment(gone, "c") },
		"InsertAudit":               func() error { return q.InsertAudit(gone, store.InsertAuditParams{}) },
		"ListAuditOfRoot":           func() error { return one(q.ListAuditOfRoot(gone, "e")) },
		"ListAuditOfEntity": func() error {
			return one(q.ListAuditOfEntity(gone, store.ListAuditOfEntityParams{}))
		},
		"ListMembershipsOf": func() error { return one(q.ListMembershipsOf(gone, nil)) },
		"ListBySlugScopes":  func() error { return one(q.ListBySlugScopes(gone, nil)) },

		"InsertIdea":             func() error { return q.InsertIdea(gone, store.InsertIdeaParams{}) },
		"NextIdeaNumber":         func() error { return one(q.NextIdeaNumber(gone, "p")) },
		"GetIdeaIDByNumber":      func() error { return one(q.GetIdeaIDByNumber(gone, store.GetIdeaIDByNumberParams{})) },
		"ListIdeaNumbers":        func() error { return one(q.ListIdeaNumbers(gone, nil)) },
		"GetIdea":                func() error { return one(q.GetIdea(gone, "i")) },
		"GetIdeaForUpdate":       func() error { return one(q.GetIdeaForUpdate(gone, "i")) },
		"ListProjectIdeas":       func() error { return one(q.ListProjectIdeas(gone, store.ListProjectIdeasParams{})) },
		"ListIdeaIDs":            func() error { return one(q.ListIdeaIDs(gone)) },
		"ListIdeasEnabledBy":     func() error { return one(q.ListIdeasEnabledBy(gone, nil)) },
		"IdeaEnablesAny":         func() error { return one(q.IdeaEnablesAny(gone, nil)) },
		"SaveIdea":               func() error { return q.SaveIdea(gone, store.SaveIdeaParams{}) },
		"ListInspiredBy":         func() error { return one(q.ListInspiredBy(gone, nil)) },
		"StatusesInspiredBy":     func() error { return one(q.StatusesInspiredBy(gone, nil)) },
		"InsertPitch":            func() error { return q.InsertPitch(gone, store.InsertPitchParams{}) },
		"GetPitch":               func() error { return one(q.GetPitch(gone, "p")) },
		"GetPitchForUpdate":      func() error { return one(q.GetPitchForUpdate(gone, "p")) },
		"SearchPitches":          func() error { return one(q.SearchPitches(gone, store.SearchPitchesParams{})) },
		"TouchPitch":             func() error { return q.TouchPitch(gone, store.TouchPitchParams{}) },
		"ArchivePitch":           func() error { return q.ArchivePitch(gone, store.ArchivePitchParams{}) },
		"InsertPitchVersion":     func() error { return q.InsertPitchVersion(gone, store.InsertPitchVersionParams{}) },
		"GetPitchVersion":        func() error { return one(q.GetPitchVersion(gone, store.GetPitchVersionParams{})) },
		"LatestPitchVersion":     func() error { return one(q.LatestPitchVersion(gone, "p")) },
		"LatestPitchVersions":    func() error { return one(q.LatestPitchVersions(gone, nil)) },
		"ListPitchVersionInfos":  func() error { return one(q.ListPitchVersionInfos(gone, "p")) },
		"InsertDossierPage":      func() error { return q.InsertDossierPage(gone, store.InsertDossierPageParams{}) },
		"ListDossierPages":       func() error { return one(q.ListDossierPages(gone, "e")) },
		"GetDossierPage":         func() error { return one(q.GetDossierPage(gone, "d")) },
		"GetDossierPageBySlug":   func() error { return one(q.GetDossierPageBySlug(gone, store.GetDossierPageBySlugParams{})) },
		"MaxDossierPosition":     func() error { return one(q.MaxDossierPosition(gone, "e")) },
		"SaveDossierPage":        func() error { return q.SaveDossierPage(gone, store.SaveDossierPageParams{}) },
		"SetDossierPagePosition": func() error { return q.SetDossierPagePosition(gone, store.SetDossierPagePositionParams{}) },
		"DeleteDossierPage":      func() error { return q.DeleteDossierPage(gone, "d") },
		"CloseDossierGapAfter":   func() error { return q.CloseDossierGapAfter(gone, store.CloseDossierGapAfterParams{}) },
		"InsertDossierAsset":     func() error { return q.InsertDossierAsset(gone, store.InsertDossierAssetParams{}) },
		"GetDossierAsset":        func() error { return one(q.GetDossierAsset(gone, "a")) },
		"ListDossierAssets":      func() error { return one(q.ListDossierAssets(gone, "e")) },
		"ListAssetPages":         func() error { return one(q.ListAssetPages(gone, "a")) },
		"ListPageAssets":         func() error { return one(q.ListPageAssets(gone, "d")) },
		"InsertPageAsset":        func() error { return q.InsertPageAsset(gone, store.InsertPageAssetParams{}) },
		"DeletePageAsset":        func() error { return q.DeletePageAsset(gone, store.DeletePageAssetParams{}) },
		"AssetsHeldByEpic":       func() error { return one(q.AssetsHeldByEpic(gone, store.AssetsHeldByEpicParams{})) },
		"AssetReferenced":        func() error { return one(q.AssetReferenced(gone, "a")) },
		"DeleteDossierAsset":     func() error { return q.DeleteDossierAsset(gone, "a") },

		"InsertRefinement":            func() error { return one(q.InsertRefinement(gone, room("e", "p", 0))) },
		"GetRefinement":               func() error { return one(q.GetRefinement(gone, 1)) },
		"GetRefinementByEntity":       func() error { return one(q.GetRefinementByEntity(gone, "e")) },
		"SetRefinementSession":        func() error { return q.SetRefinementSession(gone, store.SetRefinementSessionParams{}) },
		"LatestSurfaceChange":         func() error { return one(q.LatestSurfaceChange(gone)) },
		"ListProjectRefinements":      func() error { return one(q.ListProjectRefinements(gone, "p")) },
		"ListRefinements":             func() error { return one(q.ListRefinements(gone)) },
		"ListRefinementsWithoutToken": func() error { return one(q.ListRefinementsWithoutToken(gone)) },
		"ListRefinementTokenIDs":      func() error { return one(q.ListRefinementTokenIDs(gone)) },
		"SetRefinementDemand":         func() error { return q.SetRefinementDemand(gone, store.SetRefinementDemandParams{}) },
		"StoreRefinementToken":        func() error { return one(q.StoreRefinementToken(gone, store.StoreRefinementTokenParams{})) },
		"DeleteRefinement":            func() error { return one(q.DeleteRefinement(gone, 1)) },
		"ProjectHasEntities":          func() error { return one(q.ProjectHasEntities(gone, "p")) },
		"GetPromptDraft":              func() error { return one(q.GetPromptDraft(gone, 1)) },
		"UpsertPromptDraft":           func() error { return one(q.UpsertPromptDraft(gone, store.UpsertPromptDraftParams{})) },
		"DeletePromptDraft":           func() error { return q.DeletePromptDraft(gone, 1) },
		"ListPromptAttachments":       func() error { return one(q.ListPromptAttachments(gone, 1)) },
		"GetPromptAttachment":         func() error { return one(q.GetPromptAttachment(gone, store.GetPromptAttachmentParams{})) },
		"InsertPromptAttachment":      func() error { return q.InsertPromptAttachment(gone, store.InsertPromptAttachmentParams{}) },
		"ReplacePromptAttachment": func() error {
			return one(q.ReplacePromptAttachment(gone, store.ReplacePromptAttachmentParams{}))
		},
		"DeletePromptAttachment": func() error {
			return one(q.DeletePromptAttachment(gone, store.DeletePromptAttachmentParams{}))
		},
		"ListDesigns":        func() error { return one(q.ListDesigns(gone, 1)) },
		"GetDesign":          func() error { return one(q.GetDesign(gone, store.GetDesignParams{})) },
		"GetDesignForUpdate": func() error { return one(q.GetDesignForUpdate(gone, store.GetDesignForUpdateParams{})) },
		"InsertDesign":       func() error { return q.InsertDesign(gone, store.InsertDesignParams{}) },
		"SaveDesign":         func() error { return one(q.SaveDesign(gone, store.SaveDesignParams{})) },
		"DeleteDesign":       func() error { return one(q.DeleteDesign(gone, store.DeleteDesignParams{})) },

		"GetFrontDesk":            func() error { return one(q.GetFrontDesk(gone, "p")) },
		"LockFrontDesk":           func() error { return one(q.LockFrontDesk(gone, "p")) },
		"LockFrontDeskByLease":    func() error { return one(q.LockFrontDeskByLease(gone, ptr(lease1))) },
		"InsertFrontDesk":         func() error { return one(q.InsertFrontDesk(gone, store.InsertFrontDeskParams{})) },
		"SaveFrontDesk":           func() error { return q.SaveFrontDesk(gone, store.SaveFrontDeskParams{}) },
		"DeleteFrontDesk":         func() error { return one(q.DeleteFrontDesk(gone, "p")) },
		"ListFrontDesks":          func() error { return one(q.ListFrontDesks(gone)) },
		"ListFrontDesksWithLease": func() error { return one(q.ListFrontDesksWithLease(gone)) },
		"SetFrontDeskDemand":      func() error { return q.SetFrontDeskDemand(gone, store.SetFrontDeskDemandParams{}) },
		"StampFrontDeskEvidence":  func() error { return q.StampFrontDeskEvidence(gone, store.StampFrontDeskEvidenceParams{}) },
		"StoreFrontDeskSessionToken": func() error {
			return one(q.StoreFrontDeskSessionToken(gone, store.StoreFrontDeskSessionTokenParams{}))
		},
		"StoreFrontDeskDeliveryToken": func() error {
			return one(q.StoreFrontDeskDeliveryToken(gone, store.StoreFrontDeskDeliveryTokenParams{}))
		},
		"ClearFrontDeskDeliveryToken": func() error {
			return one(q.ClearFrontDeskDeliveryToken(gone, store.ClearFrontDeskDeliveryTokenParams{}))
		},
		"SetFrontDeskFailure":        func() error { return q.SetFrontDeskFailure(gone, store.SetFrontDeskFailureParams{}) },
		"ClearFrontDeskLeaseFailure": func() error { return q.ClearFrontDeskLeaseFailure(gone, "p") },
		"ClearFrontDeskFailure":      func() error { return q.ClearFrontDeskFailure(gone, store.ClearFrontDeskFailureParams{}) },
		"SetFrontDeskSessionID":      func() error { return q.SetFrontDeskSessionID(gone, store.SetFrontDeskSessionIDParams{}) },
		"ListFrontDeskTokenIDs":      func() error { return one(q.ListFrontDeskTokenIDs(gone)) },
		"GetLegacyPlacement":         func() error { return one(q.GetLegacyPlacement(gone, "p")) },
		"DeleteLegacyPlacement":      func() error { return one(q.DeleteLegacyPlacement(gone, "p")) },
		"InsertLegacyPlacement": func() error {
			return q.InsertLegacyPlacement(gone, store.InsertLegacyPlacementParams{})
		},
		"ListNamedAgents": func() error { return one(q.ListNamedAgents(gone, "p")) },
		"GetNamedAgent":   func() error { return one(q.GetNamedAgent(gone, store.GetNamedAgentParams{})) },
		"FindNamedAgentBySubject": func() error {
			return one(q.FindNamedAgentBySubject(gone, store.FindNamedAgentBySubjectParams{}))
		},
		"InsertNamedAgent":     func() error { return one(q.InsertNamedAgent(gone, store.InsertNamedAgentParams{})) },
		"StoreNamedAgentToken": func() error { return one(q.StoreNamedAgentToken(gone, store.StoreNamedAgentTokenParams{})) },
		"SetNamedAgentDemand":  func() error { return q.SetNamedAgentDemand(gone, store.SetNamedAgentDemandParams{}) },
		"StampNamedAgentEvidence": func() error {
			return q.StampNamedAgentEvidence(gone, store.StampNamedAgentEvidenceParams{})
		},
		"HoldNamedAgentPrompt":  func() error { return one(q.HoldNamedAgentPrompt(gone, store.HoldNamedAgentPromptParams{})) },
		"ClearNamedAgentPrompt": func() error { return q.ClearNamedAgentPrompt(gone, store.ClearNamedAgentPromptParams{}) },
		"LockNamedAgentPrompt":  func() error { return q.LockNamedAgentPrompt(gone, store.LockNamedAgentPromptParams{}) },
		"ListProjectsWithPendingPrompts": func() error {
			return one(q.ListProjectsWithPendingPrompts(gone))
		},
		"SetNamedAgentSessionID": func() error { return q.SetNamedAgentSessionID(gone, store.SetNamedAgentSessionIDParams{}) },
		"DeleteNamedAgents":      func() error { return one(q.DeleteNamedAgents(gone, "p")) },
		"ListNamedAgentTokenIDs": func() error { return one(q.ListNamedAgentTokenIDs(gone)) },
		"ListDeskTriggerWindows": func() error {
			return one(q.ListDeskTriggerWindows(gone, store.ListDeskTriggerWindowsParams{}))
		},
		"ListDeskTriggerEvents": func() error { return one(q.ListDeskTriggerEvents(gone, nil)) },
		"InsertDeskTriggerWindow": func() error {
			return q.InsertDeskTriggerWindow(gone, store.InsertDeskTriggerWindowParams{})
		},
		"InsertDeskTriggerEvent": func() error {
			return q.InsertDeskTriggerEvent(gone, store.InsertDeskTriggerEventParams{})
		},
		"LockOpenDeskTriggerWindow": func() error { return one(q.LockOpenDeskTriggerWindow(gone, "p")) },
		"OpenDeskTriggerWindow": func() error {
			return one(q.OpenDeskTriggerWindow(gone, store.OpenDeskTriggerWindowParams{}))
		},
		"AdmitDeskTriggerEvent": func() error {
			return one(q.AdmitDeskTriggerEvent(gone, store.AdmitDeskTriggerEventParams{}))
		},
		"DeleteDeskTriggerWindow": func() error { return q.DeleteDeskTriggerWindow(gone, "w") },
		"CloseDeskTriggerWindow": func() error {
			return one(q.CloseDeskTriggerWindow(gone, store.CloseDeskTriggerWindowParams{}))
		},
		"ClaimOwedDeskTriggerWindow": func() error {
			return one(q.ClaimOwedDeskTriggerWindow(gone, store.ClaimOwedDeskTriggerWindowParams{}))
		},
		"LastDeskTriggerTaken":  func() error { return one(q.LastDeskTriggerTaken(gone, "p")) },
		"LimitDeskTriggerClaim": func() error { return q.LimitDeskTriggerClaim(gone) },
		"CountDeskTriggerLinesOfRef": func() error {
			return one(q.CountDeskTriggerLinesOfRef(gone, store.CountDeskTriggerLinesOfRefParams{}))
		},
		"CountDeskTriggerLinesOfItem": func() error {
			return one(q.CountDeskTriggerLinesOfItem(gone, store.CountDeskTriggerLinesOfItemParams{}))
		},
		"ListOpenDeskTriggerWindows":          func() error { return one(q.ListOpenDeskTriggerWindows(gone)) },
		"ListOwedDeskTriggerWindows":          func() error { return one(q.ListOwedDeskTriggerWindows(gone)) },
		"ListUnconfirmedDeskTriggerWindowIDs": func() error { return one(q.ListUnconfirmedDeskTriggerWindowIDs(gone)) },
		"GetDeskTriggerWindow":                func() error { return one(q.GetDeskTriggerWindow(gone, "w")) },
		"LockDeskTriggerWindow":               func() error { return one(q.LockDeskTriggerWindow(gone, "w")) },
		"SaveDeskTriggerWindow": func() error {
			return q.SaveDeskTriggerWindow(gone, store.SaveDeskTriggerWindowParams{})
		},
		"ListLiveDeskTriggerLines": func() error { return one(q.ListLiveDeskTriggerLines(gone, "w")) },
		"DropDeskTriggerLine": func() error {
			return one(q.DropDeskTriggerLine(gone, store.DropDeskTriggerLineParams{}))
		},
		"FindOpenDeskTriggerIssue": func() error {
			return one(q.FindOpenDeskTriggerIssue(gone, store.FindOpenDeskTriggerIssueParams{}))
		},
	}
	for name, call := range calls {
		if err := call(); err == nil || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A list the database stops while it runs (here: a lock wait that times
// out) is an error, never a short answer.
func TestAListTheDatabaseStopsIsAnError(t *testing.T) {
	pool := testkit.Database(t)
	conn, err := pool.Acquire(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	q := store.New(conn)
	one := func(_ any, err error) error { return err }
	ids := []string{"a"}
	lists := map[string]func() error{
		"ListProjects":        func() error { return one(q.ListProjects(bg)) },
		"ProjectSlugs":        func() error { return one(q.ProjectSlugs(bg, ids)) },
		"ListEntities":        func() error { return one(q.ListEntities(bg, ids)) },
		"ListProjectEntities": func() error { return one(q.ListProjectEntities(bg, "p")) },
		"ListProjectRoots":    func() error { return one(q.ListProjectRoots(bg, "p")) },
		"SlugsInScope":        func() error { return one(q.SlugsInScope(bg, "p")) },
		"EntityBriefs": func() error {
			return one(q.EntityBriefs(bg, store.EntityBriefsParams{ProjectID: "p", Numbers: []int64{1}}))
		},
		"ListCriteria":      func() error { return one(q.ListCriteria(bg, ids)) },
		"ListTags":          func() error { return one(q.ListTags(bg, ids)) },
		"ListNeedsOf":       func() error { return one(q.ListNeedsOf(bg, ids)) },
		"ListProjectNeeds":  func() error { return one(q.ListProjectNeeds(bg, "p")) },
		"NeedersOf":         func() error { return one(q.NeedersOf(bg, ids)) },
		"ListChildren":      func() error { return one(q.ListChildren(bg, "a")) },
		"ListChildrenOfAll": func() error { return one(q.ListChildrenOfAll(bg, ids)) },
		"ListCommentsOf":    func() error { return one(q.ListCommentsOf(bg, ids)) },
		"ListAuditOfRoot":   func() error { return one(q.ListAuditOfRoot(bg, "e")) },
		"ListAuditOfEntity": func() error {
			return one(q.ListAuditOfEntity(bg, store.ListAuditOfEntityParams{EntityType: "EPIC", EntityID: "e"}))
		},
		"ListMembershipsOf": func() error { return one(q.ListMembershipsOf(bg, ids)) },
		"ListBySlugScopes":  func() error { return one(q.ListBySlugScopes(bg, ids)) },
	}
	// Each list runs once first, so its statement is prepared and the
	// lock stops it while it runs, not while it is prepared.
	for name, list := range lists {
		if err := list(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := conn.Exec(bg, "set lock_timeout = '100ms'"); err != nil {
		t.Fatal(err)
	}
	locker, err := pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = locker.Rollback(bg) }()
	if _, err := locker.Exec(bg, "lock table project, entity, entity_acceptance_criterion, entity_tag, work_need, "+
		"entity_membership, entity_comment, audit_entry in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	for name, list := range lists {
		if err := list(); code(err) != "55P03" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
