// Package storecheck keeps a checkout from silently switching to another database.
package storecheck

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

// ErrStoreChanged marks a database other than the one the checkout last used.
var ErrStoreChanged = errors.New("the store changed")

// Path returns the record of the checkout whose state directory is stateDir.
func Path(stateDir string) string { return filepath.Join(stateDir, names.StoreIDFile) }

// Verify returns an error wrapping ErrStoreChanged when the record names an
// identifier other than id. A record that is missing, empty or unreadable is
// written.
func Verify(stateDir, databasePath, id string) error {
	data, err := os.ReadFile(Path(stateDir))
	last := strings.TrimSpace(string(data))
	if err != nil || last == "" {
		return Record(stateDir, id)
	}
	if last != strings.TrimSpace(id) {
		return Changed(stateDir, last, databasePath, id)
	}
	return nil
}

// Changed is the error of Verify for a record that names last where the
// database holds id.
func Changed(stateDir, last, databasePath, id string) error {
	return changedError{last: last, database: databasePath, id: id, record: Path(stateDir)}
}

// Record replaces the record with id.
func Record(stateDir, id string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("record the store identifier: %w", err)
		}
	}()
	tmp, err := os.CreateTemp(stateDir, names.StoreIDFile+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.WriteString(id + "\n"); err != nil {
		return err
	}
	if err = tmp.Chmod(0o644); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(stateDir))
}

type changedError struct{ last, database, id, record string }

func (e changedError) Error() string {
	return fmt.Sprintf("this checkout last used store %s, but %s holds store %s; "+
		"if the change is intended, delete %s and run the command again", e.last, e.database, e.id, e.record)
}

func (e changedError) Unwrap() error { return ErrStoreChanged }
