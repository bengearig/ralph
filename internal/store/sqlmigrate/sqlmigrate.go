// Package sqlmigrate reads the numbered SQL migrations a store adapter embeds.
package sqlmigrate

import (
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
)

// Dir is the directory of a file system that holds the migrations.
const Dir = "migrations"

var fileName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// Migration is one numbered SQL file.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// Load reads the migrations in fsys and requires their numbers to run 1, 2, 3
// and so on without a gap or a duplicate.
func Load(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, Dir)
	if err != nil {
		return nil, fmt.Errorf("reading migrations: %w", err)
	}
	var ms []Migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		match := fileName.FindStringSubmatch(e.Name())
		if match == nil {
			return nil, fmt.Errorf("migration %q must be named NNNN_name.sql", e.Name())
		}
		version, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("migration %q: %w", e.Name(), err)
		}
		if version != len(ms)+1 {
			if len(ms) > 0 && version == ms[len(ms)-1].Version {
				return nil, fmt.Errorf("migrations %q and %q share number %d", ms[len(ms)-1].Name, e.Name(), version)
			}
			return nil, fmt.Errorf("migration %q has number %d, want %d: numbers must run 1, 2, 3 without a gap", e.Name(), version, len(ms)+1)
		}
		body, err := fs.ReadFile(fsys, Dir+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("reading migration %q: %w", e.Name(), err)
		}
		ms = append(ms, Migration{Version: version, Name: e.Name(), SQL: string(body)})
	}
	return ms, nil
}
