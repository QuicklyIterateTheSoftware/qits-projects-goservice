package projects_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

const (
	deployerYML = "names:\n  - application: qits-deployments\n    path: /deployments/api/names\n"
	deployer    = `[{"application":"qits-deployments","path":"/deployments/api/names"}]`
	twoYML      = "names:\n  - application: qits-nodes\n    path: /nodes/api/names\n  - application: qits-deployments\n    path: /deployments/api/names\n"
	two         = `[{"application":"qits-nodes","path":"/nodes/api/names"},{"application":"qits-deployments","path":"/deployments/api/names"}]`
)

// announced are the events since the last call, as "<name> <names>"; names
// is null where the event leaves the field out.
func announced(t *testing.T, env *testkit.Env) string {
	t.Helper()
	var out []string
	for _, e := range env.Bus.Events {
		raw, err := json.Marshal(e.Payload)
		if err != nil {
			t.Fatal(err)
		}
		var p struct {
			Names json.RawMessage `json:"names"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, e.Name+" "+string(p.Names))
	}
	env.Bus.Reset()
	return strings.Join(out, "\n")
}

func pushed(t *testing.T, project, repo, branch string) eventstream.Frame {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"projectId": project, "repoName": repo, "branch": branch, "repoId": "x"})
	if err != nil {
		t.Fatal(err)
	}
	return eventstream.Frame{ID: "e1", Name: "SCMPublishCommit", Payload: string(raw)}
}

// A push to the wrapper's main branch brings a changed `names` to the
// consumers without a restart or a reconcile (qits-4993). An invalid one is
// logged, and the last valid one stays, for the next start too.
func TestAPushedNamesSettingIsAnnounced(t *testing.T) {
	gh, log := &testkit.Githost{}, &logged{}
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = gh
		d.Log = slog.New(slog.NewTextHandler(log, nil))
	})
	p := create(t, env, "Cfg", "cfg")
	gh.AddWrapper("cfg", deployerYML)
	file := "cfg/cfg-cfg " + projects.ConfigPath
	env.Bus.Reset()
	svc := projects.Service{D: env.Deps}
	l := svc.Listener()
	if l.ConsumerID != projects.ConfigConsumer || strings.Join(l.Names, ",") != "SCMPublishCommit" || l.ReplayFromEpoch {
		t.Fatalf("listener: %+v", l)
	}
	push := func(f eventstream.Frame) string {
		t.Helper()
		if err := l.Handle(context.Background(), nil, f); err != nil {
			t.Fatal(err)
		}
		return announced(t, env)
	}
	main := pushed(t, "cfg", "cfg-cfg", "main")

	if !l.Selects(main) || l.Selects(pushed(t, "cfg", "cfg-service", "main")) || l.Selects(pushed(t, "cfg", "cfgcfg", "main")) ||
		l.Selects(pushed(t, "cfg", "", "main")) || l.Selects(eventstream.Frame{Payload: "nope"}) {
		t.Fatal("selects")
	}
	// Another branch, another project's repository of the wrapper's name, by its
	// slug and by an id, no such project, no payload.
	for _, f := range []eventstream.Frame{pushed(t, "cfg", "cfg-cfg", "epic/cfg-1"), pushed(t, "other", "cfg-cfg", "main"),
		pushed(t, "p-other", "cfg-cfg", "main"), pushed(t, "nope", "nope-nope", "main"), {Payload: "nope"}} {
		if got := push(f); got != "" {
			t.Fatalf("%s: %s", f.Payload, got)
		}
	}
	if got := push(main); got != "ProjectChanged "+deployer {
		t.Fatalf("first: %s", got)
	}
	// Nothing moved: nothing to announce.
	if got := push(main); got != "" {
		t.Fatalf("unchanged: %s", got)
	}
	// The order is the setting's; the project may be named by its id.
	gh.Files[file] = twoYML
	if got := push(pushed(t, p.ID, "cfg-cfg", "main")); got != "ProjectChanged "+two {
		t.Fatalf("changed: %s", got)
	}
	// An event that names no project acts on nothing it says: the project's own
	// file is read again.
	gh.Files[file] = deployerYML
	if got := push(pushed(t, "", "cfg-cfg", "main")); got != "ProjectChanged "+deployer {
		t.Fatalf("no project: %s", got)
	}
	gh.Files[file] = twoYML
	if got := push(main); got != "ProjectChanged "+two {
		t.Fatalf("back: %s", got)
	}
	gh.Files[file] = "names:\n  - application: qits-deployments\n"
	if got := push(main); got != "" || !strings.Contains(log.String(), "project.yml in the wrapper does not parse") ||
		!strings.Contains(log.String(), "names[0].path") {
		t.Fatalf("invalid: %s\n%s", got, log.String())
	}
	// A restart: the boot pass restates the last valid one.
	if failed := svc.Boot(context.Background()); len(failed) != 0 {
		t.Fatal(failed)
	}
	if got := announced(t, env); got != "ProjectChanged "+two {
		t.Fatalf("restarted: %s", got)
	}
	// The githost failing leaves the event owed.
	gh.Err = errors.New("githost down")
	if err := l.Handle(context.Background(), nil, main); err == nil {
		t.Fatal("githost down, no error")
	}
	gh.Err = nil
	// The setting removed: no source, said as an empty list.
	gh.Files[file] = "supports_environments: true\n"
	if got := push(main); got != "ProjectChanged []" {
		t.Fatalf("removed: %s", got)
	}
	env.Deps.DB.Close()
	if err := l.Handle(context.Background(), nil, main); err == nil {
		t.Fatal("no database, no error")
	}
}

// ProjectCreated carries what the new wrapper says. Where that cannot be
// read or does not parse, it leaves the names out rather than claiming none.
func TestProjectCreatedCarriesTheNames(t *testing.T) {
	for name, c := range map[string]struct {
		yml  string
		err  error
		want string
	}{
		"the deployer":  {yml: deployerYML, want: deployer},
		"no setting":    {yml: "supports_environments: true\n", want: "[]"},
		"invalid":       {yml: "names: nope\n", want: "null"},
		"githost fails": {err: errors.New("githost down"), want: "null"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &testkit.Githost{Err: c.err, Files: map[string]string{"new/new-new " + projects.ConfigPath: c.yml}}
			env := testkit.StartWith(t, func(d *app.Deps) {
				d.Githost = gh
				d.Repositories = madeRepos{}
			})
			p := create(t, env, "New", "new")
			if got := announced(t, env); got != "ProjectCreated "+c.want {
				t.Fatal(got)
			}
			// A first read that finds no valid file still knows nothing.
			if name == "invalid" {
				gh.Repos = append(gh.Repos, repositoryRow("new", "made", "new-new"))
				reconcile(t, env, p.ID)
				if got := announced(t, env); got != "ProjectChanged null" {
					t.Fatal(got)
				}
			}
		})
	}
}

// madeRepos makes every wrapper.
type madeRepos struct{ failingRepos }

func (madeRepos) CreateWrapper(_ context.Context, _, slug, _ string) (app.RepositoryRow, error) {
	return app.RepositoryRow{Name: slug + "-" + slug, MainBranch: "main", Archetype: apigen.RepositoryArchetypeProject}, nil
}

func repositoryRow(slug, id, name string) githost.Repository {
	return githost.Repository{ID: id, ProjectSlug: slug, Name: &name}
}
