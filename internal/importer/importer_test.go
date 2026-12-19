package importer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := realTempDir(t)
	git(t, root, "init", "--quiet")
	git(t, root, "config", "user.name", "t")
	git(t, root, "config", "user.email", "t@example.com")
	return root
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
}

func paths(files []File) []string {
	out := []string{}
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func reasons(skipped []Skipped) map[string]string {
	out := map[string]string{}
	for _, s := range skipped {
		out[s.Path] = s.Reason
	}
	return out
}

func collect(t *testing.T, root string, max int, inputs ...Input) ([]File, []Skipped, []string) {
	t.Helper()
	files, skipped, warnings, err := Collect(context.Background(), root, inputs, max, GitLister{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return files, skipped, warnings
}

func TestGitTreeHonorsIgnoreRules(t *testing.T) {
	t.Parallel()
	root := gitRepo(t)
	write(t, root, ".gitignore", "ignored.md\n")
	write(t, root, "docs/tracked.md", "tracked")
	write(t, root, "docs/untracked.md", "untracked")
	write(t, root, "docs/ignored.md", "ignored")
	write(t, root, ".ralph-next/ralph.db", "db")
	git(t, root, "add", ".gitignore", "docs/tracked.md")
	git(t, root, "add", "-f", ".ralph-next/ralph.db")

	files, skipped, warnings := collect(t, root, 1024, Input{Path: root, Dir: true})
	want := []string{".gitignore", "docs/tracked.md", "docs/untracked.md"}
	if got := paths(files); !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	if len(skipped) != 0 || len(warnings) != 0 {
		t.Errorf("skipped = %v, warnings = %v", skipped, warnings)
	}
}

func TestGitSubdirectoryProjectRelativePaths(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t)
	root := filepath.Join(repo, "proj")
	write(t, root, "docs/a.md", "a")
	write(t, root, "b.md", "b")
	write(t, repo, "outside.md", "x")

	files, skipped, warnings := collect(t, root, 1024, Input{Path: root, Dir: true})
	if got := paths(files); !slices.Equal(got, []string{"b.md", "docs/a.md"}) {
		t.Errorf("files = %v", got)
	}
	if len(skipped) != 0 || len(warnings) != 0 {
		t.Errorf("skipped = %v, warnings = %v", skipped, warnings)
	}
}

func TestNotAGitTreeWalksWithWarning(t *testing.T) {
	t.Parallel()
	root := realTempDir(t)
	write(t, root, "docs/a.md", "a")
	write(t, root, "docs/sub/b.md", "b")
	write(t, root, ".git/config", "x")
	write(t, root, ".ralph-next/ralph.db", "x")
	write(t, root, "docs/.git/x", "x")

	files, skipped, warnings := collect(t, root, 1024, Input{Path: root, Dir: true}, Input{Path: filepath.Join(root, "docs"), Dir: true})
	if got := paths(files); !slices.Equal(got, []string{"docs/a.md", "docs/sub/b.md"}) {
		t.Errorf("files = %v", got)
	}
	if want := []string{"not in a git work tree; .gitignore rules were not applied"}; !slices.Equal(warnings, want) {
		t.Errorf("warnings = %v, want %v", warnings, want)
	}
	if len(skipped) != 0 {
		t.Errorf("skipped = %v", skipped)
	}
}

func TestExplicitFileSkipReasons(t *testing.T) {
	t.Parallel()
	base := realTempDir(t)
	root := filepath.Join(base, "proj")
	write(t, root, "ok.md", "ok")
	write(t, root, "docs/a.md", "a")
	write(t, root, "real.md", "r")
	write(t, root, ".ralph-next/notes.md", "n")
	write(t, root, "big.md", strings.Repeat("x", 11))
	write(t, root, "nul.md", "a\x00b")
	write(t, root, "latin1.md", "caf\xe9")
	write(t, root, `back\slash.md`, "b")
	write(t, base, "other/secret.md", "s")
	symlink(t, "real.md", filepath.Join(root, "alias.md"))
	symlink(t, filepath.Join(base, "other"), filepath.Join(root, "link"))

	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	files, skipped, warnings := collect(t, root, 10,
		Input{Path: at("ok.md")},
		Input{Path: at("missing.md")},
		Input{Path: at("docs")},
		Input{Path: at("ok.md"), Dir: true},
		Input{Path: at("alias.md")},
		Input{Path: filepath.Join(root, "..", "other", "secret.md")},
		Input{Path: at("link/secret.md")},
		Input{Path: at(".ralph-next/notes.md")},
		Input{Path: at("big.md")},
		Input{Path: at("nul.md")},
		Input{Path: at("latin1.md")},
		Input{Path: at(`back\slash.md`)},
	)
	if got := paths(files); !slices.Equal(got, []string{"ok.md"}) {
		t.Errorf("files = %v", got)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	want := map[string]string{
		"missing.md":           "not found",
		"docs":                 "is a directory; use --dir",
		"ok.md":                "not a directory",
		"alias.md":             "symlink",
		".ralph-next/notes.md": "ralph or git internal file",
		"big.md":               "too large (11 bytes, limit 10)",
		"nul.md":               "not text (contains a NUL byte)",
		"latin1.md":            "not text (invalid UTF-8)",
		`back\slash.md`:        "unsupported path",
	}
	got := reasons(skipped)
	outside := 0
	for p, reason := range got {
		if reason == "outside the project" {
			outside++
			continue
		}
		if want[p] != reason {
			t.Errorf("%s: reason = %q, want %q", p, reason, want[p])
		}
		delete(want, p)
	}
	if outside != 2 {
		t.Errorf("outside the project reported %d times, want 2: %v", outside, got)
	}
	if len(want) != 0 {
		t.Errorf("missing skip entries: %v", want)
	}
}

func TestFilesFoundByListingAreFilteredSilently(t *testing.T) {
	t.Parallel()
	root := gitRepo(t)
	write(t, root, "docs/a.md", "a")
	write(t, root, "docs/gone.md", "gone")
	git(t, root, "add", "docs/gone.md")
	if err := os.Remove(filepath.Join(root, "docs", "gone.md")); err != nil {
		t.Fatal(err)
	}
	symlink(t, "a.md", filepath.Join(root, "docs", "alias.md"))

	files, skipped, _ := collect(t, root, 1024, Input{Path: filepath.Join(root, "docs"), Dir: true})
	if got := paths(files); !slices.Equal(got, []string{"docs/a.md"}) {
		t.Errorf("files = %v", got)
	}
	if got, want := reasons(skipped), map[string]string{"docs/alias.md": "symlink"}; len(got) != 1 || got["docs/alias.md"] != want["docs/alias.md"] {
		t.Errorf("skipped = %v, want %v", skipped, want)
	}

	// A lister that returns a file inside .git is filtered the same way.
	write(t, root, ".git/extra.md", "x")
	files, skipped, _, err := Collect(context.Background(), root, []Input{{Path: root, Dir: true}}, 1024,
		fakeLister{paths: []string{"docs/a.md", ".git/extra.md", "docs/gone.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(files); !slices.Equal(got, []string{"docs/a.md"}) || len(skipped) != 0 {
		t.Errorf("files = %v, skipped = %v", got, skipped)
	}
}

func TestSortedAndDeduplicated(t *testing.T) {
	t.Parallel()
	root := gitRepo(t)
	write(t, root, "docs/b.md", "b")
	write(t, root, "docs/a.md", "a")
	write(t, root, "docs/sub/c.md", "c")
	write(t, root, "z.md", "z")

	files, _, _ := collect(t, root, 1024,
		Input{Path: filepath.Join(root, "z.md")},
		Input{Path: filepath.Join(root, "docs"), Dir: true},
		Input{Path: filepath.Join(root, "docs", "sub"), Dir: true},
		Input{Path: filepath.Join(root, "docs", "b.md")},
		Input{Path: filepath.Join(root, "docs", "..", "docs", "a.md")})
	want := []string{"docs/a.md", "docs/b.md", "docs/sub/c.md", "z.md"}
	if got := paths(files); !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

func TestContentIsRead(t *testing.T) {
	t.Parallel()
	root := realTempDir(t)
	const crlf = "# Title\r\nline two\r\n"
	write(t, root, "crlf.md", crlf)
	write(t, root, "exact.md", strings.Repeat("x", 10))
	write(t, root, "over.md", strings.Repeat("x", 11))
	write(t, root, "empty.md", "")

	files, skipped, _ := collect(t, root, 20, Input{Path: filepath.Join(root, "crlf.md")}, Input{Path: filepath.Join(root, "empty.md")})
	if len(files) != 2 || files[0].Content != crlf || files[1].Content != "" || len(skipped) != 0 {
		t.Errorf("files = %q, skipped = %v", files, skipped)
	}

	files, skipped, _ = collect(t, root, 10, Input{Path: filepath.Join(root, "exact.md")}, Input{Path: filepath.Join(root, "over.md")})
	if len(files) != 1 || files[0].Path != "exact.md" || files[0].Content != strings.Repeat("x", 10) {
		t.Errorf("files = %q", files)
	}
	if r := reasons(skipped)["over.md"]; r != "too large (11 bytes, limit 10)" {
		t.Errorf("skipped = %v", skipped)
	}
}

func TestCancelledContext(t *testing.T) {
	t.Parallel()
	root := realTempDir(t)
	write(t, root, "a.md", "a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, err := Collect(ctx, root, []Input{{Path: filepath.Join(root, "a.md")}}, 1024, GitLister{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

type fakeLister struct {
	paths []string
	err   error
	calls *int
}

func (f fakeLister) List(_ context.Context, _, _ string) ([]string, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.paths, f.err
}

func TestFakeListerIsUsed(t *testing.T) {
	t.Parallel()
	root := realTempDir(t)
	write(t, root, "docs/a.md", "a")
	write(t, root, "docs/b.md", "b")
	in := []Input{{Path: filepath.Join(root, "docs"), Dir: true}, {Path: root, Dir: true}}

	files, _, _, err := Collect(context.Background(), root, in[:1], 1024, fakeLister{paths: []string{"docs/b.md"}})
	if err != nil || !slices.Equal(paths(files), []string{"docs/b.md"}) {
		t.Errorf("files = %v, err = %v", files, err)
	}

	calls := 0
	files, _, warnings, err := Collect(context.Background(), root, in, 1024, fakeLister{err: ErrNotListable, calls: &calls})
	if err != nil || !slices.Equal(paths(files), []string{"docs/a.md", "docs/b.md"}) {
		t.Errorf("files = %v, err = %v", files, err)
	}
	if want := []string{"not in a git work tree; .gitignore rules were not applied"}; !slices.Equal(warnings, want) || calls != 1 {
		t.Errorf("warnings = %v, calls = %d", warnings, calls)
	}

	boom := errors.New("boom")
	if _, _, _, err = Collect(context.Background(), root, in, 1024, fakeLister{err: boom}); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
}
