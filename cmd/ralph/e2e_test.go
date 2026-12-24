package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/testexec"
)

// fakeClaude is a POSIX stand-in for the claude CLI: it reads the prompt,
// reports the ralph MCP server as connected, appends to a file and finishes
// the task through the real binary. While the hold file exists it stalls.
const fakeClaude = `#!/bin/sh
prompt=$(cat)
task=$(printf '%%s\n' "$prompt" | sed -n 's/.*Your task: \(T-[0-9][0-9]*\).*/\1/p' | head -1)
printf '{"type":"system","subtype":"init","session_id":"fake","mcp_servers":[{"name":"%[1]s","status":"connected"}]}\n'
if [ -e %[3]q ]; then
	: > %[4]q
	exec sleep 60
fi
printf '%%s\n' "$task" >> work.txt
%[2]q task status "$task" DONE >&2 || exit 1
printf '{"type":"result","subtype":"success","is_error":false,"result":"done","total_cost_usd":0.01,"num_turns":1,"duration_ms":5}\n'
`

var (
	buildOnce  sync.Once
	buildCount atomic.Int32
	buildDir   string
	buildPath  string
	buildErr   error
)

// sharedBinary builds the binary once per test process. TestMain removes the
// directory it lives in.
func sharedBinary() (string, error) {
	buildOnce.Do(func() {
		buildCount.Add(1)
		dir, err := os.MkdirTemp("", "ralph-e2e-bin-")
		if err != nil {
			buildErr = err
			return
		}
		buildDir = dir
		path := filepath.Join(dir, names.Binary)
		if out, err := exec.CommandContext(context.Background(), "go", "build", "-o", path, ".").CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build: %w\n%s", err, out)
			return
		}
		buildPath = path
	})
	return buildPath, buildErr
}

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

type e2eProject struct {
	t      *testing.T
	bin    string
	dir    string
	hold   string
	marker string
	env    []string
}

type e2eResult struct {
	out, errOut string
	code        int
}

func newE2EProject(t *testing.T) *e2eProject {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a POSIX shell script")
	}
	for _, tool := range []string{"git", "sh", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	root := t.TempDir()
	bin, err := sharedBinary()
	if err != nil {
		t.Fatal(err)
	}

	p := &e2eProject{
		t:      t,
		bin:    bin,
		dir:    filepath.Join(root, "project"),
		hold:   filepath.Join(root, "hold"),
		marker: filepath.Join(root, "started"),
	}
	claude := filepath.Join(root, "claude")
	script := fmt.Sprintf(fakeClaude, names.MCPServerName, bin, p.hold, p.marker)
	if err := testexec.WriteFile(claude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Join(root, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		config.EnvVar("embeddings.provider") + "=none",
		"RALPH_HARNESS__CLAUDE_CODE__BINARY=" + claude,
	}

	remote := filepath.Join(root, "remote.git")
	p.git(root, "init", "-q", "--bare", "-b", "main", remote)
	p.git(p.dir, "init", "-q", "-b", "main")
	p.git(p.dir, "config", "user.name", "Test")
	p.git(p.dir, "config", "user.email", "test@example.com")
	p.git(p.dir, "commit", "-q", "--allow-empty", "-m", "base")
	p.ralph(0, "init")
	p.git(p.dir, "add", "-A", "--", ".", ":(exclude)"+names.ProjectDir)
	p.git(p.dir, "commit", "-q", "-m", "project files")
	p.git(p.dir, "remote", "add", "origin", remote)
	p.git(p.dir, "push", "-q", "origin", "main")
	return p
}

func (p *e2eProject) git(dir string, args ...string) string {
	p.t.Helper()
	cmd := exec.CommandContext(p.t.Context(), "git", append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *e2eProject) start(ctx context.Context, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, p.bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = p.dir, p.env, &out, &errOut
	return cmd, &out, &errOut
}

func exitCodeOf(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}

// run executes the binary and returns its exit code with its output.
func (p *e2eProject) run(args ...string) e2eResult {
	p.t.Helper()
	cmd, out, errOut := p.start(p.t.Context(), args...)
	code, err := exitCodeOf(cmd.Run())
	if err != nil {
		p.t.Fatalf("%v: %v", args, err)
	}
	return e2eResult{out.String(), errOut.String(), code}
}

// ralph runs the binary, requires the exit code and returns stdout.
func (p *e2eProject) ralph(want int, args ...string) string {
	p.t.Helper()
	r := p.run(args...)
	if r.code != want {
		p.t.Fatalf("%v: exit code %d, want %d\nstdout: %s\nstderr: %s", args, r.code, want, r.out, r.errOut)
	}
	return r.out
}

func (p *e2eProject) addTask(milestone, title string) {
	p.t.Helper()
	p.ralph(0, "task", "create", milestone, title, "--description", "do it", "--criteria", "it is done")
}

func (p *e2eProject) merge(milestone string) {
	p.t.Helper()
	var m struct {
		Branch string `json:"branch"`
	}
	if err := json.Unmarshal([]byte(p.ralph(0, "milestone", "show", milestone, "--json")), &m); err != nil || m.Branch == "" {
		p.t.Fatalf("milestone %s branch %q: %v", milestone, m.Branch, err)
	}
	p.git(p.dir, "merge", "-q", "--no-ff", "-m", "merge "+milestone, m.Branch)
}

func (p *e2eProject) taskStatus(id string) string {
	p.t.Helper()
	var tasks []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(p.ralph(0, "task", "list", "--json")), &tasks); err != nil {
		p.t.Fatal(err)
	}
	for _, task := range tasks {
		if task.ID == id {
			return task.Status
		}
	}
	p.t.Fatalf("task %s not found", id)
	return ""
}

func TestLoopInitiativeEndToEnd(t *testing.T) {
	t.Parallel()
	p := newE2EProject(t)
	p.ralph(0, "initiative", "create", "Plan")
	p.ralph(0, "milestone", "create", "I-1", "One")
	p.ralph(0, "milestone", "create", "I-1", "Two", "--depends-on", "M-1")
	p.ralph(0, "milestone", "create", "I-1", "Three")
	p.addTask("M-1", "first")
	p.addTask("M-2", "second")
	p.addTask("M-3", "third")
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		p.ralph(0, "task", "status", id, "TODO")
	}

	dry := p.ralph(0, "loop", "--initiative", "I-1", "--dry-run")
	if !strings.Contains(dry, "next: run M-1\n") {
		t.Fatalf("dry run:\n%s", dry)
	}

	first := p.ralph(0, "loop", "--initiative", "I-1")
	review := "M-1 is DONE; review it, then merge it and run " + names.Binary + " loop --initiative I-1 again for the next one"
	if !strings.Contains(first, review) {
		t.Fatalf("first run:\n%s", first)
	}
	r := p.run("loop", "--initiative", "I-1")
	if r.code != 3 || !strings.Contains(r.out, "stopped at M-1: needs a merge") {
		t.Fatalf("second run: code %d\n%s\n%s", r.code, r.out, r.errOut)
	}
	p.merge("M-1")

	third := p.ralph(0, "loop", "--initiative", "I-1")
	if !strings.Contains(third, "M-2 is DONE; review it") {
		t.Fatalf("third run:\n%s", third)
	}
	r = p.run("loop", "--initiative", "I-1")
	if r.code != 3 || !strings.Contains(r.out, "stopped at M-2: needs a merge") {
		t.Fatalf("fourth run: code %d\n%s\n%s", r.code, r.out, r.errOut)
	}
	p.merge("M-2")

	// M-3 has no dependency, so the chain reaches it only once M-1 and M-2 are merged.
	fifth := p.ralph(0, "loop", "--initiative", "I-1")
	if !strings.Contains(fifth, "M-3 is DONE; review it") {
		t.Fatalf("fifth run:\n%s", fifth)
	}
	p.merge("M-3")
	done := p.ralph(0, "loop", "--initiative", "I-1")
	if done != "initiative I-1 is complete: every milestone is merged or cancelled\n" {
		t.Fatalf("final run:\n%s", done)
	}

	for i, milestone := range []string{"M-1", "M-2", "M-3"} {
		task := fmt.Sprintf("T-%d", i+1)
		if got := p.taskStatus(task); got != "DONE" {
			t.Errorf("%s = %s, want DONE", task, got)
		}
		if body := p.git(p.dir, "log", "--format=%B", "--grep=^Ralph-Task: "+task+"$", "main"); !strings.Contains(body, "Ralph-Task: "+task) {
			t.Errorf("no commit carries the trailer of %s", task)
		}
		entries, err := os.ReadDir(filepath.Join(p.dir, names.ProjectDir, "runs", milestone))
		if err != nil {
			t.Fatal(err)
		}
		var prompts, transcripts int
		for _, en := range entries {
			switch {
			case strings.HasSuffix(en.Name(), ".prompt.md"):
				prompts++
			case strings.HasSuffix(en.Name(), ".jsonl"):
				transcripts++
			}
		}
		if prompts != 1 || transcripts != 1 {
			t.Errorf("runs/%s holds %d prompts and %d transcripts, want one each", milestone, prompts, transcripts)
		}
	}
	work, err := os.ReadFile(filepath.Join(p.dir, "work.txt"))
	if err != nil || string(work) != "T-1\nT-2\nT-3\n" {
		t.Errorf("work.txt = %q, %v", work, err)
	}
}

func TestLoopInitiativeMergeEndToEnd(t *testing.T) {
	t.Parallel()
	p := newE2EProject(t)
	p.ralph(0, "initiative", "create", "Plan")
	p.ralph(0, "milestone", "create", "I-1", "One")
	p.ralph(0, "milestone", "create", "I-1", "Two", "--depends-on", "M-1")
	p.addTask("M-1", "first")
	p.addTask("M-2", "second")
	for _, id := range []string{"T-1", "T-2"} {
		p.ralph(0, "task", "status", id, "TODO")
	}
	main := p.git(p.dir, "rev-parse", "main")
	const branch = "ralph/initiative/plan"

	dry := p.ralph(0, "loop", "--initiative", "I-1", "--merge", "--dry-run")
	if !strings.Contains(dry, "next: run M-1\n") || p.git(p.dir, "branch", "--list", branch) != "" {
		t.Fatalf("dry run:\n%s", dry)
	}

	var doc struct {
		InitiativeBranch string `json:"initiative_branch"`
		Result           string `json:"result"`
		Steps            []struct {
			Action    string `json:"action"`
			Milestone string `json:"milestone"`
		} `json:"steps"`
	}
	out := p.ralph(0, "loop", "--initiative", "I-1", "--merge", "--json")
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("JSON %q: %v", out, err)
	}
	if doc.Result != "complete" || doc.InitiativeBranch != branch || len(doc.Steps) != 4 {
		t.Errorf("document = %+v", doc)
	}
	done := p.ralph(0, "loop", "--initiative", "I-1", "--merge")
	want := "initiative I-1 is complete: every milestone is merged or cancelled; the work is on branch " + branch + "; next: ralph pr create --initiative I-1\n"
	if done != want {
		t.Errorf("rerun = %q, want %q", done, want)
	}

	if got := p.git(p.dir, "show", branch+":work.txt"); got != "T-1\nT-2" {
		t.Errorf("work.txt on %s = %q", branch, got)
	}
	if p.git(p.dir, "rev-parse", "main") != main || p.git(p.dir, "branch", "--show-current") != "main" {
		t.Error("main moved or was left")
	}
	if got := p.git(p.dir, "ls-remote", "--heads", "origin"); got != main+"\trefs/heads/main" {
		t.Errorf("remote heads = %q", got)
	}
}

func TestOneOffEndToEnd(t *testing.T) {
	t.Parallel()
	p := newE2EProject(t)
	hidden := regexp.MustCompile(`\b[MI]-[0-9]+\b`)
	step := func(want int, args ...string) string {
		t.Helper()
		r := p.run(args...)
		if r.code != want {
			t.Fatalf("%v: exit code %d, want %d\nstdout: %s\nstderr: %s", args, r.code, want, r.out, r.errOut)
		}
		for name, text := range map[string]string{"stdout": r.out, "stderr": r.errOut} {
			if id := hidden.FindString(text); id != "" {
				t.Errorf("%v: %s shows hidden ID %s:\n%s", args, name, id, text)
			}
		}
		return r.out
	}

	step(0, "task", "quick", "Fix login bug", "--description", "do it", "--criteria", "it is done")
	if got := p.taskStatus("T-1"); got != "TODO" {
		t.Fatalf("T-1 = %s, want TODO", got)
	}

	if out := step(0, "loop", "--task", "T-1"); !strings.Contains(out, "T-1") {
		t.Errorf("loop output does not name T-1:\n%s", out)
	}
	if got := p.taskStatus("T-1"); got != "DONE" {
		t.Fatalf("T-1 = %s, want DONE", got)
	}

	status := step(0, "status")
	if !strings.Contains(status, "T-1") {
		t.Errorf("status does not show T-1:\n%s", status)
	}
	step(0, "status", "--json")
	list := step(0, "task", "list")
	if !strings.Contains(list, "T-1") || !strings.Contains(list, "Fix login bug") {
		t.Errorf("task list does not show the one-off:\n%s", list)
	}

	step(0, "milestone", "reconcile", "T-1")
	step(0, "milestone", "reconcile", "T-1", "--json")
	step(0, "milestone", "merge", "T-1")

	body := p.git(p.dir, "log", "--format=%B", "--grep=^Ralph-Task: T-1$", "main")
	if !strings.Contains(body, "Ralph-Task: T-1") {
		t.Errorf("no commit on main carries the trailer of T-1:\n%s", body)
	}
	if hidden.MatchString(body) {
		t.Errorf("commit message shows a hidden ID:\n%s", body)
	}
	branches := p.git(p.dir, "branch", "--list", "ralph/t-1-*")
	if !strings.Contains(branches, "ralph/t-1-fix-login-bug") {
		t.Errorf("branch not named from the task:\n%s", branches)
	}

	step(0, "sync")
	step(0, "sync", "--json")
}

func TestLoopInterruptedEndToEnd(t *testing.T) {
	t.Parallel()
	p := newE2EProject(t)
	p.ralph(0, "initiative", "create", "Plan")
	p.ralph(0, "milestone", "create", "I-1", "One")
	p.addTask("M-1", "first")
	p.ralph(0, "task", "status", "T-1", "TODO")
	if err := os.WriteFile(p.hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd, out, errOut := p.start(t.Context(), "loop", "--milestone", "M-1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for {
		if _, err := os.Stat(p.marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("the fake session never started\nstdout: %s\nstderr: %s", out, errOut)
		}
		time.Sleep(10 * time.Millisecond) // allow-sleep: waiting for another process to reach a state
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	code, err := exitCodeOf(cmd.Wait())
	if err != nil {
		t.Fatal(err)
	}
	if code != 130 {
		t.Fatalf("exit code %d, want 130\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if got := p.taskStatus("T-1"); got != "IN_PROGRESS" {
		t.Errorf("T-1 = %s, want IN_PROGRESS", got)
	}

	if err := os.Remove(p.hold); err != nil {
		t.Fatal(err)
	}
	if got := p.ralph(0, "loop", "--milestone", "M-1"); !strings.Contains(got, "M-1: completed") {
		t.Errorf("rerun after the interrupt (the lock must be released):\n%s", got)
	}
	if got := p.taskStatus("T-1"); got != "DONE" {
		t.Errorf("T-1 = %s, want DONE", got)
	}
}

func TestE2EBinaryBuiltOnce(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	const callers = 8
	paths := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			paths[i], errs[i] = sharedBinary()
		}()
	}
	wg.Wait()
	for i := range callers {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if paths[i] != paths[0] {
			t.Errorf("caller %d got %q, want %q", i, paths[i], paths[0])
		}
	}
	if got := buildCount.Load(); got != 1 {
		t.Errorf("build ran %d times, want 1", got)
	}
}
