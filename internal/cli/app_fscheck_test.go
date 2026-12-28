package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/names"
)

func detectNFS(string) (fscheck.Info, error) {
	return fscheck.Info{Type: "nfs", Unsafe: true}, nil
}

func TestOpenAppRefusesUnsafeFileSystem(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, setting, db string }{
		{"default path", "", filepath.Join(names.ProjectDir, "ralph.db")},
		{"configured path", "  path: data/ralph.db\n", filepath.Join("data", "ralph.db")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, _, _ := testRuntime(t)
			initProject(t, rt)
			rt.DetectFileSystem = detectNFS
			write := func(body string) {
				t.Helper()
				if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte("storage:\n"+body), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			write(tc.setting + "  allow_unsafe_path: false\n")
			err := Execute(context.Background(), rt, []string{"status"})
			db := filepath.Join(rt.WorkDir, tc.db)
			want := "database " + db + " is on a nfs file system, where SQLite locking is not reliable; " +
				"use a local path, or set storage.allow_unsafe_path to true at your own risk"
			if !errors.Is(err, fscheck.ErrUnsafeFileSystem) || err.Error() != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
			// Any other error exits with code 1.
			var exit *errs.ExitError
			if errors.As(err, &exit) || errors.Is(err, errs.ErrNotImplemented) || errors.Is(err, errs.ErrNeedsHuman) {
				t.Errorf("err = %v, want exit code 1", err)
			}
			if tc.setting != "" {
				if _, err := os.Stat(filepath.Dir(db)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the refused database's directory was created: %v", err)
				}
			}

			write(tc.setting + "  allow_unsafe_path: true\n")
			if err := Execute(context.Background(), rt, []string{"status"}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(db); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestInitRefusesUnsafeFileSystem(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, setting, db string }{
		{"default path", "", filepath.Join(names.ProjectDir, "ralph.db")},
		{"configured path", "  path: data/ralph.db\n", filepath.Join("data", "ralph.db")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, out, _ := testRuntime(t)
			rt.DetectFileSystem = detectNFS
			db := filepath.Join(rt.WorkDir, tc.db)
			cfgPath := config.ProjectPath(rt.WorkDir)
			write := func(body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfgPath, []byte("storage:\n"+body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			refused := func(args ...string) {
				t.Helper()
				out.Reset()
				err := Execute(context.Background(), rt, args)
				if !errors.Is(err, fscheck.ErrUnsafeFileSystem) || !strings.Contains(err.Error(), db) {
					t.Fatalf("%v: err = %v, want a refusal of %s", args, err, db)
				}
				if out.Len() != 0 {
					t.Errorf("%v: stdout = %q, want empty", args, out.String())
				}
			}
			// Nothing but the config file: no database or its directory, .gitignore or harness files.
			onlyConfig := func() {
				t.Helper()
				if got := dirNames(t, rt.WorkDir); !slices.Equal(got, []string{names.ProjectDir}) {
					t.Errorf("project directory holds %v", got)
				}
				if got := dirNames(t, filepath.Dir(cfgPath)); !slices.Equal(got, []string{filepath.Base(cfgPath)}) {
					t.Errorf("%s holds %v", names.ProjectDir, got)
				}
			}

			if tc.setting == "" {
				refused("init", "--dry-run")
				if got := dirNames(t, rt.WorkDir); len(got) != 0 {
					t.Errorf("the dry run wrote %v", got)
				}
				refused("init")
				onlyConfig()
			}
			body := tc.setting + "  allow_unsafe_path: false\n"
			write(body)
			for _, args := range [][]string{{"init", "--dry-run"}, {"init"}} {
				refused(args...)
				onlyConfig()
				if got, err := os.ReadFile(cfgPath); err != nil || string(got) != "storage:\n"+body {
					t.Errorf("%v: config = %q, %v", args, got, err)
				}
			}

			write(tc.setting + "  allow_unsafe_path: true\n")
			if err := Execute(context.Background(), rt, []string{"init"}); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{db, filepath.Join(rt.WorkDir, ".gitignore"), filepath.Join(rt.WorkDir, ".mcp.json")} {
				if _, err := os.Stat(path); err != nil {
					t.Error(err)
				}
			}

			write(body)
			refused("init", "--dry-run")
			refused("init")
			refused("init", "--force", "--dry-run")
			refused("init", "--force")

			allowed := "storage:\n" + tc.setting + "  allow_unsafe_path: true\n"
			write(tc.setting + "  allow_unsafe_path: true\n")
			for _, args := range [][]string{{"init", "--force", "--dry-run"}, {"init", "--force"}} {
				if err := Execute(context.Background(), rt, args); err != nil {
					t.Errorf("%v: %v", args, err)
				}
				if got, err := os.ReadFile(cfgPath); err != nil || string(got) != allowed {
					t.Errorf("%v: config = %q, %v", args, got, err)
				}
			}
		})
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	return got
}

func TestInitUnaffected(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	rt.DetectFileSystem = detectNFS
	for _, args := range [][]string{{"version"}, {"completion", "bash"}} {
		if err := Execute(context.Background(), rt, args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}
