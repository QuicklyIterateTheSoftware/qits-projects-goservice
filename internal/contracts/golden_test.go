package contracts_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	goldenmasters "qits.wohlben.eu/qits-projects-golden-masters"
)

// The golden masters are the Java service's (qits-projects-service golden-masters/, published as
// the Go module qits-projects-golden-masters). This replays the ones of the operations this
// service serves: each recorded request, as the recorded caller, against this service in the
// interaction's provider state (states_test.go); the answer frozen as the Java recorder's Freezer
// freezes it and compared with the recorded file, key order included; and the events the request
// published compared with the recorded publishes.
//
// contracts.CheckGoldenMasters cannot do it: it has no operation filter, and its freezer is not
// this recorder's (sticky param numbers, unique tokens, frozen keys).

// replayed are the operations this service serves, and so replays. An operation is added here on
// purpose, when it is served; every other operation's interactions are skipped by design and
// counted.
var replayed = map[string]bool{
	// qits-3396: dispatch and the agent's waits.
	"dispatchWork": true, "getWorkDispatch": true, "reportWorkAgentWaiting": true,
	// qits-3395: the desk, its triggers and the named agents.
	"getFrontDesk": true, "stopFrontDesk": true, "deleteFrontDesk": true, "ensureFrontDesk": true,
	"promptFrontDesk": true, "getFrontDeskLastAnswer": true, "listAgents": true, "promptAgent": true,
	"startAgent": true, "getAgentLastAnswer": true, "listLaunchPins": true, "listDeskTriggerMessages": true,
	// qits-3390: projects, the reconcile, the guide.
	"createProject": true, "getProject": true, "listProjects": true, "updateProject": true,
	"reconcileProject": true, "deleteProject": true, "streamProjectEvents": true,
	"getDevelopmentGuide": true, "listDevelopmentGuideVariants": true,
	// qits-3391: work.
	"listProjectWorkWorkspaces": true, "listWorkWorkspaces": true, "listProjectWork": true,
	"listProjectWorkBriefs": true, "listWorkArchetypes": true, "getWorkArchetypeSchema": true,
	"getWorkAudit": true, "listWorkChildren": true, "createWorkChild": true, "listWorkComments": true,
	"addWorkComment": true, "editWorkComment": true, "deleteWorkComment": true, "getWork": true,
	"createWork": true, "putWork": true, "patchWork": true, "reprioritizeWork": true,
	"transitionWork": true, "setWorkStatus": true, "setWorkBlocked": true, "deleteWork": true,
	// qits-3392: ideas.
	"listIdeas": true, "getIdea": true, "createIdea": true, "patchIdea": true, "reprioritizeIdea": true,
	"archiveIdea": true, "unarchiveIdea": true,
	// qits-3392: pitches.
	"listPitches": true, "getPitch": true, "getPitchVersion": true, "createPitch": true, "addPitchVersion": true,
	"archivePitch": true,
	// qits-3392: dossiers.
	"listWorkDossier": true, "createWorkDossierPage": true, "getWorkDossierPage": true, "putWorkDossierPage": true,
	"moveWorkDossierPage": true, "deleteWorkDossierPage": true, "listWorkDossierAssets": true,
	"getWorkDossierAssetContent": true, "inlineWorkDossierAsset": true,
	// qits-3394: agent surfaces.
	"listAgentSurfaces": true, "getAgentSurface": true, "updateAgentSurface": true, "listAgentSurfaceRevisions": true,
	// qits-3394: the MCP catalog and its credentials.
	"listAgentMcpCatalog": true, "getAgentMcpCatalogEntry": true, "saveAgentMcpCatalogEntry": true,
	"deleteAgentMcpCatalogEntry": true, "listAgentMcpCredentials": true, "setAgentMcpCredential": true,
	"deleteAgentMcpCredential": true,
	// qits-3394: the harness capabilities.
	"getAgentCapabilities": true, "reportAgentCapabilities": true,
	// qits-3394: the agent configuration document.
	"getAgentConfiguration": true,
	// qits-3394: a project's agent configuration repository, behind the repository stub.
	"ensureAgentConfigRepository": true,
	// qits-3393: refinement rooms.
	"listProjectRefinements": true, "getRefinement": true, "ensureRefinementSession": true,
	"stopRefinementSession": true, "ensureRefinementContainer": true, "discardRefinement": true,
	"streamRefinementEvents": true, "startWorkRefinement": true, "getWorkRefinement": true,
	"listRefinementDesigns": true, "addRefinementDesign": true, "getRefinementDesign": true,
	"updateRefinementDesign": true, "deleteRefinementDesign": true,
	"listRefinementPromptAttachments": true, "addRefinementPromptAttachment": true,
	"replaceRefinementPromptAttachment": true, "getRefinementPromptAttachmentContent": true,
	"deleteRefinementPromptAttachment": true,
	"getRefinementPromptDraft":         true, "saveRefinementPromptDraft": true, "deleteRefinementPromptDraft": true,
}

// offThread are the events Java publishes off the request's thread, so its recorder never saw
// them: this service publishes them off the request too, and the replay leaves them out.
var offThread = map[string]bool{"RefinementRoomChanged": true, "NamedAgentStateChanged": true}

// goldenOp is one recorded interaction of the index.
type goldenOp struct {
	OperationID string            `json:"operationId"`
	Method      string            `json:"method"`
	Path        string            `json:"path"`
	Query       map[string]any    `json:"query"`
	Headers     map[string]string `json:"headers"`
	Body        json.RawMessage   `json:"body"`
	Status      int               `json:"status"`
	File        *string           `json:"file"`
	// ResponseHeaders are recorded for an answer that is no JSON, in place of a file.
	ResponseHeaders map[string]string `json:"responseHeaders"`
	Publishes       []string          `json:"publishes"`
	Frozen          struct {
		ListFilteredTo *string `json:"listFilteredTo"`
	} `json:"frozen"`
}

type goldenState struct {
	Name       string            `json:"name"`
	Slug       string            `json:"slug"`
	Params     map[string]string `json:"params"`
	Operations []goldenOp        `json:"operations"`
}

func goldenIndex(t *testing.T) []goldenState {
	t.Helper()
	raw, err := fs.ReadFile(goldenmasters.FS, "golden-masters/index.json")
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		Provider string        `json:"provider"`
		States   []goldenState `json:"states"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	if index.Provider != "qits-projects" {
		t.Fatalf("the golden masters are %q's, not qits-projects'", index.Provider)
	}
	return index.States
}

// TestGoldenMasters replays the Java service's golden masters of every served operation.
func TestGoldenMasters(t *testing.T) {
	ran, skipped := 0, 0
	seen := map[string]bool{}
	for _, state := range goldenIndex(t) {
		for _, op := range state.Operations {
			if !replayed[op.OperationID] {
				skipped++
				continue
			}
			ran++
			seen[op.OperationID] = true
			t.Run(state.Slug+"/"+op.OperationID, func(t *testing.T) {
				setup, ok := stateSetups[state.Slug]
				if !ok {
					t.Fatalf("no Go seed for the provider state %q", state.Name)
				}
				b := newBackend(t)
				seeded := setup(t, b, state.Name)
				replay(t, b, state, seeded, op)
			})
		}
	}
	for op := range replayed {
		if !seen[op] {
			t.Errorf("%s is served but no golden master records it", op)
		}
	}
	t.Logf("%d recorded interactions replayed; %d skipped by design (their operations are not served yet)", ran, skipped)
}

var (
	pathParam = regexp.MustCompile(`\{([^}]+)\}`)
	bodyParam = regexp.MustCompile(`"\{([A-Za-z][A-Za-z0-9]*)\}"`)
)

// expand fills a template's {param}s; a body's are quoted JSON strings.
func expand(t *testing.T, template string, params map[string]string, body bool) string {
	t.Helper()
	re := pathParam
	if body {
		re = bodyParam
	}
	return re.ReplaceAllStringFunc(template, func(m string) string {
		name := re.FindStringSubmatch(m)[1]
		v, ok := params[name]
		if !ok {
			t.Fatalf("%s names {%s}, which the state does not return", template, name)
		}
		if body {
			raw, _ := json.Marshal(v)
			return string(raw)
		}
		return v
	})
}

func replay(t *testing.T, b *backend, state goldenState, seeded seeded, op goldenOp) {
	t.Helper()
	target := b.env.URL + expand(t, op.Path, seeded.params, false)
	if len(op.Query) > 0 {
		q := url.Values{}
		for name, v := range op.Query {
			q.Add(name, expand(t, fmt.Sprint(v), seeded.params, false))
		}
		target += "?" + q.Encode()
	}
	var body io.Reader
	if len(op.Body) > 0 && string(op.Body) != "null" {
		body = strings.NewReader(expand(t, string(op.Body), seeded.params, true))
	}
	req, err := http.NewRequestWithContext(t.Context(), op.Method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The recorded caller: the person "dev" with qits:admin and qits:system.
	req.Header.Set("Authorization", "Bearer "+b.consumer)
	// A recorded header, its parameters the state's: an Authorization replaces the consumer's.
	for name, v := range op.Headers {
		req.Header.Set(name, expand(t, v, seeded.params, false))
	}
	b.env.Bus.Reset()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := io.ReadAll(res.Body)
	res.Body.Close()
	published := []string{}
	for _, name := range b.env.Bus.Names() {
		if !offThread[name] {
			published = append(published, name)
		}
	}
	if res.StatusCode != op.Status {
		t.Fatalf("%s %s in the state %q answered %d, the golden master records %d: %s", op.Method, op.Path, state.Name,
			res.StatusCode, op.Status, answer)
	}
	if got, want := eventNames(published), eventNames(op.Publishes); !slices.Equal(got, want) {
		t.Errorf("%s published %v, the golden master records %v", op.OperationID, got, want)
	}
	if op.File == nil && len(op.ResponseHeaders) > 0 {
		for name, want := range op.ResponseHeaders {
			if got := res.Header.Get(name); got != want {
				t.Errorf("%s answers %s %q, the golden master records %q", op.OperationID, name, got, want)
			}
		}
		return
	}
	if op.File == nil {
		t.Fatalf("%s records no file", op.OperationID)
	}
	committed, err := fs.ReadFile(goldenmasters.FS, "golden-masters/"+*op.File)
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if len(bytes.TrimSpace(answer)) != 0 {
		got = decodeOrdered(t, answer)
	}
	if op.Frozen.ListFilteredTo != nil {
		got = filterTo(t, got, *op.Frozen.ListFilteredTo, seeded.params)
	}
	got = newFreezer(seeded, state.Params).freeze(got, "")
	want := decodeOrdered(t, committed)
	if g, w := render(got), render(want); g != w {
		t.Fatalf("%s in the state %q answers, frozen, not what the golden master %s records:\n%s", op.OperationID, state.Name,
			*op.File, difference(g, w))
	}
}

// difference shows where two renderings part: the lines around the first that differs.
func difference(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	at := 0
	for at < len(g) && at < len(w) && g[at] == w[at] {
		at++
	}
	window := func(lines []string) string {
		from, to := max(0, at-8), min(len(lines), at+8)
		return strings.Join(lines[from:to], "\n")
	}
	return fmt.Sprintf("from line %d, the answer:\n%s\nthe golden master:\n%s", at+1, window(g), window(w))
}

// eventNames are names sorted and without repeats, as the index records them.
func eventNames(names []string) []string {
	out := []string{}
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// ordered is a JSON object with its keys in their order.
type ordered struct {
	keys []string
	vals map[string]any
}

func decodeOrdered(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		t.Fatalf("no JSON (%v): %s", err, raw)
	}
	return v
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	if d == '[' {
		list := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	}
	o := &ordered{vals: map[string]any{}}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err
		}
		v, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		o.keys = append(o.keys, k.(string))
		o.vals[k.(string)] = v
	}
	_, err = dec.Token()
	return o, err
}

// render is v as indented JSON, keys in order.
func render(v any) string {
	var b strings.Builder
	var walk func(v any, indent string)
	walk = func(v any, indent string) {
		switch t := v.(type) {
		case *ordered:
			if len(t.keys) == 0 {
				b.WriteString("{}")
				return
			}
			b.WriteString("{\n")
			for i, k := range t.keys {
				kb, _ := json.Marshal(k)
				b.WriteString(indent + "  " + string(kb) + ": ")
				walk(t.vals[k], indent+"  ")
				if i < len(t.keys)-1 {
					b.WriteString(",")
				}
				b.WriteString("\n")
			}
			b.WriteString(indent + "}")
		case []any:
			if len(t) == 0 {
				b.WriteString("[]")
				return
			}
			b.WriteString("[\n")
			for i, e := range t {
				b.WriteString(indent + "  ")
				walk(e, indent+"  ")
				if i < len(t)-1 {
					b.WriteString(",")
				}
				b.WriteString("\n")
			}
			b.WriteString(indent + "]")
		default:
			raw, _ := json.Marshal(t)
			b.Write(raw)
		}
	}
	walk(v, "")
	return b.String()
}

var (
	uuidPattern    = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	wholeUUID      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	frozenUUID     = regexp.MustCompile(`^00000000-0000-4000-8000-[0-9a-f]{12}$`)
	instantPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})`)
	wholeInstant   = regexp.MustCompile(`^` + instantPattern.String() + `$`)
)

const frozenInstant = "2026-01-01T00:00:00Z"

// The answer is compared exactly, frozen.strings included: the strings Java froze (a qualified
// id holding the slug's token, a message holding an id) freeze here the same way.

// freezer is the Java recorder's Freezer (qits-projects-service contracts/Freezer): a state's
// params keep the number the committed index gives them, every other UUID takes the next number
// above the highest one taken, by first appearance (inside text too); every instant becomes
// 2026-01-01T00:00:00Z, inside text too; a state's unique token becomes an 8-digit hex counter by
// first appearance, in values and in member names.
type freezer struct {
	ids     map[string]string
	highest int
	tokens  []string
	frozen  map[string]string
}

func frozenID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", n) }

func newFreezer(s seeded, committed map[string]string) *freezer {
	f := &freezer{ids: map[string]string{}, tokens: s.tokens, frozen: map[string]string{}}
	names := make([]string, 0, len(s.params))
	for k := range s.params {
		names = append(names, k)
	}
	sort.Strings(names)
	taken := map[string]bool{}
	for _, k := range names {
		v := s.params[k]
		if !wholeUUID.MatchString(v) {
			continue
		}
		c := committed[k]
		if !frozenUUID.MatchString(c) {
			continue
		}
		n, err := strconv.ParseInt(c[len(c)-12:], 16, 64)
		original := strings.ToLower(v)
		if err != nil || n <= 0 || f.ids[original] != "" || taken[frozenID(int(n))] {
			continue
		}
		f.ids[original] = frozenID(int(n))
		taken[frozenID(int(n))] = true
		f.highest = max(f.highest, int(n))
	}
	for _, k := range names {
		f.freezeIDs(s.params[k])
	}
	return f
}

func (f *freezer) freezeIDs(s string) string {
	return uuidPattern.ReplaceAllStringFunc(s, func(id string) string {
		id = strings.ToLower(id)
		if _, ok := f.ids[id]; !ok {
			f.highest++
			f.ids[id] = frozenID(f.highest)
		}
		return f.ids[id]
	})
}

// freezeTokens replaces each unique token in one left-to-right pass.
func (f *freezer) freezeTokens(s string) string {
	var out strings.Builder
	from := 0
	for {
		at, earliest := -1, ""
		for _, tok := range f.tokens {
			if i := strings.Index(s[from:], tok); i >= 0 && (at < 0 || from+i < at) {
				at, earliest = from+i, tok
			}
		}
		if at < 0 {
			out.WriteString(s[from:])
			return out.String()
		}
		if _, ok := f.frozen[earliest]; !ok {
			f.frozen[earliest] = fmt.Sprintf("%08x", len(f.frozen)+1)
		}
		out.WriteString(s[from:at] + f.frozen[earliest])
		from = at + len(earliest)
	}
}

func (f *freezer) freeze(v any, field string) any {
	switch t := v.(type) {
	case string:
		if wholeInstant.MatchString(t) {
			return frozenInstant
		}
		return instantPattern.ReplaceAllString(f.freezeTokens(f.freezeIDs(t)), frozenInstant)
	case []any:
		for i := range t {
			t[i] = f.freeze(t[i], field)
		}
	case *ordered:
		out := &ordered{vals: map[string]any{}}
		for _, k := range t.keys {
			fk := f.freezeTokens(k)
			out.keys = append(out.keys, fk)
			out.vals[fk] = f.freeze(t.vals[k], k)
		}
		return out
	}
	return v
}

// segments splits a $.a.b path into keys.
func segments(path string) []string {
	var out []string
	for _, part := range strings.Split(strings.TrimPrefix(path, "$."), ".") {
		name, rest, _ := strings.Cut(part, "[")
		out = append(out, name)
		for rest != "" {
			out = append(out, "*")
			_, rest, _ = strings.Cut(rest, "[")
		}
	}
	return out
}

// filterTo keeps, in the array at a $.a.b path, the entries naming one of the state's param
// values: the rows the state made, as the Java recorder filtered them.
func filterTo(t *testing.T, v any, path string, params map[string]string) any {
	t.Helper()
	keys := segments(path)
	node := v
	for _, k := range keys[:len(keys)-1] {
		o, ok := node.(*ordered)
		if !ok {
			t.Fatalf("listFilteredTo %s leads to no array", path)
		}
		node = o.vals[k]
	}
	o, ok := node.(*ordered)
	if !ok {
		t.Fatalf("listFilteredTo %s leads to no array", path)
	}
	list, _ := o.vals[keys[len(keys)-1]].([]any)
	kept := []any{}
	for _, e := range list {
		raw, _ := json.Marshal(compact(e))
		for _, p := range params {
			if strings.Contains(string(raw), p) {
				kept = append(kept, e)
				break
			}
		}
	}
	o.vals[keys[len(keys)-1]] = kept
	return v
}

// compact is v as plain Go values, for a text search.
func compact(v any) any {
	switch t := v.(type) {
	case *ordered:
		m := map[string]any{}
		for _, k := range t.keys {
			m[k] = compact(t.vals[k])
		}
		return m
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = compact(e)
		}
		return out
	}
	return v
}
