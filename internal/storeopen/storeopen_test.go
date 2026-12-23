package storeopen

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

const (
	password    = "hunter2secret"
	postgresDSN = "postgres://ralph:" + password + "@db.example/plan"
)

func options(t *testing.T, storage config.StorageConfig, env map[string]string) Options {
	t.Helper()
	return Options{
		Config:  &config.Config{Storage: storage},
		BaseDir: t.TempDir(),
		LookupEnv: func(name string) (string, bool) {
			v, ok := env[name]
			return v, ok
		},
		SQLite: []sqlite.Option{sqlite.WithoutSync()},
	}
}

func TestOpenSQLite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, setting, file string }{
		{"default path", "", filepath.Join(names.ProjectDir, "ralph.db")},
		{"relative path", filepath.Join("data", "plan.db"), filepath.Join("data", "plan.db")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := options(t, config.StorageConfig{Driver: config.StorageDriverSQLite, Path: tc.setting}, nil)
			st, err := Open(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(o.BaseDir, tc.file)
			if _, err := os.Stat(want); err != nil {
				t.Error(err)
			}
			if got := Location(o); got != want {
				t.Errorf("Location = %q, want %q", got, want)
			}
		})
	}
}

func TestOpenSQLiteUnsafeFileSystem(t *testing.T) {
	t.Parallel()
	o := options(t, config.StorageConfig{Driver: config.StorageDriverSQLite}, nil)
	o.DetectFileSystem = func(string) (fscheck.Info, error) { return fscheck.Info{Type: "nfs", Unsafe: true}, nil }
	st, err := Open(context.Background(), o)
	if !errors.Is(err, fscheck.ErrUnsafeFileSystem) || st != nil {
		t.Fatalf("Open = %v, %v, want no store and the refusal", st, err)
	}
	if _, err := os.Stat(filepath.Join(o.BaseDir, names.ProjectDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused database's directory was created: %v", err)
	}

	o.Config.Storage.AllowUnsafePath = true
	st, err = Open(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSQLiteFailureReturnsNoStore(t *testing.T) {
	t.Parallel()
	o := options(t, config.StorageConfig{Driver: config.StorageDriverSQLite, Path: "plan?.db"}, nil)
	st, err := Open(context.Background(), o)
	if err == nil || st != nil {
		t.Fatalf("Open = %v, %v, want an untyped nil store and an error", st, err)
	}
}

func TestOpenRefused(t *testing.T) {
	t.Parallel()
	postgres := func(urlEnv string) config.StorageConfig {
		return config.StorageConfig{Driver: config.StorageDriverPostgres, Postgres: config.PostgresConfig{URLEnv: urlEnv}}
	}
	for _, tc := range []struct {
		name    string
		storage config.StorageConfig
		env     map[string]string
		want    []string
		is      error
	}{
		{
			name:    "unset variable",
			storage: postgres("PLAN_URL"),
			env:     map[string]string{"RALPH_POSTGRES_URL": postgresDSN},
			want:    []string{"PLAN_URL", "storage.postgres.url_env"},
		},
		{
			name:    "empty variable",
			storage: postgres("PLAN_URL"),
			env:     map[string]string{"PLAN_URL": ""},
			want:    []string{"PLAN_URL", "storage.postgres.url_env"},
		},
		{
			name:    "no adapter",
			storage: postgres("PLAN_URL"),
			env:     map[string]string{"PLAN_URL": postgresDSN},
			want:    []string{"the postgres store is not available in this build"},
			is:      ErrPostgresUnavailable,
		},
		{
			name:    "URL in place of the variable name",
			storage: postgres(postgresDSN),
			want:    []string{"storage.postgres.url_env", "not an environment variable name"},
		},
		{
			name:    "unknown driver",
			storage: config.StorageConfig{Driver: "mysql"},
			want:    []string{"storage.driver", "mysql"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := options(t, tc.storage, tc.env)
			st, err := Open(context.Background(), o)
			if err == nil || st != nil {
				t.Fatalf("Open = %v, %v, want no store and an error", st, err)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("err = %v, want %v", err, tc.is)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %q, want it to contain %q", err, want)
				}
			}
			if strings.Contains(err.Error(), password) {
				t.Errorf("err = %q holds the password", err)
			}
			if checked := Check(o); checked == nil || checked.Error() != err.Error() {
				t.Errorf("Check = %v, want %v", checked, err)
			}
			entries, readErr := os.ReadDir(o.BaseDir)
			if readErr != nil || len(entries) != 0 {
				t.Errorf("base directory holds %v, %v", entries, readErr)
			}
		})
	}
}

func TestLocationPostgres(t *testing.T) {
	t.Parallel()
	o := options(t, config.StorageConfig{Driver: config.StorageDriverPostgres, Path: "plan.db"}, nil)
	if got := Location(o); got != "the Postgres database" {
		t.Errorf("Location = %q", got)
	}
}
