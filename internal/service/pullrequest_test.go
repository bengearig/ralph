package service

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func prRecord(n int) domain.PullRequestRecord {
	return domain.PullRequestRecord{Provider: "github", Namespace: "org", Repository: "repo", Number: n}
}

func TestRecordMilestonePullRequest(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	before := e.milestoneRecord(t)

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(7)); err != nil {
		t.Fatal(err)
	}
	want := PullRequestView{Provider: "github", Namespace: "org", Repository: "repo", Number: 7}
	v, err := e.svc.GetMilestone(ctx, e.milestone)
	if err != nil {
		t.Fatal(err)
	}
	if v.PullRequest == nil || *v.PullRequest != want {
		t.Errorf("GetMilestone pull_request = %+v, want %+v", v.PullRequest, want)
	}
	list, err := e.svc.ListMilestones(ctx, e.initiative, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].PullRequest == nil || *list[0].PullRequest != want {
		t.Errorf("list pull_request = %+v, want %+v", list, want)
	}

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(9)); err != nil {
		t.Fatal(err)
	}
	if got := e.milestoneRecord(t).PullRequest; got != prRecord(9) {
		t.Errorf("after replacing: %+v", got)
	}
	if after := e.milestoneRecord(t); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at changed from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}
}

func TestRecordSamePullRequestAgain(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	mustCreate(t, e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(7)))
	events := len(eventsOf(t, e.st, e.svc.projectID))
	padded := prRecord(7)
	padded.Provider = " " + padded.Provider + " "
	mustCreate(t, e.svc.RecordMilestonePullRequest(ctx, e.milestone, padded))
	if got := len(eventsOf(t, e.st, e.svc.projectID)); got != events {
		t.Errorf("repeat recorded %d events", got-events)
	}
}

func TestRecordPullRequestValidation(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	cases := map[string]struct {
		mutate func(*domain.PullRequestRecord)
		field  string
	}{
		"empty provider":   {func(r *domain.PullRequestRecord) { r.Provider = "" }, "provider"},
		"blank provider":   {func(r *domain.PullRequestRecord) { r.Provider = " \t" }, "provider"},
		"empty namespace":  {func(r *domain.PullRequestRecord) { r.Namespace = "" }, "namespace"},
		"blank namespace":  {func(r *domain.PullRequestRecord) { r.Namespace = "  " }, "namespace"},
		"empty repository": {func(r *domain.PullRequestRecord) { r.Repository = "" }, "repository"},
		"blank repository": {func(r *domain.PullRequestRecord) { r.Repository = "\n" }, "repository"},
		"zero number":      {func(r *domain.PullRequestRecord) { r.Number = 0 }, "number"},
		"negative number":  {func(r *domain.PullRequestRecord) { r.Number = -1 }, "number"},
	}
	for name, c := range cases {
		rec := prRecord(1)
		c.mutate(&rec)
		err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, rec)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: err = %v, want ErrInvalid naming %s", name, err, c.field)
		}
	}
	if got := e.milestoneRecord(t).PullRequest; !got.IsZero() {
		t.Errorf("refused records wrote %+v", got)
	}

	padded := domain.PullRequestRecord{Provider: " github ", Namespace: "\torg\n", Repository: " repo ", Number: 3}
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, padded); err != nil {
		t.Fatal(err)
	}
	if got := e.milestoneRecord(t).PullRequest; got != prRecord(3) {
		t.Errorf("trimmed record = %+v", got)
	}
}

func TestRecordPullRequestScope(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	if err := svcA.RecordMilestonePullRequest(ctx, b.milestone.ID, prRecord(1)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}
	other, err := st.GetMilestone(ctx, b.milestone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !other.PullRequest.IsZero() {
		t.Errorf("other project's milestone was written: %+v", other.PullRequest)
	}

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(2)); err != nil {
		t.Fatal(err)
	}
	e.archive(t)
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(5)); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
	if got := e.milestoneRecord(t).PullRequest; got != prRecord(2) {
		t.Errorf("archived refusal changed the record to %+v", got)
	}
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); !errors.Is(err, ErrArchived) {
		t.Errorf("clear archived: err = %v, want ErrArchived", err)
	}
	if _, err := svcA.ClearMilestonePullRequest(ctx, b.milestone.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("clear other project: err = %v, want ErrNotFound", err)
	}
	if got := e.milestoneRecord(t).PullRequest; got != prRecord(2) {
		t.Errorf("refused clears changed the record to %+v", got)
	}
}

func TestClearMilestonePullRequest(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(4)); err != nil {
		t.Fatal(err)
	}
	before := e.milestoneRecord(t)
	removed, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone)
	if err != nil {
		t.Fatal(err)
	}
	if removed != prRecord(4) {
		t.Errorf("removed = %+v", removed)
	}
	v, err := e.svc.GetMilestone(ctx, e.milestone)
	if err != nil {
		t.Fatal(err)
	}
	if v.PullRequest != nil {
		t.Errorf("pull_request after clear = %+v", v.PullRequest)
	}
	after := e.milestoneRecord(t)
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at changed from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}

	removed, err = e.svc.ClearMilestonePullRequest(ctx, e.milestone)
	if err != nil || !removed.IsZero() {
		t.Errorf("second clear = %+v, %v; want zero record and no error", removed, err)
	}
	if again := e.milestoneRecord(t); !again.UpdatedAt.Equal(after.UpdatedAt) || !again.PullRequest.IsZero() {
		t.Errorf("second clear wrote: %+v", again)
	}
}

func TestUpdateMilestoneKeepsPullRequest(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(8)); err != nil {
		t.Fatal(err)
	}
	title := "Renamed"
	if _, err := e.svc.UpdateMilestone(ctx, e.milestone, MilestonePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	got := e.milestoneRecord(t)
	if got.Title != title || got.PullRequest != prRecord(8) {
		t.Errorf("title %q, record %+v", got.Title, got.PullRequest)
	}
}

var prProviderNames atomic.Int64

func registerPRProvider(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("linktest-%d", prProviderNames.Add(1))
	pr.Register(name, pr.Registration{
		Locate: func(*config.Config, string) (pr.Coordinates, error) { return pr.Coordinates{}, nil },
		New:    func(*config.Config, pr.Coordinates) pr.Provider { return nil },
		Link: func(ns, repo string, n int) string {
			return fmt.Sprintf("https://%s.example/%s/%s/pulls/%d", name, ns, repo, n)
		},
	})
	return name
}

func TestPullRequestLink(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	if _, ok, err := e.svc.PullRequestLink(ctx, e.milestone); err != nil || ok {
		t.Fatalf("none recorded: ok = %v, err = %v", ok, err)
	}

	name := registerPRProvider(t)
	rec := domain.PullRequestRecord{Provider: name, Namespace: "org", Repository: "repo", Number: 7}
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, rec); err != nil {
		t.Fatal(err)
	}
	got, ok, err := e.svc.PullRequestLink(ctx, e.milestone)
	if err != nil || !ok {
		t.Fatalf("recorded: ok = %v, err = %v", ok, err)
	}
	want := taskmanager.PullRequestLink{
		ID:    name + ":org/repo#7",
		Title: "Pull request repo#7",
		URL:   "https://" + name + ".example/org/repo/pulls/7",
	}
	if got != want {
		t.Errorf("link = %+v, want %+v", got, want)
	}

	rec.Provider = "nowhere"
	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, rec); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.PullRequestLink(ctx, e.milestone)
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("unknown provider: err = %v", err)
	}
}
