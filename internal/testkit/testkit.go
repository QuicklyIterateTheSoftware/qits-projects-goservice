// Package testkit runs the service in a test: a fake idp that signs real
// RS256 bearers, a fresh schema on the package's embedded Postgres, and an
// in-memory event bus.
package testkit

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/server"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

// Main runs the package's tests with its embedded Postgres (pgtest),
// stopped after the tests.
func Main(m *testing.M) { os.Exit(pgtest.Run(m)) }

// Idp is a fake qits-idp: discovery and JWKS, and Mint for bearers. For
// the gate (qits-3260) it also has the client-credentials grant, which
// accepts GrantClient (and the service's own client, for its own bearer),
// and token introspection, which answers only the service's own client
// (OwnClient) and knows only LiveToken and CIRunToken. Every credential is
// judged here: there is no bypass.
type Idp struct {
	URL string
	key *rsa.PrivateKey
	// Grants and Introspections count the calls to those two APIs; Grants
	// leaves out the service's own client.
	Grants, Introspections atomic.Int32
	away                   atomic.Bool
}

// Close takes the fake idp out of reach before the test ends: from then on
// every request to it ends in a dropped connection, with no answer. It keeps
// its port until the test's cleanup. A freed port goes to any other test's
// server, in this process or in a package tested beside it, and that
// server's 404 is a verdict to the gate: 401, not 503 (qits-5101).
func (i *Idp) Close() { i.away.Store(true) }

// The credentials the fake idp knows for the gate.
const (
	// GrantClientID and GrantClientSecret are a client pair: the grant
	// answers a qits:system JWT for them.
	GrantClientID, GrantClientSecret = "ci-client", "ci-secret"
	// OwnClientID and OwnClientSecret are the service's own idp client, the
	// only one allowed to introspect.
	OwnClientID, OwnClientSecret = "dev-qits-projects-goservice", "secret"
	// LiveToken is a qits_tok_ value introspection knows: an agent's
	// QITS_TOKEN. It stands for a qits:agent JWT with
	// LiveTokenSubject.
	LiveToken        = "qits_tok_live"
	LiveTokenSubject = "live-token-subject"
	// CIRunToken is a CI run's token (qits-ci mints one per run): it stands
	// for a qits:ci-run JWT.
	CIRunToken = "qits_tok_ci_run"
)

// NewIdp starts a fake idp for the test.
func NewIdp(t testing.TB) *Idp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &Idp{key: key}
	mux := http.NewServeMux()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if idp.away.Load() {
			panic(http.ErrAbortHandler) // drops the connection, unlogged
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	idp.URL = srv.URL + "/idp"
	mux.HandleFunc("GET /idp/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": idp.URL, "jwks_uri": idp.URL + "/jwks"})
	})
	mux.HandleFunc("GET /idp/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /idp/token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		own := id == OwnClientID && secret == OwnClientSecret
		if !own {
			idp.Grants.Add(1)
		}
		if r.FormValue("grant_type") != "client_credentials" || !own && (id != GrantClientID || secret != GrantClientSecret) {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		tok, _ := idp.sign(nil, auth.RoleSystem)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("POST /idp/api/tokens/introspect", func(w http.ResponseWriter, r *http.Request) {
		idp.Introspections.Add(1)
		id, secret, _ := r.BasicAuth()
		if id != OwnClientID || secret != OwnClientSecret {
			http.Error(w, "not your API", http.StatusUnauthorized)
			return
		}
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		var tok string
		switch in.Token {
		case LiveToken:
			tok, _ = idp.sign(map[string]any{"sub": LiveTokenSubject}, auth.RoleAgent)
		case CIRunToken:
			tok, _ = idp.sign(map[string]any{"sub": "ci-run-subject"}, "qits:ci-run")
		default:
			http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": tok, "expiresIn": 3600})
	})
	return idp
}

// Validator checks bearers against this idp.
func (i *Idp) Validator() *auth.Validator { return &auth.Validator{IdpURL: i.URL} }

// Mint returns a bearer with roles.
func (i *Idp) Mint(t testing.TB, roles ...string) string {
	t.Helper()
	return i.MintClaims(t, nil, roles...)
}

// Person returns a person's CLI bearer: credential_type cli, named "dev",
// with roles.
func (i *Idp) Person(t testing.TB, roles ...string) string {
	t.Helper()
	return i.MintClaims(t, map[string]any{"credential_type": "cli", "preferred_username": "dev"}, roles...)
}

// ServiceClient returns a plain service client's bearer, as the idp mints
// for client credentials: sub clients/<name>, qits:system plus roles, and no
// context_kind, credential_type or act, so auth.Claims.PlainServiceClient
// holds and the on-behalf-of headers it forwards are honoured.
func (i *Idp) ServiceClient(t testing.TB, name string, roles ...string) string {
	t.Helper()
	return i.MintClaims(t, map[string]any{"sub": "clients/" + name}, append([]string{auth.RoleSystem}, roles...)...)
}

// MintClaims returns a bearer with roles and extra claims; an extra claim
// may replace sub.
func (i *Idp) MintClaims(t testing.TB, extra map[string]any, roles ...string) string {
	t.Helper()
	s, err := i.sign(extra, roles...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (i *Idp) sign(extra map[string]any, roles ...string) (string, error) {
	claims := jwt.MapClaims{
		"iss": i.URL, "aud": auth.Audience, "sub": "test-subject",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"groups": roles,
	}
	for k, v := range extra {
		claims[k] = v
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "k1"
	return tok.SignedString(i.key)
}

// Database returns a pool on a fresh schema of the package's embedded
// Postgres with the service's migrations applied. A test without its
// database fails; it never skips.
func Database(t testing.TB) *db.Pool {
	t.Helper()
	url := pgtest.DSN(t)
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "create schema "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "drop schema "+schema+" cascade")
		admin.Close()
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := db.Migrate(ctx, pool, migrations.FS, db.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	return pool
}

// Bus records the events the service publishes.
type Bus struct {
	mu     sync.Mutex
	Events []eventstream.Event
}

// Publish records e.
func (b *Bus) Publish(_ context.Context, e eventstream.Event) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Events = append(b.Events, e)
	return e.ID, nil
}

// Env is a running service.
type Env struct {
	URL  string
	Deps *app.Deps
	Idp  *Idp
	Bus  *Bus
	// Register registers the service's routes, as the running server has
	// them, on another mux: the OpenAPI check's recorder.
	Register func(mux app.Mux)
}

// PublicURL is the service's public origin in the tests: the image store's
// URLs name it.
const PublicURL = "https://projects.qits.example.test"

// Start runs the whole service for the test.
func Start(t testing.TB) *Env {
	t.Helper()
	return StartWith(t, nil)
}

// Call sends a request with bearer (none when empty) and a JSON body (none
// when nil, raw when a string); it answers the status and the body.
func (e *Env) Call(t testing.TB, method, path, bearer string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, out
}

// Names are the names of the recorded events, in order.
func (b *Bus) Names() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.Events))
	for i, e := range b.Events {
		out[i] = e.Name
	}
	return out
}

// Snapshot are the recorded events so far.
func (b *Bus) Snapshot() []eventstream.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]eventstream.Event{}, b.Events...)
}

// Reset forgets the recorded events.
func (b *Bus) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Events = nil
}

// Take answers the recorded events and forgets them, in one step, so that none
// published in between is lost.
func (b *Bus) Take() []eventstream.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.Events
	b.Events = nil
	return out
}

// StartWith runs the whole service for the test; configure, when set,
// changes the dependencies first (fakes of the other services). The event
// prefix is empty, so tests see the Java names.
func StartWith(t testing.TB, configure func(*app.Deps)) *Env {
	t.Helper()
	idp := NewIdp(t)
	bus := &Bus{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	d := &app.Deps{
		Config: config.Config{Addr: "127.0.0.1:0", DBRetryDeadline: 15 * time.Second, PublicURL: PublicURL},
		DB:     Database(t),
		Auth:   idp.Validator(),
		Bus:    bus,
		Log:    log,
		Hints:  &hints.Hub{Debounce: 10 * time.Millisecond},
		// The fakes of the other services; configure replaces them.
		Repositories: repostub.Stub{GithostURL: "https://githost.example.test", Log: log},
		Githost:      &Githost{},
		Workspaces:   &Workspaces{},
		Assignees:    NewHolders("dev", "someone", "other", "ann", "holder").AddAgents("ada", "bob", "adhoc-one").Directory(),
		RoomHints:    &hints.Hub{Debounce: 10 * time.Millisecond},
	}
	refinement.Attach(d)
	desk.Attach(d)
	if configure != nil {
		configure(d)
	}
	if w, ok := d.Workspaces.(*Workspaces); ok {
		w.itemName = func(id string) (name string) {
			_ = d.DB.QueryRow(context.Background(), "select p.slug || '-' || e.number from entity e join project p on p.id = e.project_id where e.id = $1",
				id).Scan(&name)
			return name
		}
		if g, ok := d.Githost.(*Githost); ok {
			w.repositoryOf = g.factsOf
		}
	}
	var probes health.Registry
	probes.AddReadiness("database", d.DB.Ping)
	srv := httptest.NewServer(server.New(d, &probes))
	t.Cleanup(srv.Close)
	return &Env{
		URL: srv.URL, Deps: d, Idp: idp, Bus: bus,
		Register: func(mux app.Mux) { server.Register(mux, d, &probes) },
	}
}

// Githost is a fake githost: repositories by id, per project's slug, and files
// by project, repository and path. Err, when set, is every call's answer.
type Githost struct {
	mu    sync.Mutex
	Repos []githost.Repository
	Files map[string]string // "<slug>/<repository> <path>"
	Err   error
	Asked []string // what the row reads named, in order

	// Branches are the branches' commits and Kept the commits kept of given-up
	// ones, by BranchKey. OnBranch, when set, runs ahead of a branch
	// operation (head, delete, contains), without the lock; its error is the answer.
	Branches, Kept map[string]string
	OnBranch       func(operation string) error
	// Commits are the commits that main lacks, newest first, by the commit
	// they end at; CommitsErr is the answer for one that has an entry there.
	// A branch without any has nothing that main lacks.
	Commits    map[string][]githost.Commit
	CommitsErr map[string]error
	// ListErr is the answer about the branches of a repository, by "<slug>/<repository>".
	ListErr map[string]error
	// KeepsNothing is a git host from before qits-5025, which deletes only.
	KeepsNothing bool
	// Deleted are the deletes that were asked for, as BranchKey and the commit.
	Deleted []string
}

// BranchKey names a branch in Githost.Branches, and with the commit after
// it in Githost.Kept.
func BranchKey(slug, repository, branch string) string { return slug + "/" + repository + " " + branch }

// SetBranch puts the branch at sha, as a push does; "" removes it.
func (g *Githost) SetBranch(key, sha string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Branches == nil {
		g.Branches = map[string]string{}
	}
	g.Branches[key] = sha
}

// Branch is the branch's commit now, "" for none.
func (g *Githost) Branch(key string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Branches[key]
}

// Deletes are the deletes asked for so far.
func (g *Githost) Deletes() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.Deleted...)
}

func (g *Githost) onBranch(operation string) error {
	if g.OnBranch != nil {
		if err := g.OnBranch(operation); err != nil {
			return err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Err
}

// BranchHead answers the branch's commit, or githost.ErrNotFound.
func (g *Githost) BranchHead(_ context.Context, slug, repository, branch string) (string, error) {
	if err := g.onBranch("head"); err != nil {
		return "", err
	}
	if sha := g.Branch(BranchKey(slug, repository, branch)); sha != "" {
		return sha, nil
	}
	return "", githost.ErrNotFound
}

// ListBranches answers the branches of the repository by name, each as many
// commits ahead of main as Commits has.
func (g *Githost) ListBranches(_ context.Context, slug, repository string) ([]githost.Branch, error) {
	if err := g.onBranch("list"); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ListErr[slug+"/"+repository]; err != nil {
		return nil, err
	}
	out := []githost.Branch{{Name: "main", Sha: strings.Repeat("1", 40)}}
	for _, key := range slices.Sorted(maps.Keys(g.Branches)) {
		if name, ok := strings.CutPrefix(key, BranchKey(slug, repository, "")); ok && g.Branches[key] != "" {
			ahead := len(g.Commits[g.Branches[key]])
			out = append(out, githost.Branch{Name: name, Sha: g.Branches[key], Ahead: &ahead})
		}
	}
	return out, nil
}

// UnmergedCommits answers Commits of the commit rev.
func (g *Githost) UnmergedCommits(_ context.Context, _, _, rev string) ([]githost.Commit, error) {
	if err := g.onBranch("commits"); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Commits[rev], g.CommitsErr[rev]
}

// GiveUpBranch deletes the branch and keeps its commit, as the git host does.
func (g *Githost) GiveUpBranch(_ context.Context, slug, repository, branch, sha string) error {
	if err := g.onBranch("delete"); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := BranchKey(slug, repository, branch)
	g.Deleted = append(g.Deleted, key+" "+sha)
	switch at := g.Branches[key]; {
	case at == "" && g.Kept[key+" "+sha] == "":
		return githost.ErrNotFound
	case at != "" && at != sha:
		return &githost.StatusError{Status: http.StatusConflict, Code: githost.RefMoved, Message: "the branch moved"}
	}
	delete(g.Branches, key)
	if g.KeepsNothing {
		return nil
	}
	if g.Kept == nil {
		g.Kept = map[string]string{}
	}
	g.Kept[key+" "+sha] = sha
	return nil
}

// Keeps tells whether the commit of the given-up branch is kept.
func (g *Githost) Keeps(_ context.Context, slug, repository, branch, sha string) (bool, error) {
	if err := g.onBranch("contains"); err != nil {
		return false, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Kept[BranchKey(slug, repository, branch)+" "+sha] == sha, nil
}

// Repository answers the repository with id, or githost.ErrNotFound.
func (g *Githost) Repository(_ context.Context, id string) (githost.Repository, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Asked = append(g.Asked, id)
	if g.Err != nil {
		return githost.Repository{}, g.Err
	}
	for _, r := range g.Repos {
		if r.ID == id {
			return r, nil
		}
	}
	return githost.Repository{}, githost.ErrNotFound
}

// factsOf is what qits-workspaces answers of the repository with id.
func (g *Githost) factsOf(id string) workspaces.Repository {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Err != nil {
		return workspaces.Repository{}
	}
	for _, r := range g.Repos {
		if r.ID == id {
			out := workspaces.Repository{ProjectSlug: r.ProjectSlug}
			if r.Name != nil {
				out.Name = *r.Name
			}
			return out
		}
	}
	return workspaces.Repository{Gone: true}
}

// ProjectRepositories answers the project's repositories; as with the real
// client, none is an unknown project.
func (g *Githost) ProjectRepositories(_ context.Context, slug string) ([]githost.Repository, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Asked = append(g.Asked, slug)
	if g.Err != nil {
		return nil, g.Err
	}
	var out []githost.Repository
	for _, r := range g.Repos {
		if r.ProjectSlug == slug {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the fake githost does not know the project " + slug)
	}
	return out, nil
}

// File answers a file's content, or githost.ErrNotFound.
func (g *Githost) File(_ context.Context, slug, repository, _, path string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Err != nil {
		return "", g.Err
	}
	c, ok := g.Files[slug+"/"+repository+" "+path]
	if !ok {
		return "", githost.ErrNotFound
	}
	return c, nil
}

// AddWrapper makes the githost know the wrapper of the project slug, <slug>-<slug>,
// with project.yml content (none when empty).
func (g *Githost) AddWrapper(slug, projectYML string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	id := "wrapper-" + slug
	name := slug + "-" + slug
	g.Repos = append(g.Repos, githost.Repository{ID: id, ProjectSlug: slug, Name: &name})
	if projectYML != "" {
		if g.Files == nil {
			g.Files = map[string]string{}
		}
		g.Files[slug+"/"+name+" .config/qits/project.yml"] = projectYML
	}
	return id
}

// AgentID is the id of the agent a fake dispatch makes.
const AgentID = "00000000-0000-4000-8000-000000000041"

// Workspaces is a fake qits-workspaces: agents by work item, the work item
// of each agent, and a record of the turns and signals it was sent.
type Workspaces struct {
	mu sync.Mutex
	// Agents are every agent; AgentsFor answers those of the asked work
	// items, and one without an Item always. A test may give the Item by its
	// id and a repository as Repo(id): the answer names them readably, as
	// qits-workspaces does, unless Nameless.
	Agents []workspaces.Agent
	// Nameless is a qits-workspaces that could not look any name up.
	Nameless bool
	// itemName is the qualified id of the service's own row, "" for none, and
	// repositoryOf what the fake githost says of a repository's id.
	itemName     func(id string) string
	repositoryOf func(id string) workspaces.Repository
	// AgentsErr fails ReadAgents; AgentsFor then answers none, as the real client does.
	AgentsErr error
	// Live is what LiveAgents answers, those of the asked project, and Waits
	// what DeskWaits does; AgentsErr fails both.
	Live  []workspaces.LiveAgent
	Waits []workspaces.DeskWait
	// Works maps an agent id to its work item.
	Works map[string]string
	// Adhoc maps an agent id to the ad-hoc agent it is; AdhocErr fails the
	// lookup.
	Adhoc    map[string]workspaces.AdhocAgent
	AdhocErr error
	// Asked are the items of each AgentsFor call.
	Asked   [][]workspaces.Item
	turns   []Turn
	signals []workspaces.Signal
	// Made is what Dispatch answers, with its agent's id AgentID when
	// it names none; DispatchErr fails it instead.
	Made        workspaces.Dispatched
	DispatchErr error
	// Dispatches are the dispatches asked so far.
	Dispatches []Dispatched
	// Outcome is what Turn answers (DELIVERED when empty), with Detail.
	Outcome, Detail string
}

// Dispatched is one dispatch the fake was asked for.
type Dispatched struct {
	Wrapper             workspaces.Wrapper
	Branch, Instruction string
	Subject             workspaces.Subject
}

// Dispatch records the dispatch and answers Made.
func (w *Workspaces) Dispatch(_ context.Context, wrapper workspaces.Wrapper, branch string, s workspaces.Subject, instruction string) (workspaces.Dispatched, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Dispatches = append(w.Dispatches, Dispatched{wrapper, branch, instruction, s})
	if w.DispatchErr != nil {
		return workspaces.Dispatched{}, w.DispatchErr
	}
	made := w.Made
	if made.AgentID == "" {
		made.AgentID = AgentID
	}
	return made, nil
}

// Turn records the turn and answers Outcome.
func (w *Workspaces) Turn(_ context.Context, item workspaces.Item, text string) workspaces.Turn {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.turns = append(w.turns, Turn{item.ID, item.QualifiedID, text})
	if w.Outcome == "" {
		return workspaces.Turn{Outcome: workspaces.Delivered, Detail: w.Detail}
	}
	return workspaces.Turn{Outcome: w.Outcome, Detail: w.Detail}
}

// Turn is one agent turn the fake was handed, for the item with these ids.
type Turn struct{ WorkID, QualifiedID, Text string }

// AgentsFor answers the agents of items.
func (w *Workspaces) AgentsFor(_ context.Context, items []workspaces.Item) []workspaces.Agent {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Asked = append(w.Asked, slices.Clone(items))
	if w.AgentsErr != nil {
		return nil // the real client logs a failed lookup and answers none
	}
	var out []workspaces.Agent
	for _, a := range w.Agents {
		for _, i := range items {
			if a.Item == "" || a.Item == i.ID || a.Item == i.QualifiedID {
				out = append(out, w.readable(a))
				break
			}
		}
	}
	return out
}

// named is the qualified id of the item with this id or qualified id; "" when
// it could not be looked up.
func (w *Workspaces) named(item string) string {
	switch {
	case w.Nameless:
		return ""
	case w.itemName == nil:
		return item
	}
	return cmp.Or(w.itemName(item), item)
}

// readable is a as qits-workspaces answers it.
func (w *Workspaces) readable(a workspaces.Agent) workspaces.Agent {
	a.Item = w.named(a.Item)
	repository := func(r workspaces.Repository) workspaces.Repository {
		id, byID := strings.CutPrefix(r.Name, repoByID)
		switch {
		case !byID:
			return r
		case w.Nameless || w.repositoryOf == nil:
			return workspaces.Repository{}
		}
		return w.repositoryOf(id)
	}
	a.Repository = repository(a.Repository)
	a.Branches = slices.Clone(a.Branches)
	for i := range a.Branches {
		a.Branches[i].Repository = repository(a.Branches[i].Repository)
	}
	return a
}

// repoByID marks a Repository that Workspaces looks up by its id.
const repoByID = "id:"

// Repo is the repository with this id, for an agent of Workspaces, which
// answers what the fake githost says of it: its project and name, gone when it
// has none, or nothing while Err fails it.
func Repo(id string) workspaces.Repository { return workspaces.Repository{Name: repoByID + id} }

// ReadAgents is AgentsFor, or AgentsErr.
func (w *Workspaces) ReadAgents(ctx context.Context, items []workspaces.Item) ([]workspaces.Agent, error) {
	if w.AgentsErr != nil {
		return nil, w.AgentsErr
	}
	return w.AgentsFor(ctx, items), nil
}

// WorkOf answers the agent's work item from Works.
func (w *Workspaces) WorkOf(_ context.Context, agentID string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.named(w.Works[agentID])
}

// AgentBranches answers the branches of the ACTIVE ones of Agents, or AgentsErr.
func (w *Workspaces) AgentBranches(_ context.Context, since time.Time) (map[string]bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]bool{}
	for _, a := range w.Agents {
		if !a.Active() {
			continue
		}
		if a.WrapperBranch != nil {
			out[*a.WrapperBranch] = true
		}
		for _, b := range a.Branches {
			if b.PushedAt == nil || b.PushedAt.After(since) {
				out[b.Branch] = true
			}
		}
	}
	return out, w.AgentsErr
}

// LiveAgents answers those of Live of the project, all for "", or AgentsErr.
func (w *Workspaces) LiveAgents(_ context.Context, slug string) ([]workspaces.LiveAgent, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []workspaces.LiveAgent{}
	for _, a := range w.Live {
		if slug == "" || a.Of(slug) {
			out = append(out, a)
		}
	}
	return out, w.AgentsErr
}

// DeskWaits answers Waits, or AgentsErr.
func (w *Workspaces) DeskWaits(context.Context, string) ([]workspaces.DeskWait, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.Waits), w.AgentsErr
}

// AdhocAgent answers the agent from Adhoc, or AdhocErr.
func (w *Workspaces) AdhocAgent(_ context.Context, agentID string) (*workspaces.AdhocAgent, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.AdhocErr != nil {
		return nil, w.AdhocErr
	}
	if a, ok := w.Adhoc[agentID]; ok {
		return &a, nil
	}
	return nil, nil
}

// Deliver records the turn.
func (w *Workspaces) Deliver(_ context.Context, item workspaces.Item, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.turns = append(w.turns, Turn{item.ID, item.QualifiedID, text})
}

// EntityChanged records the signal.
func (w *Workspaces) EntityChanged(_ context.Context, s workspaces.Signal) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.signals = append(w.signals, s)
}

// Turns are the turns handed so far.
func (w *Workspaces) Turns() []Turn {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Turn{}, w.turns...)
}

// Signals are the signals sent so far.
func (w *Workspaces) Signals() []workspaces.Signal {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]workspaces.Signal{}, w.signals...)
}

// WaitTurns waits up to five seconds for n turns (they are handed off the
// request) and answers those there are.
func (w *Workspaces) WaitTurns(n int) []Turn {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if t := w.Turns(); len(t) >= n {
			return t
		}
	}
	return w.Turns()
}
