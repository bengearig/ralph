package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func TestInitUnaffected(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	rt.DetectFileSystem = detectNFS
	for _, args := range [][]string{{"init"}, {"version"}, {"completion", "bash"}} {
		if err := Execute(context.Background(), rt, args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}
