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
	"qits.wohlben.eu/qits-integrations-golib/telemetry"
	"qits.wohlben.eu/qits-integrations-golib/tlscert"
	"qits.wohlben.eu/qits-integrations-golib/tlsserve"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/api"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	internalcert "qits.wohlben.eu/qits-projects-goservice/internal/certificate"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/ingress"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
	"qits.wohlben.eu/qits-projects-goservice/internal/releases"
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
	stopHangups := ignoreHangups(slog.Default())
	err := run(ctx, nil)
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
	// qits-system's lease events, applied to the desks only when owned.
	var desks *desk.Service
	if cfg.Desk.Owned {
		listeners = append(listeners, desk.LeaseListener(func() *desk.Service { return desks }))
	}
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
	desks = desk.Attach(d, leases)
	go desks.Keep(ctx, cfg.Desk.SweepInterval)
	if triggers != nil {
		triggers.Prompter, triggers.Issues = desk.Prompter{S: desks}, work.Issues{S: work.Service{D: d}}
	}
	go triggers.Keep(ctx, cfg.Desk.TriggerSweepInterval)
	// The rooms' tokens and orphans, at boot and every hour.
	go refinement.Rooms{D: d}.Upkeep(ctx)

	// The boot passes: every project's project.yml re-asserted and its
	// reserved slug named, every idea's status re-derived.
	go func() {
		projects.Service{D: d}.Boot(ctx)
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
	if cfg.DispatchOwned {
		// The floor under the wrapper-endings listener: VERIFIED tickets
		// whose wrapper release ended, every 10 minutes.
		go work.Service{D: d}.KeepReconcilingVerified(ctx, work.WrapperDoneInterval)
	}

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

	handler := ingress.Wrap(server.New(d, &probes, api.Tables...), ingressOptions(cfg, certificate, validator, tokens, log))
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
