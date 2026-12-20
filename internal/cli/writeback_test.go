package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
)

func TestWireAppRegistersIssuesNotifier(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, "processor:\n  auto: false\nissue_tracker:\n  provider: github\n")
	fk := fake.New()
	fk.Set(receiveRef, receiveIssue(issuetracker.StateOpen))
	b := newBuilder(e.rt)
	b.tracker = fk
	b.writeBackTracker = func() (issuetracker.Tracker, error) { return fk, nil }
	run := func(args ...string) {
		t.Helper()
		if _, err := e.runWith(b, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	run("process", "--once")
	run("receive", "--issue", "owner/repo#12")
	run("milestone", "create", "I-1", "First")
	run("task", "create", "M-1", "Work", "--description", "d", "--criteria", "c")
	run("process", "--once")
	run("task", "status", "T-1", "TODO")
	run("process", "--once")

	body, ok := fk.Comment(receiveRef, "I-1")
	if !ok || !strings.Contains(body, "M-1: First") || !strings.Contains(body, "0 of 1 tasks done") {
		t.Fatalf("comment = %q, %t; want the milestone with one task", body, ok)
	}
}

func TestWireAppSkipsIssuesNotifierWhenOff(t *testing.T) {
	t.Parallel()
	for name, yaml := range map[string]string{
		"write_back false":  "processor:\n  auto: false\nissue_tracker:\n  provider: github\n  write_back: false\n",
		"provider none":     "processor:\n  auto: false\n",
		"none and write on": "processor:\n  auto: false\nissue_tracker:\n  write_back: true\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newProjectEnv(t, yaml)
			b := newBuilder(e.rt)
			b.writeBackTracker = func() (issuetracker.Tracker, error) {
				t.Error("the issue tracker was built with write-back off")
				return nil, errors.New("unexpected")
			}
			a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt), withWriteBackTracker(b.writeBackTracker))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			list, err := a.notifierList()
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range list {
				if n.Name() == "issues" {
					t.Error("the issues notifier is registered")
				}
			}
		})
	}
}
