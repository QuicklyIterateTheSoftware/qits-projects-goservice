package contracts_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	goldenmasters "qits.wohlben.eu/qits-projects-golden-masters"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
)

// served are the operations this service serves: the golden masters replayed, the consumers'
// pacts verified. An operation is added here on purpose, when it is served; every other
// operation's interactions are left out by design and counted.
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
	"getAgentConfiguration",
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

// offThread are the events Java publishes off the request's thread, so its recorder never saw
// them: this service publishes them off the request too, and the replay leaves them out.
var offThread = map[string]bool{"RefinementRoomChanged": true, "NamedAgentStateChanged": true}

// TestGoldenMasters replays the Java service's golden masters (qits-projects-service
// golden-masters/, published as the Go module qits-projects-golden-masters) of every served
// operation: each recorded request, as the recorded caller, against a fresh backend in the
// interaction's provider state (states_test.go), the answer and the publishes held to the
// recording.
func TestGoldenMasters(t *testing.T) {
	var current *backend
	contracts.CheckGoldenMasters(t, contracts.GoldenOptions{
		FS:         movedForward(t, goldenmasters.FS),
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
			// A named agent's bearer: Java records "Bearer contract-ui-builder", a fixed token of its
			// fake idp; this service's idp mints a JWT per run.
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
		raw, err := fs.ReadFile(goldenmasters.FS, "golden-masters/index.json")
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

// movedTexts are the shipped texts this service changed after the Java service, which is retired
// and records no more, recorded its golden masters: each pair is the file under
// internal/agentdefaults/texts that keeps Java's text as a previous one, and the file of the text
// shipped now. qits-3967 moved the guides and the delivery desk's brief off the removed `qits ci`
// commands.
var movedTexts = [][2]string{
	{"DevelopmentGuideDefaults/QITS_3967_PREVIOUS_WORKSTATION_GUIDE.txt", "DevelopmentGuideDefaults/WORKSTATION_GUIDE.txt"},
	{"DevelopmentGuideDefaults/QITS_3967_PREVIOUS_DEVELOPMENT_FLOW.txt", "DevelopmentGuideDefaults/DEVELOPMENT_FLOW.txt"},
	{"DevelopmentGuideDefaults/QITS_3967_DESK_GUIDE.txt", "DevelopmentGuideDefaults/DESK_GUIDE.txt"},
	{"DevelopmentGuideDefaults/QITS_3967_PREVIOUS_PROJECT_AGENT_GUIDE.txt", "DevelopmentGuideDefaults/PROJECT_AGENT_GUIDE.txt"},
	{"AgentSurfaceDefaults/QITS_3967_PRE_DELIVERY_DESK_PROMPT.txt", "AgentSurfaceDefaults/DELIVERY_DESK_PROMPT.txt"},
}

// movedForward is the golden masters with every string that holds one of movedTexts' Java texts
// holding the text shipped now instead, and a guide's hash recomputed for its new markdown. Every
// other byte of the recordings is replayed as Java recorded it.
func movedForward(t testing.TB, golden fs.FS) fs.FS {
	t.Helper()
	var pairs [][2]string
	for _, m := range movedTexts {
		var texts [2]string
		for i, name := range m {
			raw, err := os.ReadFile(path.Join("..", "agentdefaults", "texts", name))
			if err != nil {
				t.Fatal(err)
			}
			texts[i] = string(raw)
		}
		pairs = append(pairs, texts)
	}
	out := fstest.MapFS{}
	err := fs.WalkDir(golden, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(golden, name)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".json") {
			raw = moveTexts(t, name, raw, pairs)
		}
		out[name] = &fstest.MapFile{Data: raw}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// moveTexts is one recording with pairs moved forward; a recording that holds none is returned as
// it is, byte for byte.
func moveTexts(t testing.TB, name string, raw []byte, pairs [][2]string) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return raw
	}
	moved := false
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			for _, p := range pairs {
				if strings.Contains(v, p[0]) {
					v, moved = strings.ReplaceAll(v, p[0], p[1]), true
				}
			}
			return v
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
			return v
		case map[string]any:
			before, isGuide := v["markdown"].(string)
			for k := range v {
				v[k] = walk(v[k])
			}
			if after, ok := v["markdown"].(string); isGuide && ok && after != before {
				if _, ok := v["hash"].(string); ok {
					v["hash"] = guide.Hash(after)
				}
			}
			return v
		}
		return v
	}
	doc = walk(doc)
	if !moved {
		return raw
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return buf.Bytes()
}
