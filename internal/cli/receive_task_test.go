package cli

import (
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/service"
)

const receiveTaskLine = "created T-1 from owner/repo#12 (https://github.com/owner/repo/issues/12)\n"

func TestReceiveIssueTask(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateOpen)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--task", "--no-session")
	if err != nil {
		t.Fatal(err)
	}
	if want := receiveTaskLine + "next: /ralph:articulate T-1\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	noHiddenIDs(t, "receive output", out)
	shown := e.mustRun("task", "show", "T-1")
	if !strings.Contains(shown, "owner/repo#12") || !strings.Contains(shown, "PROPOSED") {
		t.Errorf("task show = %q, want the source and PROPOSED", shown)
	}
	if n := e.initiativeCount(); n != 0 {
		t.Errorf("%d initiatives, want none", n)
	}
}

func TestReceiveIssueTaskJSON(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateOpen)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--task", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var v service.TaskView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if v.ID != "T-1" || !v.OneOff || v.Source == nil || v.Source.Number != 12 {
		t.Errorf("view = %+v, want T-1 with its source", v)
	}
	noHiddenIDs(t, "receive --json output", out)
}

func TestReceiveIssueTaskTrackerErrorCreatesNothing(t *testing.T) {
	t.Parallel()
	e, b, fk := receiveEnv(t, issuetracker.StateOpen)
	fk.SetReadError(receiveRef, errors.New("tracker down"))
	if _, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--task"); err == nil {
		t.Fatal("receive succeeded, want the tracker error")
	}
	if got := e.mustRun("task", "list"); strings.Contains(got, "T-") {
		t.Errorf("task list = %q, want no tasks", got)
	}
}

func TestReceiveTaskWithoutIssueRefused(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateOpen)
	_, err := e.runWith(b, "receive", "--task")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--task needs --issue") {
		t.Fatalf("error = %v, want ErrInvalid with '--task needs --issue'", err)
	}
}

func TestReceiveIssueTaskLaunchesArticulate(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{}
	e, b := sessionEnv(t, fh, true)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--task")
	if err != nil {
		t.Fatal(err)
	}
	if len(fh.reqs) != 1 || fh.reqs[0].Prompt != "/ralph:articulate T-1" || fh.reqs[0].WorkDir != e.rt.WorkDir {
		t.Fatalf("launches = %+v, want one with prompt /ralph:articulate T-1", fh.reqs)
	}
	if strings.Contains(out, "next:") {
		t.Errorf("output = %q, want no next-step line", out)
	}

	fh = &fakeSessionHarness{code: 3}
	e, b = sessionEnv(t, fh, true)
	_, err = e.runWith(b, "receive", "--issue", "owner/repo#12", "--task")
	var exit *errs.ExitError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Fatalf("err = %v, want exit code 3", err)
	}
	if want := "harness exited with code 3; the task T-1 was created\n"; e.errOut.String() != want {
		t.Errorf("stderr = %q, want %q", e.errOut.String(), want)
	}
}

func TestReceiveIssueTaskNoSession(t *testing.T) {
	t.Parallel()
	const next = "next: /ralph:articulate T-1\n"
	cases := map[string]struct {
		fh       *fakeSessionHarness
		terminal bool
		args     []string
	}{
		"no-session flag": {&fakeSessionHarness{}, true, []string{"--no-session"}},
		"no terminal":     {&fakeSessionHarness{}, false, nil},
		"missing binary":  {&fakeSessionHarness{err: errors.Join(exec.ErrNotFound, errors.New("claude"))}, true, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, b := sessionEnv(t, c.fh, c.terminal)
			out, err := e.runWith(b, append([]string{"receive", "--issue", "owner/repo#12", "--task"}, c.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, next) {
				t.Errorf("output = %q, want the next-step line", out)
			}
			if name != "missing binary" && len(c.fh.reqs) != 0 {
				t.Errorf("launches = %d, want 0", len(c.fh.reqs))
			}
			if name == "missing binary" && !strings.Contains(e.errOut.String(), "executable file not found") {
				t.Errorf("stderr = %q, want the reason", e.errOut.String())
			}
		})
	}
}

func TestReceiveIssueTaskClosedIssue(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateClosed)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--task", "--no-session")
	if err != nil {
		t.Fatal(err)
	}
	want := "created T-1 from owner/repo#12 (https://github.com/owner/repo/issues/12, closed)\nnext: /ralph:articulate T-1\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}
