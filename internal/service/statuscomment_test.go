package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const commentFooter = "\n\nWritten by ralph from its plan. Edits to this comment are overwritten."

const commentHeader = "| Milestone | Status | Pull request |\n|---|---|---|\n"

func renderComment(t *testing.T, svc *Service, initiative int64) StatusComment {
	t.Helper()
	c, err := svc.StatusComment(t.Context(), initiative)
	if err != nil {
		t.Fatalf("StatusComment: %v", err)
	}
	return c
}

func TestStatusCommentNoMilestones(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in := newInitiative(t, svc, "Alpha")
	want := "**ralph progress for I-1: Alpha**\n\nNo milestones planned yet." + commentFooter
	if got := renderComment(t, svc, in).Body; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestStatusCommentRows(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in := newInitiative(t, svc, "Alpha")
	m1 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "First"}))
	m2 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Second"}))
	m3 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Third"}))
	newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Empty"})

	a := readyTask(t, svc, m1, "a")
	mustSet(t, svc, a, domain.StatusTodo, "")
	readyTask(t, svc, m1, "b")
	cancelled := readyTask(t, svc, m1, "c")
	mustSet(t, svc, cancelled, domain.StatusCancelled, "")

	for _, id := range []int64{readyTask(t, svc, m2, "d"), readyTask(t, svc, m2, "e")} {
		mustSet(t, svc, id, domain.StatusTodo, "")
	}
	d := readyTask(t, svc, m2, "f")
	mustSet(t, svc, d, domain.StatusTodo, "")
	mustSet(t, svc, d, domain.StatusInProgress, "")
	mustSet(t, svc, d, domain.StatusDone, "")
	g := readyTask(t, svc, m2, "g")
	mustSet(t, svc, g, domain.StatusTodo, "")
	mustSet(t, svc, g, domain.StatusInProgress, "")

	h := readyTask(t, svc, m3, "h")
	mustSet(t, svc, h, domain.StatusTodo, "")
	mustSet(t, svc, h, domain.StatusInProgress, "")
	mustSet(t, svc, h, domain.StatusDone, "")
	if _, err := svc.RecordMilestoneMerged(t.Context(), m3, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	got := renderComment(t, svc, in)
	statuses := map[int64]string{}
	ms, err := svc.ListMilestones(t.Context(), in, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		statuses[milestoneID(t, m)] = m.Status
	}
	want := "**ralph progress for I-1: Alpha**\n\n" + commentHeader +
		"| M-1: First | " + statuses[m1] + " (0 of 2 tasks done) | - |\n" +
		"| M-2: Second | " + statuses[m2] + " (1 of 4 tasks done) | - |\n" +
		"| M-3: Third | MERGED (1 of 1 tasks done) | - |\n" +
		"| M-4: Empty | " + statuses[milestoneID(t, ms[3])] + " | - |" + commentFooter
	if got.Body != want {
		t.Errorf("body =\n%s\nwant\n%s", got.Body, want)
	}
	if statuses[m1] == statuses[m2] {
		t.Errorf("milestones share status %q; the test needs distinct ones", statuses[m1])
	}
}

func TestStatusCommentPullRequestCell(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in := newInitiative(t, svc, "Alpha")
	provider := registerPRProvider(t)
	var ids []int64
	for _, title := range []string{"Linked", "Unknown", "None"} {
		ids = append(ids, milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: title})))
	}
	rec := domain.PullRequestRecord{Provider: provider, Namespace: "org", Repository: "repo", Number: 12}
	if err := svc.RecordMilestonePullRequest(t.Context(), ids[0], rec); err != nil {
		t.Fatal(err)
	}
	rec.Provider = "nowhere"
	if err := svc.RecordMilestonePullRequest(t.Context(), ids[1], rec); err != nil {
		t.Fatal(err)
	}

	body := renderComment(t, svc, in).Body
	for _, want := range []string{
		"| M-1: Linked | EMPTY | [org/repo#12](https://" + provider + ".example/org/repo/pulls/12) |",
		"| M-2: Unknown | EMPTY | nowhere org/repo#12 |",
		"| M-3: None | EMPTY | - |",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestStatusCommentEscapesTitles(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in := newInitiative(t, svc, "A | B\nC")
	newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "x|y\r\nz"})

	body := renderComment(t, svc, in).Body
	for _, want := range []string{"**ralph progress for I-1: A \\| B C**", "| M-1: x\\|y z | "} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestStatusCommentIsDeterministic(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	in, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "t")

	first := renderComment(t, svc, in)
	if second := renderComment(t, svc, in); second != first {
		t.Errorf("renders differ:\n%s\n%s", first.Body, second.Body)
	}
	mustSet(t, svc, task, domain.StatusTodo, "")
	if changed := renderComment(t, svc, in); changed.Body == first.Body {
		t.Errorf("render did not change with the plan:\n%s", changed.Body)
	}
}

func TestStatusCommentMarkerIsStableID(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	newInitiative(t, svc, "One")
	in := newInitiative(t, svc, "Two")
	c := renderComment(t, svc, in)
	if c.Marker != "I-2" {
		t.Errorf("marker = %q, want I-2", c.Marker)
	}
	title := "Renamed"
	if _, err := svc.UpdateInitiative(t.Context(), in, InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if again := renderComment(t, svc, in); again.Marker != c.Marker {
		t.Errorf("marker changed to %q", again.Marker)
	}
}

func TestStatusCommentUnknownInitiative(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	if _, err := svc.StatusComment(t.Context(), 99); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want store.ErrNotFound", err)
	}
}
