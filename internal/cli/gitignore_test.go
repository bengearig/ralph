package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
)

const (
	localIgnore = "/.ralph/ralph.db*\n/.ralph/runs/\n/.ralph/loop.lock\n"
	cloneIgnore = "/.ralph/clone_id\n/.ralph/unreported.json\n/.ralph/runs/\n/.ralph/loop.lock\n"

	ignoreNotice = "ralph: added ralph's lines to .gitignore; commit it"
	// oldIgnore is what an earlier init left, among a person's own lines.
	oldIgnore = "/bin/\n/.ralph/ralph.db*\nnode_modules"
)

func readIgnore(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeIgnore(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// installedProject is an initialized project with the given init.update and
// .gitignore.
func installedProject(t *testing.T, initConfig, ignore string) Runtime {
	t.Helper()
	rt, _, _ := testRuntime(t)
	initProject(t, rt)
	if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte("init:\n  "+initConfig+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeIgnore(t, rt.WorkDir, ignore)
	return rt
}

func listInitiatives(t *testing.T, rt Runtime) string {
	t.Helper()
	out, errOut := rt.Out, rt.Err
	var stdout, stderr strings.Builder
	rt.Out, rt.Err = &stdout, &stderr
	defer func() { rt.Out, rt.Err = out, errOut }()
	if err := Execute(t.Context(), rt, []string{"initiative", "list"}); err != nil {
		t.Fatal(err)
	}
	return stderr.String()
}

func TestInitWritesIgnoreLines(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if rows := initRows(t, rt, out); rows[".gitignore"] != "created" {
		t.Errorf("row = %q, want created", rows[".gitignore"])
	}
	if got := readIgnore(t, rt.WorkDir); got != localIgnore {
		t.Errorf(".gitignore = %q, want %q", got, localIgnore)
	}
	if rows := initRows(t, rt, out); rows[".gitignore"] != "unchanged" {
		t.Errorf("rerun row = %q, want unchanged", rows[".gitignore"])
	}
	if got := readIgnore(t, rt.WorkDir); got != localIgnore {
		t.Errorf("after rerun .gitignore = %q, want %q", got, localIgnore)
	}
}

func TestConnectWritesCloneIgnoreLines(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.mustJoin()
	if got := e.read(".gitignore"); got != cloneIgnore {
		t.Errorf("connect: .gitignore = %q, want %q", got, cloneIgnore)
	}
	e.mustJoin()
	e.ok("init")
	if got := e.read(".gitignore"); got != cloneIgnore {
		t.Errorf("reruns: .gitignore = %q, want %q", got, cloneIgnore)
	}
	if err := os.Remove(filepath.Join(e.dir, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	e.ok("init")
	e.ok("init")
	if got := e.read(".gitignore"); got != cloneIgnore {
		t.Errorf("connected init: .gitignore = %q, want %q", got, cloneIgnore)
	}
}

func TestStartupAddsIgnoreLines(t *testing.T) {
	t.Parallel()
	rt := installedProject(t, "update: auto", oldIgnore)
	want := oldIgnore + "\n/.ralph/runs/\n/.ralph/loop.lock\n"

	stderr := listInitiatives(t, rt)
	if got := noticeLines(stderr); len(got) != 1 || got[0] != ignoreNotice {
		t.Errorf("stderr = %q, want only %q", stderr, ignoreNotice)
	}
	if got := readIgnore(t, rt.WorkDir); got != want {
		t.Errorf(".gitignore = %q, want %q", got, want)
	}
	if stderr := listInitiatives(t, rt); stderr != "" {
		t.Errorf("second run stderr = %q, want empty", stderr)
	}
	if got := readIgnore(t, rt.WorkDir); got != want {
		t.Errorf("after second run .gitignore = %q, want %q", got, want)
	}
}

func TestStartupCountsIgnoreApartFromIntegrationFiles(t *testing.T) {
	t.Parallel()
	rt := installedProject(t, "update: auto", "")
	if err := os.Remove(filepath.Join(rt.WorkDir, commandsDir, "search.md")); err != nil {
		t.Fatal(err)
	}
	stderr := listInitiatives(t, rt)
	want := []string{noticePrefix + "updated 1 integration file(s) for this version", ignoreNotice}
	if got := noticeLines(stderr); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("notices = %q, want %q", got, want)
	}
	if got := readIgnore(t, rt.WorkDir); got != localIgnore {
		t.Errorf(".gitignore = %q, want %q", got, localIgnore)
	}
}

func TestStartupManualLeavesIgnoreFile(t *testing.T) {
	t.Parallel()
	rt := installedProject(t, "update: manual", oldIgnore)
	want := noticePrefix + `integration files are out of date; run "ralph init"`
	stderr := listInitiatives(t, rt)
	if got := noticeLines(stderr); len(got) != 1 || got[0] != want {
		t.Errorf("stderr = %q, want only %q", stderr, want)
	}
	if got := readIgnore(t, rt.WorkDir); got != oldIgnore {
		t.Errorf(".gitignore = %q, want it unchanged", got)
	}
}

func TestStartupHonoursIgnoredGitignore(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"auto", "manual"} {
		rt := installedProject(t, "update: "+mode+"\n  ignore: [.gitignore]", oldIgnore)
		if stderr := listInitiatives(t, rt); stderr != "" {
			t.Errorf("%s: stderr = %q, want empty", mode, stderr)
		}
		if got := readIgnore(t, rt.WorkDir); got != oldIgnore {
			t.Errorf("%s: .gitignore = %q, want it unchanged", mode, got)
		}
	}
}

func TestStartupWithoutIntegrationLeavesIgnoreFile(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	runInitCmd(t, rt, out, "--no-harness")
	writeIgnore(t, rt.WorkDir, oldIgnore)
	if stderr := listInitiatives(t, rt); stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if got := readIgnore(t, rt.WorkDir); got != oldIgnore {
		t.Errorf(".gitignore = %q, want it unchanged", got)
	}
}

func TestStartupUnwritableIgnoreFileWarns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spoil func(path string) error
		want  string
	}{
		// It reads as absent and cannot be created, even by root.
		"unwritable": {
			func(path string) error { return os.Symlink(filepath.Join("missing", "file"), path) },
			"warning: could not update the integration files",
		},
		"unreadable": {
			func(path string) error { return os.Mkdir(path, 0o755) },
			"warning: could not check the integration files",
		},
	} {
		rt := installedProject(t, "update: auto", "")
		path := filepath.Join(rt.WorkDir, ".gitignore")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := c.spoil(path); err != nil {
			t.Fatal(err)
		}
		stderr := listInitiatives(t, rt)
		if !strings.Contains(stderr, noticePrefix+c.want) || strings.Contains(stderr, ignoreNotice) {
			t.Errorf("%s: stderr = %q, want %q and no commit notice", name, stderr, c.want)
		}
	}
}

func TestConnectedCloneStartupAddsCloneIgnoreLines(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.write(".gitignore", "")
	e.ok("status")
	if !strings.Contains(e.errOut, ignoreNotice+"\n") {
		t.Errorf("stderr = %q, want %q", e.errOut, ignoreNotice)
	}
	if got := e.read(".gitignore"); got != cloneIgnore {
		t.Errorf(".gitignore = %q, want %q", got, cloneIgnore)
	}
}
