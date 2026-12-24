package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	_ "github.com/bengearig/ralph/internal/issuetracker/github" // registers the github issue tracker
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storecheck"
	"github.com/bengearig/ralph/internal/storeopen"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/watch"
	"github.com/bengearig/ralph/internal/webhook"
	"github.com/bengearig/ralph/internal/writeback"
)

// app is an opened project: its store, its application and its configuration.
type app struct {
	application application.Application
	// svc is the local service; read it through localService.
	svc        *service.Service
	st         store.Store
	project    store.ImplicitProject
	projectDir string
	cfg        *config.Config
	rt         Runtime
	log        *slog.Logger
	json       bool
	watchClock watch.Clock
	proc       *processor.Processor
	notifiers  []notifier.Notifier
	// sender posts webhooks; tests replace it.
	sender *webhook.Sender
	// cardProvider builds the task manager provider on its first use; tests
	// replace it.
	cardProvider func() (taskmanager.Provider, error)
	// tracker replaces the issue tracker; tests set it.
	tracker issuetracker.Tracker
	// writeBackTracker builds the issue tracker the issues notifier writes
	// to, on first use; tests replace it.
	writeBackTracker func() (issuetracker.Tracker, error)
	// lookupHarness finds the configured harness; tests replace it.
	lookupHarness harnessLookup
	// chainOverview reads an initiative's state for loop --merge; tests
	// replace it.
	chainOverview chainOverviewFunc
}

// findProjectDir returns the nearest directory, starting at flag or else the working directory, that holds names.ProjectDir.
func findProjectDir(rt Runtime, flag string) (string, error) {
	start := flag
	if start == "" {
		start = rt.WorkDir
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	switch {
	case err != nil:
		return "", fmt.Errorf("project directory: %w", err)
	case !info.IsDir():
		return "", fmt.Errorf("project directory %s is not a directory", abs)
	}
	for dir := abs; ; {
		if info, err := os.Stat(filepath.Join(dir, names.ProjectDir)); err == nil && info.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", notFoundError{fmt.Sprintf("no %s directory found from %s or any parent; run \"%s init\"",
		names.ProjectDir, abs, names.Binary)}
}

// notFoundError carries a message of its own and satisfies errors.Is(err, store.ErrNotFound).
type notFoundError struct{ msg string }

func (e notFoundError) Error() string { return e.msg }
func (e notFoundError) Unwrap() error { return store.ErrNotFound }

// openApp discovers the project, loads its configuration and opens its store. The caller closes the app.
func openApp(ctx context.Context, rt Runtime, flags *pflag.FlagSet, opts ...appOption) (*app, error) {
	flagDir, err := flags.GetString("project-dir")
	if err != nil {
		return nil, err
	}
	asJSON, err := flags.GetBool("json")
	if err != nil {
		return nil, err
	}
	projectDir, err := findProjectDir(rt, flagDir)
	if err != nil {
		return nil, err
	}
	loaded, err := loadConfig(rt, projectDir, flags)
	if err != nil {
		return nil, err
	}
	cfg := loaded.Config
	if err := requireProjectSetting(cfg); err != nil {
		return nil, err
	}
	storeOpts := rt.openOptions(projectDir, cfg)
	st, err := storeopen.Open(ctx, storeOpts)
	if err != nil {
		return nil, err
	}
	project, err := selectProject(ctx, st, projectDir, storeopen.Location(storeOpts), cfg)
	if err != nil {
		return nil, errors.Join(err, st.Close())
	}
	a, err := wireApp(ctx, st, project, rt, projectDir, cfg, opts)
	if err != nil {
		return nil, errors.Join(err, st.Close())
	}
	a.json = asJSON
	return a, nil
}

// openOptions is how a command opens the configured store, taking a relative database path from baseDir.
func (rt Runtime) openOptions(baseDir string, cfg *config.Config) storeopen.Options {
	return storeopen.Options{
		Config:           cfg,
		BaseDir:          baseDir,
		LookupEnv:        func(name string) (string, bool) { return lookupEnviron(rt.Environ, name) },
		SQLite:           rt.StoreOptions,
		Postgres:         rt.PostgresOptions,
		DetectFileSystem: rt.DetectFileSystem,
	}
}

// requireProjectSetting refuses a Postgres store, whose projects share one
// database, unless the checkout names its own.
func requireProjectSetting(cfg *config.Config) error {
	if cfg.Storage.Driver == config.StorageDriverPostgres && cfg.Storage.Postgres.Project == "" {
		return fmt.Errorf("%w: storage.postgres.project: not set; set it to the slug of this checkout's project",
			domain.ErrInvalid)
	}
	return nil
}

// selectProject returns the checkout's project once the store ID check passes.
// A SQLite database gets its project when it has none; in Postgres only init
// creates one.
func selectProject(ctx context.Context, st store.Store, projectDir, database string, cfg *config.Config) (store.ImplicitProject, error) {
	var none store.ImplicitProject
	if cfg.Storage.Driver != config.StorageDriverPostgres {
		// Before the project is created, so a refused database gets none.
		if err := checkStoreID(ctx, st, projectDir, database, cfg); err != nil {
			return none, err
		}
		return store.EnsureImplicitProject(ctx, st, cfg.ProjectName(projectDir))
	}
	// Before the store ID check, which writes, so a refused command writes nothing.
	project, err := store.ProjectBySlug(ctx, st, cfg.Storage.Postgres.Project)
	if errors.Is(err, store.ErrNotFound) {
		return none, fmt.Errorf("storage.postgres.project: %w; correct the setting, or run %q to create what is missing",
			err, names.Binary+" init")
	}
	if err != nil {
		return none, err
	}
	return project, checkStoreID(ctx, st, projectDir, database, cfg)
}

func wireApp(ctx context.Context, st store.Store, project store.ImplicitProject, rt Runtime, projectDir string, cfg *config.Config,
	opts []appOption,
) (*app, error) {
	var err error
	log := newLogger(rt.Err, cfg.Log)
	svcOpts := appservice.Options(cfg, log)
	if svcOpts.LoopScope, err = loopScope(rt, projectDir, cfg); err != nil {
		return nil, err
	}
	svcOpts.ProjectID = project.Project.ID
	svcOpts.LoopGuard = looplock.NewGuard(config.LoopLockPath(projectDir, cfg))
	svcOpts.TakenStoreIDs = takenStoreIDs(projectDir, cfg)
	svc, err := service.New(st, svcOpts)
	if err != nil {
		return nil, err
	}
	a := &app{application: svc, svc: svc, st: st, project: project, projectDir: projectDir, cfg: cfg, rt: rt, log: log, sender: webhook.NewSender()}
	for _, o := range opts {
		o(a)
	}
	if a.proc, err = a.newProcessor(svcOpts.Index); err != nil {
		return nil, err
	}
	return a, nil
}

// localService is the service behind a.application, for what needs more than
// that interface.
func (a *app) localService() *service.Service { return a.svc }

// newProcessor builds the processor of the app's project over its notifiers,
// embedding with index when it has an embedder.
func (a *app) newProcessor(index *search.Index) (*processor.Processor, error) {
	list, err := a.notifierList()
	if err != nil {
		return nil, err
	}
	handlers, err := notifier.Handlers(list)
	if err != nil {
		return nil, err
	}
	var indexer processor.Indexer
	if index.Embedder != nil {
		indexer = index
	}
	return processor.New(processor.Options{
		Store:     a.st,
		ProjectID: a.project.Project.ID,
		Handlers:  handlers,
		Indexer:   indexer,
		Clock:     func() time.Time { return time.Now().UTC() },
		Log:       a.log,
	})
}

// loopScope is the limit a loop's session marker puts on the project's store.
func loopScope(rt Runtime, projectDir string, cfg *config.Config) (*service.LoopScope, error) {
	value, _ := lookupEnviron(rt.Environ, names.LoopSessionEnv)
	if value == "" {
		return nil, nil
	}
	return loop.ParseSessionMarker(value, config.StoreIdentity(projectDir, cfg))
}

// takenStoreIDs returns a reader of the identifiers that have an ID file in the
// plan directory.
func takenStoreIDs(projectDir string, cfg *config.Config) func() (map[string]bool, error) {
	return func() (map[string]bool, error) {
		dir := config.PlanDir(projectDir, cfg)
		ids, err := planfile.StoreIDs(dir)
		if err != nil {
			return nil, fmt.Errorf("read the store identifiers in the plan directory %s: %w", dir, err)
		}
		return ids, nil
	}
}

// checkStoreID gives the database an identifier and refuses one that differs
// from the checkout's record.
func checkStoreID(ctx context.Context, st store.Store, projectDir, database string, cfg *config.Config) error {
	id, err := store.EnsureStoreIDAvoiding(ctx, st, nil, takenStoreIDs(projectDir, cfg))
	if err != nil {
		return err
	}
	return storecheck.Verify(filepath.Join(projectDir, names.ProjectDir), database, id)
}

// appOption adjusts an app before its processor is built.
type appOption func(*app)

func withNotifiers(ns []notifier.Notifier) appOption {
	return func(a *app) { a.notifiers = ns }
}

func withCardProvider(f func() (taskmanager.Provider, error)) appOption {
	return func(a *app) {
		if f != nil {
			a.cardProvider = f
		}
	}
}

func withTracker(t issuetracker.Tracker) appOption {
	return func(a *app) { a.tracker = t }
}

func withWriteBackTracker(f func() (issuetracker.Tracker, error)) appOption {
	return func(a *app) {
		if f != nil {
			a.writeBackTracker = f
		}
	}
}

func withHarnessLookup(f harnessLookup) appOption {
	return func(a *app) { a.lookupHarness = f }
}

func withSender(s *webhook.Sender) appOption {
	return func(a *app) {
		if s != nil {
			a.sender = s
		}
	}
}

// notifierList returns the app's notifiers; it is the one place a notifier is added.
func (a *app) notifierList() ([]notifier.Notifier, error) {
	hooks, err := webhook.New(webhook.Notifier{
		Store:     a.st,
		ProjectID: a.project.Project.ID,
		Sender:    a.sender,
		Env:       a.lookupEnv,
	})
	if err != nil {
		return nil, err
	}
	list := []notifier.Notifier{hooks}
	if a.cfg.TaskManager.Provider != config.TaskManagerNone {
		cn, err := cards.New(cards.Notifier{
			Store:        a.st,
			Source:       a.application,
			ProviderName: a.cfg.TaskManager.Provider,
			Provider:     a.cardProviderFunc(),
			Config:       a.cfg.TaskManager,
			Log:          a.log,
		})
		if err != nil {
			return nil, err
		}
		list = append(list, cn)
	}
	if a.cfg.IssueTracker.WritesBack() {
		wn, err := writeback.New(writeback.Notifier{
			Store:   a.st,
			Source:  a.localService().WithImplicit(),
			Tracker: a.writeBackTrackerFunc(),
		})
		if err != nil {
			return nil, err
		}
		list = append(list, wn)
	}
	return append(list, a.notifiers...), nil
}

// writeBackTrackerFunc is the function that builds the issue tracker the
// issues notifier writes to, the one tests replace.
func (a *app) writeBackTrackerFunc() func() (issuetracker.Tracker, error) {
	if a.writeBackTracker != nil {
		return a.writeBackTracker
	}
	return func() (issuetracker.Tracker, error) { return issuetracker.Require(a.cfg, a.lookupEnv) }
}

// cardProviderFunc is the function that builds the task manager provider, the
// one tests replace.
func (a *app) cardProviderFunc() func() (taskmanager.Provider, error) {
	if a.cardProvider != nil {
		return a.cardProvider
	}
	return a.newCardProvider
}

// newCardProvider builds and validates the configured task manager provider.
func (a *app) newCardProvider() (taskmanager.Provider, error) {
	p, err := taskmanager.New(a.cfg, a.lookupEnv)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("no task manager provider is configured")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// lookupEnv looks a name up in the runtime's environment.
func (a *app) lookupEnv(name string) (string, bool) {
	return lookupEnviron(a.rt.Environ, name)
}

// lookupEnviron looks a name up in "NAME=value" entries, the last one winning.
func lookupEnviron(environ []string, name string) (string, bool) {
	for i := len(environ) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(environ[i], name+"="); ok {
			return v, true
		}
	}
	return "", false
}

// Close releases the store.
func (a *app) Close() error { return a.st.Close() }

// appOptions are the builder's replacements for the parts of an app.
func (b *builder) appOptions() []appOption {
	return []appOption{
		withNotifiers(b.notifiers), withSender(b.sender), withCardProvider(b.cardProvider), withTracker(b.tracker),
		withWriteBackTracker(b.writeBackTracker), withHarnessLookup(b.lookupHarness),
	}
}

// withApp opens the project for cmd, runs fn and closes the app, joining a close error to fn's.
func (b *builder) withApp(cmd *cobra.Command, fn func(ctx context.Context, a *app) error) error {
	a, err := openApp(cmd.Context(), b.rt, cmd.Flags(), b.appOptions()...)
	if err != nil {
		return err
	}
	a.watchClock = b.watchClock
	a.chainOverview = b.chainOverview
	if a.cfg.Processor.Auto && cmd.Annotations[annotationSkipAuto] == "" {
		a.autoProcess(cmd.Context())
	}
	return errors.Join(fn(cmd.Context(), a), a.Close())
}

// annotationSkipAuto marks a command that makes no automatic processing pass before it runs.
const annotationSkipAuto = "ralph.skip_auto_process"

// autoProcess makes one pass bounded by processor.auto_timeout; a failure only warns.
func (a *app) autoProcess(ctx context.Context) {
	timeout := a.cfg.Processor.AutoTimeout
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := a.proc.Once(pctx, processor.PassOptions{})
	switch {
	case err == nil:
	case errors.Is(pctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		a.warn(fmt.Sprintf("stopped processing queued work after %s; the rest stays queued", timeout))
	default:
		a.warn(fmt.Sprintf("processing queued work: %v", err))
	}
	if res.Failed > 0 {
		a.warn(fmt.Sprintf("%d queued item(s) failed; run %q", res.Failed, names.Binary+" process status"))
	}
}
