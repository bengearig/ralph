package importer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

// ErrNotListable is returned by a FileLister that cannot list the directory,
// for example because it is not in a git work tree.
var ErrNotListable = errors.New("directory cannot be listed")

// FileLister lists the files under a directory that should be considered for
// import, as slash-separated paths relative to root. dir is absolute and
// inside root.
type FileLister interface {
	List(ctx context.Context, root, dir string) (paths []string, err error)
}

// GitLister lists tracked and untracked files minus ignored ones with git.
type GitLister struct{}

// List implements FileLister. Files outside root are dropped.
func (GitLister) List(ctx context.Context, root, dir string) ([]string, error) {
	out, err := runGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		var exit *exec.ExitError
		if errors.Is(err, exec.ErrNotFound) || errors.As(err, &exit) {
			return nil, fmt.Errorf("%w: %w", ErrNotListable, err)
		}
		return nil, err
	}
	top, err := filepath.EvalSymlinks(strings.TrimSuffix(string(out), "\n"))
	if err != nil {
		return nil, fmt.Errorf("resolving git work tree: %w", err)
	}
	rel, err := filepath.Rel(top, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("directory %s is outside its git work tree %s", dir, top)
	}
	out, err = runGit(ctx, top, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ":(literal)"+filepath.ToSlash(rel))
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		r, err := filepath.Rel(root, filepath.Join(top, filepath.FromSlash(p)))
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			continue
		}
		paths = append(paths, filepath.ToSlash(r))
	}
	return paths, nil
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

// WalkLister lists every file under a directory, skipping git and ralph
// internal directories and applying no ignore rules.
type WalkLister struct{}

// List implements FileLister. Symlinks are listed, not followed.
func (WalkLister) List(ctx context.Context, root, dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (d.Name() == ".git" || d.Name() == names.ProjectDir) {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil
		}
		paths = append(paths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}
