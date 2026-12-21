package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/service"
)

// newPRTaskEnv runs a one-off T-1 to DONE and registers the fake provider.
func newPRTaskEnv(t *testing.T) *prEnv {
	t.Helper()
	e := &prEnv{loopEnv: newLoopEnv(t, 0)}
	id := e.oneOff("Fix login")
	if out, err := e.loop("--task", id); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	e.fake = &fakePRProvider{created: pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 7, URL: "provider-url"}}
	name := strings.TrimPrefix(e.rt.Environ[0], "RALPH_PROJECT__NAME=")
	prFakes.Store(name, e.fake)
	t.Cleanup(func() { prFakes.Delete(name) })
	e.branch = "ralph/t-1-fix-login"
	return e
}

func TestPRCreateTask(t *testing.T) {
	t.Parallel()
	e := newPRTaskEnv(t)
	out, err := e.run("pr", "create", "--task", "T-1")
	if err != nil {
		t.Fatalf("pr create: %v\n%s", err, e.errOut)
	}
	if out != "opened "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
	e.noHiddenIDs("output", out)
	e.noHiddenIDs("error stream", e.errOut.String())
	if !e.remoteHas() {
		t.Error("branch not pushed")
	}

	if out, err = e.run("pr", "create", "--task", "T-1"); err != nil || out != "exists "+prURL+"\n" {
		t.Errorf("second run: %q, %v", out, err)
	}

	if _, err = e.run("pr", "unlink", "--task", "T-1"); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Outcome     string                  `json:"outcome"`
		Pushed      bool                    `json:"pushed"`
		PullRequest service.PullRequestView `json:"pull_request"`
	}
	e.mustJSON(&got, "pr", "create", "--task", "T-1")
	if got.Outcome != "opened" || got.PullRequest.Number != 7 {
		t.Errorf("JSON = %+v", got)
	}
	e.noHiddenIDs("JSON output", e.out.String())
	e.noHiddenIDs("error stream", e.errOut.String())
}

func TestPRCreateTaskDryRun(t *testing.T) {
	t.Parallel()
	e := newPRTaskEnv(t)
	out, err := e.run("pr", "create", "--task", "T-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "title:    T-1: Fix login\n", "branches: "+e.branch+" → main\n", "Task T-1 (Fix login).\n", "- [x] T-1 Fix login (DONE)")
	e.noHiddenIDs("dry run", out)
	e.noHiddenIDs("error stream", e.errOut.String())
	if e.remoteHas() {
		t.Error("branch pushed in a dry run")
	}
	if got := e.fake.apiCalls(); len(got) != 0 {
		t.Errorf("API calls = %q", got)
	}

	out, err = e.run("pr", "create", "--task", "T-1", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	e.noHiddenIDs("JSON dry run", out)
	mustContain(t, out, `"milestone": "T-1"`, `"one_off": true`)
}

func TestPRUnlinkTask(t *testing.T) {
	t.Parallel()
	e := newPRTaskEnv(t)
	if _, err := e.run("pr", "create", "--task", "T-1"); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Milestone string                   `json:"milestone"`
		Unlinked  *service.PullRequestView `json:"unlinked"`
	}
	e.mustJSON(&got, "pr", "unlink", "--task", "T-1")
	if got.Milestone != "T-1" || got.Unlinked == nil || got.Unlinked.URL != prURL {
		t.Errorf("JSON = %+v", got)
	}
	if out := e.mustRun("pr", "unlink", "--task", "T-1"); out != "nothing to unlink\n" {
		t.Errorf("second output = %q", out)
	}
	e.noHiddenIDs("error stream", e.errOut.String())
}

func TestPRCreateTaskOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	for _, sub := range []string{"create", "unlink"} {
		_, err := e.run("pr", sub, "--task", "T-1")
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "M-1") {
			t.Errorf("pr %s: err = %v, want ErrInvalid naming M-1", sub, err)
		}
	}
	e.wantNoProviderCalls()
}

func TestPRCreateTaskExclusiveWithMilestone(t *testing.T) {
	t.Parallel()
	e := newPRTaskEnv(t)
	for _, sub := range []string{"create", "unlink"} {
		if _, err := e.run("pr", sub, "--task", "T-1", "--milestone", "M-1"); err == nil || !strings.Contains(err.Error(), "milestone") || !strings.Contains(err.Error(), "task") {
			t.Errorf("pr %s: err = %v, want an exclusive-flags error", sub, err)
		}
		if _, err := e.run("pr", sub); err == nil || !strings.Contains(err.Error(), "task") {
			t.Errorf("pr %s without a flag: err = %v", sub, err)
		}
	}
	e.wantNoProviderCalls()
}
