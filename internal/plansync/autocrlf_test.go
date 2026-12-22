package plansync

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
)

func autocrlfGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.autocrlf=true"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1", "XDG_CONFIG_HOME="+dir,
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestPlanFilesSurviveAutocrlf(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := newFixture(t)
	tk := must(f.st.GetTask(t.Context(), f.taskA))
	tk.Description = "a\r\nb"
	ok(t, f.st.UpdateTask(t.Context(), &tk))

	root := t.TempDir()
	src, clone := filepath.Join(root, "src"), filepath.Join(root, "clone")
	ok(t, os.Mkdir(src, 0o755))
	dir := filepath.Join(src, "plan")
	f.export(t, dir, ExportOptions{})
	autocrlfGit(t, src, "init", "--quiet")
	autocrlfGit(t, src, "add", "--all")
	autocrlfGit(t, src, "commit", "--quiet", "-m", "plan")
	autocrlfGit(t, root, "clone", "--quiet", src, clone)

	cloned := filepath.Join(clone, "plan")
	want, got := snapshot(t, dir), snapshot(t, cloned)
	if !mapsEqual(want, got) {
		for p, v := range want {
			if got[p] != v {
				t.Errorf("%s = %q, want %q", p, got[p], v)
			}
		}
		t.Fatalf("%d files in the clone, want %d", len(got), len(want))
	}
	g := newTarget(t)
	g.mustRebuild(t, cloned)
	rebuilt := records(t, must(Collect(t.Context(), g.st, g.projectID)))
	key := f.stable(t, domain.KindTask, f.taskA)
	if d := get[planfile.Task](t, rebuilt, planfile.KindTask, key).Description; d != "a\r\nb" {
		t.Errorf("rebuilt description = %q", d)
	}
}
