package livestream_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/live"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const api = "/projects/api"

type fixture struct {
	t     *testing.T
	env   *testkit.Env
	admin string
}

// setup runs the service with the platform's project and alpha, which has the
// tickets alpha-1 (its id t) and alpha-2 (u), and a wrapper to refine against.
func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, env: testkit.StartWith(t, func(d *app.Deps) {
		wrapper := "alpha-alpha"
		d.Githost = &testkit.Githost{Repos: []githost.Repository{{ID: "r-wrap", ProjectSlug: "alpha", Name: &wrapper}}}
	})}
	q := store.New(f.env.Deps.DB)
	for _, p := range []string{"qits", "alpha"} {
		if err := q.InsertProject(t.Context(), store.InsertProjectParams{ID: "p-" + p, Name: p, Slug: p}); err != nil {
			t.Fatal(err)
		}
	}
	kind, impetus := "BUG", "it broke"
	for i, id := range []string{"t", "u"} {
		if err := q.InsertEntity(t.Context(), store.InsertEntityParams{TicketType: &kind, Impetus: &impetus, ID: id, ProjectID: "p-alpha", Archetype: "TICKET",
			Number: int64(i + 1), Title: id, Slug: id, SlugScope: "p-alpha", Status: "REPORTED", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	f.admin = f.env.Idp.Person(t, "qits:admin")
	return f
}

func (f *fixture) token(claims map[string]any, roles ...string) string {
	return f.env.Idp.MintClaims(f.t, claims, roles...)
}

func (f *fixture) must(want int, method, path, bearer string, body any) {
	f.t.Helper()
	if code, raw := f.env.Call(f.t, method, api+path, bearer, body); code != want {
		f.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, code, raw)
	}
}

type message struct {
	Kind, ID string
	Row      map[string]any
}

// open is the stream's messages.
func (f *fixture) open(query, bearer string) <-chan message {
	f.t.Helper()
	ctx, cancel := context.WithCancel(f.t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.env.URL+api+"/live?"+query, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { cancel(); res.Body.Close() })
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("Content-Encoding") != "" {
		f.t.Fatal(res.StatusCode, res.Header)
	}
	out := make(chan message, 64)
	go func() {
		defer close(out)
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			if data, ok := strings.CutPrefix(lines.Text(), "data:"); ok {
				var m message
				_ = json.Unmarshal([]byte(data), &m)
				out <- m
			}
		}
	}()
	return out
}

func (f *fixture) next(from <-chan message) message {
	f.t.Helper()
	select {
	case m, ok := <-from:
		if !ok {
			f.t.Fatal("the stream ended")
		}
		return m
	case <-time.After(10 * time.Second):
		f.t.Fatal("nothing came")
	}
	return message{}
}

func TestARoomIsFollowed(t *testing.T) {
	f := setup(t)
	one, other := f.open("refinement=alpha-1", f.admin), f.open("refinement=u", f.admin)
	for _, s := range []<-chan message{one, other} {
		if m := f.next(s); m.Kind != "ready" {
			t.Fatal(m)
		}
	}
	f.must(200, "POST", "/work/alpha-1/refinement", f.admin, nil)
	m := f.next(one)
	for ; m.Row["kind"] != "ROOM"; m = f.next(one) {
	}
	if m.Kind != "room" || m.ID != "1/ROOM" || m.Row["qualifiedId"] != "alpha-1" || m.Row["workId"] != "t" ||
		m.Row["refinementId"] != 1.0 || m.Row["projectId"] != "alpha" {
		t.Fatal(m)
	}
	// By the room's own id, too.
	byRoom := f.open("refinement=1", f.admin)
	for f.next(byRoom).Kind != "ready" {
	}
	f.must(200, "PUT", "/refinements/1/prompt-draft", f.admin, map[string]any{"content": "{}"})
	for _, s := range []<-chan message{one, byRoom} {
		for f.next(s).ID != "1/DRAFT" {
		}
	}
	// The other item's stream, for its list of the project's rooms, heard that the room is there, and not of its draft.
	f.must(200, "POST", "/work/alpha-2/refinement", f.admin, nil)
	var kinds []any
	m = f.next(other)
	for ; m.Row["workId"] != "u"; m = f.next(other) {
		kinds = append(kinds, m.Row["kind"])
	}
	if !slices.Contains(kinds, any("ROOM")) || slices.Contains(kinds, any("DRAFT")) {
		t.Fatal("told of another item's room", kinds)
	}
}

// Of the other rooms a page hears what a list of them shows, in its project and as far as its caller may read them.
func TestTheOtherRoomsOfTheProject(t *testing.T) {
	qualified := "alpha-2"
	row := func(change func(r *refinement.RoomChange)) live.Frame {
		r := refinement.RoomChange{ProjectID: "alpha", WorkID: "u", QualifiedID: &qualified, Kind: "ROOM"}
		change(&r)
		return live.Frame{Kind: refinement.LiveKind, Scope: r.WorkID, Row: r}
	}
	f := setup(t)
	followed := refinement.Followed{Item: "t", Project: "alpha"}
	anybody := caller.Caller{}
	for name, c := range map[string]struct {
		change func(r *refinement.RoomChange)
		want   bool
	}{
		"it opened or went":         {func(*refinement.RoomChange) {}, true},
		"its session":               {func(r *refinement.RoomChange) { r.Kind = "SESSION" }, true},
		"its draft":                 {func(r *refinement.RoomChange) { r.Kind = "DRAFT" }, false},
		"its chat":                  {func(r *refinement.RoomChange) { r.Kind = "CHAT" }, false},
		"a room of another project": {func(r *refinement.RoomChange) { r.ProjectID = "beta" }, false},
		"the item's own draft":      {func(r *refinement.RoomChange) { r.WorkID, r.Kind = "t", "DRAFT" }, true},
	} {
		if got := followed.Sees(anybody, row(c.change)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	// A caller bound to one item hears of its own room alone.
	bound := f.open("refinement=alpha-1", f.token(map[string]any{"project": "p-alpha", "entity": "t"}, "qits:agent"))
	for f.next(bound).Kind != "ready" {
	}
	f.must(200, "POST", "/work/alpha-2/refinement", f.admin, nil)
	f.must(200, "POST", "/work/alpha-1/refinement", f.admin, nil)
	if m := f.next(bound); m.Row["workId"] != "t" {
		t.Fatal("told of a room it may not read", m)
	}
}

func TestANamedAgentIsFollowed(t *testing.T) {
	f := setup(t)
	s := f.open("agent=refiner", f.admin)
	if m := f.next(s); m.Kind != "agent" || m.ID != "refiner" || m.Row["agentName"] != "refiner" || m.Row["state"] != "STOPPED" {
		t.Fatal("the present state comes first", m)
	}
	if m := f.next(s); m.Kind != "ready" {
		t.Fatal(m)
	}
	// Legacy agent=ui-builder aliases to refiner (qits-6153).
	alias := f.open("agent=ui-builder", f.admin)
	if m := f.next(alias); m.Kind != "agent" || m.ID != "refiner" || m.Row["agentName"] != "refiner" || m.Row["state"] != "STOPPED" {
		t.Fatal("alias receives refiner state", m)
	}
	if m := f.next(alias); m.Kind != "ready" {
		t.Fatal(m)
	}
	f.must(200, "POST", "/projects/p-qits/agents/refiner/start", f.admin, nil)
	if m := f.next(s); m.ID != "refiner" || m.Row["state"] != "STARTING" {
		t.Fatal(m)
	}
	if m := f.next(alias); m.ID != "refiner" || m.Row["state"] != "STARTING" {
		t.Fatal("alias receives updates", m)
	}
}

// Who may not read the room or the agents gets no stream of them.
func TestWhoMayFollow(t *testing.T) {
	f := setup(t)
	f.must(200, "POST", "/work/alpha-1/refinement", f.admin, nil)
	agent := f.token(map[string]any{"project": "p-alpha"}, "qits:agent")
	boundToU := f.token(map[string]any{"project": "p-alpha", "entity": "u"}, "qits:agent")
	boundAdmin := f.token(map[string]any{"entity": "alpha-2"}, "qits:admin")
	deskAdmin := f.token(map[string]any{"project": "p-alpha"}, "qits:desk-admin")
	noProject := f.token(map[string]any{}, "qits:desk-admin")
	for _, c := range []struct {
		name, query, bearer string
		want                int
		read                string // the read beside it, which refuses the same
	}{
		{"no role of the door", "refinement=alpha-1", f.token(nil, "qits:ci-run"), 403, "/refinements/alpha-1"},
		{"bound to another item", "refinement=alpha-1", boundToU, 403, "/refinements/alpha-1"},
		{"by the item's id", "refinement=t", boundToU, 403, "/refinements/t"},
		{"by the room's id", "refinement=1", boundToU, 403, "/refinements/1"},
		{"bound, whatever its role", "refinement=alpha-1", boundAdmin, 403, "/refinements/alpha-1"},
		{"no such item", "refinement=alpha-99", f.admin, 404, "/refinements/alpha-99"},
		{"no such room", "refinement=99", f.admin, 404, "/refinements/99"},
		{"an agent reads no named agent", "agent=refiner", agent, 403, "/projects/p-alpha/agents"},
		{"a desk-admin of no project", "agent=refiner", noProject, 403, "/projects/p-qits/agents"},
		{"no such agent", "agent=nobody", f.admin, 404, ""},
		{"nothing named", "", f.admin, 400, ""},
		{"both named", "agent=desk&refinement=alpha-1", f.admin, 400, ""},
	} {
		if code, raw := f.env.Call(t, "GET", api+"/live?"+c.query, c.bearer, nil); code != c.want {
			t.Errorf("%s: want %d, got %d %s", c.name, c.want, code, raw)
		}
		if c.read != "" {
			f.must(c.want, "GET", c.read, c.bearer, nil)
		}
	}
	// An item without a room is no way around the binding either.
	boundToT := f.token(map[string]any{"project": "p-alpha", "entity": "t"}, "qits:agent")
	f.must(403, "GET", "/live?refinement=alpha-2", boundToT, nil)
	f.must(200, "GET", "/refinements/alpha-1", boundToT, nil)
	f.must(200, "GET", "/projects/p-alpha/agents", deskAdmin, nil)
	f.open("refinement=alpha-1", boundToT)
	f.open("refinement=alpha-1", agent)
	f.open("agent=refiner", deskAdmin)
}

// A deployment ends the stream at once, and then no other opens.
func TestTheStreamEndsWithTheService(t *testing.T) {
	f := setup(t)
	ctx, stop := context.WithCancel(t.Context())
	f.env.Deps.Live = live.NewHub(ctx, live.Options{})
	s := f.open("agent=desk", f.admin)
	stop()
	for deadline := time.After(10 * time.Second); ; {
		select {
		case _, open := <-s:
			if open {
				continue
			}
		case <-deadline:
			t.Fatal("the stream is still open")
		}
		break
	}
	f.must(503, "GET", "/live?agent=desk", f.admin, nil)
}
