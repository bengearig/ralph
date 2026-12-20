package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
)

// newImportEnv is a project initialised with --no-harness, outside any git work tree.
func newImportEnv(t *testing.T) *planEnv {
	t.Helper()
	rt, out, errOut := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"init", "--no-harness"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte("embeddings:\n  provider: none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &planEnv{t: t, rt: rt, out: out, errOut: errOut}
}

func TestImportEnvEmbeddingsOff(t *testing.T) {
	t.Parallel()

	e := newImportEnv(t)
	loaded, err := config.Load(config.Sources{ProjectFile: config.ProjectPath(e.rt.WorkDir)})
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Config.Embeddings.Provider; got != "none" {
		t.Fatalf("embeddings.provider = %q, want none", got)
	}
}

func (e *planEnv) write(rel, content string) {
	e.t.Helper()
	path := filepath.Join(e.rt.WorkDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *planEnv) docsFixture() {
	e.t.Helper()
	e.write("docs/a.md", "# Alpha\n\nfirst\n")
	e.write("docs/b.md", "second\n")
}

func TestImportRequiresInput(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no input", []string{"import"}, "give at least one --dir or --file"},
		{"kind", []string{"import", "--dir", "d", "--kind", "design"}, "--kind, --initiative and --again require --as-new"},
		{"initiative", []string{"import", "--dir", "d", "--initiative", "I-1"}, "--kind, --initiative and --again require --as-new"},
		{"again", []string{"import", "--dir", "d", "--again"}, "--kind, --initiative and --again require --as-new"},
		{"bad kind", []string{"import", "--dir", "d", "--as-new", "--kind", "bogus"}, "bogus"},
		{"bad initiative", []string{"import", "--dir", "d", "--as-new", "--initiative", "X-1"}, "X-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := Execute(context.Background(), rt, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
			if errors.Is(err, errs.ErrNeedsHuman) || strings.Contains(err.Error(), "no .ralph") {
				t.Errorf("error %v is not a bad-flag error raised before opening the project", err)
			}
		})
	}
}

func TestImportQueueText(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()
	e.write("docs/blob.bin", "a\x00b")

	out := e.mustRun("import", "--dir", "docs")
	want := "new (2):\n  docs/a.md\n  docs/b.md\n\n" +
		"skipped (1):\n  docs/blob.bin: not text (contains a NUL byte)\n\n" +
		"next: run /ralph:import (Claude Code) or the ralph MCP import prompt to integrate 2 queued file(s)\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if !strings.Contains(e.errOut.String(), ".gitignore rules were not applied") {
		t.Errorf("stderr = %q lacks the gitignore warning", e.errOut.String())
	}

	out = e.mustRun("import", "--dir", "docs")
	if !strings.Contains(out, "already queued (2):") {
		t.Errorf("second output = %q", out)
	}

	e.write("docs/a.md", "# Alpha\n\nchanged\n")
	out = e.mustRun("import", "--dir", "docs")
	if !strings.Contains(out, "changed (1):\n  docs/a.md\n") {
		t.Errorf("third output = %q", out)
	}
}

func TestImportQueueJSON(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()

	var got map[string]json.RawMessage
	e.mustJSON(&got, "import", "--dir", "docs")
	for _, k := range []string{"queued", "skipped", "warnings"} {
		if _, ok := got[k]; !ok {
			t.Errorf("JSON lacks %q: %v", k, got)
		}
	}
	if strings.Contains(e.errOut.String(), "queueing") {
		t.Errorf("stderr = %q holds progress", e.errOut.String())
	}

	e.write("empty/.keep", "")
	if err := os.Remove(filepath.Join(e.rt.WorkDir, "empty", ".keep")); err != nil {
		t.Fatal(err)
	}
	out := e.mustRun("import", "--dir", "empty", "--json")
	var empty map[string][]any
	if err := json.Unmarshal([]byte(out), &empty); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"queued", "skipped", "warnings"} {
		if v, ok := empty[k]; !ok || v == nil || len(v) != 0 {
			if k == "warnings" && len(v) == 1 {
				continue
			}
			t.Errorf("%s = %v, want an empty array", k, v)
		}
	}
}

func TestImportInGitRepository(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	e := newImportEnv(t)
	e.docsFixture()
	e.write(".gitignore", "docs/b.md\n")
	cmd := exec.CommandContext(context.Background(), "git", "init", "-q")
	cmd.Dir = e.rt.WorkDir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	out := e.mustRun("import", "--dir", "docs")
	if !strings.Contains(out, "new (1):\n  docs/a.md\n") || strings.Contains(out, "b.md") {
		t.Errorf("output = %q", out)
	}
	if strings.Contains(e.errOut.String(), "warning") {
		t.Errorf("stderr = %q, want no warning", e.errOut.String())
	}
}

func TestImportAsNew(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()
	e.mustRun("initiative", "create", "First", "--brief", "b")

	out := e.mustRun("import", "--dir", "docs", "--as-new", "--kind", "design", "--initiative", "I-1")
	if !strings.HasPrefix(out, "created (2):\n  docs/a.md -> D-") || !strings.Contains(out, "\n  docs/b.md -> D-") {
		t.Errorf("output = %q", out)
	}
	if list := e.mustRun("doc", "list", "--initiative", "I-1"); !strings.Contains(list, "Alpha") {
		t.Errorf("doc list = %q", list)
	}

	out = e.mustRun("import", "--dir", "docs", "--as-new", "--kind", "design", "--initiative", "I-1")
	if !strings.Contains(out, "skipped (2):\n  docs/a.md: already imported\n  docs/b.md: already imported\n") {
		t.Errorf("rerun output = %q", out)
	}

	e.write("docs/a.md", "# Alpha\n\nchanged\n")
	out, err := e.run("import", "--dir", "docs", "--as-new")
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "1 file(s) refused and 0 failed") {
		t.Errorf("error = %v, want needs-human", err)
	}
	if !strings.Contains(out, "refused (1):\n  docs/a.md: changed since its last import") || !strings.Contains(out, "skipped (1):") {
		t.Errorf("refused output = %q", out)
	}

	out = e.mustRun("import", "--dir", "docs", "--as-new", "--again")
	if !strings.Contains(out, "created (2):") {
		t.Errorf("--again output = %q", out)
	}

	var res struct {
		Imported []struct {
			Path     string `json:"path"`
			Outcome  string `json:"outcome"`
			Document string `json:"document"`
		} `json:"imported"`
		Skipped  []any `json:"skipped"`
		Warnings []any `json:"warnings"`
	}
	e.mustJSON(&res, "import", "--dir", "docs", "--as-new", "--again")
	if len(res.Imported) != 2 || res.Imported[0].Outcome != "created" || !strings.HasPrefix(res.Imported[0].Document, "D-") {
		t.Errorf("imported = %+v", res.Imported)
	}
	if res.Skipped == nil || res.Warnings == nil {
		t.Errorf("skipped %v and warnings %v must be arrays", res.Skipped, res.Warnings)
	}
}

func TestImportProgressPlain(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()

	out := e.mustRun("import", "--dir", "docs")
	if got, want := e.errOut.String(), "queueing files: 2 items\n[1/2] docs/a.md\n[2/2] docs/b.md\n"; !strings.HasSuffix(got, want) {
		t.Errorf("stderr = %q, want suffix %q", got, want)
	}
	if strings.Contains(out, "queueing") || strings.Contains(out, "[1/2]") {
		t.Errorf("stdout = %q holds progress", out)
	}

	out = e.mustRun("import", "--dir", "docs", "--as-new")
	if got, want := e.errOut.String(), "importing files: 2 items\n[1/2] docs/a.md\n[2/2] docs/b.md\n"; !strings.HasSuffix(got, want) {
		t.Errorf("as-new stderr = %q, want suffix %q", got, want)
	}
	if strings.Contains(out, "importing files") || strings.Contains(out, "[1/2]") {
		t.Errorf("as-new stdout = %q holds progress", out)
	}

	e.mustRun("import", "--dir", "empty")
	if got := e.errOut.String(); strings.Contains(got, "items") || strings.Contains(got, "[") {
		t.Errorf("no files: stderr = %q holds progress", got)
	}
}

func TestImportProgressOff(t *testing.T) {
	t.Parallel()
	const warning = "warning: not in a git work tree; .gitignore rules were not applied\n"
	tests := []struct {
		name  string
		args  []string
		extra string
		json  bool
	}{
		{name: "no-progress", args: []string{"--no-progress"}},
		{name: "json", args: []string{"--json"}, json: true},
		{name: "setting never", extra: "ui:\n  progress: never\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newImportEnv(t)
			e.docsFixture()
			if tt.extra != "" {
				path := config.ProjectPath(e.rt.WorkDir)
				if err := os.WriteFile(path, []byte("embeddings:\n  provider: none\n"+tt.extra), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out := e.mustRun(append([]string{"import", "--dir", "docs"}, tt.args...)...)
			want := warning
			if tt.json {
				want = ""
			}
			if got := e.errOut.String(); got != want {
				t.Errorf("stderr = %q, want %q", got, want)
			}
			if tt.json {
				if !strings.HasPrefix(out, "{") {
					t.Errorf("stdout = %q", out)
				}
			} else if !strings.HasPrefix(out, "new (2):\n  docs/a.md\n  docs/b.md\n") {
				t.Errorf("stdout = %q", out)
			}
		})
	}
}

func TestImportProgressLive(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()
	e.rt.ErrIsTerminal = true
	e.rt.Environ = []string{"TERM=xterm"}

	out := e.mustRun("import", "--dir", "docs")
	got := e.errOut.String()
	if !strings.Contains(got, "\r") || !strings.Contains(got, "[") {
		t.Errorf("stderr = %q lacks the bar and carriage returns", got)
	}
	if !strings.HasSuffix(got, "\r\x1b[2K") {
		t.Errorf("stderr = %q does not end with the line cleared", got)
	}
	if !strings.Contains(out, "new (2):") || strings.Contains(out, "\r") {
		t.Errorf("stdout = %q", out)
	}
}

func TestImportSkippedFilesKeepExitZero(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	e.docsFixture()
	if err := os.Symlink("a.md", filepath.Join(e.rt.WorkDir, "docs", "link.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	out := e.mustRun("import", "--file", "missing.md", "--file", "docs/link.md")
	for _, want := range []string{"skipped (2):", "missing.md: not found", "docs/link.md: symlink"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "next:") {
		t.Errorf("output %q offers a next step with nothing queued", out)
	}
}
