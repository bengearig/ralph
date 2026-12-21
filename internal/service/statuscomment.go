package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/store"
)

// StatusComment is the text of an initiative's status comment on its issue;
// Marker identifies the comment across edits.
type StatusComment struct {
	Marker, Body string
}

var cellEscaper = strings.NewReplacer("|", `\|`, "\r\n", " ", "\r", " ", "\n", " ")

func tableCell(s string) string { return strings.TrimSpace(cellEscaper.Replace(s)) }

// StatusComment renders the status comment from the plan as it is now.
func (s *Service) StatusComment(ctx context.Context, initiativeID int64) (StatusComment, error) {
	in, err := s.ownInitiative(ctx, initiativeID)
	if err != nil {
		return StatusComment{}, err
	}
	if in.Implicit {
		return s.oneOffStatusComment(ctx, in)
	}
	ms, err := s.ListMilestones(ctx, initiativeID, ListOptions{IncludeArchived: true})
	if err != nil {
		return StatusComment{}, err
	}
	marker := domain.FormatID(domain.KindInitiative, in.ID)
	lines := []string{fmt.Sprintf("**ralph progress for %s: %s**", marker, tableCell(in.Title)), ""}
	if len(ms) == 0 {
		lines = append(lines, "No milestones planned yet.")
	} else {
		lines = append(lines, "| Milestone | Status | Pull request |", "|---|---|---|")
		for _, m := range ms {
			lines = append(lines, fmt.Sprintf("| %s: %s | %s | %s |", m.ID, tableCell(m.Title), statusCell(m), pullRequestCell(m.PullRequest)))
		}
	}
	lines = append(lines, "", "Written by ralph from its plan. Edits to this comment are overwritten.")
	return StatusComment{Marker: marker, Body: strings.Join(lines, "\n")}, nil
}

// oneOffStatusComment renders the comment of a one-off from its hidden
// initiative. It names the task only, never the hidden initiative or milestone.
func (s *Service) oneOffStatusComment(ctx context.Context, in domain.Initiative) (StatusComment, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, InitiativeID: in.ID, Implicit: store.ImplicitOnly})
	if err != nil {
		return StatusComment{}, err
	}
	if len(tasks) != 1 {
		return StatusComment{}, fmt.Errorf("render the status comment: a one-off has %d tasks, want 1", len(tasks))
	}
	t := tasks[0]
	m, err := s.store.GetMilestone(ctx, t.MilestoneID)
	if err != nil {
		return StatusComment{}, err
	}
	status := string(t.Status)
	if !m.MergedAt.IsZero() {
		status = "MERGED"
	}
	var prView *PullRequestView
	if r := m.PullRequest; !r.IsZero() {
		prView = &PullRequestView{Provider: r.Provider, Namespace: r.Namespace, Repository: r.Repository, Number: r.Number}
	}
	task := fmt.Sprintf("%s: %s", domain.FormatID(domain.KindTask, t.ID), tableCell(t.Title))
	lines := []string{
		fmt.Sprintf("**ralph progress for %s**", task), "",
		"| Task | Status | Pull request |", "|---|---|---|",
		fmt.Sprintf("| %s | %s | %s |", task, status, pullRequestCell(prView)),
		"", "Written by ralph from its plan. Edits to this comment are overwritten.",
	}
	return StatusComment{Marker: domain.FormatID(domain.KindInitiative, in.ID), Body: strings.Join(lines, "\n")}, nil
}

func statusCell(m MilestoneView) string {
	status := m.Status
	if m.MergedAt != "" {
		status = "MERGED"
	}
	total := 0
	for st, n := range m.TaskCounts {
		if st != string(domain.StatusCancelled) {
			total += n
		}
	}
	if total == 0 {
		return status
	}
	return fmt.Sprintf("%s (%d of %d tasks done)", status, m.TaskCounts[string(domain.StatusDone)], total)
}

func pullRequestCell(r *PullRequestView) string {
	if r == nil {
		return "-"
	}
	ref := fmt.Sprintf("%s/%s#%d", r.Namespace, r.Repository, r.Number)
	if url, ok := pr.Link(r.Provider, r.Namespace, r.Repository, r.Number); ok {
		return fmt.Sprintf("[%s](%s)", ref, url)
	}
	return r.Provider + " " + ref
}
