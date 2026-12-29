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
	"os"
	"os/signal"
	"syscall"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/health"
	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-integrations-golib/live"
	"qits.wohlben.eu/qits-integrations-golib/telemetry"
	"qits.wohlben.eu/qits-integrations-golib/tlscert"
	"qits.wohlben.eu/qits-integrations-golib/tlsserve"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	internalcert "qits.wohlben.eu/qits-projects-goservice/internal/certificate"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/ingress"
	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/releases"
	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
	"qits.wohlben.eu/qits-projects-goservice/internal/server"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemtargets"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	"qits.wohlben.eu/qits-projects-goservice/migrations"
)

func main() { os.Exit(start(nil)) }

// start runs the service until SIGINT or SIGTERM and returns its exit code.
// listening, when set, is told the bound addresses.
func start(listening func(plain, secure net.Addr)) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	stopHangups := ignoreHangups(slog.Default())
	err := run(ctx, listening)
	stopHangups()
	stop()
	if err != nil {
		slog.Error("qits-projects-goservice stopped", "error", err)
		return 1
	}
	return 0
}

// ignoreHangups makes a SIGHUP a log line instead of a stop (Java
// HangupImmunity): this service runs as PID 1 with no terminal to lose, so
// a hangup is never somebody's session ending. It answers the undo.
func ignoreHangups(log *slog.Logger) func() {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range hup {
			log.Warn("ignored a SIGHUP: only SIGINT and SIGTERM stop this service")
		}
	}()
	return func() {
		signal.Stop(hup)
		close(hup)
		<-done
	}
}

// run serves until ctx ends, configured from the environment. listening,
// when set, is told the addresses the server listens on: plain, and TLS (nil
// without a certificate).
func run(ctx context.Context, listening func(plain, secure net.Addr)) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	tokens, err := auth.FromEnv()
	if err != nil {
		return err
	}
	certificate, err := certificateFromEnv(cfg, tokens)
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
	validator := auth.NewValidator()
	gh := githost.New(cfg.GithostURL, tokens)
	d := &app.Deps{
		Config:       cfg,
		DB:           pool,
		Auth:         validator,
		Log:          log,
		Repositories: repostub.NewGithost(gh),
		Githost:      gh,
		Releases:     releases.New(cfg.ReleaseURL, tokens, gh),
		Deployments:  deployments.New(cfg.DeploymentsURL, tokens),
		Targets:      systemtargets.New(cfg.SystemURL, tokens),
		Hints:        &hints.Hub{},
		Workspaces:   workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("workspaces")),
		RoomHints:    &hints.Hub{},
		// With ctx: no deployment waits for an open page.
		Live: live.NewHub(ctx, live.Options{Log: log}),
	}
	d.Assignees = &assignees.Directory{Users: assignees.NewIdpUsers(auth.IdpURL(), tokens),
		Agents: workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("assignees"))}
	d.Workers = workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("workers"))
	d.Turns = workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("turns"))
	listeners := work.Listeners(d)
	triggers := desktriggers.New(d)
	listeners = append(listeners, triggers.Listener())
	listeners = certificateListener(listeners, certificate)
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
	// The desk's capacity: qits-workspaces counts qits-system's leases and the nodes' memory (qits-5341).
	d.Capacity = systemleases.New(cfg.WorkspacesURL, tokens)
	if cfg.NodesURL != "" {
		d.Suggestions = nodescontrol.New(cfg.NodesURL, tokens)
	}
	desks := desk.Attach(d)
	desks.Runner = workspaces.New(cfg.WorkspacesURL, tokens, telemetry.Logger("projectagents"))
	desks.Triggers = triggers
	go desks.Keep(ctx, cfg.Desk.SweepInterval)
	triggers.Prompter, triggers.Issues = desk.Prompter{S: desks}, work.Issues{S: work.Service{D: d}}
	go triggers.Keep(ctx, cfg.Desk.TriggerSweepInterval)
	// The rooms' leftover tokens and orphans, at boot and every hour.
	go refinement.Rooms{D: d}.Upkeep(ctx)

	// The boot passes: every project's project.yml re-asserted, every idea's
	// status re-derived.
	go func() {
		unread := projects.Service{D: d}.Boot(ctx)
		go projects.Service{D: d}.AskAgain(ctx, unread, projects.AskAgainAfter)
		if _, err := (ideas.Service{D: d}).ReconcileAll(ctx); err != nil {
			log.Warn("the idea status reconcile failed; the next boot tries again", "error", err)
		}
	}()

	// Seed and roll forward the shipped agent configuration, beside serving:
	// a surface without its row reads as its shipped default meanwhile.
	go agentconfig.Service{D: d}.Boot(ctx)

	// The agents' waits that cross the debounce, every 10 s, and the
	// pre-approved runs their met needs left held, once at boot.
	go work.Service{D: d}.KeepSweepingWaits(ctx, work.WaitingSweepInterval)
	go work.Service{D: d}.ResumeHeld(ctx)
	// The needs that are no work items: the dates when they are due, the
	// release requests and branches at boot and every 10 minutes.
	go work.Service{D: d}.KeepNeeds(ctx, work.NeedsSweepInterval)
	// The assignees from before the ids get theirs, once.
	go work.Service{D: d}.IdentifyHolders(ctx, work.IdentifyAgainAfter)
	// The work whose holder is gone, and each project's issue about it.
	go work.Service{D: d}.KeepSweepingOrphans(ctx, cfg.OrphanSweepInterval)
	// The items in work and the workers that hold them, unless it is off.
	go work.Service{D: d}.KeepQueue(ctx, work.QueueInterval)
	// The given-up branches: the calls that broke off, and what was pushed
	// again without its event being heard, now and every 5 minutes.
	go work.Service{D: d}.KeepGivenUp(ctx, work.GivenUpInterval)
	// The VERIFIED tickets that may have nothing left to release now.
	go work.Service{D: d}.KeepClosingVerified(ctx)
	// The floor under it and its listeners: every VERIFIED ticket, soon after
	// the start and every 10 minutes.
	go work.Service{D: d}.KeepReconcilingVerified(ctx, work.WrapperDoneAfterStart, work.WrapperDoneInterval)

	var probes health.Registry
	probes.AddReadiness("database", pool.Ping)
	probes.AddReadiness("eventstream database", esdb.Ping)
	if certificate != nil {
		probes.AddReadiness("public-certificate", func(context.Context) error {
			if !certificate.Ready() {
				return errors.New("no public certificate yet")
			}
			return nil
		})
	}

	handler := ingress.Wrap(server.New(d, &probes), ingressOptions(cfg, certificate, validator, tokens, log))
	plain, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	opts := tlsserve.Options{
		PlainListener: plain,
		Log:           log,
		// The drain the service had before tlsserve.
		Linger: 30 * time.Second,
		// Without a certificate the service stops as it did before: no
		// delay. With one, tlsserve's 5 s, so pooled clients move on.
		ShutdownDelay: -1,
	}
	var secure net.Addr
	if certificate != nil {
		tl, err := net.Listen("tcp", cfg.TLSAddr)
		if err != nil {
			plain.Close()
			return err
		}
		opts.Source, opts.TLSListener, opts.ShutdownDelay, secure = certificate, tl, 0, tl.Addr()
	}
	log.Info("qits-projects-goservice listening", "addr", plain.Addr().String(), "tls", secure != nil,
		"gate", certificate != nil && cfg.Ingress.Gate)
	if listening != nil {
		listening(plain.Addr(), secure)
	}
	return tlsserve.Serve(ctx, handler, opts)
}

// certificateFromEnv holds the certificate in memory (qits-3258, qits-4193):
// the one the deployer hands over for `tls: wildcard` (QITS_TLS_CERT_FILE,
// QITS_TLS_KEY_FILE), then each new one from qits-certificates, fetched with
// the service's bearer. Nil: no file named, or direct ingress turned off with
// QITS_INGRESS_TLS_ENABLED=false. One file without the other, or a pair that
// does not load, refuses to start; the files alone are enough to start.
func certificateFromEnv(cfg config.Config, tokens tlscert.TokenSource) (*tlscert.Holder, error) {
	if !cfg.Ingress.TLS {
		return nil, nil
	}
	return internalcert.FromEnv(tlscert.Options{Tokens: tokens})
}

// certificateListener adds the holder's listener to the durable listeners
// when there is a certificate.
func certificateListener(listeners []eventstream.Listener, certificate *tlscert.Holder) []eventstream.Listener {
	if certificate == nil {
		return listeners
	}
	return append(listeners, internalcert.Listener(certificate))
}

// ingressOptions: with a certificate, the gate (unless turned off) and CORS
// (unless turned off); without one, nothing, as before qits-3260.
func ingressOptions(cfg config.Config, certificate *tlscert.Holder, validator *auth.Validator,
	tokens *auth.ClientCredentials, log *slog.Logger) ingress.Options {
	if certificate == nil {
		return ingress.Options{}
	}
	o := ingress.Options{CORS: cfg.Ingress.CORS}
	if cfg.Ingress.Gate {
		o.Gate = &auth.Normalizer{Validator: validator, Client: tokens, Log: log}
	}
	return o
}

// Publisher names this service on every event it publishes: its application
// name, fixed, so its events can be told from the Java service's while both
// run.
const Publisher = "qits-projects-goservice"
