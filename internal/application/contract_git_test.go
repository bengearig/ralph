package application_test

import (
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var (
	baseCommit = strings.Repeat("a", 40)
	headCommit = strings.Repeat("b", 40)
	taskCommit = strings.Repeat("c", 40)
)

// done moves a task from PROPOSED to DONE.
func (s scenario) done(task int64) {
	s.t.Helper()
	for _, to := range []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone} {
		_, err := s.a.app.SetTaskStatus(s.ctx(), task, to, "")
		s.ok(err)
	}
}

func testGitRecords(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()

	_, err := app.MilestoneRepository(ctx, 1)
	s.is(err, store.ErrNotFound)
	_, err = app.AddRepository(ctx, service.RepositoryInput{Name: "web", RemoteURL: "https://git.example.test/a/web.git"})
	s.ok(err)
	_, err = app.MilestoneRepository(ctx, 1)
	s.ok(err)
	_, err = app.MilestoneRepository(ctx, 99)
	s.is(err, store.ErrNotFound)

	s.is(app.RecordMilestoneHead(ctx, 1, headCommit), domain.ErrInvalid)
	s.ok(app.RecordMilestoneHead(ctx, 1, ""))
	s.is(app.RecordMilestoneGit(ctx, 1, domain.MilestoneGit{BaseCommit: baseCommit}), domain.ErrInvalid)
	s.is(app.RecordMilestoneGit(ctx, 1, domain.MilestoneGit{Branch: "b", BaseCommit: "no"}), domain.ErrInvalid)
	s.is(app.RecordMilestoneGit(ctx, 99, domain.MilestoneGit{Branch: "b"}), store.ErrNotFound)
	s.ok(app.RecordMilestoneGit(ctx, 1, domain.MilestoneGit{Branch: "ralph/M-1", BaseCommit: baseCommit}))
	s.ok(app.RecordMilestoneHead(ctx, 1, headCommit))
	s.is(app.RecordMilestoneHead(ctx, 1, "no"), domain.ErrInvalid)
	s.is(app.RecordMilestoneHead(ctx, 99, headCommit), store.ErrNotFound)
	_, err = app.GetMilestone(ctx, 1)
	s.ok(err)

	none, err := app.InitiativeGit(ctx, 1)
	s.ok(err)
	s.check(none == domain.InitiativeGit{}, "initiative git = %+v", none)
	record := domain.InitiativeGit{Branch: "ralph/I-1", BaseCommit: baseCommit}
	s.ok(app.RecordInitiativeGit(ctx, 1, record))
	got, err := app.InitiativeGit(ctx, 1)
	s.ok(err)
	s.check(got == record, "initiative git = %+v", got)
	_, err = app.MilestoneInitiativeGit(ctx, 1)
	s.ok(err)
	_, err = app.InitiativeGit(ctx, 99)
	s.is(err, store.ErrNotFound)
	_, err = app.MilestoneInitiativeGit(ctx, 99)
	s.is(err, store.ErrNotFound)
	s.is(app.RecordInitiativeGit(ctx, 1, domain.InitiativeGit{Branch: "only"}), domain.ErrInvalid)
	s.is(app.RecordInitiativeGit(ctx, 1, domain.InitiativeGit{BaseCommit: baseCommit}), domain.ErrInvalid)
	s.is(app.RecordInitiativeGit(ctx, 1, domain.InitiativeGit{Branch: "b", BaseCommit: "no"}), domain.ErrInvalid)
	s.is(app.RecordInitiativeGit(ctx, 99, record), store.ErrNotFound)
	s.ok(app.ClearInitiativeGit(ctx, 1))
	s.ok(app.RecordInitiativeGit(ctx, 1, record))
	s.ok(app.RecordInitiativeGit(ctx, 1, domain.InitiativeGit{}))
	_, err = app.InitiativeGit(ctx, 1)
	s.ok(err)
	s.is(app.ClearInitiativeGit(ctx, 99), store.ErrNotFound)

	_, err = app.ReopenTask(ctx, 1, "lost")
	s.is(err, domain.ErrInvalid)
	s.done(1)
	s.ok(app.RecordTaskCommit(ctx, 1, taskCommit))
	s.is(app.RecordTaskCommit(ctx, 1, "no"), domain.ErrInvalid)
	s.is(app.RecordTaskCommit(ctx, 99, taskCommit), store.ErrNotFound)
	_, err = app.GetTask(ctx, 1)
	s.ok(err)
	_, err = app.ReopenTask(ctx, 1, " ")
	s.is(err, domain.ErrInvalid)
	_, err = app.ReopenTask(ctx, 1, "")
	s.is(err, domain.ErrInvalid)
	_, err = app.ReopenTask(ctx, 99, "lost")
	s.is(err, store.ErrNotFound)
	_, err = app.ReopenTask(ctx, 1, "lost")
	s.ok(err)
	_, err = app.ReopenTask(ctx, 1, "lost")
	s.ok(err)
	s.ok(app.RecordTaskCommit(ctx, 1, ""))

	pr := domain.PullRequestRecord{Provider: "github", Namespace: "a", Repository: "web", Number: 7}
	_, ok, err := app.PullRequestLink(ctx, 1)
	s.ok(err)
	s.check(!ok, "a link without a pull request")
	removed, err := app.ClearMilestonePullRequest(ctx, 1)
	s.ok(err)
	s.check(removed.IsZero(), "removed %+v", removed)
	s.is(app.RecordMilestonePullRequest(ctx, 1, domain.PullRequestRecord{}), domain.ErrInvalid)
	s.is(app.RecordMilestonePullRequest(ctx, 99, pr), store.ErrNotFound)
	s.ok(app.RecordMilestonePullRequest(ctx, 1, pr))
	s.ok(app.RecordMilestonePullRequest(ctx, 1, pr))
	_, ok, err = app.PullRequestLink(ctx, 1)
	s.ok(err)
	s.check(ok, "no link for a pull request")
	_, _, err = app.PullRequestLink(ctx, 99)
	s.is(err, store.ErrNotFound)
	removed, err = app.ClearMilestonePullRequest(ctx, 1)
	s.ok(err)
	s.check(removed == pr, "removed %+v", removed)
	_, err = app.ClearMilestonePullRequest(ctx, 99)
	s.is(err, store.ErrNotFound)

	at := time.Date(2026, 3, 1, 12, 0, 0, 5, time.FixedZone("x", 3600))
	recorded, err := app.RecordMilestoneMerged(ctx, 1, at)
	s.ok(err)
	s.check(recorded, "the merge was not recorded")
	recorded, err = app.RecordMilestoneMerged(ctx, 1, at)
	s.ok(err)
	s.check(!recorded, "the merge was recorded twice")
	_, err = app.RecordMilestoneMerged(ctx, 99, at)
	s.is(err, store.ErrNotFound)
	m, err := app.GetMilestone(ctx, 1)
	s.ok(err)
	s.check(m.MergedAt == "2026-03-01T11:00:00Z", "merged at %q", m.MergedAt)

	_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{})
	s.ok(err)
	s.is(app.RecordMilestoneGit(ctx, 1, domain.MilestoneGit{}), service.ErrArchived)
	s.is(app.RecordTaskCommit(ctx, 1, taskCommit), service.ErrArchived)
}

func testDrift(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()
	s.done(1)
	recorded := domain.MilestoneGit{Branch: "ralph/M-1", BaseCommit: baseCommit, HeadCommit: headCommit}
	s.ok(app.RecordMilestoneGit(ctx, 1, recorded))
	s.ok(app.RecordTaskCommit(ctx, 1, headCommit))

	s.ok(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{Expected: recorded}))
	moved := domain.MilestoneGit{Branch: "ralph/M-1", BaseCommit: baseCommit, HeadCommit: taskCommit}
	s.ok(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{
		Expected: recorded, Record: &moved,
		Commits: []service.DriftCommit{{TaskID: 1, Commit: taskCommit, Note: "rewritten"}},
	}))
	s.is(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{Expected: recorded, Record: &recorded}),
		store.ErrConflict)
	s.is(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{Expected: moved, Reopen: []int64{1}}), domain.ErrInvalid)
	s.is(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{
		Expected: moved, Commits: []service.DriftCommit{{TaskID: 99, Commit: taskCommit}},
	}), store.ErrNotFound)
	s.is(app.ApplyDriftResolution(ctx, 99, service.DriftResolution{}), store.ErrNotFound)
	s.ok(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{
		Expected: moved, Reopen: []int64{1}, Reason: "the commit is gone",
	}))
	v, err := app.GetTask(ctx, 1)
	s.ok(err)
	s.check(v.Status == string(domain.StatusTodo) && v.Commit == "", "task = %+v", v)
	s.ok(app.ApplyDriftResolution(ctx, 1, service.DriftResolution{Expected: moved, Record: &domain.MilestoneGit{}}))
	_, err = app.GetMilestone(ctx, 1)
	s.ok(err)

	// A one-off's branch is on its hidden milestone.
	_, err = app.CreateOneOff(ctx, service.OneOffInput{Title: "Fix"})
	s.ok(err)
	s.ok(app.RecordMilestoneGit(ctx, 2, recorded))
	// A run on a one-off records through the view that sees it.
	s.ok(s.a.implicit.RecordMilestoneHead(ctx, 2, taskCommit))
	s.ok(s.a.implicit.ApplyDriftResolution(ctx, 2, service.DriftResolution{Expected: withHead(recorded, taskCommit)}))
	_, err = app.MilestoneInitiativeGit(ctx, 2)
	s.ok(err)
	s.ok(app.RecordMilestonePullRequest(ctx, 2, domain.PullRequestRecord{
		Provider: "github", Namespace: "a", Repository: "web", Number: 8,
	}))
	_, err = app.ClearMilestonePullRequest(ctx, 2)
	s.ok(err)
	_, err = app.RecordMilestoneMerged(ctx, 2, time.Now())
	s.ok(err)
	_, err = app.WorkMilestone(ctx, 2)
	s.ok(err)
}

func withHead(g domain.MilestoneGit, head string) domain.MilestoneGit {
	g.HeadCommit = head
	return g
}
