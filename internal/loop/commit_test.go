package loop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/testexec"
)

// taskView creates an IN_PROGRESS task and returns it.
func (b *branchEnv) taskView(t *testing.T, title string) service.TaskView {
	t.Helper()
	id := b.task(t, title, 0, domain.StatusInProgress)
	tv, err := b.svc.GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tv
}

func (b *branchEnv) write(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(b.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (b *branchEnv) recordedCommit(t *testing.T, tv service.TaskView) string {
	t.Helper()
	got, err := b.svc.GetTask(t.Context(), mustTaskID(t, tv))
	if err != nil {
		t.Fatal(err)
	}
	return got.Commit
}

func mustTaskID(t *testing.T, tv service.TaskView) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindTask, tv.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCommitTaskCommitsAndRecords(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	tv := b.taskView(t, "add login")
	b.write(t, "login.go", "package login\n")
	b.write(t, ".ralph/state", "x\n")
	hash, err := commitTask(t.Context(), b.run(), tv, &unreported{})
	if err != nil {
		t.Fatal(err)
	}
	if want := b.rev(t, "HEAD"); hash == "" || hash != want {
		t.Errorf("hash = %q, want %q", hash, want)
	}
	if got := b.recordedCommit(t, tv); got != hash {
		t.Errorf("recorded commit = %q, want %q", got, hash)
	}
	if subject := gitCmd(t, b.dir, "log", "-1", "--format=%s"); subject != "T-1: add login" {
		t.Errorf("subject = %q", subject)
	}
	if body := gitCmd(t, b.dir, "log", "-1", "--format=%b"); !strings.Contains(body, "Ralph-Task: T-1") {
		t.Errorf("body = %q, want the trailer", body)
	}
	files := gitCmd(t, b.dir, "show", "--name-only", "--format=", "HEAD")
	if files != "login.go" {
		t.Errorf("committed files = %q, want only login.go", files)
	}
	if !strings.Contains(b.out.String(), "committed "+hash[:7]) {
		t.Errorf("feed = %q", b.out.String())
	}
}

func TestCommitTaskWithoutTrailer(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	b.cfg.Git.CommitTrailer = false
	tv := b.taskView(t, "add login")
	b.write(t, "login.go", "package login\n")
	if _, err := commitTask(t.Context(), b.run(), tv, &unreported{}); err != nil {
		t.Fatal(err)
	}
	if body := gitCmd(t, b.dir, "log", "-1", "--format=%B"); strings.Contains(body, "Ralph-Task") {
		t.Errorf("message = %q, want no trailer", body)
	}
}

func TestCommitTaskTemplate(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	b.cfg.Git.CommitTemplate = "feat({{.Milestone.Slug}}): {{.Task.Title}} [{{.Task.ID}}]"
	tv := b.taskView(t, "add login")
	b.write(t, "login.go", "package login\n")
	run := b.run()
	run.plan.Milestone.Slug = "oidc-login"
	if _, err := commitTask(t.Context(), run, tv, &unreported{}); err != nil {
		t.Fatal(err)
	}
	if subject := gitCmd(t, b.dir, "log", "-1", "--format=%s"); subject != "feat(oidc-login): add login [T-1]" {
		t.Errorf("subject = %q", subject)
	}
}

func TestCommitTaskWithoutCommitPerTask(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	b.cfg.Loop.CommitPerTask = false
	tv := b.taskView(t, "add login")
	b.write(t, "login.go", "package login\n")
	before := b.rev(t, "HEAD")
	hash, err := commitTask(t.Context(), b.run(), tv, &unreported{})
	if err != nil || hash != "" {
		t.Fatalf("commitTask = %q, %v; want nothing", hash, err)
	}
	if after := b.rev(t, "HEAD"); after != before {
		t.Errorf("HEAD moved to %s", after)
	}
	if got := b.recordedCommit(t, tv); got != "" {
		t.Errorf("recorded commit = %q", got)
	}
	if dirty, err := b.repo.Dirty(t.Context()); err != nil || len(dirty) != 1 {
		t.Errorf("dirty = %v, %v; want the change kept", dirty, err)
	}
}

func TestCommitTaskNothingToCommit(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	tv := b.taskView(t, "add login")
	before := b.rev(t, "HEAD")
	hash, err := commitTask(t.Context(), b.run(), tv, &unreported{})
	if err != nil || hash != "" {
		t.Fatalf("commitTask = %q, %v; want empty and no error", hash, err)
	}
	if b.rev(t, "HEAD") != before {
		t.Error("HEAD moved")
	}
	if got := b.recordedCommit(t, tv); got != "" {
		t.Errorf("recorded commit = %q", got)
	}
	if !strings.Contains(b.out.String(), "no changes to commit") {
		t.Errorf("feed = %q", b.out.String())
	}
}

func TestCommitHookFailureRecordsNothing(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	hook := filepath.Join(b.dir, ".git", "hooks", "pre-commit")
	if err := testexec.WriteFile(hook, []byte("#!/bin/sh\necho rejected by hook >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tv := b.taskView(t, "add login")
	b.write(t, "login.go", "package login\n")
	before := b.rev(t, "HEAD")
	hash, err := commitTask(t.Context(), b.run(), tv, &unreported{})
	if err == nil || !strings.Contains(err.Error(), "rejected by hook") {
		t.Fatalf("commitTask = %q, %v; want the hook's failure", hash, err)
	}
	if hash != "" {
		t.Errorf("hash = %q", hash)
	}
	if b.rev(t, "HEAD") != before {
		t.Error("HEAD moved")
	}
	if got := b.recordedCommit(t, tv); got != "" {
		t.Errorf("recorded commit = %q", got)
	}
	if dirty, err := b.repo.Dirty(t.Context()); err != nil || len(dirty) != 1 || dirty[0] != "login.go" {
		t.Errorf("dirty = %v, %v; want login.go kept", dirty, err)
	}
	if !strings.Contains(b.out.String(), "committing T-1 failed") {
		t.Errorf("feed = %q", b.out.String())
	}
}

func TestStashLeftoverBeforeNextTask(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	prev := b.taskView(t, "unfinished")
	next := b.taskView(t, "other")
	b.write(t, "README.md", "changed\n")
	b.write(t, "new.txt", "untracked\n")
	b.write(t, ".ralph/state", "x\n")
	msg, err := stashLeftover(t.Context(), b.run(), prev, next)
	if err != nil {
		t.Fatal(err)
	}
	want := names.Binary + ": unfinished work on T-1 (M-1)"
	if msg != want {
		t.Errorf("message = %q, want %q", msg, want)
	}
	if list := gitCmd(t, b.dir, "stash", "list"); !strings.Contains(list, want) {
		t.Errorf("stash list = %q", list)
	}
	if dirty, err := b.repo.Dirty(t.Context()); err != nil || len(dirty) != 0 {
		t.Errorf("dirty = %v, %v; want a clean tree", dirty, err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, ".ralph", "state")); err != nil {
		t.Errorf("project directory file was stashed: %v", err)
	}
	if !strings.Contains(b.out.String(), want) {
		t.Errorf("feed = %q", b.out.String())
	}
}

func TestStashKeepsWorkForRetryOfSameTask(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	tv := b.taskView(t, "unfinished")
	b.write(t, "README.md", "changed\n")
	msg, err := stashLeftover(t.Context(), b.run(), tv, tv)
	if err != nil || msg != "" {
		t.Fatalf("stashLeftover = %q, %v; want nothing", msg, err)
	}
	if list := gitCmd(t, b.dir, "stash", "list"); list != "" {
		t.Errorf("stash list = %q", list)
	}
	if dirty, err := b.repo.Dirty(t.Context()); err != nil || len(dirty) != 1 {
		t.Errorf("dirty = %v, %v; want the change kept", dirty, err)
	}
}

func TestStashCleanTreeStashesNothing(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	prev := b.taskView(t, "unfinished")
	next := b.taskView(t, "other")
	msg, err := stashLeftover(t.Context(), b.run(), prev, next)
	if err != nil || msg != "" {
		t.Fatalf("stashLeftover = %q, %v; want nothing", msg, err)
	}
	if list := gitCmd(t, b.dir, "stash", "list"); list != "" {
		t.Errorf("stash list = %q", list)
	}
	if b.out.Len() != 0 {
		t.Errorf("feed = %q", b.out.String())
	}
}

func TestRecordsHeadAfterUnfinishedIteration(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	commitFile(t, b.dir, "by-agent.txt")
	_ = recordHead(t.Context(), b.run(), &unreported{})
	if _, _, head := b.milestone(t); head != b.rev(t, "HEAD") {
		t.Errorf("head = %q, want %q", head, b.rev(t, "HEAD"))
	}
}

func TestCommitUsesCardKeyAndTrailer(t *testing.T) {
	t.Parallel()
	const provider = "fake"
	setup := func(t *testing.T, key string) (*branchEnv, service.TaskView) {
		t.Helper()
		b := newBranchEnv(t)
		p, err := store.EnsureImplicitProject(t.Context(), b.st, "Demo")
		if err != nil {
			t.Fatal(err)
		}
		b.svc, err = service.New(b.st, service.Options{ProjectID: p.Project.ID, CardProvider: provider})
		if err != nil {
			t.Fatal(err)
		}
		b.cfg.Git.CommitTemplate = "{{.Task.CardKeyPrefix}}{{.Task.ID}}: {{.Task.Title}}"
		b.cfg.Git.CommitCardTrailer = true
		tv := b.taskView(t, "add login")
		if key != "" {
			rec := taskmanager.Record{Kind: domain.KindTask, EntityID: mustTaskID(t, tv), Provider: provider, Key: key}
			if err := b.st.SaveCard(t.Context(), rec); err != nil {
				t.Fatal(err)
			}
		}
		b.write(t, "login.go", "package login\n")
		return b, tv
	}

	t.Run("with a card", func(t *testing.T) {
		t.Parallel()
		b, tv := setup(t, "ABC-12")
		if _, err := commitTask(t.Context(), b.run(), tv, &unreported{}); err != nil {
			t.Fatal(err)
		}
		if subject := gitCmd(t, b.dir, "log", "-1", "--format=%s"); subject != "[ABC-12] T-1: add login" {
			t.Errorf("subject = %q", subject)
		}
		body := gitCmd(t, b.dir, "log", "-1", "--format=%b")
		if want := "Ralph-Task: T-1\nCard: ABC-12"; !strings.Contains(body, want) {
			t.Errorf("body = %q, want %q", body, want)
		}
	})

	t.Run("trailer off", func(t *testing.T) {
		t.Parallel()
		b, tv := setup(t, "ABC-12")
		b.cfg.Git.CommitCardTrailer = false
		if _, err := commitTask(t.Context(), b.run(), tv, &unreported{}); err != nil {
			t.Fatal(err)
		}
		if body := gitCmd(t, b.dir, "log", "-1", "--format=%B"); strings.Contains(body, "Card:") {
			t.Errorf("message = %q, want no Card trailer", body)
		}
	})

	t.Run("without a card", func(t *testing.T) {
		t.Parallel()
		b, tv := setup(t, "")
		if _, err := commitTask(t.Context(), b.run(), tv, &unreported{}); err != nil {
			t.Fatal(err)
		}
		if subject := gitCmd(t, b.dir, "log", "-1", "--format=%s"); subject != "T-1: add login" {
			t.Errorf("subject = %q", subject)
		}
		if body := gitCmd(t, b.dir, "log", "-1", "--format=%B"); strings.Contains(body, "Card:") || !strings.Contains(body, "Ralph-Task: T-1") {
			t.Errorf("message = %q, want the Ralph-Task trailer only", body)
		}
	})
}

func TestCommitSubjectOneOff(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	mid, tid := b.oneOff(t, "Fix login bug")
	b.cfg.Git.CommitTemplate = "{{.Milestone.ID}}: {{.Task.Title}}"
	plan, err := Planner{Service: b.svc.WithImplicit(), Config: b.cfg, ProjectDir: b.dir}.Plan(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	run := b.run()
	run.plan = plan
	run.svc = b.svc.WithImplicit()
	b.write(t, "fix.go", "package fix\n")
	task, err := run.svc.ListTasks(t.Context(), service.TaskFilter{MilestoneID: mid})
	if err != nil || len(task) != 1 {
		t.Fatalf("ListTasks = %v, %v", task, err)
	}
	hash, err := commitTask(t.Context(), run, task[0], &unreported{})
	if err != nil || hash == "" {
		t.Fatalf("commitTask = %q, %v", hash, err)
	}
	want := tid + ": Fix login bug"
	if got := gitCmd(t, b.dir, "log", "-1", "--format=%s"); got != want {
		t.Errorf("subject = %q, want %q", got, want)
	}
}
