package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
)

func sourceView(src domain.InitiativeSource) SourceView {
	return SourceView{
		Provider:       src.Provider,
		Namespace:      src.Namespace,
		Repository:     src.Repository,
		Number:         src.IssueNumber,
		URL:            src.URL,
		Revision:       src.Revision,
		CheckedAt:      src.CheckedAt,
		DriftFlaggedAt: src.DriftFlaggedAt,
		Drift:          src.DriftFlagged(),
	}
}

// GetSource returns the initiative's source link and true, or false when it
// has none. It returns store.ErrNotFound when the initiative is not in the
// service's project.
func (s *Service) GetSource(ctx context.Context, initiativeID int64) (SourceView, bool, error) {
	if _, err := s.ownInitiative(ctx, initiativeID); err != nil {
		return SourceView{}, false, err
	}
	src, err := s.store.GetInitiativeSource(ctx, initiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return SourceView{}, false, nil
	}
	if err != nil {
		return SourceView{}, false, err
	}
	return sourceView(src), true, nil
}

// createSource links the initiative to its source and records
// initiative.source_linked, or task.updated for a one-off. It must run in a
// transaction.
func (s *Service) createSource(ctx context.Context, in domain.InitiativeSource) (domain.InitiativeSource, error) {
	if err := s.store.CreateInitiativeSource(ctx, &in); err != nil {
		return domain.InitiativeSource{}, err
	}
	if err := s.recordSource(ctx, event.InitiativeSourceLinked, in); err != nil {
		return domain.InitiativeSource{}, err
	}
	return in, nil
}

// saveSource writes the source link and records initiative.source_updated, or
// task.updated for a one-off. It must
// run in a transaction.
func (s *Service) saveSource(ctx context.Context, src domain.InitiativeSource) (domain.InitiativeSource, error) {
	if err := s.store.UpdateInitiativeSource(ctx, &src); err != nil {
		return domain.InitiativeSource{}, err
	}
	if err := s.recordSource(ctx, event.InitiativeSourceUpdated, src); err != nil {
		return domain.InitiativeSource{}, err
	}
	return src, nil
}

// recordSource records the source event for the initiative, or task.updated
// for the one-off when the initiative is hidden.
func (s *Service) recordSource(ctx context.Context, typ event.Type, src domain.InitiativeSource) error {
	i, err := s.loadInitiative(ctx, src.InitiativeID)
	if err != nil {
		return err
	}
	if i.Implicit {
		return s.recordOneOffSource(ctx, i.ID)
	}
	return s.record(ctx, typ, domain.KindInitiative, src.InitiativeID, sourceView(src), event.Change{})
}

// CreateInitiativeFromIssue creates an initiative from the issue, its brief
// the issue's text, and links it to the issue, in one transaction. An issue
// that already sources another initiative is accepted. A blank title is an
// error wrapping domain.ErrInvalid.
func (s *Service) CreateInitiativeFromIssue(ctx context.Context, issue issuetracker.Issue) (InitiativeView, error) {
	if err := s.refuseInLoop("an initiative"); err != nil {
		return InitiativeView{}, err
	}
	if err := domain.RequireText("title", issue.Title); err != nil {
		return InitiativeView{}, err
	}
	brief := issuetracker.Text(issue)
	var view InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		var err error
		if view, err = tx.createInitiative(ctx, InitiativeInput{Title: issue.Title, Brief: brief}); err != nil {
			return err
		}
		id, err := domain.ParseID(domain.KindInitiative, view.ID)
		if err != nil {
			return err
		}
		_, err = tx.createSource(ctx, domain.InitiativeSource{
			InitiativeID: id,
			Provider:     issue.Ref.Provider,
			Namespace:    issue.Ref.Namespace,
			Repository:   issue.Ref.Repository,
			IssueNumber:  issue.Ref.Number,
			URL:          strings.TrimSpace(issue.URL),
			SnapshotHash: issuetracker.Hash(brief),
			Revision:     issue.Revision,
			CheckedAt:    time.Now().UTC(),
		})
		return err
	})
	return view, err
}

// CreateOneOffFromIssue creates a PROPOSED one-off from the issue, its
// description the issue's text, and links its hidden initiative to the issue,
// in one transaction. Only task.created is recorded, its view carrying the
// source. An issue that already sources another one-off or initiative is
// accepted. A blank title is an error wrapping domain.ErrInvalid.
func (s *Service) CreateOneOffFromIssue(ctx context.Context, issue issuetracker.Issue) (TaskView, error) {
	if err := s.refuseInLoop("a one-off task"); err != nil {
		return TaskView{}, err
	}
	if err := domain.RequireText("title", issue.Title); err != nil {
		return TaskView{}, err
	}
	text := issuetracker.Text(issue)
	t := domain.Task{
		Title:       strings.TrimSpace(issue.Title),
		Description: text,
		Status:      domain.StatusProposed,
		Position:    1,
	}
	return s.createOneOff(ctx, t, &domain.InitiativeSource{
		Provider:     issue.Ref.Provider,
		Namespace:    issue.Ref.Namespace,
		Repository:   issue.Ref.Repository,
		IssueNumber:  issue.Ref.Number,
		URL:          strings.TrimSpace(issue.URL),
		SnapshotHash: issuetracker.Hash(text),
		Revision:     issue.Revision,
		CheckedAt:    time.Now().UTC(),
	})
}

// Drift check states.
const (
	DriftNone         = "no_drift"
	DriftFlagged      = "drift_flagged"
	DriftStillFlagged = "drift_still_flagged"
	DriftCleared      = "drift_cleared"
)

// CheckResult is the outcome of one drift check.
type CheckResult struct {
	Initiative     string    `json:"initiative"`
	Ref            string    `json:"ref"`
	State          string    `json:"state"`
	CheckedAt      time.Time `json:"checked_at"`
	DriftFlaggedAt time.Time `json:"drift_flagged_at,omitzero"`
}

// readSourceIssue reads the initiative's source issue through the tracker,
// outside any transaction. It returns an error wrapping store.ErrNotFound when
// the initiative has no source.
func (s *Service) readSourceIssue(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker) (domain.InitiativeSource, issuetracker.Issue, error) {
	if tracker == nil {
		return domain.InitiativeSource{}, issuetracker.Issue{}, errors.New("no issue tracker")
	}
	if _, err := s.ownInitiative(ctx, initiativeID); err != nil {
		return domain.InitiativeSource{}, issuetracker.Issue{}, err
	}
	if err := s.CheckProjectWritable(ctx); err != nil {
		return domain.InitiativeSource{}, issuetracker.Issue{}, err
	}
	src, err := s.store.GetInitiativeSource(ctx, initiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.InitiativeSource{}, issuetracker.Issue{}, fmt.Errorf("%w: %s has no source", store.ErrNotFound, domain.FormatID(domain.KindInitiative, initiativeID))
	}
	if err != nil {
		return domain.InitiativeSource{}, issuetracker.Issue{}, err
	}
	issue, err := tracker.Read(ctx, issuetracker.Ref{
		Provider: src.Provider, Namespace: src.Namespace, Repository: src.Repository, Number: src.IssueNumber,
	})
	if err != nil {
		return domain.InitiativeSource{}, issuetracker.Issue{}, fmt.Errorf("read %s: %w", src.Ref(), err)
	}
	return src, issue, nil
}

// CheckSource reads the initiative's source issue through the tracker and
// compares its text with the stored reviewed hash. It records the check time,
// sets or clears the drift flag, and records initiative.source_updated only
// when the flag changed. The brief and the stored hash never change. An
// archived initiative is checkable. A tracker error returns with nothing
// recorded.
func (s *Service) CheckSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (CheckResult, error) {
	_, issue, err := s.readSourceIssue(ctx, initiativeID, tracker)
	if err != nil {
		return CheckResult{}, err
	}
	hash := issuetracker.Hash(issuetracker.Text(issue))
	var res CheckResult
	err = s.InTx(ctx, func(tx *Service) error {
		src, err := tx.store.GetInitiativeSource(ctx, initiativeID)
		if err != nil {
			return err
		}
		now = now.UTC()
		wasFlagged := src.DriftFlagged()
		src.CheckedAt = now
		switch {
		case hash == src.SnapshotHash && wasFlagged:
			src.DriftFlaggedAt = time.Time{}
			res.State = DriftCleared
		case hash == src.SnapshotHash:
			res.State = DriftNone
		case wasFlagged:
			res.State = DriftStillFlagged
		default:
			src.DriftFlaggedAt = now
			res.State = DriftFlagged
		}
		if res.State == DriftFlagged || res.State == DriftCleared {
			if src, err = tx.saveSource(ctx, src); err != nil {
				return err
			}
		} else if err := tx.store.UpdateInitiativeSource(ctx, &src); err != nil {
			return err
		}
		res.Initiative = domain.FormatID(domain.KindInitiative, initiativeID)
		res.Ref = src.Ref()
		res.CheckedAt = src.CheckedAt
		res.DriftFlaggedAt = src.DriftFlaggedAt
		return nil
	})
	if err != nil {
		return CheckResult{}, err
	}
	return res, nil
}

// AcceptSource reads the source issue and records its current hash and
// revision as reviewed, clears any drift flag, and sets the check time. The
// brief is left alone. It records initiative.source_updated.
func (s *Service) AcceptSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (SourceView, error) {
	_, issue, err := s.readSourceIssue(ctx, initiativeID, tracker)
	if err != nil {
		return SourceView{}, err
	}
	hash := issuetracker.Hash(issuetracker.Text(issue))
	var view SourceView
	err = s.InTx(ctx, func(tx *Service) error {
		src, err := tx.store.GetInitiativeSource(ctx, initiativeID)
		if err != nil {
			return err
		}
		src.SnapshotHash = hash
		src.Revision = issue.Revision
		src.DriftFlaggedAt = time.Time{}
		src.CheckedAt = now.UTC()
		if src, err = tx.saveSource(ctx, src); err != nil {
			return err
		}
		view = sourceView(src)
		return nil
	})
	if err != nil {
		return SourceView{}, err
	}
	return view, nil
}

// RefreshResult is the outcome of RefreshSource: the updated source and the
// brief document that keeps the previous brief, empty when the brief was empty.
type RefreshResult struct {
	Source        SourceView `json:"source"`
	PreviousBrief string     `json:"previous_brief,omitempty"`
}

// RefreshSource replaces the brief with the source issue's current text; see
// RefreshSourceKeepingBrief.
func (s *Service) RefreshSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (SourceView, error) {
	res, err := s.RefreshSourceKeepingBrief(ctx, initiativeID, tracker, now)
	return res.Source, err
}

// RefreshSourceKeepingBrief reads the source issue, then in one transaction
// keeps the previous brief in a brief document (none when it is empty), sets
// the brief to the issue's text, records the new hash and revision and clears
// the drift flag. An error reading the issue changes nothing; an archived
// initiative is an error wrapping ErrArchived. For a one-off's hidden
// initiative the previous description is kept as a note on the task, and the
// task's description and the brief are set to the text; no document is made.
func (s *Service) RefreshSourceKeepingBrief(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (RefreshResult, error) {
	_, issue, err := s.readSourceIssue(ctx, initiativeID, tracker)
	if err != nil {
		return RefreshResult{}, err
	}
	text := issuetracker.Text(issue)
	now = now.UTC()
	var res RefreshResult
	err = s.InTx(ctx, func(tx *Service) error {
		i, err := tx.ownInitiative(ctx, initiativeID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindInitiative, initiativeID); err != nil {
			return err
		}
		src, err := tx.store.GetInitiativeSource(ctx, initiativeID)
		if err != nil {
			return err
		}
		if i.Implicit {
			if err := tx.replaceOneOffDescription(ctx, i, src, text, now); err != nil {
				return err
			}
		} else if i.Brief != "" {
			doc, err := tx.CreateDocument(ctx, DocumentInput{
				InitiativeID: initiativeID,
				Kind:         domain.DocBrief,
				Title:        fmt.Sprintf("Brief before refresh from %s (%s)", src.Ref(), now.Format(time.DateOnly)),
				Body:         i.Brief,
			})
			if err != nil {
				return err
			}
			res.PreviousBrief = doc.ID
		}
		if _, err := tx.UpdateInitiative(ctx, initiativeID, InitiativePatch{Brief: &text}); err != nil {
			return err
		}
		src.SnapshotHash = issuetracker.Hash(text)
		src.Revision = issue.Revision
		src.DriftFlaggedAt = time.Time{}
		src.CheckedAt = now
		if src, err = tx.saveSource(ctx, src); err != nil {
			return err
		}
		res.Source = sourceView(src)
		return nil
	})
	if err != nil {
		return RefreshResult{}, err
	}
	return res, nil
}

// replaceOneOffDescription keeps the one-off task's description as a note and
// sets it to text. The task is written directly because UpdateTask refuses a
// DONE one. It must run in a transaction.
func (s *Service) replaceOneOffDescription(ctx context.Context, hidden domain.Initiative, src domain.InitiativeSource, text string, now time.Time) error {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, InitiativeID: hidden.ID, Implicit: store.ImplicitOnly})
	if err != nil {
		return err
	}
	if len(tasks) != 1 {
		return fmt.Errorf("%s has %d tasks, want 1 one-off task", domain.FormatID(domain.KindInitiative, hidden.ID), len(tasks))
	}
	t := tasks[0]
	if t.Description != "" {
		body := fmt.Sprintf("Description before refresh from %s (%s):\n%s", src.Ref(), now.Format(time.DateOnly), t.Description)
		if _, err := s.AddTaskNote(ctx, t.ID, domain.NoteGeneral, body); err != nil {
			return err
		}
	}
	t.Description = text
	if err := s.store.UpdateTask(ctx, &t); err != nil {
		return err
	}
	if err := s.chunk(ctx, taskItem(t, hidden.ID)); err != nil {
		return err
	}
	view := taskView(t, nil, false, true)
	if view.Source, err = s.oneOffSource(ctx, t, true); err != nil {
		return err
	}
	return s.record(ctx, event.TaskUpdated, domain.KindTask, t.ID, view, event.Change{})
}

// sourceViews returns the source views of the project's initiatives by
// initiative ID.
func (s *Service) sourceViews(ctx context.Context) (map[int64]SourceView, error) {
	srcs, err := s.store.ListInitiativeSources(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]SourceView, len(srcs))
	for _, src := range srcs {
		out[src.InitiativeID] = sourceView(src)
	}
	return out, nil
}

// SourceInitiatives returns the IDs of the initiatives that have a source, in
// ascending order; archived ones only with opts.IncludeArchived. A one-off's
// hidden initiative is left out; see SourceOneOffs.
func (s *Service) SourceInitiatives(ctx context.Context, opts ListOptions) ([]int64, error) {
	srcs, err := s.store.ListInitiativeSources(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{
		ProjectID: s.projectID, ExcludeArchived: !opts.IncludeArchived, Implicit: store.ImplicitExclude,
	})
	if err != nil {
		return nil, err
	}
	live := make(map[int64]bool, len(is))
	for _, i := range is {
		live[i.ID] = true
	}
	ids := make([]int64, 0, len(srcs))
	for _, src := range srcs {
		if live[src.InitiativeID] {
			ids = append(ids, src.InitiativeID)
		}
	}
	return ids, nil
}

// IssueFullyMerged reports whether all the work sourced from the issue has
// merged: at least one unarchived initiative is linked to it, and each has
// milestones, every one with merged_at set.
func (s *Service) IssueFullyMerged(ctx context.Context, ref issuetracker.Ref) (bool, error) {
	srcs, err := s.store.ListInitiativeSourcesByIssue(ctx, s.projectID, ref.Provider, ref.Namespace, ref.Repository, ref.Number)
	if err != nil {
		return false, err
	}
	live := 0
	for _, src := range srcs {
		in, err := s.store.GetInitiative(ctx, src.InitiativeID)
		if err != nil {
			return false, err
		}
		if !in.ArchivedAt.IsZero() {
			continue
		}
		ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: in.ID})
		if err != nil {
			return false, err
		}
		if len(ms) == 0 {
			return false, nil
		}
		for _, m := range ms {
			if m.MergedAt.IsZero() {
				return false, nil
			}
		}
		live++
	}
	return live > 0, nil
}

// oneOffSource returns the source link of a one-off task, kept on its hidden
// initiative, or nil for a task that is not a one-off or has no link.
func (s *Service) oneOffSource(ctx context.Context, t domain.Task, oneOff bool) (*SourceView, error) {
	if !oneOff {
		return nil, nil
	}
	m, err := s.store.GetMilestone(ctx, t.MilestoneID)
	if err != nil {
		return nil, err
	}
	src, err := s.store.GetInitiativeSource(ctx, m.InitiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := sourceView(src)
	return &v, nil
}

// SourceTarget is the link owner a source command operates on: the initiative
// that holds the link, the one-off task when the person named one, and the ID
// to show them.
type SourceTarget struct {
	InitiativeID int64
	TaskID       int64
	Display      string
}

// Rename returns err naming a one-off by its task ID in place of the hidden
// initiative that holds its link. It matches what err matches. A tracker's
// error is left alone: it names no initiative, but its repository may look like
// one.
func (t SourceTarget) Rename(err error) error {
	if err == nil || t.TaskID == 0 ||
		errors.Is(err, issuetracker.ErrNotFound) || errors.Is(err, issuetracker.ErrUnavailable) {
		return err
	}
	hidden := regexp.MustCompile(`\b` + domain.FormatID(domain.KindInitiative, t.InitiativeID) + `\b`)
	return renamedError{hidden.ReplaceAllString(err.Error(), t.Display), err}
}

type renamedError struct {
	msg string
	err error
}

func (e renamedError) Error() string { return e.msg }
func (e renamedError) Unwrap() error { return e.err }

// ResolveSource turns "I-n" or "T-n" into the owner of a source link. A hidden
// initiative is store.ErrNotFound, and a task of a real milestone is refused
// with the initiative to use instead.
func (s *Service) ResolveSource(ctx context.Context, id string) (SourceTarget, error) {
	id = strings.TrimSpace(id)
	prefix, _, _ := strings.Cut(id, "-")
	switch {
	case strings.EqualFold(prefix, domain.KindInitiative.Prefix()):
		iid, err := domain.ParseID(domain.KindInitiative, id)
		if err != nil {
			return SourceTarget{}, err
		}
		if _, err := s.ownInitiative(ctx, iid); err != nil {
			return SourceTarget{}, err
		}
		return SourceTarget{InitiativeID: iid, Display: domain.FormatID(domain.KindInitiative, iid)}, nil
	case strings.EqualFold(prefix, domain.KindTask.Prefix()):
		tid, err := domain.ParseID(domain.KindTask, id)
		if err != nil {
			return SourceTarget{}, err
		}
		_, m, i, err := s.ownTask(ctx, tid)
		if err != nil {
			return SourceTarget{}, err
		}
		name := domain.FormatID(domain.KindTask, tid)
		if !i.Implicit {
			init := domain.FormatID(domain.KindInitiative, i.ID)
			return SourceTarget{}, fmt.Errorf("%w: %s is not a one-off task; use its initiative %s", domain.ErrInvalid, name, init)
		}
		return SourceTarget{InitiativeID: m.InitiativeID, TaskID: tid, Display: name}, nil
	}
	return SourceTarget{}, fmt.Errorf("%w: %q is not an initiative or task ID (want I-<number> or T-<number>)", domain.ErrInvalid, id)
}

// SourceOneOffs returns the one-off tasks that have a source, in task ID
// order, as targets.
func (s *Service) SourceOneOffs(ctx context.Context) ([]SourceTarget, error) {
	srcs, err := s.store.ListInitiativeSources(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	hidden, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	isHidden := make(map[int64]bool, len(hidden))
	for _, i := range hidden {
		isHidden[i.ID] = true
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	initOf := make(map[int64]int64, len(ms))
	for _, m := range ms {
		initOf[m.ID] = m.InitiativeID
	}
	linked := make(map[int64]bool, len(srcs))
	for _, src := range srcs {
		if isHidden[src.InitiativeID] {
			linked[src.InitiativeID] = true
		}
	}
	var out []SourceTarget
	for _, t := range tasks {
		if iid := initOf[t.MilestoneID]; linked[iid] {
			out = append(out, SourceTarget{InitiativeID: iid, TaskID: t.ID, Display: domain.FormatID(domain.KindTask, t.ID)})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].TaskID < out[b].TaskID })
	return out, nil
}
