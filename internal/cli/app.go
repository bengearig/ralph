package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/ollama"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/watch"
)

// app is an opened project: its store, its service and its configuration.
type app struct {
	svc        *service.Service
	st         store.Store
	project    store.ImplicitProject
	projectDir string
	cfg        *config.Config
	rt         Runtime
	json       bool
	watchClock watch.Clock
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
func openApp(ctx context.Context, rt Runtime, flags *pflag.FlagSet) (*app, error) {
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
	st, err := sqlite.Open(ctx, config.StoragePath(projectDir, cfg))
	if err != nil {
		return nil, err
	}
	a, err := wireApp(ctx, st, rt, projectDir, cfg)
	if err != nil {
		return nil, errors.Join(err, st.Close())
	}
	a.json = asJSON
	return a, nil
}

func wireApp(ctx context.Context, st store.Store, rt Runtime, projectDir string, cfg *config.Config) (*app, error) {
	project, err := store.EnsureImplicitProject(ctx, st, cfg.ProjectName(projectDir))
	if err != nil {
		return nil, err
	}
	log := newLogger(rt.Err, cfg.Log)
	var embedder embed.Embedder
	if cfg.Embeddings.Provider == "ollama" {
		embedder = ollama.FromConfig(cfg.Embeddings)
	}
	svc, err := service.New(st, service.Options{
		ProjectID:      project.Project.ID,
		Log:            log,
		StallThreshold: cfg.Loop.StallThreshold,
		LoopGuard:      looplock.NewGuard(looplock.Path(projectDir)),
		Index: &search.Index{
			Embedder: embedder,
			Chunker:  search.Chunker{MaxChars: cfg.Embeddings.Chunk.MaxChars, OverlapChars: cfg.Embeddings.Chunk.OverlapChars},
			Timeout:  cfg.Embeddings.Timeout,
			Log:      log,
		},
		SearchLimit: cfg.Search.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &app{svc: svc, st: st, project: project, projectDir: projectDir, cfg: cfg, rt: rt}, nil
}

// warnIndex prints a write's index warning on standard error.
func (a *app) warnIndex(warning string) {
	if warning != "" {
		_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", warning)
	}
}

// Close releases the store.
func (a *app) Close() error { return a.st.Close() }

// withApp opens the project for cmd, runs fn and closes the app, joining a close error to fn's.
func (b *builder) withApp(cmd *cobra.Command, fn func(ctx context.Context, a *app) error) error {
	a, err := openApp(cmd.Context(), b.rt, cmd.Flags())
	if err != nil {
		return err
	}
	a.watchClock = b.watchClock
	return errors.Join(fn(cmd.Context(), a), a.Close())
}
