package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/plansync"
)

func (e *planEnv) seedPlan() {
	e.t.Helper()
	e.mustRun("initiative", "create", "Share", "--brief", "Between clones.")
	e.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")
}

func (e *planEnv) planFiles(dir string) []string {
	e.t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(e.rt.WorkDir, filepath.FromSlash(dir)), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestPlanExportCommand(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.seedPlan()

	out := e.mustRun("plan", "export")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	re := regexp.MustCompile(`^exported (\d+) files to \.ralph/plan \((\d+) added, 0 changed, 0 removed, 0 unchanged\)$`)
	if !re.MatchString(lines[0]) || lines[len(lines)-1] != "next: commit the plan files" {
		t.Fatalf("output = %q", out)
	}
	if got := len(e.planFiles(".ralph/plan")); got != len(lines)-2 || !strings.Contains(out, "  added tasks/") {
		t.Errorf("%d files on disk, output = %q", got, out)
	}

	out = e.mustRun("plan", "export")
	if !strings.HasPrefix(out, "exported ") || !strings.Contains(out, "(0 added, 0 changed, 0 removed, ") || strings.Contains(out, "next:") {
		t.Errorf("second run output = %q", out)
	}

	var r plansync.ExportReport
	e.mustJSON(&r, "plan", "export")
	if r.Refused || r.Dir == "" || r.Added.Count != 0 || r.Unchanged.Count == 0 {
		t.Errorf("report = %+v", r)
	}
}

func TestPlanExportRefusalExitCode(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.seedPlan()
	e.mustRun("plan", "export")
	var tasks []string
	for _, p := range e.planFiles(".ralph/plan") {
		if filepath.Base(filepath.Dir(p)) == "tasks" {
			tasks = append(tasks, p)
		}
	}
	if len(tasks) == 0 {
		t.Fatal("no task file")
	}
	if err := os.WriteFile(tasks[0], []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := e.run("plan", "export")
	if !errors.Is(err, errs.ErrNeedsHuman) || out != "" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	for _, want := range []string{"tasks/" + strings.TrimSuffix(filepath.Base(tasks[0]), ".md"), "changed in the files", "plan import first", "--force"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if got, _ := os.ReadFile(tasks[0]); string(got) != "edited\n" {
		t.Error("the refused export wrote the file")
	}

	out = e.mustRun("plan", "export", "--force")
	if !strings.Contains(out, "  changed tasks/") {
		t.Errorf("forced output = %q", out)
	}
}

func TestPlanExportDryRun(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.seedPlan()

	out := e.mustRun("plan", "export", "--dry-run")
	if !strings.HasPrefix(out, "would export ") || !strings.Contains(out, "  would add tasks/") || strings.Contains(out, "next:") {
		t.Errorf("output = %q", out)
	}
	if _, err := os.Stat(filepath.Join(e.rt.WorkDir, ".ralph", "plan")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plan directory exists: %v", err)
	}
}

func TestPlanExportNoHiddenIDs(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Share", "--brief", "Between clones.")
	var v struct {
		ID string `json:"id"`
	}
	e.mustJSON(&v, "task", "quick", "Fix it", "--description", "d", "--criteria", "c")

	a, err := openApp(context.Background(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	taskID, err := domain.ParseID(domain.KindTask, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.st.GetTask(t.Context(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.st.GetMilestone(t.Context(), task.MilestoneID)
	if err != nil {
		t.Fatal(err)
	}
	hidden := regexp.MustCompile(`\b(` + domain.FormatID(domain.KindMilestone, m.ID) + `|` + domain.FormatID(domain.KindInitiative, m.InitiativeID) + `)\b`)

	text := e.mustRun("plan", "export", "--force")
	js := e.mustRun("plan", "export", "--force", "--json")
	for _, out := range []string{text, js} {
		if hidden.MatchString(out) {
			t.Errorf("output names a hidden parent: %s", out)
		}
	}
	if !strings.Contains(text, "  changed ") && !strings.Contains(text, "exported ") {
		t.Errorf("output = %q", text)
	}
	if got := len(e.planFiles(".ralph/plan/milestones")); got != 1 {
		t.Errorf("%d milestone files, want the implicit one", got)
	}
}

func TestPlanDirSetting(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.setProject("plan:\n  dir: plans\n")
	e.seedPlan()

	out := e.mustRun("plan", "export")
	if !strings.Contains(out, " files to plans (") {
		t.Errorf("output = %q", out)
	}
	if len(e.planFiles("plans")) == 0 {
		t.Error("no files in plans")
	}
	if _, err := os.Stat(filepath.Join(e.rt.WorkDir, ".ralph", "plan")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("default directory exists: %v", err)
	}
}
