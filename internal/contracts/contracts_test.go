// Package contracts_test holds this service to the platform's contract
// tooling (qits-integrations-golib contracts): the consumers' published pacts,
// its golden masters (golden-masters/, golden_test.go), the OpenAPI document,
// the entity docs, this service's own consumer pacts and the call guard. The service declares; the library does the work.
package contracts_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/pact-foundation/pact-go/v2/models"
	"github.com/pact-foundation/pact-go/v2/provider"
	"gopkg.in/yaml.v3"
	certificatesgoldenmasters "qits.wohlben.eu/qits-certificates-golden-masters"
	eventsgoldenmasters "qits.wohlben.eu/qits-events-golden-masters"
	"qits.wohlben.eu/qits-eventstream-golib"
	idpgoldenmasters "qits.wohlben.eu/qits-idp-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-integrations-golib/tlscert"
	"qits.wohlben.eu/qits-projects-goservice/docs"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	internalcert "qits.wohlben.eu/qits-projects-goservice/internal/certificate"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

func TestMain(m *testing.M) {
	contracts.RoleFindingsFail = true
	testkit.Main(m)
}

// TestConsumerPacts verifies the pacts the consumers PUBLISHED for this service: every deployed
// and rollback version, the interactions of the served operations only. A consumer names this
// service contracts.provider of .config/qits/release.yml, qits-projects-goservice, or, until it has
// moved, a name in contracts.former-providers: qits-projects-service, the Java service this one
// replaced. The pacts of every name are verified, so none goes unverified while the consumers move.
// The release's "fetch deployed pacts" step fetches them all into QITS_DEPLOYED_PACTS_DIR; without
// it, the signed-in qits CLI fetches them.
func TestConsumerPacts(t *testing.T) {
	providers := pactProviders(t)
	dirs, total := map[string]string{}, 0
	for _, name := range providers {
		dir := os.Getenv(contracts.DeployedPactsDirEnv)
		if dir == "" {
			dir = contracts.FetchDeployedPacts(t, name)
		}
		files, err := contracts.FindPacts(name, nil, dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Logf("no deployed consumer has a pact for %s", name)
			continue
		}
		dirs[name], total = dir, total+len(files)
	}
	if total == 0 {
		t.Fatalf("no deployed consumer has a pact for any of %v, so nothing is verified", providers)
	}
	f := newFront(t)
	// The verifier waits 10 s at most for a state; the first one starts the embedded Postgres,
	// which can take longer, so it starts here.
	if _, err := f.setUp(t, "no projects exist"); err != nil {
		t.Fatal(err)
	}
	handlers := models.StateHandlers{}
	for name := range stateSlugs(t) {
		handlers[name] = func(setUp bool, state models.ProviderState) (models.ProviderStateResponse, error) {
			if !setUp {
				return nil, nil
			}
			params, err := f.setUp(t, name)
			if err == nil {
				f.pin(state.Parameters, params)
			}
			return models.ProviderStateResponse(anyParams(params)), err
		}
	}
	for _, name := range providers {
		dir, ok := dirs[name]
		if !ok {
			continue
		}
		t.Run(name, func(t *testing.T) {
			contracts.Verify(t, contracts.Options{
				Provider:         name,
				DeployedPactsDir: dir,
				Required:         true,
				Operations:       served,
				// An event a consumer reads is published anew, by the recorded request.
				Golden: golden(),
				Request: provider.VerifyRequest{
					ProviderBaseURL: f.url,
					StateHandlers:   handlers,
					RequestFilter: func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							if f.prepare(w, r) {
								next.ServeHTTP(w, r)
							}
						})
					},
				},
			})
		})
	}
}

// pactProviders are the names the consumers' pacts may give this service: contracts.provider, then
// contracts.former-providers.
func pactProviders(t *testing.T) []string {
	t.Helper()
	root := contracts.RepositoryRoot(".")
	d, err := contracts.ReadDeclaration(root)
	if err != nil {
		t.Fatal(err)
	}
	if !d.ProviderDeclared {
		t.Fatalf("%s declares no contracts.provider", contracts.ReleaseConfig)
	}
	raw, err := os.ReadFile(filepath.Join(root, contracts.ReleaseConfig))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Contracts struct {
			FormerProviders []string `yaml:"former-providers"`
		} `yaml:"contracts"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return append([]string{d.Provider}, doc.Contracts.FormerProviders...)
}

// front is the provider at one address for the pact verifier, which takes one ProviderBaseURL:
// every provider state gets a fresh backend (states_test.go), and the front forwards to the
// current one.
type front struct {
	url     string
	mu      sync.Mutex
	current *backend
	proxy   http.Handler
	scope   *scope
	// pinned are the current state's params as the consumer pinned them (its examples), returned
	// as this run's state answered them.
	pinned, returned map[string]string
}

func newFront(t *testing.T) *front {
	t.Helper()
	f := &front{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		proxy := f.proxy
		f.mu.Unlock()
		if proxy == nil {
			http.Error(w, "no provider state is set up", http.StatusInternalServerError)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.scope != nil {
			f.scope.close()
		}
	})
	f.url = srv.URL
	return f
}

// TestRewriteBody holds the body rewrite to the Java provider's StateParamRequestBody.
func TestRewriteBody(t *testing.T) {
	pinned := map[string]string{"qualifiedId": "contract-00000001-1", "projectId": "00000000-0000-4000-8000-000000000001",
		"same": "kept"}
	returned := map[string]string{"qualifiedId": "contract-ab12cd34-1", "projectId": "real-project", "same": "kept",
		"anchor": "real-anchor"}
	for _, c := range []struct{ body, want string }{
		{`{"contract-00000001-1":{"title":"contract-00000001-1 is a ticket"}}`, `{"contract-ab12cd34-1":{"title":"contract-00000001-1 is a ticket"}}`},
		{`{"project":"{projectId}","below":"{anchor}","n":1.50}`, `{"below":"real-anchor","n":1.50,"project":"real-project"}`},
		{`{"project":"00000000-0000-4000-8000-000000000001","x":["{unknown}","kept"]}`, `{"project":"real-project","x":["{unknown}","kept"]}`},
		{`{"title":"nothing to swap"}`, ``},
		{`not json`, ``},
		{`"{projectId}"`, ``},
	} {
		got, err := rewriteBody([]byte(c.body), pinned, returned)
		if err != nil || string(got) != c.want {
			t.Errorf("rewriteBody(%s) = %s, %v; want %s", c.body, got, err, c.want)
		}
	}
	shared := map[string]string{"a": "pin", "b": "pin"}
	if _, err := rewriteBody([]byte(`{"x":"pin"}`), shared, map[string]string{"a": "one", "b": "two"}); err == nil {
		t.Error("a pinned example two params share, answered differently, is no error")
	}
}

// TestPrepareAgentPatch holds both the legacy deployed qits-workspaces-goservice pact
// (2026.1230.235515, without agentId in pinned params and with a ticketId-colliding UUID) and
// the canonical pact (with agentId and replacementAgentId rewritten via standard rewriteBody) to
// HTTP 200 against the provider state.
func TestPrepareAgentPatch(t *testing.T) {
	const (
		pinnedTicket = "00000000-0000-4000-8000-000000000002"
		pinnedAgent  = "00000000-0000-4000-8000-000000000004"
		pinnedRepl   = "00000000-0000-4000-8000-000000000005"
	)
	returned := map[string]string{
		"ticketId":           "real-ticket",
		"agentId":            "real-developer",
		"replacementAgentId": "real-replacement",
		"projectId":          "real-project",
	}
	legacyPinned := map[string]string{
		"ticketId":  pinnedTicket,
		"projectId": "00000000-0000-4000-8000-000000000001",
	}
	canonicalPinned := map[string]string{
		"ticketId":           pinnedTicket,
		"agentId":            pinnedAgent,
		"replacementAgentId": pinnedRepl,
		"projectId":          "00000000-0000-4000-8000-000000000001",
	}
	legacyBody := `{"assigneeId":"` + pinnedTicket + `","assigneeType":"AGENT","expectedAssigneeId":"` + pinnedTicket + `","priority":2}`
	canonicalBody := `{"assigneeId":"` + pinnedRepl + `","assigneeType":"AGENT","expectedAssigneeId":"` + pinnedAgent + `"}`

	runPrepare := func(t *testing.T, method, body string, pinned map[string]string) string {
		t.Helper()
		f := &front{pinned: pinned, returned: returned}
		req := httptest.NewRequest(method, "/projects/api/work/contract-1-1", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		if !f.prepare(rec, req) {
			t.Fatalf("prepare(%s) failed: %d %s", method, rec.Code, rec.Body.String())
		}
		got, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}

	t.Run("legacy PATCH rewrites colliding agent ids and preserves other fields", func(t *testing.T) {
		got := runPrepare(t, http.MethodPatch, legacyBody, legacyPinned)
		want := `{"assigneeId":"real-developer","assigneeType":"AGENT","expectedAssigneeId":"real-developer","priority":2}`
		if got != want {
			t.Fatalf("prepare(PATCH legacy) = %s; want %s", got, want)
		}
	})

	t.Run("non-PATCH does not trigger legacy rewrite", func(t *testing.T) {
		got := runPrepare(t, http.MethodPut, legacyBody, legacyPinned)
		want := `{"assigneeId":"real-ticket","assigneeType":"AGENT","expectedAssigneeId":"real-ticket","priority":2}`
		if got != want {
			t.Fatalf("prepare(PUT legacy) = %s; want %s", got, want)
		}
	})

	t.Run("non-AGENT assigneeType does not trigger legacy rewrite", func(t *testing.T) {
		body := `{"assigneeId":"` + pinnedTicket + `","assigneeType":"USER","expectedAssigneeId":"` + pinnedTicket + `"}`
		got := runPrepare(t, http.MethodPatch, body, legacyPinned)
		want := `{"assigneeId":"real-ticket","assigneeType":"USER","expectedAssigneeId":"real-ticket"}`
		if got != want {
			t.Fatalf("prepare(PATCH USER) = %s; want %s", got, want)
		}
	})

	t.Run("canonical PATCH uses standard rewriteBody and skips legacy rewrite", func(t *testing.T) {
		if got := rewriteLegacyAgentPatch([]byte(legacyBody), canonicalPinned, returned); got != nil {
			t.Fatalf("rewriteLegacyAgentPatch fired when pinned[agentId] is set: %s", got)
		}
		got := runPrepare(t, http.MethodPatch, canonicalBody, canonicalPinned)
		want := `{"assigneeId":"real-replacement","assigneeType":"AGENT","expectedAssigneeId":"real-developer"}`
		if got != want {
			t.Fatalf("prepare(PATCH canonical) = %s; want %s", got, want)
		}
	})

	t.Run("end-to-end provider PATCH returns 200 for legacy and canonical pacts", func(t *testing.T) {
		const state = "an implementing ticket an agent holds and another needs"
		cases := []struct {
			name         string
			pinned       map[string]any
			body         string
			wantAssignee string
			wantIDParam  string
		}{
			{
				name: "legacy",
				pinned: map[string]any{
					"projectId":          "00000000-0000-4000-8000-000000000001",
					"qualifiedId":        "contract-00000001-1",
					"ticketId":           pinnedTicket,
					"waitingQualifiedId": "contract-00000001-2",
					"waitingTicketId":    "00000000-0000-4000-8000-000000000003",
				},
				body:         `{"assigneeId":"` + pinnedTicket + `","assigneeType":"AGENT","expectedAssigneeId":"` + pinnedTicket + `"}`,
				wantAssignee: "developer",
				wantIDParam:  "agentId",
			},
			{
				name: "canonical",
				pinned: map[string]any{
					"projectId":          "00000000-0000-4000-8000-000000000001",
					"qualifiedId":        "contract-00000001-1",
					"ticketId":           pinnedTicket,
					"waitingQualifiedId": "contract-00000001-2",
					"waitingTicketId":    "00000000-0000-4000-8000-000000000003",
					"agentId":            pinnedAgent,
					"replacementAgentId": pinnedRepl,
				},
				body:         canonicalBody,
				wantAssignee: "replacement",
				wantIDParam:  "replacementAgentId",
			},
		}
		f := newFront(t)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stateParams, err := f.setUp(t, state)
				if err != nil {
					t.Fatal(err)
				}
				f.pin(map[string]any{"params": tc.pinned}, stateParams)
				req := httptest.NewRequest(http.MethodPatch, "/projects/api/work/"+stateParams["qualifiedId"], bytes.NewBufferString(tc.body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				if !f.prepare(rec, req) {
					t.Fatalf("prepare failed: %d %s", rec.Code, rec.Body.String())
				}
				f.mu.Lock()
				proxy := f.proxy
				f.mu.Unlock()
				proxy.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("PATCH answered %d: %s", rec.Code, rec.Body.String())
				}
				var out map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatalf("unmarshal response: %v: %s", err, rec.Body.String())
				}
				if out["assignee"] != tc.wantAssignee || out["assigneeType"] != "AGENT" || out["assigneeId"] != stateParams[tc.wantIDParam] {
					t.Fatalf("got assignee=%v type=%v id=%v; want %s AGENT %s",
						out["assignee"], out["assigneeType"], out["assigneeId"], tc.wantAssignee, stateParams[tc.wantIDParam])
				}
			})
		}
	})
}

// pin keeps the current state's params, pinned and returned, for the request's body. pact-go
// hands the pinned params over as libpact_ffi sends them, under "params".
func (f *front) pin(pinned map[string]any, returned map[string]string) {
	if nested, ok := pinned["params"].(map[string]any); ok {
		pinned = nested
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pinned, f.returned = map[string]string{}, returned
	for k, v := range pinned {
		if v != nil {
			f.pinned[k] = fmt.Sprint(v)
		}
	}
}

// prepare sends a request as the consumer's caller sends it, as the Java provider's verification
// does (ConsumerPactVerificationTest.asTheConsumerSendsIt): the recorded caller, the person dev
// with qits:admin and qits:system, unless the interaction names its own (a state's authorization
// param); and the body's state-param stand-ins replaced by this run's values (rewriteBody).
func (f *front) prepare(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	b, pinned, returned := f.current, f.pinned, f.returned
	f.mu.Unlock()
	if r.Header.Get("Authorization") == "" && b != nil {
		r.Header.Set("Authorization", "Bearer "+b.consumer)
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	raw, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	if r.Method == http.MethodPatch {
		if rewritten := rewriteLegacyAgentPatch(raw, pinned, returned); rewritten != nil {
			raw = rewritten
		}
	}
	if rewritten, err := rewriteBody(raw, pinned, returned); err != nil {
		http.Error(w, "the test cannot send this body: "+err.Error(), http.StatusInternalServerError)
		return false
	} else if rewritten != nil {
		raw = rewritten
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	r.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return true
}

// rewriteLegacyAgentPatch bridges the deployed qits-workspaces-goservice pact 2026.1230.235515
// (qits-6055): that pact predates the state's agentId param and pinned developer's frozen UUID
// from another state, which collides with this state's ticketId (00000000-0000-4000-8000-000000000002).
// Rewriting assigneeId and expectedAssigneeId to returned["agentId"] before rewriteBody keeps
// rewriteBody from mapping them to returned["ticketId"], while leaving canonical pacts (which pin
// agentId) untouched for standard rewriteBody.
func rewriteLegacyAgentPatch(raw []byte, pinned, returned map[string]string) []byte {
	if pinned["agentId"] != "" || returned["agentId"] == "" || pinned["ticketId"] == "" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil
	}
	assigneeType, _ := obj["assigneeType"].(string)
	assigneeID, _ := obj["assigneeId"].(string)
	expectedAssigneeID, _ := obj["expectedAssigneeId"].(string)
	if assigneeType != "AGENT" || assigneeID != pinned["ticketId"] || expectedAssigneeID != pinned["ticketId"] {
		return nil
	}
	obj["assigneeId"] = returned["agentId"]
	obj["expectedAssigneeId"] = returned["agentId"]
	out, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return out
}

// bodyPlaceholder is the golden masters' own stand-in for a param in a request body: the whole
// string {name}.
var bodyPlaceholder = regexp.MustCompile(`^\{([A-Za-z][A-Za-z0-9]*)\}$`)

// rewriteBody is the Java provider's StateParamRequestBody: pact's ProviderState generator cannot
// reach a JSON member name (transitionWork's body is keyed by qualified id), and a consumer that
// replays a golden master's body carries its "{name}" placeholders as written. So in a JSON
// request body, a string (value or member name) that is exactly "{name}" for a param the state
// returned, or exactly the consumer's pinned example of a param the state returned differently,
// becomes the returned value. Nothing partial, nothing but strings, nothing in the response. It is
// nil when the body is no JSON object or array, or nothing changed; a pinned example two params
// share, answered differently, is ambiguous and an error.
func rewriteBody(raw []byte, pinned, returned map[string]string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, nil
	}
	switch root.(type) {
	case map[string]any, []any:
	default:
		return nil, nil
	}
	byPinned, owner := map[string]string{}, map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(pinned)) {
		from, to, ok := pinned[name], "", false
		if to, ok = returned[name]; !ok || from == to {
			continue
		}
		if earlier, taken := owner[from]; taken && byPinned[from] != to {
			return nil, fmt.Errorf("the pact pins %q for both %s and %s, which this run's state answered differently", from, earlier, name)
		}
		owner[from], byPinned[from] = name, to
	}
	changed := false
	swap := func(s string) string {
		if m := bodyPlaceholder.FindStringSubmatch(s); m != nil {
			if to, ok := returned[m[1]]; ok {
				changed = true
				return to
			}
		}
		if to, ok := byPinned[s]; ok {
			changed = true
			return to
		}
		return s
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, e := range t {
				out[swap(k)] = walk(e)
			}
			return out
		case []any:
			for i, e := range t {
				t[i] = walk(e)
			}
			return t
		case string:
			return swap(t)
		}
		return v
	}
	out := walk(root)
	if !changed {
		return nil, nil
	}
	return json.Marshal(out)
}

// setUp leaves the previous state's backend and serves a fresh one in state; its params.
func (f *front) setUp(t testing.TB, state string) (params map[string]string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scope != nil {
		f.scope.close()
	}
	f.current, f.proxy, f.pinned, f.returned = nil, nil, nil, nil
	f.scope = &scope{TB: t}
	// A state handler runs off the test's goroutine, where a Fatal must not: the scope's Fatal
	// panics, and it comes back here as the handler's error.
	defer func() {
		switch failed := recover().(type) {
		case nil:
		case scopeFailure:
			params, err = nil, fmt.Errorf("setting up the provider state %q: %s", state, failed)
		default:
			panic(failed)
		}
	}()
	setup := setupOf(f.scope, state)
	b := newBackend(f.scope)
	s := setup(f.scope, b, state)
	target, err := url.Parse(b.env.URL)
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1 // the event streams flush every write
	f.current, f.proxy = b, proxy
	return s.params, nil
}

// scope is a test's TB for one provider state: its cleanups run when the state is left, not when
// the test ends, and a Fatal in it panics with a scopeFailure instead of stopping a goroutine
// that is not the test's.
type scope struct {
	testing.TB
	mu       sync.Mutex
	cleanups []func()
}

type scopeFailure string

func (s *scope) Cleanup(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanups = append(s.cleanups, f)
}

func (s *scope) FailNow()                          { panic(scopeFailure("failed")) }
func (s *scope) Fatal(args ...any)                 { panic(scopeFailure(fmt.Sprint(args...))) }
func (s *scope) Fatalf(format string, args ...any) { panic(scopeFailure(fmt.Sprintf(format, args...))) }

func (s *scope) close() {
	s.mu.Lock()
	fs := s.cleanups
	s.cleanups = nil
	s.mu.Unlock()
	for i := len(fs) - 1; i >= 0; i-- {
		fs[i]()
	}
}

// TestOpenAPI keeps the OpenAPI document in step with the routes.
func TestOpenAPI(t *testing.T) {
	env := testkit.Start(t)
	contracts.CheckOpenAPI(t, contracts.OpenAPIOptions{
		File:     docs.OpenAPIFile,
		Register: func(m contracts.Mux) { env.Register(app.Mux(m)) },
	})
}

// ownPacts are this service's calls to other services, built from the
// providers' golden masters (their modules in go.mod): the platform
// libraries' kits, and the calls to qits-idp's tokens API; and the events
// every durable listener reads (listenerPacts, certificateEventsPact,
// nodesEventPact), from the payloads their providers recorded.
func ownPacts(t *testing.T) []contracts.ConsumerPact {
	return contracts.Merge(t, append([]contracts.ConsumerPact{
		contracts.IdpPact(t, idpgoldenmasters.FS, contracts.IdpCalls{Discover: auth.PactDiscover, JWKS: auth.PactJWKS, Mint: auth.PactMint,
			// The gate (qits-3260): a caller's client pair, and a qits_tok_ value.
			Grant: auth.PactGrant, IntrospectToken: auth.PactIntrospectToken}),
		contracts.EventsPact(t, eventsgoldenmasters.FS, contracts.EventsCalls{Publish: eventstream.PactPublish, Body: eventstream.PactEventBody,
			Newest: eventstream.PactNewest, After: eventstream.PactAfter, PageSize: eventstream.PactPageSize,
			Listeners: []contracts.CatchUpListener{{ConsumerID: work.WrapperEndingsConsumer, Names: []string{"BranchDeliveryChanged"}},
				{ConsumerID: projects.ConfigConsumer, Names: []string{"SCMPublishCommit"}},
				{ConsumerID: work.NeedsConsumer, Names: []string{"ReleaseRequestStateChanged", "BranchDeliveryChanged"}},
				{ConsumerID: work.NeedRenamesConsumer, Names: []string{"RepositoryRenamed"}},
				{ConsumerID: work.EndedAgentsConsumer, Names: []string{"AgentRemoved"}},
				{ConsumerID: work.ReturnedBranchesConsumer, Names: []string{"SCMPublishCommit"}},
				{ConsumerID: work.FinishedAgentsConsumer, Names: []string{"AgentActivityChanged"}},
				{ConsumerID: desktriggers.ConsumerID, Names: desktriggers.New(&app.Deps{}).Listener().Names},
				{ConsumerID: internalcert.ListenerID, Names: internalcert.Events}}}),
		contracts.CertificatesPact(t, certificatesgoldenmasters.FS, contracts.CertificatesCalls{Fetch: tlscert.PactFetch}),
		idpUsersPact(t),
		githostPact(t),
		releasePact(t),
		workspacesPact(t),
		nodesControlPact(t),
		deploymentsPact(t),
		nodesEventPact(t),
		certificateEventsPact(t),
	}, listenerPacts(t)...)...)
}

func TestOwnPacts(t *testing.T) {
	for _, p := range ownPacts(t) {
		p.Run(t)
	}
}

// TestEveryCallHasAPact fails when the code makes a call no pact covers.
//
// The guard asks for one row per call site. githostPact, releasePact and workspacesPact bind the
// answers a decision hangs on and those an id is read of; the other calls of those clients (a
// file's content, the removal of a project's repositories, a work item's new state) have no row yet.
func TestEveryCallHasAPact(t *testing.T) {
	contracts.Guard(t, contracts.GuardOptions{Pacts: ownPacts(t)})
}
