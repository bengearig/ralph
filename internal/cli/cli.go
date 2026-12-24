// Package cli builds ralph's command tree. Commands read the process only through Runtime.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/watch"
	"github.com/bengearig/ralph/internal/webhook"
)

// Runtime carries everything a command needs from the process.
type Runtime struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
	// Environ is in os.Environ form.
	Environ []string
	WorkDir string
	// ConfigDir returns the user configuration directory.
	ConfigDir func() (string, error)
	// IsTerminal reports whether r is an interactive terminal; nil checks for a character device.
	IsTerminal func(r io.Reader) bool
	// ErrIsTerminal reports whether standard error is an interactive terminal.
	ErrIsTerminal bool
	// OutIsTerminal reports whether standard output is an interactive terminal.
	OutIsTerminal bool
	// OutSize returns the size of the output terminal; ok is false when unknown. A nil function means unknown.
	OutSize func() (width, height int, ok bool)
	// StoreOptions are applied to every SQLite store a command opens. Production leaves it empty.
	StoreOptions []sqlite.Option
	// PostgresOptions is StoreOptions for a PostgreSQL store.
	PostgresOptions []postgres.Option
	// DetectFileSystem replaces the detection of the database's file system; production leaves it nil.
	DetectFileSystem fscheck.Detector
	// NewAPIHandler builds the handler serve runs; nil means api.New, as in production.
	NewAPIHandler func(api.Options) http.Handler
}

type builder struct {
	rt     Runtime
	root   *cobra.Command
	log    *slog.Logger
	loaded *config.Loaded
	// watchClock drives watches; nil means the real clock.
	watchClock watch.Clock
	// clock supplies the time of source checks and server administration; nil means the real clock.
	clock func() time.Time
	// notifiers are handed to each opened app; tests set them.
	notifiers []notifier.Notifier
	// sender replaces the webhook sender; nil means the default.
	sender *webhook.Sender
	// cardProvider replaces the task manager provider's builder; nil means the default.
	cardProvider func() (taskmanager.Provider, error)
	// cardJobLease replaces how long the server claims a card job; tests set it.
	cardJobLease time.Duration
	// tracker replaces the issue tracker; nil means the configured one.
	tracker issuetracker.Tracker
	// writeBackTracker replaces the builder of the issues notifier's tracker; nil means the configured one.
	writeBackTracker func() (issuetracker.Tracker, error)
	// lookupHarness replaces the harness lookup; nil means newLoopHarness.
	lookupHarness harnessLookup
	// chainOverview replaces loop.Overview in loop --merge; nil means the default.
	chainOverview chainOverviewFunc
	// wrapHandler wraps the handler serve runs; nil leaves it as it is.
	wrapHandler func(http.Handler) http.Handler
}

// Execute runs the command line and returns its error; cancellation of ctx is reported as errs.ErrInterrupted.
func Execute(ctx context.Context, rt Runtime, args []string) error {
	return newBuilder(rt).execute(ctx, args)
}

func newBuilder(rt Runtime) *builder {
	a := &builder{rt: rt}
	a.log = slog.New(slog.NewTextHandler(rt.Err, &slog.HandlerOptions{Level: slog.LevelWarn}))

	root := &cobra.Command{
		Use:           names.Binary,
		SilenceUsage:  true,
		SilenceErrors: true,

		PersistentPreRunE: a.checkFreshness,
	}
	root.SetIn(rt.In)
	root.SetOut(rt.Out)
	root.SetErr(rt.Err)

	f := root.PersistentFlags()
	f.String("project-dir", "", "project directory (default: the working directory)")
	f.String("config", "", "extra configuration file")
	f.String("log-level", "", "log level: debug, info, warn, or error")
	f.Bool("json", false, "write results as JSON")

	root.AddCommand(
		a.versionCommand(), a.configCommand(), a.initCommand(), a.initiativeCommand(), a.receiveCommand(), a.milestoneCommand(),
		a.taskCommand(), a.noteCommand(), a.docCommand(), a.statusCommand(), a.mcpCommand(), a.projectCommand(), a.webhookCommand(), a.searchCommand(), a.indexCommand(), a.processCommand(), a.migrateCommand(), a.planCommand(), a.importCommand(), a.loopCommand(), a.prCommand(), a.syncCommand(), a.cardsCommand(), a.updateCommand(), a.sourceCommand(), a.serveCommand(), a.serverCommand(), a.dbCommand(),
	)
	a.root = root
	return a
}

func (a *builder) execute(ctx context.Context, args []string) error {
	a.root.SetArgs(args)
	err := a.root.ExecuteContext(ctx)
	if err != nil && errors.Is(err, context.Canceled) {
		return errs.ErrInterrupted
	}
	return err
}

// load reads the configuration once per run and builds the logger from it.
func (a *builder) load() (*config.Loaded, error) {
	if a.loaded != nil {
		return a.loaded, nil
	}
	flags := a.root.Flags()
	projectDir, err := flags.GetString("project-dir")
	if err != nil {
		return nil, err
	}
	if projectDir == "" {
		projectDir = a.rt.WorkDir
	}
	loaded, err := loadConfig(a.rt, projectDir, flags)
	if err != nil {
		return nil, err
	}
	a.loaded = loaded
	a.log = newLogger(a.rt.Err, loaded.Config.Log)
	return loaded, nil
}

// loadConfig merges every configuration layer for projectDir.
func loadConfig(rt Runtime, projectDir string, flags *pflag.FlagSet) (*config.Loaded, error) {
	return loadLayers(rt, config.ProjectPath(projectDir), flags)
}

// loadLayers merges the configuration layers; an empty projectFile leaves the project's out.
func loadLayers(rt Runtime, projectFile string, flags *pflag.FlagSet) (*config.Loaded, error) {
	extra, err := flags.GetString("config")
	if err != nil {
		return nil, err
	}
	src := config.Sources{
		ProjectFile: projectFile,
		ExtraFile:   extra,
		Environ:     rt.Environ,
		Flags:       flags,
	}
	if rt.ConfigDir != nil {
		dir, err := rt.ConfigDir()
		if err != nil {
			return nil, fmt.Errorf("locating user config directory: %w", err)
		}
		src.GlobalFile = config.GlobalPath(dir)
	}
	return config.Load(src)
}

func newLogger(w io.Writer, c config.LogConfig) *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.Level)); err != nil {
		level = slog.LevelWarn
	}
	opts := &slog.HandlerOptions{Level: level}
	if c.Format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
