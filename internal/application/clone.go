package application

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// maxCloneText is the longest holder or host a claim accepts.
const maxCloneText = 255

// cloneClaims is the Claims of a connected clone.
type cloneClaims struct {
	lock       LockFile
	projectDir string
	server     func(holder, host string) Claims
}

// NewCloneClaims returns the claims of the connected clone in projectDir: its
// loop lock, then the claim on the server that server's Claims make for this
// clone's ID and host. A rerun in the clone takes its own claim back.
func NewCloneClaims(projectDir string, cfg *config.Config, server func(holder, host string) Claims) Claims {
	return cloneClaims{lock: NewLockFile(projectDir, cfg), projectDir: projectDir, server: server}
}

// ClaimWork takes the lock, then claims the work on the server.
func (c cloneClaims) ClaimWork(ctx context.Context, work service.Work) (func(context.Context) error, error) {
	unlock, err := c.lock.ClaimWork(ctx, work)
	if err != nil {
		return nil, err
	}
	release, err := c.claim(ctx, work)
	if err != nil {
		return nil, errors.Join(err, unlock(context.WithoutCancel(ctx)))
	}
	return func(ctx context.Context) error {
		err := release(ctx)
		if err != nil {
			err = fmt.Errorf("%w; run the loop here again to take the claim back, or run `%s`", err, releaseCommand(work.DisplayID))
		}
		return errors.Join(err, unlock(ctx))
	}, nil
}

func (c cloneClaims) claim(ctx context.Context, work service.Work) (func(context.Context) error, error) {
	id, err := ensureCloneID(c.projectDir)
	if err != nil {
		return nil, err
	}
	// Not cancelled midway, which could leave a claim nothing here releases.
	release, err := c.server(id, hostLabel()).ClaimWork(context.WithoutCancel(ctx), work)
	switch {
	case errors.Is(err, service.ErrClaimed):
		return nil, fmt.Errorf("%w: %w; %s", errs.ErrNeedsHuman, err, releaseHint(work.DisplayID))
	case err != nil:
		return nil, err
	case ctx.Err() != nil:
		return nil, errors.Join(ctx.Err(), release(context.WithoutCancel(ctx)))
	}
	return release, nil
}

func releaseCommand(work string) string { return names.Binary + " loop release " + work }

func releaseHint(work string) string {
	return fmt.Sprintf("once no run of it is left, release the claim with `%s`", releaseCommand(work))
}

// ClaimReason says why another clone's claim refuses an action, and how to end it.
func ClaimReason(c service.ClaimView) string {
	return c.Describe() + "; " + releaseHint(c.Work)
}

// ForeignClaims returns the claims other clones hold, by milestone ID. A local
// database has none: its loop lock says what is being run. It changes nothing.
func ForeignClaims(ctx context.Context, records ClaimRecords, cfg *config.Config, projectDir string) (map[int64]service.ClaimView, error) {
	if cfg.Remote.URL == "" {
		return nil, nil
	}
	claims, err := records.ListClaims(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the claims: %w", err)
	}
	own, err := readCloneID(projectDir)
	if err != nil {
		return nil, err
	}
	out := map[int64]service.ClaimView{}
	for _, c := range claims {
		if c.Holder == own {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, c.MilestoneID)
		if err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, nil
}

func cloneIDPath(projectDir string) string {
	return filepath.Join(projectDir, names.ProjectDir, names.CloneIDFile)
}

// readCloneID returns the clone's ID, or "" when it has none yet.
func readCloneID(projectDir string) (string, error) {
	path := cloneIDPath(projectDir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the clone ID: %w", err)
	}
	id := strings.TrimSpace(string(data))
	if id == "" || len(id) > maxCloneText || !utf8.ValidString(id) || strings.ContainsFunc(id, unicode.IsControl) {
		return "", fmt.Errorf("%w: %s does not hold a clone ID; delete it, then release any claim this clone left with `%s`",
			domain.ErrInvalid, path, releaseCommand("<M-n|T-n>"))
	}
	return id, nil
}

// ensureCloneID returns the clone's ID, making one first if needed. The caller
// holds the loop lock.
func ensureCloneID(projectDir string) (id string, err error) {
	if id, err = readCloneID(projectDir); err != nil || id != "" {
		return id, err
	}
	path := cloneIDPath(projectDir)
	tmp, err := os.CreateTemp(filepath.Dir(path), names.CloneIDFile+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("creating the clone ID: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			err = fmt.Errorf("creating the clone ID: %w", err)
		}
	}()
	id = rand.Text()
	if _, err = tmp.WriteString(id + "\n"); err != nil {
		return "", err
	}
	if err = tmp.Sync(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return id, nil
}

// hostLabel names this machine to whoever finds its claim.
func hostLabel() string {
	name, err := os.Hostname()
	if err != nil {
		name = ""
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, "")))
	for len(name) > maxCloneText {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" {
		return "unknown"
	}
	return name
}
