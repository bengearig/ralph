// Package importer reads files and directories into the form the import
// queue accepts, applying the project boundary, ignore rules, and size and
// text checks.
package importer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
)

// Input is a file or directory to import, relative to the current directory
// or absolute.
type Input struct {
	Path string
	Dir  bool
}

// Skipped is a file or input that was not queued, with the reason.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// File is a file ready to queue: its project-relative slash path and text.
type File struct {
	Path    string
	Content string
}

const (
	reasonNotFound   = "not found"
	reasonOutside    = "outside the project"
	reasonSymlink    = "symlink"
	reasonNotRegular = "not a regular file"
	reasonInternal   = "ralph or git internal file"
	reasonIsDir      = "is a directory; use --dir"
	reasonNotDir     = "not a directory"
	reasonPath       = "unsupported path"

	warnNotGit = "not in a git work tree; .gitignore rules were not applied"
)

type collector struct {
	root     string
	maxBytes int
	files    map[string]string
	skipped  map[string]string
}

// Collect reads the inputs under the project root, listing directories with
// lister (GitLister when nil). Problems with an individual input or file are
// reported in skipped; err is reserved for failures that stop the whole
// collection.
func Collect(ctx context.Context, root string, inputs []Input, maxBytes int, lister FileLister) (files []File, skipped []Skipped, warnings []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	if lister == nil {
		lister = GitLister{}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolving project root: %w", err)
	}
	c := &collector{root: realRoot, maxBytes: maxBytes, files: map[string]string{}, skipped: map[string]string{}}

	walkOnly := false
	for _, in := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		abs, rel, ok := c.resolve(in.Path)
		if !ok {
			continue
		}
		info, err := os.Lstat(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			c.skip(rel, reasonNotFound)
			continue
		case err != nil:
			c.skip(rel, "unreadable: "+err.Error())
			continue
		case info.Mode()&fs.ModeSymlink != 0:
			c.skip(rel, reasonSymlink)
			continue
		case !in.Dir && info.IsDir():
			c.skip(rel, reasonIsDir)
			continue
		case in.Dir && !info.IsDir():
			c.skip(rel, reasonNotDir)
			continue
		}
		if !in.Dir {
			c.addFile(abs, rel, true)
			continue
		}
		var paths []string
		if !walkOnly {
			paths, err = lister.List(ctx, c.root, abs)
			if errors.Is(err, ErrNotListable) {
				walkOnly = true
			}
		}
		if walkOnly {
			if !slices.Contains(warnings, warnNotGit) {
				warnings = append(warnings, warnNotGit)
			}
			paths, err = WalkLister{}.List(ctx, c.root, abs)
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("listing %s: %w", rel, err)
		}
		for _, p := range paths {
			c.addFile(filepath.Join(c.root, filepath.FromSlash(p)), p, false)
		}
	}

	for p := range c.files {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		content, err := c.read(p)
		if err != nil {
			c.skip(p, err.Error())
			delete(c.files, p)
			continue
		}
		c.files[p] = content
	}
	files = make([]File, 0, len(c.files))
	for p, content := range c.files {
		files = append(files, File{Path: p, Content: content})
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	skipped = make([]Skipped, 0, len(c.skipped))
	for p, reason := range c.skipped {
		skipped = append(skipped, Skipped{Path: p, Reason: reason})
	}
	slices.SortFunc(skipped, func(a, b Skipped) int { return strings.Compare(a.Path, b.Path) })
	return files, skipped, warnings, nil
}

func (c *collector) skip(rel, reason string) {
	if _, dup := c.skipped[rel]; !dup {
		c.skipped[rel] = reason
	}
}

// resolve returns the input's absolute path with its parent's symlinks
// resolved, and its project-relative path. ok is false when the input was
// recorded as skipped instead.
func (c *collector) resolve(in string) (abs, rel string, ok bool) {
	given := filepath.ToSlash(in)
	a, err := filepath.Abs(in)
	if err != nil {
		c.skip(given, "unreadable: "+err.Error())
		return "", "", false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(a))
	if err != nil {
		c.skip(given, reasonNotFound)
		return "", "", false
	}
	abs = filepath.Join(parent, filepath.Base(a))
	rel, inside := c.relative(abs)
	if !inside {
		c.skip(given, reasonOutside)
		return "", "", false
	}
	return abs, rel, true
}

func (c *collector) relative(abs string) (string, bool) {
	rel, err := filepath.Rel(c.root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func internalPath(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == ".git" || part == names.ProjectDir {
			return true
		}
	}
	return false
}

// addFile registers a file candidate. Entries found by directory listing
// that are internal or deleted are dropped silently; explicit inputs are
// reported.
func (c *collector) addFile(abs, rel string, explicit bool) {
	if rel == "." {
		c.skip(rel, reasonNotRegular)
		return
	}
	if internalPath(rel) {
		if explicit {
			c.skip(rel, reasonInternal)
		}
		return
	}
	if err := domain.ValidateImportPath(rel); err != nil {
		c.skip(rel, reasonPath)
		return
	}
	info, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Tracked but deleted from the work tree.
		if explicit {
			c.skip(rel, reasonNotFound)
		}
		return
	case err != nil:
		c.skip(rel, "unreadable: "+err.Error())
		return
	case info.Mode()&fs.ModeSymlink != 0:
		c.skip(rel, reasonSymlink)
		return
	case !info.Mode().IsRegular():
		c.skip(rel, reasonNotRegular)
		return
	case info.Size() > int64(c.maxBytes):
		c.skip(rel, tooLarge(info.Size(), c.maxBytes))
		return
	}
	c.files[rel] = ""
}

func tooLarge(size int64, limit int) string {
	return fmt.Sprintf("too large (%d bytes, limit %d)", size, limit)
}

// read returns the file's content, or an error whose text is the skip reason.
func (c *collector) read(rel string) (string, error) {
	f, err := os.Open(filepath.Join(c.root, filepath.FromSlash(rel)))
	if err != nil {
		return "", fmt.Errorf("unreadable: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, int64(c.maxBytes)+1))
	if err != nil {
		return "", fmt.Errorf("unreadable: %w", err)
	}
	switch {
	case len(data) > c.maxBytes:
		size := int64(len(data))
		if info, err := f.Stat(); err == nil && info.Size() > size {
			size = info.Size()
		}
		return "", errors.New(tooLarge(size, c.maxBytes))
	case strings.IndexByte(string(data), 0) >= 0:
		return "", errors.New("not text (contains a NUL byte)")
	case !utf8.Valid(data):
		return "", errors.New("not text (invalid UTF-8)")
	}
	return string(data), nil
}
