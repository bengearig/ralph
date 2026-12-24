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
	"github.com/bengearig/ralph/internal/planfile"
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

func TestPlanHelpPointsAtTheGuide(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if help := e.mustRun("plan", "--help"); !strings.Contains(help, "See docs/guide/systems/plan-sharing.md.") {
		t.Errorf("plan --help does not point at the guide:\n%s", help)
	}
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
	task, err := a.local.st.GetTask(t.Context(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.local.st.GetMilestone(t.Context(), task.MilestoneID)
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

// cloneWithPlan returns a fresh project holding a copy of from's plan files.
func cloneWithPlan(t *testing.T, from *planEnv) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	dir := func(x *planEnv) string { return filepath.Join(x.rt.WorkDir, ".ralph", "plan") }
	if err := os.CopyFS(dir(e), os.DirFS(dir(from))); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPlanRebuildCommand(t *testing.T) {
	t.Parallel()
	source := newPlanEnv(t)
	source.seedPlan()
	source.mustRun("plan", "export")
	const next = `next: run "ralph index --rebuild" to build the search index; search finds nothing until then`

	e := cloneWithPlan(t, source)
	out := e.mustRun("plan", "rebuild", "--dry-run")
	if !strings.Contains(out, "dry run: nothing was written") || strings.Contains(out, "next:") {
		t.Errorf("dry run output = %q", out)
	}

	out = e.mustRun("plan", "rebuild")
	for _, want := range []string{`(?m)^plan files: \.ralph/plan$`, `(?m)^KIND +COUNT$`, `(?m)^initiative +2$`, `(?m)^task +1$`} {
		if !regexp.MustCompile(want).MatchString(out) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, next+"\n") {
		t.Errorf("output lacks the next step:\n%s", out)
	}
	if _, err := e.run("plan", "rebuild"); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Errorf("second rebuild err = %v", err)
	}

	var r plansync.RebuildReport
	cloneWithPlan(t, source).mustJSON(&r, "plan", "rebuild")
	if !r.OK || r.DryRun || r.Dir == "" || r.Counts[planfile.KindTask] != 1 || len(r.Differences) != 0 || len(r.Warnings) == 0 {
		t.Errorf("report = %+v", r)
	}
}

func TestPlanRebuildNoHiddenIDs(t *testing.T) {
	t.Parallel()
	source := newPlanEnv(t)
	source.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	source.mustRun("plan", "export")
	// The one-off is the only work, so its hidden parents are numbered 1.
	hidden := regexp.MustCompile(`\b[IM]-[0-9]+\b`)

	for _, args := range [][]string{{"plan", "rebuild"}, {"plan", "rebuild", "--json"}, {"plan", "rebuild", "--dry-run"}} {
		out := cloneWithPlan(t, source).mustRun(args...)
		if hidden.MatchString(out) {
			t.Errorf("%v names a hidden parent: %s", args, out)
		}
	}

	e := cloneWithPlan(t, source)
	e.mustRun("plan", "rebuild")
	if _, err := e.run("plan", "rebuild"); err == nil || hidden.MatchString(err.Error()) {
		t.Errorf("refusal = %v", err)
	}
}

func TestPlanRebuildFailedVerificationExitCode(t *testing.T) {
	t.Parallel()
	source := newPlanEnv(t)
	source.seedPlan()
	source.mustRun("plan", "export")
	e := cloneWithPlan(t, source)
	var task string
	for _, p := range e.planFiles(".ralph/plan") {
		if filepath.Base(filepath.Dir(p)) == "tasks" {
			task = p
		}
	}
	// Quoting the title keeps the file valid but not as ralph writes it.
	data, err := os.ReadFile(task)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(data), "title: Fix it", `title: "Fix it"`, 1)
	if edited == string(data) {
		t.Fatalf("no title to quote in %s", data)
	}
	if err := os.WriteFile(task, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := e.run("plan", "rebuild")
	var exit *errs.ExitError
	if err == nil || err.Error() != "verification failed: the target was not changed" ||
		errors.As(err, &exit) || errors.Is(err, errs.ErrNeedsHuman) || errors.Is(err, errs.ErrNotImplemented) {
		t.Fatalf("err = %v, want a plain error, which exits 1", err)
	}
	want := "tasks/" + filepath.Base(task) + ": " + plansync.ReasonDiffers
	if !strings.Contains(out, want) || strings.Contains(out, "next:") {
		t.Errorf("output = %q, want %q", out, want)
	}
	var tasks []any
	e.mustJSON(&tasks, "task", "list")
	if len(tasks) != 0 {
		t.Errorf("%d tasks after the failed rebuild", len(tasks))
	}
}

// exportedPlan returns a project with an exported plan and the path of the
// file of its one task.
func exportedPlan(t *testing.T) (*planEnv, string) {
	t.Helper()
	e := newPlanEnv(t)
	e.seedPlan()
	e.mustRun("plan", "export")
	tasks := e.planFiles(".ralph/plan/tasks")
	if len(tasks) != 1 {
		t.Fatalf("task files = %v", tasks)
	}
	return e, tasks[0]
}

func editFile(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s lacks %q:\n%s", path, old, data)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanStatusText(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.seedPlan()
	if out := e.mustRun("plan", "status"); out != "no plan files: run ralph plan export\n" {
		t.Errorf("without a plan: %q", out)
	}
	e.mustRun("plan", "export")
	if out := e.mustRun("plan", "status"); out != "plan files in .ralph/plan: in sync\n" {
		t.Errorf("after export: %q", out)
	}

	task := e.planFiles(".ralph/plan/tasks")[0]
	name := "tasks/" + filepath.Base(task)
	e.mustRun("initiative", "create", "Later")
	editFile(t, task, "title: Fix it", "title: Theirs")
	out := e.mustRun("plan", "status")
	want := regexp.MustCompile(`^plan files in \.ralph/plan: 1 to export, 1 to import, 0 diverged\n` +
		`  export +initiative +Later +initiatives/\S+\.md\n` +
		`  import +task +Theirs +` + regexp.QuoteMeta(name) + `\n` +
		"run: ralph plan import\nrun: ralph plan export\n$")
	if !want.MatchString(out) {
		t.Errorf("output = %q", out)
	}

	editFile(t, task, "title: Theirs", "title: Other")
	e.mustRun("task", "update", "T-1", "--title", "Ours")
	out = e.mustRun("plan", "status")
	for _, want := range []string{"1 to export, 0 to import, 1 diverged", "run: ralph plan import and settle the conflicts\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`(?m)^  diverged +task +Ours +`+regexp.QuoteMeta(name)+`$`).MatchString(out) ||
		strings.Contains(out, "run: ralph plan import\n") {
		t.Errorf("output = %q", out)
	}
}

func TestPlanStatusJSON(t *testing.T) {
	t.Parallel()
	e, task := exportedPlan(t)
	var r plansync.StatusReport
	e.mustJSON(&r, "plan", "status")
	if !r.InSync || !r.Exists || r.Items == nil || len(r.Items) != 0 || r.Dir == "" {
		t.Errorf("report = %+v", r)
	}

	editFile(t, task, "title: Fix it", "title: Theirs")
	e.mustJSON(&r, "plan", "status")
	want := plansync.StatusItem{
		Kind: planfile.KindTask, Path: "tasks/" + filepath.Base(task), Title: "Theirs",
		State: plansync.StateChanged, Direction: plansync.DirectionImport,
	}
	if r.InSync || r.ToImport != 1 || r.Counts[plansync.StateChanged][planfile.KindTask] != 1 || len(r.Items) != 1 || r.Items[0] != want {
		t.Errorf("report = %+v", r)
	}

	out := newPlanEnv(t).mustRun("plan", "status", "--json")
	if !strings.Contains(out, `"exists": false`) {
		t.Errorf("without a plan: %s", out)
	}
}

func TestPlanStatusCheckExitCode(t *testing.T) {
	t.Parallel()
	exitsThree := func(e *planEnv, args ...string) {
		t.Helper()
		_, err := e.run(args...)
		var exit *errs.ExitError
		if !errors.As(err, &exit) || exit.Code != 3 {
			t.Errorf("%v: err = %v, want exit 3", args, err)
		}
	}
	empty := newPlanEnv(t)
	exitsThree(empty, "plan", "status", "--check")
	exitsThree(empty, "plan", "status", "--check", "--json")
	empty.mustRun("plan", "status")

	e, task := exportedPlan(t)
	e.mustRun("plan", "status", "--check")
	editFile(t, task, "title: Fix it", "title: Theirs")
	exitsThree(e, "plan", "status", "--check")
	exitsThree(e, "plan", "status", "--check", "--json")
	e.mustRun("plan", "status")
}
