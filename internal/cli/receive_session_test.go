package cli

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
)

type fakeSessionHarness struct {
	code int
	err  error
	reqs []harness.LaunchRequest
}

func (*fakeSessionHarness) Name() string                                 { return "fake" }
func (*fakeSessionHarness) Command(harness.Request) []string             { return nil }
func (*fakeSessionHarness) LaunchCommand(harness.LaunchRequest) []string { return nil }
func (*fakeSessionHarness) Run(context.Context, harness.Request) (harness.Result, error) {
	return harness.Result{}, nil
}

func (f *fakeSessionHarness) Launch(_ context.Context, req harness.LaunchRequest) (int, error) {
	f.reqs = append(f.reqs, req)
	return f.code, f.err
}

type plainHarness struct{}

func (plainHarness) Name() string                     { return "plain" }
func (plainHarness) Command(harness.Request) []string { return nil }
func (plainHarness) Run(context.Context, harness.Request) (harness.Result, error) {
	return harness.Result{}, nil
}

func sessionEnv(t *testing.T, h harness.Harness, terminal bool) (*planEnv, *builder) {
	t.Helper()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	fk := fake.New()
	fk.Set(receiveRef, receiveIssue(issuetracker.StateOpen))
	e.rt.In = strings.NewReader("")
	e.rt.IsTerminal = func(io.Reader) bool { return terminal }
	e.rt.OutIsTerminal = terminal
	b := newBuilder(e.rt)
	b.tracker = fk
	b.lookupHarness = func(cfg *config.Config, step config.Step) (harness.Harness, config.StepResolution, error) {
		return h, config.StepResolution{}, nil
	}
	return e, b
}

func TestReceiveIssueLaunchesSession(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{}
	e, b := sessionEnv(t, fh, true)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	if err != nil {
		t.Fatal(err)
	}
	if len(fh.reqs) != 1 {
		t.Fatalf("launches = %d, want 1", len(fh.reqs))
	}
	if got := fh.reqs[0]; got.Prompt != "/ralph:receive I-1" || got.WorkDir != e.rt.WorkDir {
		t.Errorf("request = %+v, want prompt /ralph:receive I-1 in %s", got, e.rt.WorkDir)
	}
	if strings.Contains(out, "next:") {
		t.Errorf("output = %q, want no next-step line", out)
	}

	fh = &fakeSessionHarness{code: 7}
	e, b = sessionEnv(t, fh, true)
	_, err = e.runWith(b, "receive", "--issue", "owner/repo#12")
	var exit *errs.ExitError
	if !errors.As(err, &exit) || exit.Code != 7 {
		t.Fatalf("err = %v, want exit code 7", err)
	}
}

func assertNextStep(t *testing.T, e *planEnv, out string, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "next: /ralph:receive I-1\n") {
		t.Errorf("output = %q, want the next-step line", out)
	}
	if e.initiativeCount() != 1 {
		t.Errorf("initiatives = %d, want 1", e.initiativeCount())
	}
}

func TestReceiveIssueNoSessionPrintsNextStep(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{}
	e, b := sessionEnv(t, fh, true)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--no-session")
	assertNextStep(t, e, out, err)
	if len(fh.reqs) != 0 {
		t.Errorf("launches = %d, want 0", len(fh.reqs))
	}
}

func TestReceiveIssueWithoutTerminalPrintsNextStep(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{}
	e, b := sessionEnv(t, fh, false)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	assertNextStep(t, e, out, err)
	if len(fh.reqs) != 0 {
		t.Errorf("launches = %d, want 0", len(fh.reqs))
	}
}

func TestReceiveIssueMissingBinaryPrintsNextStep(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{err: errors.Join(exec.ErrNotFound, errors.New("claude"))}
	e, b := sessionEnv(t, fh, true)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	stderr := e.errOut.String()
	assertNextStep(t, e, out, err)
	if !strings.Contains(stderr, "executable file not found") {
		t.Errorf("stderr = %q, want the reason", stderr)
	}
}

func TestReceiveIssueNonZeroSessionExitIsReported(t *testing.T) {
	t.Parallel()
	fh := &fakeSessionHarness{code: 3}
	e, b := sessionEnv(t, fh, true)
	_, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	var exit *errs.ExitError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Fatalf("err = %v, want exit code 3", err)
	}
	if want := "harness exited with code 3; the initiative I-1 was created\n"; e.errOut.String() != want {
		t.Errorf("stderr = %q, want %q", e.errOut.String(), want)
	}
}

func TestReceiveIssueHarnessWithoutInteractiveSupportPrintsNextStep(t *testing.T) {
	t.Parallel()
	e, b := sessionEnv(t, plainHarness{}, true)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	assertNextStep(t, e, out, err)
}
