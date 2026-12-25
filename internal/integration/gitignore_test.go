package integration

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
)

func TestCheckAndUpdateIgnoreLines(t *testing.T) {
	t.Parallel()
	local := "/.ralph/ralph.db*\n/.ralph/runs/\n/.ralph/loop.lock\n"
	clone := "/.ralph/clone_id\n/.ralph/unreported.json\n/.ralph/runs/\n/.ralph/loop.lock\n"
	for name, c := range map[string]struct {
		configure  func(*config.Config)
		have, want string
		action     string
	}{
		"absent":   {want: local, action: harness.Created},
		"current":  {have: local, want: local},
		"trimmed":  {have: "  /.ralph/runs/ \r\n/.ralph/loop.lock\r\n/.ralph/ralph.db*", want: "  /.ralph/runs/ \r\n/.ralph/loop.lock\r\n/.ralph/ralph.db*"},
		"partial":  {have: "a\n/.ralph/runs/", want: "a\n/.ralph/runs/\n/.ralph/ralph.db*\n/.ralph/loop.lock\n", action: harness.Updated},
		"postgres": {configure: func(c *config.Config) { c.Storage.Driver = config.StorageDriverPostgres }, want: local, action: harness.Created},
		"connected": {
			configure: func(c *config.Config) { c.Remote.URL = "https://ralph.example.com" },
			want:      clone, action: harness.Created,
		},
	} {
		cfg := testConfig(t)
		if c.configure != nil {
			c.configure(cfg)
		}
		root := t.TempDir()
		install(t, root, cfg)
		if err := os.Remove(filepath.Join(root, GitignoreFile)); err != nil {
			t.Fatal(err)
		}
		if c.have != "" {
			write(t, root, GitignoreFile, c.have)
		}
		res, err := Check(context.Background(), root, cfg)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var want []harness.Change
		if c.action != "" {
			want = []harness.Change{{Path: GitignoreFile, Action: c.action}}
		}
		assertChanges(t, name+": Check", res.Stale, want)
		done, err := Update(context.Background(), root, cfg)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		assertChanges(t, name+": Update", done, want)
		got, err := os.ReadFile(filepath.Join(root, GitignoreFile))
		if err != nil || string(got) != c.want {
			t.Errorf("%s: .gitignore = %q, %v; want %q", name, got, err, c.want)
		}
	}
}

func TestIgnoreLinesNeedInstalledIntegration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	res, err := Check(context.Background(), root, testConfig(t))
	if err != nil || res.Stale != nil {
		t.Errorf("result = %+v, %v; want nothing", res, err)
	}
}

func assertChanges(t *testing.T, label string, got, want []harness.Change) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %+v, want %+v", label, got, want)
	}
}
