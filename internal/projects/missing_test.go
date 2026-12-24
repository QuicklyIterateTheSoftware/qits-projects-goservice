package projects_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// host is a githost behind the real client: one wrapper, qits-qits, whose
// project.yml read and whose project's removal answer as set.
type host struct {
	mu           sync.Mutex
	file, delete reply
	files        int    // project.yml reads
	list         string // the project's repositories, when not the wrapper alone
}

type reply struct {
	status int
	body   string
}

func (h *host) set(file, remove reply) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.file, h.delete = file, remove
}

func (h *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := reply{404, "404 page not found\n"}
	switch {
	case r.Method == http.MethodDelete:
		a = h.delete
	case r.URL.Path == "/githost/api/repositories/qits-qits/file" && r.URL.Query().Get("project") == "qits":
		h.files++
		a = h.file
	case strings.HasSuffix(r.URL.Path, "/repositories"):
		a = reply{200, `{"repositories":[{"id":"wrap","name":"qits-qits","mainBranch":"main"}]}`}
		if h.list != "" {
			a.body = h.list
		}
	}
	w.WriteHeader(a.status)
	_, _ = w.Write([]byte(a.body))
}

func hosted(t *testing.T) (*testkit.Env, *host, projects.Project) {
	t.Helper()
	h := &host{}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = &githost.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	})
	return env, h, create(t, env, "Cfg", "qits")
}

// unclear are answers that do not say that the file is missing.
var unclear = map[string]reply{
	"an empty 404":      {404, ``},
	"a gateway's page":  {404, `<html><body>404 Not Found</body></html>`},
	"a mux's answer":    {404, "404 page not found\n"},
	"a code of no file": {404, `{"error":"no-such-project"}`},
	// Its name leads nowhere: that does not say that it has no project.yml.
	"no such repository": {404, `{"error":"no-such-repository"}`},
	"an ambiguous name":  {409, `{"error":"ambiguous-repository"}`},
}

const configured = `{"binary":false,"content":"front_desk:\n  lifecycle: ALWAYS_ON\n  delivery:\n    enabled: true\n    approves: [contract]\nagents:\n  - name: developer\n"}`

func row(t *testing.T, env *testkit.Env, id string) store.Project {
	t.Helper()
	p, err := store.New(env.Deps.DB).GetProject(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func isConfigured(p store.Project) bool {
	return p.FrontDeskLifecycle == "ALWAYS_ON" && p.DeliveryEnabled && len(p.DeliveryApproves) == 1 &&
		strings.Contains(string(p.StandingAgents), "developer")
}

func isDefault(p store.Project) bool {
	return p.SupportsEnvironments && p.FrontDeskLifecycle == "ON_DEMAND" && !p.DeliveryEnabled &&
		len(p.DeliveryApproves) == 0 && string(p.StandingAgents) == "[]"
}

// Only a 404 that names the file or its revision as missing
// is a project without project.yml; any other changes and announces nothing
// (qits-4626).
func TestOnlyANamedMissingProjectYMLIsTheDefaultConfiguration(t *testing.T) {
	env, h, p := hosted(t)
	h.set(reply{200, configured}, reply{})
	reconcile(t, env, p.ID)
	if !isConfigured(row(t, env, p.ID)) {
		t.Fatalf("configured: %+v", row(t, env, p.ID))
	}
	for name, a := range unclear {
		env.Bus.Reset()
		h.set(a, reply{})
		if code, _ := reconcile(t, env, p.ID); code != 200 || !isConfigured(row(t, env, p.ID)) || len(env.Bus.Events) != 0 {
			t.Errorf("%s: %d %+v %v", name, code, row(t, env, p.ID), env.Bus.Names())
		}
	}
	// No file, an empty repository: the defaults.
	for _, code := range []string{"no-such-path", "no-such-rev"} {
		h.set(reply{200, configured}, reply{})
		reconcile(t, env, p.ID)
		env.Bus.Reset()
		h.set(reply{404, `{"error":"` + code + `"}`}, reply{})
		reconcile(t, env, p.ID)
		if !isDefault(row(t, env, p.ID)) || len(env.Bus.Events) != 1 {
			t.Errorf("%s: %+v %v", code, row(t, env, p.ID), env.Bus.Names())
		}
	}
}

// A new project whose wrapper is empty has the default configuration, and
// says so.
func TestANewProjectWithAnEmptyWrapperHasTheDefaults(t *testing.T) {
	env, h, p := hosted(t)
	if !isDefault(row(t, env, p.ID)) {
		t.Fatalf("created: %+v", row(t, env, p.ID))
	}
	h.set(reply{404, `{"error":"no-such-rev"}`}, reply{})
	env.Bus.Reset()
	reconcile(t, env, p.ID)
	if !isDefault(row(t, env, p.ID)) || len(env.Bus.Events) != 1 {
		t.Fatalf("reconciled: %+v %v", row(t, env, p.ID), env.Bus.Names())
	}
}

// A project goes only after the githost confirmed its repositories are gone
// (qits-4626): its caller hears a failure, not a 404 about the project.
func TestAProjectGoesOnlyWithItsRepositories(t *testing.T) {
	env, h, p := hosted(t)
	env.Deps.Repositories = repostub.NewGithost(env.Deps.Githost.(*githost.Client))
	tok := env.Idp.Person(t, "qits:admin")
	remove := func() int { code, _ := env.Call(t, "DELETE", base+"/"+p.ID, tok, nil); return code }
	answers := map[string]reply{
		"an empty 404":     {404, ``},
		"a gateway's page": {404, `<html>404 Not Found</html>`},
		// The githost lists the wrapper, so its project's 404 proves nothing.
		"no such project, but a repository": {404, `{"error":"no-such-project"}`},
	}
	env.Bus.Reset()
	for name, a := range answers {
		h.set(reply{}, a)
		if code := remove(); code != 500 || row(t, env, p.ID).ID != p.ID || len(env.Bus.Events) != 0 {
			t.Errorf("%s: %d %v", name, code, env.Bus.Names())
		}
	}
	h.set(reply{}, reply{200, `{"deleted":["wrap"]}`})
	if code := remove(); code/100 != 2 || strings.Join(env.Bus.Names(), ",") != "ProjectDeleted" {
		t.Fatalf("confirmed: %d %v", code, env.Bus.Names())
	}
}

// The boot pass answers the projects whose project.yml it could not read, and
// they are asked for again until it can (qits-4626).
func TestTheBootPassAsksAgain(t *testing.T) {
	env, h, p := hosted(t)
	svc := projects.Service{D: env.Deps}
	h.set(reply{404, `<html>404 Not Found</html>`}, reply{})
	failed := svc.Boot(context.Background())
	if len(failed) != 1 || failed[0] != p.ID || !isDefault(row(t, env, p.ID)) {
		t.Fatalf("failed: %v", failed)
	}
	done := make(chan struct{})
	go func() {
		svc.AskAgain(context.Background(), append(failed, "deleted-meanwhile"), time.Millisecond)
		close(done)
	}()
	reads := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.files
	}
	for deadline := time.Now().Add(20 * time.Second); reads() < 3; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not asked again:", reads())
		}
	}
	h.set(reply{200, configured}, reply{})
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("still asking")
	}
	if !isConfigured(row(t, env, p.ID)) {
		t.Fatalf("%+v", row(t, env, p.ID))
	}
	// Nothing left to ask, or the service stops: it ends.
	if again := svc.Boot(context.Background()); len(again) != 0 {
		t.Fatal(again)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.AskAgain(ctx, failed, time.Hour)
}

// A list that does not show the wrapper, and does not say that there is none,
// is a failure: the project is asked for again at the next pass (qits-4951).
func TestAnUnclearListIsNoMissingWrapper(t *testing.T) {
	env, h, p := hosted(t)
	h.set(reply{200, configured}, reply{})
	svc := projects.Service{D: env.Deps}
	for name, c := range map[string]struct {
		list   string
		failed int
	}{
		"empty, as for an unknown project": {`{"repositories":[]}`, 1},
		"a wrapper without a name":         {`{"repositories":[{"id":"wrap","name":null,"archetype":"PROJECT"}]}`, 1},
		"no wrapper":                       {`{"repositories":[{"id":"r","name":"api","archetype":"SERVICE"}]}`, 0},
	} {
		h.list = c.list
		if failed := svc.Boot(context.Background()); len(failed) != c.failed || !isDefault(row(t, env, p.ID)) {
			t.Errorf("%s: %v", name, failed)
		}
	}
}
