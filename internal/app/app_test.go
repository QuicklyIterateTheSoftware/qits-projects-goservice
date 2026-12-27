package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/apicall"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestWriteError(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
		body string
	}{
		{app.Errorf(400, "bad %s", "x"), 400, `{"message":"bad x"}`},
		{&app.HTTPError{Status: 409, Message: "no", Code: "NO"}, 409, `{"message":"no","error":"NO"}`},
		{errors.New("secret detail"), 500, `{"message":"Internal Server Error"}`},
	} {
		w := httptest.NewRecorder()
		var log bytes.Buffer
		r := httptest.NewRequest("POST", "/projects/api/work?x=1", nil)
		app.WriteError(w, r, slog.New(slog.NewTextHandler(&log, nil)), c.err)
		if w.Code != c.code || strings.TrimSpace(w.Body.String()) != c.body {
			t.Errorf("%v: %d %s", c.err, w.Code, w.Body)
		}
		if c.code == 500 && !strings.Contains(log.String(), "method=POST path=/projects/api/work error=") {
			t.Errorf("the log of a 500 names no method and path: %s", log.String())
		}
	}
	w := httptest.NewRecorder()
	app.WriteError(w, nil, nil, errors.New("x"))
	if w.Code != 500 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	var log bytes.Buffer
	app.WriteError(w, nil, slog.New(slog.NewTextHandler(&log, nil)), errors.New("x"))
	if w.Code != 500 || !strings.Contains(log.String(), "a request failed") {
		t.Fatal(w.Code, log.String())
	}
	if (&app.HTTPError{Message: "m"}).Error() != "m" {
		t.Fatal("Error")
	}
}

// Only the cancellation of the request's own caller is no ERROR (qits-4773).
func TestWriteErrorOfACancelledRequest(t *testing.T) {
	for _, c := range []struct {
		name  string
		gone  bool
		err   error
		level string
	}{
		{"the caller went away", true, fmt.Errorf("list: %w", context.Canceled), "DEBUG"},
		{"the call beneath was cancelled, the caller waits", false, context.Canceled, "ERROR"},
		{"the call beneath timed out, the caller waits", false, context.DeadlineExceeded, "ERROR"},
		{"the call beneath timed out, then the caller went away", true, context.DeadlineExceeded, "ERROR"},
		{"a real failure, and the caller went away", true, errors.New("x"), "ERROR"},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		if c.gone {
			cancel()
		}
		var log bytes.Buffer
		w := httptest.NewRecorder()
		app.WriteError(w, httptest.NewRequest("GET", "/projects/api/work", nil).WithContext(ctx),
			slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})), c.err)
		cancel()
		if w.Code != 500 || !strings.Contains(log.String(), "level="+c.level) {
			t.Errorf("%s: %d %s", c.name, w.Code, log.String())
		}
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type shape struct{ A int }

// bodyOf is a call's body as an operation reads it.
func bodyOf(body io.Reader) (v shape, err error) {
	apicall.Handler(app.Failed(nil), func(_ context.Context, c apicall.Call) (apicall.Answer, error) {
		v, err = app.Body(func(limit int64) (shape, error) { return apicall.Body[shape](c, limit) })
		return apicall.Empty(http.StatusNoContent), nil
	}).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/", body))
	return v, err
}

func TestBody(t *testing.T) {
	var v shape
	read := func(body io.Reader) (err error) {
		v, err = bodyOf(body)
		return err
	}
	if err := read(strings.NewReader(`{"A":2}`)); err != nil || v.A != 2 {
		t.Fatal(err)
	}
	if err := read(strings.NewReader("  ")); err != nil {
		t.Fatal(err)
	}
	var he *app.HTTPError
	if err := read(strings.NewReader("{")); !errors.As(err, &he) || he.Status != 400 {
		t.Fatal(err)
	}
	if err := read(failing{}); !errors.As(err, &he) || he.Status != 400 {
		t.Fatal(err)
	}
}

func TestDeps(t *testing.T) {
	d := &app.Deps{}
	if p := d.Publisher(); p == nil || d.Publisher() != p {
		t.Fatal("publisher")
	}
	at := time.Date(2026, 1, 1, 1, 0, 0, 123456789, time.FixedZone("x", 3600))
	d.Now = func() time.Time { return at }
	if got := d.Clock(); got.Location() != time.UTC || got.Nanosecond() != 123456000 {
		t.Fatal(got)
	}
	if (&app.Deps{}).Clock().IsZero() {
		t.Fatal("clock")
	}
	w := httptest.NewRecorder()
	app.WriteError(w, nil, nil, app.Errorf(http.StatusTeapot, "<b>"))
	if strings.TrimSpace(w.Body.String()) != `{"message":"<b>"}` {
		t.Fatal(w.Body.String())
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestReadBodyCap(t *testing.T) {
	under := httptest.NewRequest("POST", "/", io.LimitReader(zeros{}, app.MaxBody))
	if raw, err := app.ReadBody(under); err != nil || len(raw) != app.MaxBody {
		t.Fatalf("at the cap: %d %v", len(raw), err)
	}
	over := httptest.NewRequest("POST", "/", io.LimitReader(zeros{}, app.MaxBody+1))
	var he *app.HTTPError
	if _, err := app.ReadBody(over); !errors.As(err, &he) || he.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the cap: %v", err)
	}
	if _, err := bodyOf(io.LimitReader(zeros{}, app.MaxBody+1)); !errors.As(err, &he) || he.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("JSON over the cap: %v", err)
	}
}

// Without the seams set, a move hands nothing on and no agent is known.
func TestUnsetSeams(t *testing.T) {
	d := &app.Deps{}
	ctx := context.Background()
	r := d.ReleasesOf()
	d.RoomsOf().DiscardOf(ctx, "e")
	if _, err := r.ReleaseVerified(ctx, app.VerifiedItem{}); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.ItemBranches(ctx, "b"); !errors.Is(err, app.ErrUnknown) {
		t.Fatalf("ItemBranches: %v", err)
	}
	if _, err := r.OpenCarrying(ctx, "r", "b"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.WrapperEnded(ctx, "p", "s", "r", "b"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.WrapperRow(ctx, "p", "r", "b"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.RequestState(ctx, "p", "p-rr-1"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.OpenRequests(ctx, "p"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if _, err := r.RequestComments(ctx, "p-rr-1"); !errors.Is(err, app.ErrUnknown) {
		t.Fatal("unset release requests answer", err)
	}
	if held, err := d.DeploymentsOf().HeldDeployments(ctx); held != nil || err == nil {
		t.Fatal("unset deployments say what is held")
	}
	if targets, err := d.TargetsOf().Targets(ctx); targets != nil || err == nil {
		t.Fatal("unset targets are known")
	}
	w := d.Agents()
	if agents, err := w.LiveAgents(ctx, ""); agents != nil || err == nil {
		t.Fatal("an unset workspaces knows the live agents")
	}
	if waits, err := w.DeskWaits(ctx, "p"); waits != nil || err == nil {
		t.Fatal("an unset workspaces knows the desk's waits")
	}
	if len(w.AgentsFor(ctx, []workspaces.Item{{ID: "e"}})) != 0 || w.WorkOf(ctx, "a") != "" {
		t.Fatal("an unset workspaces knows agents")
	}
	if a, err := w.AdhocAgent(ctx, "a"); a != nil || err == nil {
		t.Fatal("an unset workspaces says whether an agent is ad-hoc")
	}
	w.Deliver(ctx, workspaces.Item{ID: "e"}, "x")
	w.EntityChanged(ctx, workspaces.Signal{})
	if _, ok := (&app.Deps{}).Named().Resolve(ctx, "p", "s"); ok {
		t.Fatal("no named agent is known")
	}
	if _, err := (&app.Deps{}).Sources().Figure(ctx, "e", "s", "IMAGE"); err == nil || err.Error() != "No refinement is open for epic e" {
		t.Fatal(err)
	}
	set := &app.Deps{Workspaces: app.NoWorkspaces{}, Releases: app.NoReleases{}, NamedAgents: app.NoNamedAgents{}, Figures: app.NoFigures{},
		Deployments: app.NoDeployments{}, Targets: app.NoTargets{}}
	if set.DeploymentsOf() != (app.NoDeployments{}) || set.TargetsOf() != (app.NoTargets{}) {
		t.Fatal("a set seam is not used")
	}
	if set.Sources() != (app.NoFigures{}) {
		t.Fatal("a set seam is not used")
	}
	if set.Named() != (app.NoNamedAgents{}) {
		t.Fatal("a set seam is not used")
	}
	if set.Agents() != (app.NoWorkspaces{}) || set.ReleasesOf() != (app.NoReleases{}) {
		t.Fatal("a set seam is not used")
	}
}
