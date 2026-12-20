package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/service"
)

var receiveRef = issuetracker.Ref{Provider: "fake", Namespace: "owner", Repository: "repo", Number: 12}

func receiveIssue(state string) issuetracker.Issue {
	return issuetracker.Issue{
		Title: "Add widgets", Body: "Make them.", State: state,
		URL: "https://github.com/owner/repo/issues/12", Revision: "rev-1",
	}
}

// receiveEnv is a project whose tracker is a fake holding one issue.
func receiveEnv(t *testing.T, state string) (*planEnv, *builder, *fake.Tracker) {
	t.Helper()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	fk := fake.New()
	fk.Set(receiveRef, receiveIssue(state))
	b := newBuilder(e.rt)
	b.tracker = fk
	return e, b, fk
}

func (e *planEnv) runWith(b *builder, args ...string) (string, error) {
	e.t.Helper()
	e.out.Reset()
	e.errOut.Reset()
	err := b.execute(e.t.Context(), args)
	return e.out.String(), err
}

func (e *planEnv) initiativeCount() int {
	e.t.Helper()
	var views []service.InitiativeView
	if err := json.Unmarshal([]byte(e.mustRun("initiative", "list", "--json")), &views); err != nil {
		e.t.Fatal(err)
	}
	return len(views)
}

func TestReceiveIssueCreatesInitiative(t *testing.T) {
	t.Parallel()
	for name, ref := range map[string]string{"short form": "owner/repo#12", "prefixed form": "fake/owner/repo#12"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, b, _ := receiveEnv(t, issuetracker.StateOpen)
			out, err := e.runWith(b, "receive", "--issue", ref)
			if err != nil {
				t.Fatal(err)
			}
			want := "created I-1 from owner/repo#12 (https://github.com/owner/repo/issues/12)\nnext: /ralph:receive I-1\n"
			if out != want {
				t.Fatalf("output = %q, want %q", out, want)
			}
			show := e.mustRun("initiative", "show", "I-1", "--json")
			if !strings.Contains(show, "Make them.") {
				t.Errorf("initiative = %s, want the issue's body in the brief", show)
			}
		})
	}
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		e, b, _ := receiveEnv(t, issuetracker.StateOpen)
		out, err := e.runWith(b, "receive", "--issue", "owner/repo#12", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var got receiveResult
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v in %q", err, out)
		}
		if got.Initiative.ID != "I-1" || got.Initiative.Title != "Add widgets" {
			t.Errorf("initiative = %+v", got.Initiative)
		}
		if got.Source.Namespace != "owner" || got.Source.Repository != "repo" || got.Source.Number != 12 ||
			got.Source.URL != "https://github.com/owner/repo/issues/12" || got.Source.Drift {
			t.Errorf("source = %+v", got.Source)
		}
	})
}

func TestReceiveIssueReadFailureCreatesNothing(t *testing.T) {
	t.Parallel()
	t.Run("read error", func(t *testing.T) {
		t.Parallel()
		e, b, fk := receiveEnv(t, issuetracker.StateOpen)
		boom := errors.New("tracker unreachable")
		fk.SetReadError(receiveRef, boom)
		if _, err := e.runWith(b, "receive", "--issue", "owner/repo#12"); !errors.Is(err, boom) {
			t.Fatalf("error = %v, want the read error", err)
		}
		if n := e.initiativeCount(); n != 0 {
			t.Errorf("%d initiatives, want none", n)
		}
	})
	t.Run("unknown issue", func(t *testing.T) {
		t.Parallel()
		e, b, _ := receiveEnv(t, issuetracker.StateOpen)
		if _, err := e.runWith(b, "receive", "--issue", "owner/repo#99"); err == nil {
			t.Fatal("receive of an unknown issue succeeded")
		}
		if n := e.initiativeCount(); n != 0 {
			t.Errorf("%d initiatives, want none", n)
		}
	})
	t.Run("unset provider", func(t *testing.T) {
		t.Parallel()
		e := newProjectEnv(t, "processor:\n  auto: false\n")
		_, err := e.run("receive", "--issue", "owner/repo#12")
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "issue_tracker.provider") {
			t.Fatalf("error = %v, want ErrInvalid naming issue_tracker.provider", err)
		}
		if n := e.initiativeCount(); n != 0 {
			t.Errorf("%d initiatives, want none", n)
		}
	})
}

func TestReceiveIssueNeedsTheFlag(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateOpen)
	_, err := e.runWith(b, "receive")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--issue") {
		t.Fatalf("error = %v, want ErrInvalid naming --issue", err)
	}
	if n := e.initiativeCount(); n != 0 {
		t.Errorf("%d initiatives, want none", n)
	}
}

func TestReceiveIssueClosedIssueIsAccepted(t *testing.T) {
	t.Parallel()
	e, b, _ := receiveEnv(t, issuetracker.StateClosed)
	out, err := e.runWith(b, "receive", "--issue", "owner/repo#12")
	if err != nil {
		t.Fatal(err)
	}
	want := "created I-1 from owner/repo#12 (https://github.com/owner/repo/issues/12, closed)\nnext: /ralph:receive I-1\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}
