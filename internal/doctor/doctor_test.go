package doctor

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

func found(f Finding) func(context.Context) Finding {
	return func(context.Context) Finding { return f }
}

func TestDoctorRunOrdersByGroupAndCounts(t *testing.T) {
	t.Parallel()
	got, err := Run(t.Context(), []Spec{
		{ID: "git.first", Run: found(ok("a"))},
		{ID: "database.first", Run: found(warning("b", "fix b"))},
		{ID: "git.second", Needs: []string{"database.first"}, Run: found(failure("c", "fix c"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Report{
		Checks: []Check{
			{ID: "git.first", Group: "git", Status: OK, Message: "a"},
			{ID: "git.second", Group: "git", Status: Failure, Message: "c", Fix: "fix c"},
			{ID: "database.first", Group: "database", Status: Warning, Message: "b", Fix: "fix b"},
		},
		Failures: 1, Warnings: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("report = %+v, want %+v", got, want)
	}
}

func TestDoctorRunSkipsDependents(t *testing.T) {
	t.Parallel()
	mustNotRun := func(context.Context) Finding {
		t.Error("a check with a failed prerequisite ran")
		return ok("")
	}
	got, err := Run(t.Context(), []Spec{
		{ID: "a.failed", Run: found(failure("broken", "fix"))},
		{ID: "a.fine", Run: found(ok("fine"))},
		{ID: "a.direct", Needs: []string{"a.fine", "a.failed"}, Run: mustNotRun},
		{ID: "a.indirect", Needs: []string{"a.direct"}, Run: mustNotRun},
		{ID: "a.unlisted", Needs: []string{"a.absent"}, Run: mustNotRun},
		{ID: "b.database", Project: "one", Run: found(failure("broken", "fix"))},
		{ID: "b.database", Project: "two", Run: found(ok("fine"))},
		{ID: "b.queue", Project: "one", Needs: []string{"b.database"}, Run: mustNotRun},
		{ID: "b.queue", Project: "two", Needs: []string{"b.database", "a.fine"}, Run: found(ok("empty"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range got.Checks {
		lines = append(lines, strings.TrimSpace(c.ID+" "+c.Project)+": "+string(c.Status)+" "+c.Message)
		if c.Status == Skipped && c.Fix != "" {
			t.Errorf("%s: skipped with the fix %q", c.ID, c.Fix)
		}
	}
	want := []string{
		"a.failed: failure broken",
		"a.fine: ok fine",
		"a.direct: skipped needs a.failed",
		"a.indirect: skipped needs a.direct",
		"a.unlisted: skipped needs a.absent",
		"b.database one: failure broken",
		"b.database two: ok fine",
		"b.queue one: skipped needs b.database",
		"b.queue two: ok empty",
	}
	if !reflect.DeepEqual(lines, want) || got.Failures != 2 || got.Warnings != 0 {
		t.Errorf("checks = %q (%d, %d), want %q", lines, got.Failures, got.Warnings, want)
	}
}

func TestDoctorRunStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Run(ctx, []Spec{
		{ID: "a.cancels", Run: func(context.Context) Finding {
			cancel()
			return failure("cut short", "")
		}},
		{ID: "a.after", Run: func(context.Context) Finding {
			t.Error("a check ran after the cancellation")
			return ok("")
		}},
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestDoctorGitVersion(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]Status{
		"git version 2.32.0\n":                 OK,
		"git version 2.34.1":                   OK,
		"git version 3.0":                      OK,
		"git version 2.39.3 (Apple Git-145)":   OK,
		"git version 2.42.0.windows.1":         OK,
		"git version 2.32.0-rc1":               OK,
		"git version 2.31.9":                   Failure,
		"git version 1.99.0":                   Failure,
		"git version next":                     Warning,
		"hg 6.0":                               Warning,
		"":                                     Warning,
		"git version 99999999999999999999.1.0": Warning,
	} {
		got := gitVersion(out)
		if got.Status != want || (got.Fix == "") != (want == OK) {
			t.Errorf("gitVersion(%q) = %+v, want %s", out, got, want)
		}
	}
}

func TestDoctorGitThatDoesNotRun(t *testing.T) {
	t.Parallel()
	report, err := Run(t.Context(), Checkout{
		ProjectDir: func() (string, error) { return t.TempDir(), nil },
		LoadConfig: func(string) error { return nil },
		Git: func(context.Context, string, ...string) (string, error) {
			return "", errors.New("executable file not found")
		},
	}.Specs())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Status{
		checkProjectDirectory: OK, checkProjectConfig: OK,
		checkGitVersion: Failure, checkGitRepository: Skipped, checkGitIdentity: Skipped,
	}
	got := map[string]Status{}
	for _, c := range report.Checks {
		got[c.ID] = c.Status
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("statuses = %v, want %v", got, want)
	}
}

func TestDoctorConfigSkippedWithoutProject(t *testing.T) {
	t.Parallel()
	report, err := Run(t.Context(), Checkout{
		ProjectDir: func() (string, error) { return "", store.ErrNotFound },
		LoadConfig: func(string) error {
			t.Error("the configuration was loaded without a project")
			return nil
		},
		Git: func(context.Context, string, ...string) (string, error) { return "git version 2.40.0", nil },
	}.Specs())
	if err != nil {
		t.Fatal(err)
	}
	if report.Failures != 1 {
		t.Errorf("report = %+v, want only the project directory to fail", report)
	}
}
