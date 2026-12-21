package service

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

const oneOffFooter = "Written by ralph from its plan. Edits to this comment are overwritten."

func oneOffComment(task, title, status, pr string) string {
	return strings.Join([]string{
		"**ralph progress for " + task + ": " + title + "**",
		"",
		"| Task | Status | Pull request |",
		"|---|---|---|",
		"| " + task + ": " + title + " | " + status + " | " + pr + " |",
		"",
		oneOffFooter,
	}, "\n")
}

func TestStatusCommentOneOff(t *testing.T) {
	t.Parallel()
	e := newOneOffEventEnv(t)
	ctx := t.Context()
	task := domain.FormatID(domain.KindTask, e.taskID)
	hidden := domain.FormatID(domain.KindInitiative, e.hidden)

	check := func(name, title, status, pr string) {
		t.Helper()
		c := renderComment(t, e.svc, e.hidden)
		if want := oneOffComment(task, title, status, pr); c.Body != want {
			t.Errorf("%s: body =\n%s\nwant\n%s", name, c.Body, want)
		}
		if c.Marker != hidden {
			t.Errorf("%s: marker = %q, want %q", name, c.Marker, hidden)
		}
		for _, id := range []string{"M-", "I-"} {
			if strings.Contains(c.Body, id) {
				t.Errorf("%s: body contains %q:\n%s", name, id, c.Body)
			}
		}
	}

	check("todo", "Fix it", "TODO", "-")
	e.setStatus(t, domain.StatusInProgress)
	check("in progress", "Fix it", "IN_PROGRESS", "-")
	e.setStatus(t, domain.StatusDone)
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, domain.PullRequestRecord{Provider: "forge", Namespace: "org", Repository: "repo", Number: 7}); err != nil {
		t.Fatal(err)
	}
	check("done", "Fix it", "DONE", "forge org/repo#7")
	e.merge(t)
	check("merged", "Fix it", "MERGED", "forge org/repo#7")

	tk, err := e.env.st.GetTask(ctx, e.taskID)
	if err != nil {
		t.Fatal(err)
	}
	tk.Title = "A | B\r\nC"
	if err := e.env.st.UpdateTask(ctx, &tk); err != nil {
		t.Fatal(err)
	}
	check("unsafe title", `A \| B C`, "MERGED", "forge org/repo#7")
}

func (e oneOffEventEnv) setStatus(t *testing.T, to domain.Status) {
	t.Helper()
	if _, err := e.svc.SetTaskStatus(t.Context(), e.taskID, to, ""); err != nil {
		t.Fatal(err)
	}
}

func TestInitiativeOfOneOffTaskEvent(t *testing.T) {
	t.Parallel()
	e := newOneOffEventEnv(t)
	ctx := t.Context()
	e.setStatus(t, domain.StatusInProgress)
	e.merge(t)
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, domain.PullRequestRecord{Provider: "forge", Namespace: "org", Repository: "repo", Number: 7}); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []event.Type{event.TaskUpdated, event.TaskMerged, event.TaskStatusChanged} {
		requireInitiativeOf(t, e.svc, lastEventOf(t, e.svc, typ, e.taskID), e.hidden, true)
	}

	updated := lastEventOf(t, e.svc, event.TaskUpdated, e.taskID)
	if _, err := e.svc.DeleteTask(ctx, e.taskID, true); err != nil {
		t.Fatal(err)
	}
	requireInitiativeOf(t, e.svc, updated, 0, false)
}

func TestStatusCommentInitiativeUnchanged(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in := newInitiative(t, svc, "Alpha")
	m := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "First"}))
	readyTask(t, svc, m, "a")

	want := strings.Join([]string{
		"**ralph progress for I-1: Alpha**",
		"",
		"| Milestone | Status | Pull request |",
		"|---|---|---|",
		"| M-1: First | ARTICULATING (0 of 1 tasks done) | - |",
		"",
		oneOffFooter,
	}, "\n")
	if c := renderComment(t, svc, in); c.Body != want || c.Marker != "I-1" {
		t.Errorf("comment = %+v, want body\n%s", c, want)
	}
	if _, err := svc.StatusComment(t.Context(), in+100); err == nil {
		t.Error("unknown initiative rendered")
	}
}
