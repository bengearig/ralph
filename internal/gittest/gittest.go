// Package gittest builds a git repository once per test process and restores a
// copy of it for each test. It is imported only by tests.
package gittest

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type file struct {
	data []byte
	mode fs.FileMode
}

// Template is a repository built once and restored into a new directory for
// each caller. It holds no absolute paths, so any directory can host a copy;
// add remotes after Restore.
type Template struct {
	build func(t testing.TB, dir string)
	once  sync.Once
	files map[string]file
}

// NewTemplate returns a Template whose repository is made by build in an empty
// directory.
func NewTemplate(build func(t testing.TB, dir string)) *Template {
	return &Template{build: build}
}

// Restore copies the repository into a new t.TempDir and returns it. The first
// call builds the repository; a failing build is reported through that call's t.
func (tpl *Template) Restore(t testing.TB) string {
	t.Helper()
	tpl.once.Do(func() {
		root, err := os.MkdirTemp("", "ralph-gittest-")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.RemoveAll(root) }()
		tpl.build(t, root)
		tpl.files = readTree(t, root)
	})
	if tpl.files == nil {
		t.Fatal("gittest: the template failed to build in an earlier test")
	}
	dir := t.TempDir()
	restoreTree(t, dir, tpl.files)
	return dir
}

func readTree(t testing.TB, root string) map[string]file {
	t.Helper()
	files := map[string]file{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[rel] = file{mode: info.Mode().Perm() | fs.ModeDir}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = file{data: data, mode: info.Mode().Perm()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func restoreTree(t testing.TB, root string, files map[string]file) {
	t.Helper()
	for rel, f := range files {
		path := filepath.Join(root, rel)
		if f.mode.IsDir() {
			if err := os.MkdirAll(path, f.mode.Perm()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, f.mode.Perm()); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, f.data, f.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, f.mode); err != nil {
			t.Fatal(err)
		}
	}
}
