package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

func (b *builder) serveCommand() *cobra.Command {
	var allowNonLoopback, noProcessor bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the HTTP API, and MCP at /projects/<slug>/mcp",
		Long: `Serves the HTTP API from a database until interrupted, and MCP for each
of its projects at /projects/<slug>/mcp.

It needs no project: it reads no project config file, and --project-dir has no
effect. Settings come from the user config file, --config, ` + config.EnvPrefix + `* environment
variables and flags.

storage.driver chooses the database: sqlite, the default, or postgres.

With sqlite it is the file at storage.path, set in the user config file, a
--config file or ` + config.EnvVar("storage.path") + `, and has no default. A relative
path is taken from the working directory. It is created or migrated as needed.

With postgres the connection URL is read from the environment variable that
storage.postgres.url_env names, RALPH_POSTGRES_URL unless set otherwise. Every
project in the database is served, and storage.path and storage.postgres.project
are not used. serve never migrates the database: run "` + names.Binary + ` db migrate" with
the server's settings before the first start, and again after an upgrade that
asks for it.

Every request but GET /v1/health and GET /v1/openapi.yaml needs an API key,
those for MCP included, sent as "Authorization: Bearer <key>".

While it serves, it also does the work of "` + names.Binary + ` process" for every
project: every processor.interval it delivers recorded events to webhooks, Jira
cards and issue write-back and embeds queued text, as the server's configuration
says. It also runs the card syncs and reconciles requested through the API. Every
project shares those settings, and the environment of serve must hold the
secrets they name. With --no-processor or server.processor false it does none of
that work, which stays queued.

The server listens on server.listen. An address that is not loopback is refused
without --allow-non-loopback; TLS must then be provided by a reverse proxy.

On SIGINT or SIGTERM it stops accepting requests and starting deliveries,
embeddings and cards, gives those in flight up to server.shutdown_timeout to
finish and exits 0. If any had to be cut off, it exits 1; a delivery or embedding
cut off is tried again after a restart. A card sync or reconcile that did not
finish is queued again.`,
		Example: "  " + names.Binary + " serve --config /etc/" + names.Binary + "/server.yaml\n" +
			"  " + config.EnvVar("storage.path") + "=/var/lib/" + names.Binary + "/server.db " + names.Binary + " serve",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annotationSkipAuto: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.serve(cmd.Context(), cmd.Flags(), allowNonLoopback, noProcessor)
		},
	}
	f := cmd.Flags()
	f.String("listen", "", "host:port to listen on (overrides server.listen)")
	f.BoolVar(&allowNonLoopback, "allow-non-loopback", false, "allow listening on an address that is not loopback")
	f.BoolVar(&noProcessor, "no-processor", false, "do no delivery or embedding, leaving the work queued (\""+
		names.Binary+" process\" cannot do it for a database with several projects)")
	return cmd
}

// serve runs the API server until ctx is cancelled.
func (b *builder) serve(ctx context.Context, flags *pflag.FlagSet, allowNonLoopback, noProcessor bool) (err error) {
	loaded, err := loadLayers(b.rt, "", flags)
	if err != nil {
		return err
	}
	cfg := loaded.Config
	exposed, err := checkListenAddress(cfg.Server.Listen, allowNonLoopback)
	if err != nil {
		return err
	}
	st, database, err := b.openServerDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	// Before serving, so that no request is the first to generate it.
	if _, err := store.EnsureStoreID(ctx, st); err != nil {
		return err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Server.Listen)
	if err != nil {
		return err
	}
	log := newLogger(b.rt.Err, cfg.Log)
	announce(log, ln.Addr().String(), database, exposed)

	newHandler := b.rt.NewAPIHandler
	if newHandler == nil {
		newHandler = api.New
	}
	env := func(name string) (string, bool) { return lookupEnviron(b.rt.Environ, name) }
	services := appservice.NewFactory(st, cfg, log, b.vertexOptions...)
	proc := b.newServerProcessor(st, cfg, log, services)
	handler := newHandler(api.Options{
		Logger:         log,
		MaxBodyBytes:   cfg.Server.MaxBodyBytes,
		Healthy:        storeHealth(st),
		Version:        b.buildVersion,
		ConfirmOutline: cfg.Receive.ConfirmOutline,
		PublicHosts:    cfg.Server.PublicHosts,
		Identity:       st,
		Projects:       st,
		Services:       proc.registering(ctx, services),
		Administration: st,
		Sender:         b.sender,
		Env:            env,
		Tracker:        func() (issuetracker.Tracker, error) { return issuetracker.Require(cfg, env) },
	})
	if b.wrapHandler != nil {
		handler = b.wrapHandler(handler)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	if noProcessor || !cfg.Server.Processor {
		log.Info("event processing is off; deliveries, embeddings and card jobs stay queued")
	} else {
		procCtx, stopProcessor := context.WithCancel(ctx)
		processed := make(chan error, 1)
		go func() { processed <- proc.run(procCtx, cfg.Server.ShutdownTimeout) }()
		// Before the store closes.
		defer func() {
			stopProcessor()
			err = errors.Join(err, <-processed)
		}()
	}
	return serveUntilDone(ctx, srv, ln, cfg.Server.ShutdownTimeout)
}

// checkListenAddress applies the address rule; exposed reports an allowed address that is not loopback.
func checkListenAddress(listen string, allowNonLoopback bool) (exposed bool, err error) {
	switch err := api.CheckLoopback(listen); {
	case err == nil:
		return false, nil
	case allowNonLoopback:
		return true, nil
	default:
		return false, err
	}
}

func announce(log *slog.Logger, address string, database slog.Attr, exposed bool) {
	log.Info("listening", "address", address, database)
	if exposed {
		log.Warn("listening on a non-loopback address; TLS must be provided by a reverse proxy", "address", address)
	}
}

// storeHealth reads one metadata value, whose absence still proves the store answers.
func storeHealth(st store.Store) func(context.Context) error {
	return func(ctx context.Context) error {
		if _, err := st.GetMeta(ctx, store.StoreIDMetaKey); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	}
}

// serveUntilDone serves ln until ctx is cancelled, then gives requests in flight up to grace to finish.
func serveUntilDone(ctx context.Context, srv *http.Server, ln net.Listener, grace time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return errors.Join(err, srv.Close())
	case <-ctx.Done():
	}
	graceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	err := srv.Shutdown(graceCtx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("requests still running after server.shutdown_timeout (%s) were cut off: %w", grace, err)
	}
	if err != nil {
		err = errors.Join(err, srv.Close())
	}
	if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}
	return err
}
