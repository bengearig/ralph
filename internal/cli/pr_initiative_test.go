package cli

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
)

func createInitiativePR(e *mergeEnv, args ...string) (string, error) {
	e.t.Helper()
	return e.run(append([]string{"pr", "create", "--initiative", "I-1"}, args...)...)
}

func TestPRInitiativeFlagsAreExclusive(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	for _, verb := range []string{"create", "unlink"} {
		for _, other := range [][]string{{"--milestone", "M-1"}, {"--task", "T-1"}} {
			_, err := e.run(append([]string{"pr", verb, "--initiative", "I-1"}, other...)...)
			if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
				t.Errorf("pr %s --initiative with %s: err = %v", verb, other[0], err)
			}
		}
		_, err := e.run("pr", verb, "--initiative", "M-1")
		if err == nil || !strings.Contains(err.Error(), "--initiative") {
			t.Errorf("pr %s --initiative M-1: err = %v", verb, err)
		}
	}
}

func TestPRCreateInitiative(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	fake := e.fakeProvider()

	out, err := createInitiativePR(e, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "title:        I-1: Plan", "branches:     "+dropBranch+" → main", "milestones:   M-1",
		"not included: none", "## M-1: Work")
	if len(fake.apiCalls()) != 0 || e.milestone("M-1").PullRequest != nil {
		t.Errorf("dry run: calls %q, milestone %+v", fake.apiCalls(), e.milestone("M-1").PullRequest)
	}

	out, err = createInitiativePR(e)
	if err != nil {
		t.Fatalf("create: %v\n%s", err, e.errOut)
	}
	if out != "opened "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
	if got, want := fake.apiCalls(), []string{"FindOpen " + dropBranch + " main", "Create"}; !slices.Equal(got, want) {
		t.Errorf("API calls = %q, want %q", got, want)
	}
	if p := e.milestone("M-1").PullRequest; p == nil || p.Number != 7 {
		t.Errorf("milestone pull request = %+v", p)
	}

	var res struct {
		Outcome    string   `json:"outcome"`
		Milestones []string `json:"milestones"`
	}
	e.mustJSON(&res, "pr", "create", "--initiative", "I-1")
	if res.Outcome != "exists" || !slices.Equal(res.Milestones, []string{"M-1"}) {
		t.Errorf("JSON = %+v", res)
	}
}

func TestPRCreateInitiativeRefusalNeedsHuman(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.fakeProvider()
	_, err := createInitiativePR(e)
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "no initiative branch")
}

func TestPRUnlinkInitiative(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	e.fakeProvider()
	if out := e.mustRun("pr", "unlink", "--initiative", "I-1"); out != "nothing to unlink\n" {
		t.Errorf("output = %q", out)
	}
	if _, err := createInitiativePR(e); err != nil {
		t.Fatalf("create: %v\n%s", err, e.errOut)
	}
	if out := e.mustRun("pr", "unlink", "--initiative", "I-1"); out != "unlinked "+prURL+" from M-1\n" {
		t.Errorf("output = %q", out)
	}
	if p := e.milestone("M-1").PullRequest; p != nil {
		t.Errorf("still recorded: %+v", p)
	}
	out := e.mustRun("pr", "unlink", "--initiative", "I-1", "--json")
	var res struct {
		Initiative string `json:"initiative"`
		Unlinked   []any  `json:"unlinked"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Initiative != "I-1" || res.Unlinked == nil || len(res.Unlinked) != 0 {
		t.Errorf("JSON = %s (%v)", out, err)
	}
}

func TestInitiativeDropBranchRefusesRecordedPullRequest(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	e.fakeProvider()
	if _, err := createInitiativePR(e); err != nil {
		t.Fatalf("create: %v\n%s", err, e.errOut)
	}
	_, err := e.run("initiative", "drop-branch", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "M-1", "pr unlink --initiative I-1", "--force")
	e.assertDropped(false)

	e.mustRun("pr", "unlink", "--initiative", "I-1")
	_, err = e.run("initiative", "drop-branch", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) || strings.Contains(err.Error(), "pr unlink") {
		t.Errorf("after unlink: %v", err)
	}
}

func TestInitiativeDropBranchForceWithRecordedPullRequest(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	e.fakeProvider()
	if _, err := createInitiativePR(e); err != nil {
		t.Fatalf("create: %v\n%s", err, e.errOut)
	}
	e.mustRun("initiative", "drop-branch", "I-1", "--force")
	e.assertDropped(true)
}
