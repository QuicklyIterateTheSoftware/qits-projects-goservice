package projects_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

type logged struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// At boot each project with a wrapper has its project.yml re-asserted and
// its ProjectChanged restated (Java ProjectConfigBootPass), and a project
// holding a reserved slug is named (Java ReservedSlugAudit).
func TestTheBootPass(t *testing.T) {
	gh := &testkit.Githost{}
	log := &logged{}
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = gh
		d.Log = slog.New(slog.NewTextHandler(log, nil))
	})
	p := create(t, env, "Cfg", "cfg")
	gh.AddWrapper(p.ID, "cfg", "front_desk:\n  lifecycle: ALWAYS_ON\n")
	if err := store.New(env.Deps.DB).InsertProject(context.Background(), store.InsertProjectParams{ID: "p-dev", Name: "dev",
		Slug: "dev"}); err != nil {
		t.Fatal(err)
	}
	env.Deps.Config.ReservedEnvironments = []string{"dev"}
	env.Bus.Reset()
	svc := projects.Service{D: env.Deps}
	svc.Boot(context.Background())
	row, _ := store.New(env.Deps.DB).GetProject(context.Background(), p.ID)
	if row.FrontDeskLifecycle != "ALWAYS_ON" || strings.Join(env.Bus.Names(), ",") != "ProjectChanged" {
		t.Fatalf("%+v %v", row.FrontDeskLifecycle, env.Bus.Names())
	}
	if !strings.Contains(log.String(), "a project holds a reserved slug") || !strings.Contains(log.String(), "slug=dev") ||
		strings.Contains(log.String(), "slug=cfg") {
		t.Fatal(log.String())
	}
	gh.Err = errors.New("githost down")
	svc.Boot(context.Background())
	if !strings.Contains(log.String(), "could not re-assert the configuration of a project at boot") {
		t.Fatal(log.String())
	}
	env.Deps.DB.Close()
	svc.Boot(context.Background())
	if !strings.Contains(log.String(), "could not list the projects") {
		t.Fatal(log.String())
	}
}
