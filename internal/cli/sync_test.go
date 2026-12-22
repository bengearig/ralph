package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
)

// advanceRemoteBy adds n commits to main on the bare remote through a clone and
// returns the new tip.
func (e *loopEnv) advanceRemoteBy(n int) string {
	e.t.Helper()
	clone := filepath.Join(e.t.TempDir(), "clone")
	gitIn(e.t, e.t.TempDir(), "clone", "-q", e.remote, clone)
	gitIn(e.t, clone, "config", "user.name", "Other")
	gitIn(e.t, clone, "config", "user.email", "other@example.com")
	for range n {
		gitIn(e.t, clone, "commit", "-q", "--allow-empty", "-m", "upstream")
	}
	gitIn(e.t, clone, "push", "-q", "origin", "main")
	return gitIn(e.t, clone, "rev-parse", "HEAD")
}

func (e *loopEnv) commitLocal(file string) string {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, file), []byte(file+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", file)
	e.git("commit", "--quiet", "-m", "add "+file)
	return e.git("rev-parse", "HEAD")
}

func TestSyncCommand(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	from := e.git("rev-parse", "main")

	if out, err := e.run("sync"); err != nil || out != "main is already up to date with origin/main\n" {
		t.Fatalf("current: %q %v", out, err)
	}

	to := e.advanceRemoteBy(3)
	out, err := e.run("sync", "--dry-run")
	want := "would fast-forward main to origin/main: " + shortHash(from) + ".." + shortHash(to) + " (3 commit(s))\n"
	if err != nil || out != want {
		t.Fatalf("dry run: %q %v, want %q", out, err, want)
	}
	if got := e.git("rev-parse", "main"); got != from {
		t.Errorf("dry run moved main to %s", got)
	}

	out, err = e.run("sync")
	want = "fast-forwarded main to origin/main: " + shortHash(from) + ".." + shortHash(to) + " (3 commit(s))\n"
	if err != nil || out != want {
		t.Fatalf("sync: %q %v, want %q", out, err, want)
	}
	if got := e.git("rev-parse", "main"); got != to {
		t.Errorf("main = %s, want %s", got, to)
	}
}

func TestSyncCommandAheadAndJSON(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	tip := e.commitLocal("ahead.txt")
	out, err := e.run("sync")
	if err != nil || out != "" || !strings.Contains(e.errOut.String(), "main is 1 commit(s) ahead of origin/main; nothing to sync") {
		t.Fatalf("ahead: %q %q %v", out, e.errOut, err)
	}

	out, err = e.run("--json", "sync")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(raw) != 13 {
		t.Errorf("keys = %v", raw)
	}
	for k, want := range map[string]any{"remote": "origin", "base_branch": "main", "state": "ahead", "behind": 0.0, "ahead": 1.0, "from": tip, "to": tip, "dry_run": false, "synced": false} {
		if raw[k] != want {
			t.Errorf("%s = %v, want %v", k, raw[k], want)
		}
	}
	if nm, ok := raw["newly_merged"].([]any); !ok || len(nm) != 0 {
		t.Errorf("newly_merged = %#v, want []", raw["newly_merged"])
	}
	if r, ok := raw["retired_initiative_branches"].([]any); !ok || len(r) != 0 {
		t.Errorf("retired_initiative_branches = %#v, want []", raw["retired_initiative_branches"])
	}
	if w, ok := raw["warnings"].([]any); !ok || len(w) != 1 {
		t.Errorf("warnings = %v", raw["warnings"])
	}
	if !strings.Contains(e.errOut.String(), "ahead of origin/main") {
		t.Errorf("stderr = %q", e.errOut)
	}
}

func TestSyncCommandNeedsHuman(t *testing.T) {
	t.Parallel()
	t.Run("diverged", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 0)
		e.advanceRemoteBy(1)
		e.commitLocal("local.txt")
		_, err := e.run("sync")
		if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "have diverged (1 ahead, 1 behind)") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("fetch failure", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 0)
		e.git("remote", "rename", "origin", "elsewhere")
		_, err := e.run("sync")
		if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "could not fetch") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestSyncCommandHelp(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	help := e.mustRun("sync", "--help")
	for _, want := range []string{"--dry-run", "--delete-branches", "Sync also retires initiative branches", "Exit codes: 0 when synced or already current, 3 when it needs a person"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if root := e.mustRun("--help"); !strings.Contains(root, "Fast-forward the base branch to its remote") {
		t.Errorf("root help lacks sync:\n%s", root)
	}
}

func TestSyncCommandReportsMergedMilestones(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	base := e.git("rev-parse", "HEAD")
	task := e.addTask("M-1", "Route")
	e.mustRun("task", "status", task, "IN_PROGRESS")
	e.mustRun("task", "status", task, "DONE")
	e.git("switch", "--quiet", "-c", "ralph/login")
	head := e.commitLocal("route.txt")
	e.git("switch", "--quiet", "main")
	if err := e.service().RecordMilestoneGit(context.Background(), 1, domain.MilestoneGit{Branch: "ralph/login", BaseCommit: base, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}

	e.git("push", "--quiet", "origin", "ralph/login")
	clone := filepath.Join(t.TempDir(), "clone")
	gitIn(t, t.TempDir(), "clone", "-q", "--branch", "main", e.remote, clone)
	gitIn(t, clone, "config", "user.name", "Other")
	gitIn(t, clone, "config", "user.email", "other@example.com")
	gitIn(t, clone, "merge", "--quiet", "--no-ff", "-m", "merge login", "origin/ralph/login")
	gitIn(t, clone, "push", "--quiet", "origin", "main")

	out := e.mustRun("sync", "--dry-run", "--delete-branches")
	if !strings.HasSuffix(out, "\nwould be merged: M-1 (branch ralph/login, kept locally)\n  would delete branch ralph/login\n") {
		t.Errorf("dry run: %q", out)
	}
	if e.git("branch", "--list", "ralph/login") == "" {
		t.Fatal("dry run deleted the branch")
	}
	out = e.mustRun("sync", "--dry-run")
	if !strings.HasSuffix(out, "\nwould be merged: M-1 (branch ralph/login, kept locally)\n") {
		t.Errorf("dry run: %q", out)
	}
	out = e.mustRun("sync", "--delete-branches", "--json")
	if !strings.Contains(out, `"branch_deleted": true`) || strings.Contains(out, "delete_error") {
		t.Errorf("json: %s", out)
	}
	if e.git("branch", "--list", "ralph/login") != "" {
		t.Error("branch not deleted")
	}
	if out = e.mustRun("sync"); strings.Contains(out, "merged:") {
		t.Errorf("a second sync reported merges: %q", out)
	}
}

func TestSyncPrintsRecordedMerges(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git("merge", "--quiet", "--ff-only", e.branch)
	e.git("push", "--quiet", "origin", "main")

	out, err := e.run("--json", "sync", "--dry-run")
	if err != nil || !strings.Contains(out, `"recorded_merges": []`) {
		t.Fatalf("dry run: %q %v", out, err)
	}
	if out, err := e.run("sync", "--dry-run"); err != nil || strings.Contains(out, "recorded") {
		t.Fatalf("dry run text: %q %v", out, err)
	}

	out, err = e.run("sync")
	if want := "main is already up to date with origin/main\nrecorded merged: M-1\n"; err != nil || out != want {
		t.Fatalf("sync: %q %v, want %q", out, err, want)
	}
	if out, err := e.run("sync"); err != nil || out != "main is already up to date with origin/main\n" {
		t.Fatalf("second sync: %q %v", out, err)
	}

	e.advanceRemoteBy(1)
	var res struct {
		Recorded []string `json:"recorded_merges"`
	}
	e.mustJSON(&res, "sync")
	if res.Recorded == nil || len(res.Recorded) != 0 {
		t.Errorf("recorded_merges = %#v, want []", res.Recorded)
	}
}

// mergeOneOffOnRemote runs a one-off through the loop and merges its branch
// on the remote; it returns the task ID and the branch.
func (e *loopEnv) mergeOneOffOnRemote() (string, string) {
	e.t.Helper()
	id := e.oneOff("Fix login")
	if out, err := e.loop("--task", id); err != nil {
		e.t.Fatalf("loop: %v\n%s", err, out)
	}
	branch := "ralph/t-1-fix-login"
	e.git("push", "--quiet", "origin", branch)
	clone := filepath.Join(e.t.TempDir(), "clone")
	gitIn(e.t, e.t.TempDir(), "clone", "-q", "--branch", "main", e.remote, clone)
	gitIn(e.t, clone, "config", "user.name", "Other")
	gitIn(e.t, clone, "config", "user.email", "other@example.com")
	gitIn(e.t, clone, "merge", "--quiet", "--no-ff", "-m", "merge one-off", "origin/"+branch)
	gitIn(e.t, clone, "push", "--quiet", "origin", "main")
	return id, branch
}

func TestSyncReportsMergedOneOff(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	id, branch := e.mergeOneOffOnRemote()

	out := e.mustRun("sync", "--dry-run", "--delete-branches")
	if !strings.HasSuffix(out, "\nwould be merged: "+id+" (branch "+branch+", kept locally)\n  would delete branch "+branch+"\n") {
		t.Errorf("dry run: %q", out)
	}
	e.noHiddenIDs("dry run output", out)

	var res struct {
		NewlyMerged []struct {
			ID     string `json:"id"`
			OneOff bool   `json:"one_off"`
		} `json:"newly_merged"`
	}
	e.mustJSON(&res, "sync", "--dry-run")
	if len(res.NewlyMerged) != 1 || res.NewlyMerged[0].ID != id || !res.NewlyMerged[0].OneOff {
		t.Errorf("JSON = %+v", res)
	}
	e.noHiddenIDs("JSON output", e.out.String())

	out = e.mustRun("sync", "--delete-branches")
	if !strings.Contains(out, "\nmerged: "+id+" (branch "+branch+", kept locally)\n  deleted branch "+branch+"\n") {
		t.Errorf("text: %q", out)
	}
	e.noHiddenIDs("text output", out)
	e.noHiddenIDs("error stream", e.errOut.String())
	if e.git("branch", "--list", branch) != "" {
		t.Error("branch not deleted")
	}
}

func TestSyncRecordsOneOffMerge(t *testing.T) {
	t.Parallel()
	t.Run("text", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 0)
		id, _ := e.mergeOneOffOnRemote()
		out := e.mustRun("sync")
		if !strings.HasSuffix(out, "recorded merged: "+id+"\n") {
			t.Errorf("output = %q", out)
		}
		e.noHiddenIDs("text output", out)
		e.noHiddenIDs("error stream", e.errOut.String())
	})
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 0)
		id, _ := e.mergeOneOffOnRemote()
		var res struct {
			Recorded []string `json:"recorded_merges"`
		}
		e.mustJSON(&res, "sync")
		if len(res.Recorded) != 1 || res.Recorded[0] != id {
			t.Errorf("recorded_merges = %v, want [%s]", res.Recorded, id)
		}
		e.noHiddenIDs("JSON output", e.out.String())
		e.noHiddenIDs("error stream", e.errOut.String())
	})
}

func TestSyncRetiresInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	const branch = "ralph/initiative/sso"
	e.git("branch", branch, e.branch)
	g := domain.InitiativeGit{Branch: branch, BaseCommit: e.git("rev-parse", "main")}
	if err := e.service().RecordInitiativeGit(context.Background(), 1, g); err != nil {
		t.Fatal(err)
	}
	e.git("merge", "--quiet", "--ff-only", branch)
	e.git("push", "--quiet", "origin", "main")
	upToDate := "main is already up to date with origin/main\n"

	out := e.mustRun("sync", "--dry-run", "--delete-branches")
	if want := upToDate + "would retire initiative branch " + branch + " of I-1\n  would delete branch " + branch + "\n"; out != want {
		t.Errorf("dry run = %q, want %q", out, want)
	}
	out = e.mustRun("sync", "--dry-run")
	if want := upToDate + "would retire initiative branch " + branch + " of I-1\n"; out != want {
		t.Errorf("dry run = %q, want %q", out, want)
	}
	out = e.mustRun("sync", "--delete-branches")
	if want := upToDate + "recorded merged: M-1\nretired initiative branch " + branch + " of I-1\n  deleted branch " + branch + "\n"; out != want {
		t.Errorf("sync = %q, want %q", out, want)
	}

	e.git("branch", branch, "main~0")
	g.BaseCommit = e.git("rev-parse", "main~1")
	if err := e.service().RecordInitiativeGit(context.Background(), 1, g); err != nil {
		t.Fatal(err)
	}
	out = e.mustRun("sync", "--json")
	for _, want := range []string{`"initiative": "I-1"`, `"branch": "` + branch + `"`, `"deleted": false`} {
		if !strings.Contains(out, want) {
			t.Errorf("json lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, "delete_error") {
		t.Errorf("json: %s", out)
	}
}
