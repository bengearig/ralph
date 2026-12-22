// Package fscheck refuses database files on file systems where SQLite's locks are not reliable.
package fscheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrUnsafeFileSystem marks a database on a network or virtual file system.
var ErrUnsafeFileSystem = errors.New("unsafe file system")

// Info describes the file system that holds a path.
type Info struct {
	Type   string
	Unsafe bool
}

// Detector reads the file system type of an existing file or directory.
type Detector func(existing string) (Info, error)

// FileSystem describes the file system of path, or of its nearest existing
// ancestor when path does not exist.
func FileSystem(path string) (Info, error) { return fileSystem(path, detect) }

// Check returns an error wrapping ErrUnsafeFileSystem when the database at path
// is on an unsafe file system, unless allow is set. A type that cannot be read
// passes.
func Check(path string, allow bool) error { return CheckWith(path, allow, nil) }

// CheckWith is Check with a replaceable detector; nil reads the real file system.
func CheckWith(path string, allow bool, d Detector) error {
	if allow {
		return nil
	}
	if d == nil {
		d = detect
	}
	info, err := fileSystem(path, d)
	if err != nil || !info.Unsafe {
		return nil
	}
	return unsafeError{path: path, fsType: info.Type}
}

type unsafeError struct{ path, fsType string }

func (e unsafeError) Error() string {
	return fmt.Sprintf("database %s is on a %s file system, where SQLite locking is not reliable; "+
		"use a local path, or set storage.allow_unsafe_path to true at your own risk", e.path, e.fsType)
}

func (e unsafeError) Unwrap() error { return ErrUnsafeFileSystem }

func fileSystem(path string, d Detector) (Info, error) {
	for p := path; ; {
		_, err := os.Stat(p)
		if err == nil {
			return d(p)
		}
		parent := filepath.Dir(p)
		if !errors.Is(err, fs.ErrNotExist) || parent == p {
			return Info{}, err
		}
		p = parent
	}
}
