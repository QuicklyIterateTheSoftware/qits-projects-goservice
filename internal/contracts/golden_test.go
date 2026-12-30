package contracts_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// served are the operations this service serves, all of docs/openapi.yml: the golden masters
// replayed, the consumers' pacts verified. The consumers' pacts for the Java service name more
// operations; their interactions are left out by design and counted.
var served = []string{
	// qits-3396: the agent's waits.
	"reportWorkAgentWaiting",
	// qits-3395: the desk, its triggers and the named agents.
	"promptFrontDesk", "getFrontDeskLastAnswer", "listAgents", "promptAgent",
	"startAgent", "getAgentLastAnswer", "listLaunchPins", "listDeskTriggerMessages",
	// qits-5515: the message a desk without its conversation gets.
	"getDeskOpening",
	// qits-5513: the desk's conversation, and the request to replace it.
	"getFrontDeskConversation", "requestNewFrontDeskConversation", "cancelNewFrontDeskConversation",
	// qits-5859: the harness of its next one.
	"chooseFrontDeskHarness",
	// qits-3390: projects, the reconcile, the guide.
	"createProject", "getProject", "getProjectDelivery", "listProjects", "updateProject",
	"reconcileProject", "deleteProject", "streamProjectEvents",
	"getDevelopmentGuide", "listDevelopmentGuideVariants",
	// qits-3391: work.
	"listProjectWorkWorkspaces", "listWorkWorkspaces", "listProjectWork",
	"listProjectWorkBriefs", "listWorkArchetypes", "getWorkArchetypeSchema",
	"getWorkAudit", "listWorkChildren", "createWorkChild", "listWorkComments",
	"addWorkComment", "editWorkComment", "deleteWorkComment", "getWork",
	"createWork", "putWork", "patchWork", "reprioritizeWork",
	"transitionWork", "setWorkStatus", "setWorkBlocked", "giveUpWorkBranch", "sweepStaleBranches", "getWorkQueue", "setWorkQueue", "listWorkers", "createWorker", "endWorker", "transitionWorker", "deleteWork",
	// qits-3392: ideas.
	"listIdeas", "getIdea", "createIdea", "patchIdea", "reprioritizeIdea",
	"archiveIdea", "unarchiveIdea",
	// qits-3392: pitches.
	"listPitches", "getPitch", "getPitchVersion", "createPitch", "addPitchVersion",
	"archivePitch",
	// qits-3392: dossiers.
	"listWorkDossier", "createWorkDossierPage", "getWorkDossierPage", "putWorkDossierPage",
	"moveWorkDossierPage", "deleteWorkDossierPage", "listWorkDossierAssets",
	"getWorkDossierAssetContent", "inlineWorkDossierAsset",
	// qits-3394: agent surfaces.
	"listAgentSurfaces", "getAgentSurface", "updateAgentSurface", "listAgentSurfaceRevisions",
	// qits-3394: the MCP catalog and its credentials.
	"listAgentMcpCatalog", "getAgentMcpCatalogEntry", "saveAgentMcpCatalogEntry",
	"deleteAgentMcpCatalogEntry", "listAgentMcpCredentials", "setAgentMcpCredential",
	"deleteAgentMcpCredential",
	// qits-3394: the harness capabilities.
	"getAgentCapabilities",
	// qits-3394: the agent configuration document.
	"getAgentConfiguration", "getAgentConfigurationDocument",
	// qits-3393: refinement rooms.
	"listProjectRefinements", "listRefinements", "getRefinement", "ensureRefinementSession",
	"stopRefinementSession", "ensureRefinementContainer", "discardRefinement",
	"streamRefinementEvents", "startWorkRefinement", "getWorkRefinement",
	"listRefinementDesigns", "addRefinementDesign", "getRefinementDesign",
	"updateRefinementDesign", "deleteRefinementDesign",
	"listRefinementPromptAttachments", "addRefinementPromptAttachment",
	"replaceRefinementPromptAttachment", "getRefinementPromptAttachmentContent",
	"deleteRefinementPromptAttachment",
	"getRefinementPromptDraft", "saveRefinementPromptDraft", "deleteRefinementPromptDraft",
	// qits-3873: the wrapper-closings read.
	"listWrapperClosings",
	// qits-5603: the live stream.
	"streamLive",
	// qits-5036: the work whose holder is gone.
	"listOrphanedWork",
	// qits-5417: the work of all projects.
	"listWork",
	// qits-5414: open items per holder across all projects.
	"listWorkLoads",
	// qits-5892: the orphaned work and the wrapper closings of all projects.
	"listAllOrphanedWork", "listAllWrapperClosings",
	// qits-5210: the image store.
	"addImage", "getImage", "getImageContent", "deleteImage",
	// qits-5882: work item file attachments.
	"addWorkAttachment", "listWorkAttachments", "getWorkAttachment", "getWorkAttachmentContent", "deleteWorkAttachment",
}

// TestGoldenMasters keeps this service's golden masters current (golden-masters/, published as
// qits-projects-goservice-golden-masters): each recorded request, as the recorded caller, against a
// fresh backend in the interaction's provider state (states_test.go), the answer and the events it
// published, with their payloads (qits-5244), held to the recording. The set started as the Java
// service's recordings of the served operations (qits-3398). With QITS_GOLDEN_UPDATE=true the
// answers, the payloads and the index's publishes are written again from this service's run.
func TestGoldenMasters(t *testing.T) {
	contracts.CheckGoldenMasters(t, golden())
}

// golden is how the golden masters are replayed, for TestGoldenMasters and for a consumer's pact of
// an event (TestConsumerPacts). Every state has a backend, and so a bus, of its own.
func golden() contracts.GoldenOptions {
	var current *backend
	return contracts.GoldenOptions{
		Operations: served,
		State: func(t *testing.T, state string) contracts.GoldenState {
			setup := setupOf(t, state)
			current = newBackend(t)
			s := setup(t, current, state)
			return contracts.GoldenState{Params: anyParams(s.params), Tokens: s.tokens, BaseURL: current.env.URL}
		},
		// The recorded caller: the person dev with qits:admin and qits:system. A recorded
		// Authorization replaces it.
		Prepare: func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+current.consumer) },
		PublishedEvents: func() []contracts.PublishedEvent {
			var out []contracts.PublishedEvent
			for _, e := range current.env.Bus.Take() {
				out = append(out, contracts.PublishedEvent{Name: e.Name, Payload: e.Payload})
			}
			return out
		},
		VolatileParams: []string{
			// The bearers of a named agent, a person and a work item's agent: the recordings hold
			// "Bearer contract-<who>", the first of them the Java service's fixed token; this
			// service's idp mints a JWT per run.
			"authorization", "agentAuthorization",
		},
	}
}

// TestRoles holds the roles docs/openapi.yml names to the running service: every operation refuses a
// caller without them, and each named role alone sends the recorded request. The states are the golden
// masters', in an environment of their own. A caller's token names the state's project, because an
// agent, the desk and a desk-admin act only in their own.
func TestRoles(t *testing.T) {
	probed := newBackend(t)
	current, project := probed, ""
	contracts.CheckRoles(t, contracts.RolesOptions{
		Golden: contracts.GoldenOptions{
			BaseURL:    probed.env.URL,
			Operations: served,
			State: func(t *testing.T, state string) contracts.GoldenState {
				setup := setupOf(t, state)
				current = newBackend(t)
				t.Cleanup(func() { current, project = probed, "" }) // the next operation's refusals ask probed again
				s := setup(t, current, state)
				project = s.params["projectId"]
				return contracts.GoldenState{Params: anyParams(s.params), Tokens: s.tokens, BaseURL: current.env.URL}
			},
		},
		Authorization: func(t *testing.T, roles ...string) string {
			return "Bearer " + current.env.Idp.MintClaims(t, map[string]any{caller.ClaimProject: project}, roles...)
		},
		Exceptions: finerRules,
	})
}

// finerRules are the rules the handlers hold beside the roles, by operation and caller; the
// document's 403s state them. The golden masters record the callers these operations accept.
var finerRules = func() map[string]string {
	out := map[string]string{
		"createProject qits:desk":   "of the desks only the platform's creates projects; the recorded state has no platform project",
		"deleteWork qits:agent":     "an agent deletes only a feature or a task; the recorded item is a ticket",
		"setWorkStatus qits:system": "a platform service moves no epic; the recorded item is one",
	}
	for _, rule := range []struct {
		operation, why string
		callers        []string
	}{
		{"createPitch", "only a named agent pitches", []string{caller.Admin, caller.AdminAgent, caller.DeskAdmin, caller.Desk, caller.Agent, caller.System}},
		{"addPitchVersion", "only the pitch's agent adds a version", []string{caller.Admin, caller.AdminAgent, caller.DeskAdmin, caller.Desk, caller.Agent, caller.System}},
		{"setWorkQueue", "of the desks only the platform's; the recorded state has no platform project", []string{caller.DeskAdmin}},
		{"createWorker", "of the desks only the platform's; the recorded state has no platform project", []string{caller.DeskAdmin}},
		{"endWorker", "of the desks only the platform's; the recorded state has no platform project", []string{caller.DeskAdmin}},
		{"transitionWorker", "of the desks only the platform's; the recorded state has no platform project", []string{caller.DeskAdmin}},
		{"archivePitch", "only the pitch's agent archives it without an admin's role", []string{caller.Desk, caller.Agent, caller.System}},
		{"editWorkComment", "only the comment's author edits it", []string{caller.Admin, caller.AdminAgent, caller.DeskAdmin, caller.Agent}},
		{"giveUpWorkBranch", "only an admin, the item's agent and its project's desk give up a branch; nobody holds the recorded item",
			[]string{caller.Agent}},
		{"deleteImage", "only the image's uploader and an admin delete it; the recorded image is the seeder's",
			[]string{caller.DeskAdmin, caller.Desk, caller.Agent}},
	} {
		for _, role := range rule.callers {
			out[rule.operation+" "+role] = rule.why
		}
	}
	return out
}()

// setupOf is the set-up of the provider state named state, as the golden-masters index and the
// pacts name it; the set-ups are keyed by the index's slug.
func setupOf(t testing.TB, state string) stateSetup {
	t.Helper()
	slug, ok := stateSlugs(t)[state]
	if !ok {
		t.Fatalf("the golden-masters index records no provider state %q", state)
	}
	setup, ok := stateSetups[slug]
	if !ok {
		t.Fatalf("no Go seed for the provider state %q (%s)", state, slug)
	}
	return setup
}

var (
	slugsOnce sync.Once
	slugs     map[string]string
	slugsErr  error
)

// stateSlugs are the index's state slugs by state name.
func stateSlugs(t testing.TB) map[string]string {
	t.Helper()
	slugsOnce.Do(func() {
		raw, err := os.ReadFile(filepath.Join(contracts.RepositoryRoot("."), "golden-masters", "index.json"))
		if err != nil {
			slugsErr = err
			return
		}
		var index struct {
			States []struct {
				Name string `json:"name"`
				Slug string `json:"slug"`
			} `json:"states"`
		}
		if slugsErr = json.Unmarshal(raw, &index); slugsErr != nil {
			return
		}
		slugs = map[string]string{}
		for _, s := range index.States {
			slugs[s.Name] = s.Slug
		}
	})
	if slugsErr != nil {
		t.Fatalf("reading the golden-masters index: %v", slugsErr)
	}
	return slugs
}

// anyParams are a state's params as the library takes them.
func anyParams(params map[string]string) map[string]any {
	out := make(map[string]any, len(params))
	for k, v := range params {
		out[k] = v
	}
	return out
}
