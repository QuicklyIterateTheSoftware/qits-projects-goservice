// Command qits-projects-goservice is qits-projects in Go (epic qits-3369):
// the Java qits-projects-service's API without release requests and
// repositories, which move to qits-release and the githost.
//
// This is the skeleton (qits-3389): it starts, migrates its databases,
// checks every caller's roles as the Java service does, and answers 501 on
// each route until the route's feature lands.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-integrations-golib/telemetry"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
	"qits.wohlben.eu/qits-projects-goservice/internal/server"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

func main() { os.Exit(start()) }

// start runs the service until SIGINT or SIGTERM and returns its exit code.
func start() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, nil)
	stop()
	if err != nil {
		slog.Error("qits-projects-goservice stopped", "error", err)
		return 1
	}
	return 0
}

// run serves until ctx ends, configured from the environment. listening,
// when set, is told the address the server listens on.
func run(ctx context.Context, listening func(net.Addr)) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	tokens, err := auth.FromEnv()
	if err != nil {
		return err
	}
	shutdown, err := telemetry.Setup(ctx, telemetry.Options{Tokens: tokens})
	switch {
	case errors.Is(err, telemetry.ErrNoEndpoint):
		shutdown = func(context.Context) error { return nil }
	case err != nil:
		return err
	}
	defer shutdown(context.Background())
	log := telemetry.Logger("qits-projects-goservice")
	slog.SetDefault(log)

	pool, err := db.OpenFromEnv(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.Patience = cfg.DBRetryDeadline
	if _, err := db.Migrate(ctx, pool, migrations.FS, db.MigrateOptions{}); err != nil {
		return err
	}

	esCfg, err := db.ConfigFromPrefix("QITS_RESOURCE_EVENTSTREAM")
	if err != nil {
		return err
	}
	esdb, err := db.Open(ctx, esCfg)
	if err != nil {
		return err
	}
	defer esdb.Close()
	esdb.Patience = cfg.DBRetryDeadline
	if _, err := db.Migrate(ctx, esdb, eventstream.Migrations, db.MigrateOptions{}); err != nil {
		return err
	}
	d := &app.Deps{
		Config: cfg,
		DB:     pool,
		Auth:   auth.NewValidator(),
		Log:    log,
		// Repositories move to the githost (qits-3396 wires the real client).
		Repositories: repostub.Stub{GithostURL: cfg.GithostURL, Log: log},
		Githost:      githost.New(cfg.GithostURL, tokens),
		Hints:        &hints.Hub{},
		Workspaces:   workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("workspaces")),
		RoomHints:    &hints.Hub{},
		Tokens:       idptokens.New(auth.IdpURL(), tokens.ClientID, tokens.ClientSecret),
	}
	// The dispatch. Only when this service owns it (QITS_PROJECTS_DISPATCH_OWNED)
	// does a press reach qits-workspaces, a phase advance hand agents their
	// turns, and a listener act on qits-release's events; otherwise the Java
	// service owns them and this one answers a press 503.
	listeners := work.Own(d, cfg.DispatchOwned, workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("dispatch")))
	// The desk triggers: listened for and swept only when this service owns
	// the desks (QITS_PROJECTS_DESKS_OWNED).
	triggers, triggerListeners := desktriggers.Own(d, cfg.Desk.Owned)
	listeners = append(listeners, triggerListeners...)
	bus, err := eventstream.New(eventstream.Options{
		Tokens:        tokens,
		Client:        httpx.NewClient(nil),
		DB:            esdb,
		Causation:     func(ctx context.Context) string { return httpx.From(ctx).CausationID },
		WithCausation: httpx.WithCausation,
		OnBehalfOf:    func(ctx context.Context) string { return httpx.From(ctx).OnBehalfOf },
		Logger:        telemetry.Logger("eventstream"),
		Publisher:     Publisher,
		Listeners:     listeners,
	})
	if err != nil {
		return err
	}
	d.Bus = bus
	go bus.Run(ctx)

	refinement.Attach(d)
	// The desks. Only when this service owns them (QITS_PROJECTS_DESKS_OWNED)
	// does it ask qits-system for leases and run the keeper; otherwise the
	// Java service runs them and this one only serves the daemon's wire.
	var leases systemleases.Leases
	if cfg.Desk.SystemURL != "" {
		// Read only when the desks or the dispatch are owned: both check
		// the targets' workspace capacity.
		system := systemleases.New(cfg.Desk.SystemURL, tokens)
		d.Capacity = system
		if cfg.Desk.Owned {
			leases = system
		}
	}
	desks := desk.Attach(d, leases)
	go desks.Keep(ctx, cfg.Desk.SweepInterval)
	if triggers != nil {
		triggers.Prompter, triggers.Issues = desk.Prompter{S: desks}, work.Issues{S: work.Service{D: d}}
	}
	go triggers.Keep(ctx, cfg.Desk.TriggerSweepInterval)
	// The rooms' tokens and orphans, at boot and every hour.
	go refinement.Rooms{D: d}.Upkeep(ctx)

	// Seed and roll forward the shipped agent configuration, beside serving:
	// a surface without its row reads as its shipped default meanwhile.
	go agentconfig.Service{D: d}.Boot(ctx)

	// The agents' waits that cross the debounce, every 10 s, and the
	// pre-approved runs their met needs left held, once at boot.
	go work.Service{D: d}.KeepSweepingWaits(ctx, work.WaitingSweepInterval)
	go work.Service{D: d}.ResumeHeld(ctx)
	if cfg.DispatchOwned {
		// The floor under the wrapper-endings listener: VERIFIED tickets
		// whose wrapper release ended, every 10 minutes.
		go work.Service{D: d}.KeepReconcilingVerified(ctx, work.WrapperDoneInterval)
	}

	var probes health.Registry
	probes.AddReadiness("database", pool.Ping)
	probes.AddReadiness("eventstream database", esdb.Ping)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.New(d, &probes, api.Tables...),
		ReadHeaderTimeout: 30 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	errs := make(chan error, 1)
	go func() { errs <- srv.Serve(ln) }()
	log.Info("qits-projects-goservice listening", "addr", cfg.Addr)
	if listening != nil {
		listening(ln.Addr())
	}
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return srv.Shutdown(stopCtx)
}

// Publisher names this service on every event it publishes: its application
// name, fixed, so its events can be told from the Java service's while both
// run.
const Publisher = "qits-projects-goservice"
