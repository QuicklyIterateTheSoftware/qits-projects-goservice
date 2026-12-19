package contracts_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
)

// served are the operations this service serves, all of docs/openapi.yml: the golden masters
// replayed, the consumers' pacts verified. The consumers' pacts for the Java service name more
// operations; their interactions are left out by design and counted.
var served = []string{
	// qits-3396: dispatch and the agent's waits.
	"dispatchWork", "getWorkDispatch", "reportWorkAgentWaiting",
	// qits-3395: the desk, its triggers and the named agents.
	"getFrontDesk", "stopFrontDesk", "deleteFrontDesk", "ensureFrontDesk",
	"promptFrontDesk", "getFrontDeskLastAnswer", "listAgents", "promptAgent",
	"startAgent", "getAgentLastAnswer", "listLaunchPins", "listDeskTriggerMessages",
	// qits-3390: projects, the reconcile, the guide.
	"createProject", "getProject", "listProjects", "updateProject",
	"reconcileProject", "deleteProject", "streamProjectEvents",
	"getDevelopmentGuide", "listDevelopmentGuideVariants",
	// qits-3391: work.
	"listProjectWorkWorkspaces", "listWorkWorkspaces", "listProjectWork",
	"listProjectWorkBriefs", "listWorkArchetypes", "getWorkArchetypeSchema",
	"getWorkAudit", "listWorkChildren", "createWorkChild", "listWorkComments",
	"addWorkComment", "editWorkComment", "deleteWorkComment", "getWork",
	"createWork", "putWork", "patchWork", "reprioritizeWork",
	"transitionWork", "setWorkStatus", "setWorkBlocked", "deleteWork",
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
	"getAgentCapabilities", "reportAgentCapabilities",
	// qits-3394: the agent configuration document.
	"getAgentConfiguration", "getAgentConfigurationDocument",
	// qits-3394: a project's agent configuration repository, behind the repository stub.
	"ensureAgentConfigRepository",
	// qits-3393: refinement rooms.
	"listProjectRefinements", "getRefinement", "ensureRefinementSession",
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
}

// offThread are the events this service publishes off the request, as the Java service did: when
// one lands is not fixed, so the recordings leave them out.
var offThread = map[string]bool{"RefinementRoomChanged": true, "NamedAgentStateChanged": true}

// TestGoldenMasters keeps this service's golden masters current (golden-masters/, published as
// qits-projects-goservice-golden-masters): each recorded request, as the recorded caller, against a
// fresh backend in the interaction's provider state (states_test.go), the answer and the events it
// published held to the recording. The set started as the Java service's recordings of the served
// operations (qits-3398). With QITS_GOLDEN_UPDATE=true the answers and the index's publishes are
// written again from this service's run.
func TestGoldenMasters(t *testing.T) {
	var current *backend
	contracts.CheckGoldenMasters(t, contracts.GoldenOptions{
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
		Published: func() []string {
			bus := current.env.Bus
			names := bus.Names()
			bus.Reset()
			out := []string{}
			for _, name := range names {
				if !offThread[name] {
					out = append(out, name)
				}
			}
			return out
		},
		VolatileParams: []string{
			// A named agent's bearer: the recording holds "Bearer contract-ui-builder", the Java
			// service's fixed token; this service's idp mints a JWT per run.
			"authorization",
		},
	})
}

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
