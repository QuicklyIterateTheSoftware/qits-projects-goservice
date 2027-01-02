package contracts_test

import (
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/entitydocs"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"
)

// entityDocs are this service's entity docs: the ER diagram of its database
// (docs/database/projects.md) and the entity exposure map (docs/entities.json),
// written from the migrations and the sqlc models. .config/qits/release.yml
// declares both, so the release publishes them in @contracts/<application>.
//
// EVERY TABLE NEEDS A MARKING HERE. A new table adds its line, then writes
// both files again:
//
//	QITS_GOLDEN_UPDATE=true go test ./internal/contracts/ -run 'TestEntity' -count=1
//
// The markings follow the Java service's map (its docs/entities.json), with
// the operations this service serves.
var entityDocs = entitydocs.Options{
	Units: []entitydocs.Unit{{Name: "projects", Schema: "migrations"}},
	Tables: map[string]entitydocs.Marking{
		// projects
		"project": entitydocs.Domain("listProjects", "getProject", "getProjectDelivery", "createProject", "updateProject"),
		// work
		"entity": entitydocs.Domain("getWork", "listProjectWork", "listWork", "listProjectWorkBriefs", "listWorkChildren",
			"createWork", "createWorkChild", "putWork", "patchWork", "transitionWork", "setWorkStatus", "setWorkBlocked",
			"reprioritizeWork", "deleteWork"),
		"given_up_branch":             entitydocs.Domain("giveUpWorkBranch", "sweepStaleBranches", "getWork", "listWrapperClosings", "listAllWrapperClosings"),
		"item_release":                entitydocs.Technical("Which replica asks for a VERIFIED item's release now, and whether every repository was read for it"),
		"item_release_branch":         entitydocs.Technical("The branches a VERIFIED item is released with, as they were when it was moved there"),
		"entity_acceptance_criterion": entitydocs.Domain("getWork", "putWork", "patchWork"),
		"entity_attachment":           entitydocs.Domain("addWorkAttachment", "listWorkAttachments", "getWorkAttachment", "getWorkAttachmentContent", "deleteWorkAttachment", "getWork"),
		"entity_comment":              entitydocs.Domain("listWorkComments", "addWorkComment", "editWorkComment", "deleteWorkComment"),
		"entity_membership":           entitydocs.Domain("getWork", "listProjectWork", "listWork", "listWorkChildren", "createWorkChild"),
		"entity_number_sequence": entitydocs.Technical("The next number of each project's qualified ids; " +
			"a work item's qualified id shows the number it took"),
		"entity_tag":         entitydocs.Domain("getWork", "listProjectWork", "listWork", "putWork", "patchWork"),
		"work_need":          entitydocs.Domain("getWork", "listProjectWork", "listWork", "putWork", "patchWork"),
		"work_need_outside":  entitydocs.Domain("getWork", "listProjectWork", "listWork", "putWork", "patchWork"),
		"item_hold":          entitydocs.Domain("getWorkQueue"),
		"work_queue":         entitydocs.Domain("getWorkQueue"),
		"work_queue_setting": entitydocs.Domain("getWorkQueue", "setWorkQueue"),
		"worker_by_hand":     entitydocs.Domain("listWorkers", "createWorker", "endWorker"),
		"worker_transition":  entitydocs.Domain("listWorkers", "transitionWorker", "getWorkQueue"),
		"audit_entry":        entitydocs.Domain("getWorkAudit"),
		"orphaned_work":      entitydocs.Domain("listOrphanedWork", "listAllOrphanedWork"),
		"orphaned_work_issue": entitydocs.Technical("The one open issue of each project about its orphaned work, " +
			"so that there is never a second; the issue itself is a work item"),
		// ideas (legacy pitches retired by qits-6096; tables retained for existing data and rollback safety)
		"idea": entitydocs.Domain("listIdeas", "getIdea", "createIdea", "patchIdea", "archiveIdea", "unarchiveIdea"),
		"idea_number_sequence": entitydocs.Technical("The next number of each project's idea logical ids; " +
			"an idea's qualifiedId shows the number it took"),
		"pitch":         entitydocs.Technical("Retired legacy UI Builder pitches (qits-6096); table retained for existing data and rollback safety"),
		"pitch_version": entitydocs.Technical("Retired legacy UI Builder pitch versions (qits-6096); table retained for existing data and rollback safety"),
		// dossiers
		"dossier_page": entitydocs.Domain("listWorkDossier", "getWorkDossierPage", "createWorkDossierPage",
			"putWorkDossierPage", "moveWorkDossierPage", "deleteWorkDossierPage"),
		"dossier_asset":           entitydocs.Domain("listWorkDossierAssets", "getWorkDossierAssetContent", "inlineWorkDossierAsset"),
		"dossier_page_asset":      entitydocs.Domain("listWorkDossierAssets"),
		"dossier_page_attachment": entitydocs.Domain("listWorkDossierAssets"),
		// the image store
		"image": entitydocs.Domain("addImage", "getImage", "getImageContent", "deleteImage"),
		// agent configuration
		"agent_surface_configuration":           entitydocs.Technical("Retired runtime agent surface overrides (qits-6154); table retained for existing data and rollback safety"),
		"agent_surface_configuration_revision":  entitydocs.Technical("Retired runtime agent surface overrides (qits-6154); table retained for existing data and rollback safety"),
		"agent_surface_mcp_attachment":          entitydocs.Technical("Retired runtime agent surface overrides (qits-6154); table retained for existing data and rollback safety"),
		"agent_surface_external_mcp_attachment": entitydocs.Technical("Retired runtime agent surface overrides (qits-6154); table retained for existing data and rollback safety"),
		"agent_mcp_catalog_entry":               entitydocs.Domain("listAgentMcpCatalog", "getAgentMcpCatalogEntry", "saveAgentMcpCatalogEntry", "getAgentConfiguration", "getAgentConfigurationDocument"),
		"agent_mcp_credential":                  entitydocs.Domain("listAgentMcpCredentials", "setAgentMcpCredential"),
		"agent_harness_capability":              entitydocs.Domain("getAgentCapabilities"),
		// refinement rooms
		"refinement": entitydocs.Domain("listProjectRefinements", "listRefinements", "getRefinement", "getWorkRefinement",
			"startWorkRefinement", "ensureRefinementSession"),
		"refinement_design": entitydocs.Domain("listRefinementDesigns", "getRefinementDesign", "addRefinementDesign",
			"updateRefinementDesign"),
		"refinement_prompt_attachment": entitydocs.Domain("listRefinementPromptAttachments", "addRefinementPromptAttachment",
			"replaceRefinementPromptAttachment", "getRefinementPromptAttachmentContent"),
		"refinement_prompt_draft": entitydocs.Domain("getRefinementPromptDraft", "saveRefinementPromptDraft"),
		// the desk
		"front_desk": entitydocs.Domain("startAgent", "promptFrontDesk", "getFrontDeskLastAnswer",
			"getFrontDeskConversation", "requestNewFrontDeskConversation", "cancelNewFrontDeskConversation", "chooseFrontDeskHarness", "setNamedAgentHarness"),
		"front_desk_harness_config": entitydocs.Domain("getFrontDeskConversation", "requestNewFrontDeskConversation",
			"cancelNewFrontDeskConversation", "chooseFrontDeskHarness"),
		"named_agent": entitydocs.Domain("listAgents", "startAgent", "promptAgent", "getAgentLastAnswer", "setNamedAgentHarness"),
		"runner_agent": entitydocs.Technical("Who the project agents are that qits-workspaces runs, as it last " +
			"reported them; listAgents shows their state"),
		"desk_trigger_window": entitydocs.Domain("listDeskTriggerMessages"),
		"desk_trigger_event":  entitydocs.Domain("listDeskTriggerMessages"),
	},
}

// TestEntityDiagram keeps docs/database/projects.md current.
func TestEntityDiagram(t *testing.T) {
	o := entityDocs
	o.DSN = pgtest.DSN(t)
	entitydocs.CheckDiagrams(t, o)
}

// TestEntityExposure keeps docs/entities.json current and every table marked.
func TestEntityExposure(t *testing.T) {
	o := entityDocs
	o.DSN = pgtest.DSN(t)
	entitydocs.CheckExposure(t, o)
}
