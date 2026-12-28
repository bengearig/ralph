package sqlite

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

// unchanged fails the test when, after fn, the file at path differs or its
// directory holds another file than it did, -wal and -shm aside.
func unchanged(t *testing.T, path string, fn func()) {
	t.Helper()
	files := func() []string {
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range entries {
			if n := e.Name(); n != filepath.Base(path)+"-wal" && n != filepath.Base(path)+"-shm" {
				got = append(got, n)
			}
		}
		return got
	}
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return data
	}
	names, data := files(), read()
	fn()
	if got := files(); !slices.Equal(got, names) {
		t.Errorf("files = %v, want %v", got, names)
	}
	if !bytes.Equal(read(), data) {
		t.Errorf("%s changed", path)
	}
}

func TestDoctorOpenReadOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ralph.db")
	writer, err := Open(ctx, path, WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	unchanged(t, path, func() {
		st, schema, err := OpenReadOnly(ctx, path)
		if err != nil || st == nil {
			t.Fatalf("OpenReadOnly = %v, %v", st, err)
		}
		defer func() {
			if err := st.Close(); err != nil {
				t.Error(err)
			}
		}()
		if schema.Found != schema.Supported || schema.Supported == 0 {
			t.Errorf("schema = %+v", schema)
		}
		if id, err := store.StoreID(ctx, st); err != nil || id != "abc" {
			t.Errorf("store ID = %q, %v", id, err)
		}
		if _, err := st.SetMetaIfAbsent(ctx, "other", "value"); err == nil {
			t.Error("a write succeeded")
		}
	})
}

func TestDoctorOpenReadOnlyOtherSchema(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change string
		delta  int
	}{
		"older": {`DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations)`, -1},
		"newer": {`INSERT INTO schema_migrations (version, name, applied_at)
			SELECT MAX(version) + 1, 'later', '' FROM schema_migrations`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "ralph.db")
			writer, err := Open(ctx, path, WithoutSync())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.db.ExecContext(ctx, c.change); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			unchanged(t, path, func() {
				st, schema, err := OpenReadOnly(ctx, path)
				if err != nil || st != nil || schema.Found != schema.Supported+c.delta {
					t.Errorf("OpenReadOnly = %v, %+v, %v", st, schema, err)
				}
			})
		})
	}
}

func TestDoctorOpenReadOnlyRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, c := range map[string]struct {
		file    string
		content []byte
		want    error
	}{
		"missing":           {file: "ralph.db", want: fs.ErrNotExist},
		"missing directory": {file: filepath.Join("absent", "ralph.db"), want: fs.ErrNotExist},
		"empty":             {file: "ralph.db", content: []byte{}, want: ErrNotRalph},
		"not SQLite":        {file: "ralph.db", content: bytes.Repeat([]byte("text\n"), 200), want: ErrNotRalph},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, c.file)
			if c.content != nil {
				if err := os.WriteFile(path, c.content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			refused := func() {
				st, _, err := OpenReadOnly(ctx, path)
				if st != nil || !errors.Is(err, c.want) {
					t.Errorf("OpenReadOnly = %v, %v, want %v", st, err, c.want)
				}
			}
			if filepath.Dir(path) == dir {
				unchanged(t, path, refused)
				return
			}
			refused()
			if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the directory was created: %v", err)
			}
		})
	}
	t.Run("another database", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "other.db")
		writer, err := Open(ctx, path, WithoutSync())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.db.ExecContext(ctx, `DROP TABLE schema_migrations`); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		unchanged(t, path, func() {
			if _, _, err := OpenReadOnly(ctx, path); !errors.Is(err, ErrNotRalph) {
				t.Errorf("err = %v, want ErrNotRalph", err)
			}
		})
	})
}
