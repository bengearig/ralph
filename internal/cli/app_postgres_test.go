package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
)

func TestPostgresDriverUnusable(t *testing.T) {
	t.Parallel()
	const password = "hunter2secret"
	// A port nothing listens on.
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "postgres://ralph:" + password + "@" + l.Addr().String() + "/plan?sslmode=disable"
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// A dry run connects to nothing, so only a missing URL stops it.
	all := [][]string{{"status"}, {"init", "--dry-run"}, {"init"}}
	for _, tc := range []struct {
		name    string
		environ []string
		refused [][]string
		want    string
	}{
		{"unset variable", nil, all, "set the environment variable RALPH_POSTGRES_URL, named by storage.postgres.url_env"},
		{"empty variable", []string{"RALPH_POSTGRES_URL="}, all, "set the environment variable RALPH_POSTGRES_URL"},
		{"no server", []string{"RALPH_POSTGRES_URL=" + url}, [][]string{{"status"}, {"init"}}, "the PostgreSQL connection failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, out, errOut := testRuntime(t)
			rt.Environ = tc.environ
			// A Postgres store has no file, so its file system is not looked at.
			rt.DetectFileSystem = detectNFS
			cfgPath := config.ProjectPath(rt.WorkDir)
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte("storage:\n  driver: postgres\n  postgres:\n    project: plan\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, args := range tc.refused {
				err := Execute(context.Background(), rt, args)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("%v: err = %v, want %q", args, err, tc.want)
				}
				for _, text := range []string{err.Error(), out.String(), errOut.String()} {
					if strings.Contains(text, password) {
						t.Errorf("%v: %q holds the password", args, text)
					}
				}
			}
			if got := dirNames(t, rt.WorkDir); !slices.Equal(got, []string{names.ProjectDir}) {
				t.Errorf("project directory holds %v", got)
			}
			if got := dirNames(t, filepath.Dir(cfgPath)); !slices.Equal(got, []string{filepath.Base(cfgPath)}) {
				t.Errorf("%s holds %v", names.ProjectDir, got)
			}
		})
	}
}
