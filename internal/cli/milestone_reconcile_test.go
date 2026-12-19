package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/service"
)

const reconcileBranch = "feature"

// reconcileEnv is a git repository with a ralph project, one initiative, and
// milestone M-1 whose DONE tasks T-1.. each have a commit on reconcileBranch.
type reconcileEnv struct {
	*planEnv
	base    string
	commits []string
}

func (e *reconcileEnv) git(args ...string) string {
	e.t.Helper()
	full := append([]string{
		"-C", e.rt.WorkDir, "-c", "user.name=Test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false",
	}, args...)
	out, err := exec.CommandContext(context.Background(), "git", full...).CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit adds a commit on the checked-out branch and returns its hash.
func (e *reconcileEnv) commit(subject, trailer string) string {
	e.t.Helper()
	e.git("commit", "-q", "--allow-empty", "-m", subject+trailer)
	return e.git("rev-parse", "HEAD")
}

func newReconcileEnv(t *testing.T, tasks int) *reconcileEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	e := &reconcileEnv{planEnv: newPlanEnv(t)}
	e.git("init", "-q", "-b", "main")
	e.base = e.commit("base", "")
	e.git("switch", "-q", "-c", reconcileBranch)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Work")
	svc := e.service()
	ctx := context.Background()
	for i := 1; i <= tasks; i++ {
		title := "task " + string(rune('0'+i))
		v, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: title, Description: "d", AcceptanceCriteria: "a"})
		if err != nil {
			t.Fatal(err)
		}
		for _, to := range []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone} {
			if v, err = svc.SetTaskStatus(ctx, int64(i), to, "setup"); err != nil {
				t.Fatal(err)
			}
		}
		c := e.commit(title, "\n\nRalph-Task: "+v.ID)
		e.commits = append(e.commits, c)
		if err := svc.RecordTaskCommit(ctx, int64(i), c); err != nil {
			t.Fatal(err)
		}
	}
	head := e.base
	if tasks > 0 {
		head = e.commits[tasks-1]
	}
	g := domain.MilestoneGit{Branch: reconcileBranch, BaseCommit: e.base, HeadCommit: head}
	if err := svc.RecordMilestoneGit(ctx, 1, g); err != nil {
		t.Fatal(err)
	}
	return e
}

// reconcile runs the command and returns stdout and the error.
func (e *reconcileEnv) reconcile(args ...string) (string, error) {
	e.t.Helper()
	return e.run(append([]string{"milestone", "reconcile", "M-1"}, args...)...)
}

func (e *reconcileEnv) needsHuman(args ...string) (string, error) {
	e.t.Helper()
	out, err := e.reconcile(args...)
	if !errors.Is(err, errs.ErrNeedsHuman) {
		e.t.Fatalf("reconcile %v: err = %v, want ErrNeedsHuman\n%s", args, err, out)
	}
	return out, err
}

func (e *reconcileEnv) snapshot() string {
	e.t.Helper()
	out := e.mustRun("milestone", "show", "M-1", "--json")
	return out + e.mustRun("task", "list", "--json")
}

func short(h string) string { return h[:12] }

func mustContain(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func TestReconcileClean(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 1)
	out, err := e.reconcile()
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	head := e.commits[0]
	mustContain(t, out,
		"M-1 branch "+reconcileBranch+" is at its recorded head "+short(head),
		"state:    unchanged",
		"tip:      "+short(head),
		"recorded: "+reconcileBranch+" "+short(e.base)+".."+short(head),
	)
	for _, bad := range []string{"applied:", "after:", "commits beyond"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q:\n%s", bad, out)
		}
	}
}

func TestReconcileAheadNeedsHuman(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 1)
	extra := e.commit("extra work", "")
	out, err := e.needsHuman()
	mustContain(t, out, "state:    ahead", "commits beyond the recorded head:", "  "+short(extra)+"  extra work",
		"unattributed commits:")
	if !strings.HasSuffix(err.Error(), "review the report, then run: ralph-next milestone reconcile M-1 --accept") {
		t.Errorf("err = %q", err)
	}
}

func TestReconcileAcceptThenClean(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 2)
	extra := e.commit("extra work", "")
	out, err := e.reconcile("--accept")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, out,
		"\napplied:\n  accepted "+reconcileBranch+" at "+short(extra)+", base "+short(e.base)+"\n",
		"  T-1 commit "+short(e.commits[0]), "  T-2 commit "+short(e.commits[1]),
		"\nafter:\n", "state:    ahead", "state:    unchanged",
	)
	if i, j := strings.Index(out, "\nafter:\n"), strings.LastIndex(out, "state:    "); j < i {
		t.Errorf("final report is not after the 'after:' line:\n%s", out)
	}
	if out, err := e.reconcile(); err != nil || !strings.Contains(out, "state:    unchanged") {
		t.Errorf("second run: err = %v\n%s", err, out)
	}
}

func TestReconcileReopen(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 2)
	// T-2's commit is rewritten into one the branch no longer has.
	e.git("reset", "-q", "--hard", e.commits[0])
	e.commit("unrelated rewrite", "")

	out, err := e.needsHuman()
	mustContain(t, out, "missing")
	if !strings.Contains(err.Error(), `(add --reopen T-2 --reason "<why>" to send tasks without a commit back to the loop)`) {
		t.Errorf("err = %q", err)
	}
	if strings.Contains(err.Error(), "T-1") {
		t.Errorf("err names a task that is present: %q", err)
	}

	out, err = e.reconcile("--reopen", "T-2", "--reason", "lost in squash", "--accept")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, out, "  reopened T-2 (now TODO)\n", "  accepted "+reconcileBranch)
	var task service.TaskView
	e.mustJSON(&task, "task", "show", "T-2")
	if task.Status != "TODO" {
		t.Errorf("status = %s", task.Status)
	}
	var notes strings.Builder
	for _, n := range task.Notes {
		notes.WriteString(n.Body + "\n")
	}
	mustContain(t, notes.String(), "lost in squash")
}

func TestReconcileBranchRename(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 1)
	head := e.commits[0]
	e.git("branch", "-m", reconcileBranch, "renamed")

	out, err := e.needsHuman()
	mustContain(t, out, "state:    branch_missing", "tip:      (branch does not exist locally)\n")
	want := "run: ralph-next milestone reconcile M-1 --branch <name>"
	if !strings.HasSuffix(err.Error(), "; "+want) || strings.Contains(err.Error(), "restore it with") {
		t.Errorf("err = %q", err)
	}

	e.git("update-ref", "refs/remotes/origin/"+reconcileBranch, head)
	out, err = e.needsHuman()
	mustContain(t, out, "tip:      (branch does not exist locally; origin/"+reconcileBranch+" does)")
	wantErr := "restore it with `git branch " + reconcileBranch + " origin/" + reconcileBranch + "`, or " + want
	if !strings.HasSuffix(err.Error(), wantErr) {
		t.Errorf("err = %q, want suffix %q", err, wantErr)
	}

	out, err = e.reconcile("--branch", "renamed")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, out, "  recorded branch renamed\n", "\nafter:\n", "state:    unchanged")
}

func TestReconcileMerged(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 1)
	e.git("branch", "-f", "main", reconcileBranch)
	out, err := e.needsHuman()
	mustContain(t, out, "state:    merged", "merged by: ancestry")
	if !strings.HasSuffix(err.Error(), "its work is already in the base branch; there is nothing to reconcile or open a pull request for") {
		t.Errorf("err = %q", err)
	}
}

func TestReconcileJSON(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 1)
	var got struct {
		Before drift.Report  `json:"before"`
		After  *drift.Report `json:"after"`
	}
	out, err := e.reconcile("--json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if string(raw["after"]) != "null" || len(raw) != 2 {
		t.Errorf("raw = %v", raw)
	}

	e.commit("extra work", "")
	out, err = e.reconcile("--json", "--accept")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if dec.More() {
		t.Errorf("extra output after the JSON value: %q", out)
	}
	if got.Before.State != drift.StateAhead || got.After == nil || got.After.State != drift.StateUnchanged {
		t.Errorf("got = %+v", got)
	}
}

func TestReconcileBadInput(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 2)
	e.mustRun("milestone", "create", "I-1", "Other")
	if _, err := e.service().CreateTask(context.Background(), service.TaskInput{MilestoneID: 2, Title: "elsewhere"}); err != nil {
		t.Fatal(err)
	}
	e.commit("extra work", "")
	before := e.snapshot()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"task id", []string{"milestone", "reconcile", "T-1"}, "M-"},
		{"empty branch", []string{"--branch", ""}, "--branch must not be empty"},
		{"blank branch", []string{"--branch", "  "}, "--branch must not be empty"},
		{"bad reopen id", []string{"--reopen", "nope", "--reason", "x"}, "--reopen:"},
		{"reopen without reason", []string{"--reopen", "T-2"}, "reason"},
		{"reason without reopen", []string{"--reason", "x"}, "reason"},
		{"task of another milestone", []string{"--reopen", "T-3", "--reason", "x"}, "T-3 belongs to M-2, not M-1"},
		{"unknown branch", []string{"--branch", "nope"}, `branch "nope" does not exist locally`},
		{"reopen then bad accept id", []string{"--reopen", "T-1,T-3", "--reason", "x", "--accept"}, "T-3 belongs to M-2"},
	}
	for _, tt := range tests {
		args := append([]string{"milestone", "reconcile", "M-1"}, tt.args...)
		if tt.args[0] == "milestone" {
			args = tt.args
		}
		out, err := e.run(args...)
		if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid\n%s", tt.name, err, out)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %q, want %q", tt.name, err, tt.want)
		}
		if out != "" {
			t.Errorf("%s: stdout = %q", tt.name, out)
		}
		if after := e.snapshot(); after != before {
			t.Errorf("%s: changed the store", tt.name)
		}
	}
}

func TestReconcileNeedsGit(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Work")
	out, err := e.run("milestone", "reconcile", "M-1")
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !errors.Is(err, git.ErrNotGitRepo) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, err.Error(), "not a git repository")
}

func TestReconcileNonPrimaryRepository(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 0)
	ctx := context.Background()
	svc := e.service()
	repo, err := svc.AddRepository(ctx, service.RepositoryInput{Name: "api", BaseBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	st := svc.Store()
	m, err := st.GetMilestone(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := domain.ParseID(domain.KindRepository, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.RepositoryID = &id
	if err := st.UpdateMilestone(ctx, &m); err != nil {
		t.Fatal(err)
	}
	out, err := e.reconcile()
	if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, err.Error(), "M-1", `"api"`, "not the project's primary repository")
}

func TestReconcileTaskTable(t *testing.T) {
	t.Parallel()
	e := newReconcileEnv(t, 3)
	// T-1 stays present; T-2 is found by its trailer on a rewritten commit;
	// T-3 has no commit left.
	e.git("reset", "-q", "--hard", e.commits[0])
	trailer := e.commit("rewritten", "\n\nRalph-Task: T-2")
	out, err := e.reconcile()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	var rows []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && (f[0] == "TASK" || strings.HasPrefix(f[0], "T-")) {
			rows = append(rows, strings.Join(f, " "))
		}
	}
	want := []string{
		"TASK MATCH COMMIT TITLE",
		"T-1 present " + short(e.commits[0]) + " task 1",
		"T-2 trailer " + short(trailer) + " task 2",
		"T-3 missing - task 3",
	}
	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
	}

	empty := newReconcileEnv(t, 0)
	out, err = empty.reconcile()
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	mustContain(t, out, "no DONE tasks")
	if strings.Contains(out, "TASK") {
		t.Errorf("table printed for no tasks:\n%s", out)
	}
}
