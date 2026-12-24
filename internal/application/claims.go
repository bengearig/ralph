package application

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
)

// Claims keeps a second run off what a run works on.
type Claims interface {
	// ClaimWork takes the work for the caller's run, and returns what releases
	// it. Only the DisplayID, OneOff and MilestoneID of work are needed. It
	// returns an error wrapping looplock.ErrLoopRunning while another run has
	// it.
	ClaimWork(ctx context.Context, work service.Work) (release func(context.Context) error, err error)
}

// LockFile is the Claims of a local database: the project's loop lock, which
// one run holds whatever its work.
type LockFile struct {
	path string
	// checkout is the project directory to name in the lock, or empty.
	checkout string
}

// NewLockFile returns the lock of the project in projectDir. It names the
// directory when storage.path lets other checkouts share the lock.
func NewLockFile(projectDir string, cfg *config.Config) LockFile {
	l := LockFile{path: config.LoopLockPath(projectDir, cfg)}
	if cfg.Storage.Path != "" && cfg.Remote.URL == "" {
		l.checkout = projectDir
	}
	return l
}

// ClaimWork takes the lock.
func (l LockFile) ClaimWork(_ context.Context, work service.Work) (func(context.Context) error, error) {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return nil, fmt.Errorf("creating the loop lock's directory: %w", err)
	}
	holds := "milestone " + work.DisplayID
	if work.OneOff {
		holds = "task " + work.DisplayID
	}
	lock, err := looplock.Acquire(l.path, holds, looplock.InCheckout(l.checkout))
	if err != nil {
		return nil, err
	}
	return func(context.Context) error { return lock.Release() }, nil
}
