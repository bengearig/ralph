package cards_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

const linkPRProvider = "cardlink"

var registerLinkPR sync.Once

func (w *world) recordPR(t *testing.T, milestone int64) {
	t.Helper()
	registerLinkPR.Do(func() {
		pr.Register(linkPRProvider, pr.Registration{
			Locate: func(*config.Config, string) (pr.Coordinates, error) { return pr.Coordinates{}, nil },
			New:    func(*config.Config, pr.Coordinates) pr.Provider { return nil },
			Link: func(ns, repo string, n int) string {
				return fmt.Sprintf("https://pr.example/%s/%s/%d", ns, repo, n)
			},
		})
	})
	rec := domain.PullRequestRecord{Provider: linkPRProvider, Namespace: "org", Repository: "repo", Number: 7}
	if err := w.svc.RecordMilestonePullRequest(t.Context(), milestone, rec); err != nil {
		t.Fatal(err)
	}
}

// linkWorld has a milestone whose card exists.
func linkWorld(t *testing.T) (*world, int64) {
	t.Helper()
	w := newWorld(t, allKinds...)
	m := w.milestone(t, w.initiative(t, "Init"), "Mile")
	w.mustNotify(t, event.MilestoneCreated, m)
	return w, m
}

func TestRecordedPullRequestLinksMilestoneCard(t *testing.T) {
	t.Parallel()
	w, m := linkWorld(t)
	key := w.record(t, domain.KindMilestone, m).Key
	w.recordPR(t, m)

	w.mustNotify(t, event.PullRequestRecorded, m)

	want := []fake.LinkCall{{Key: key, Link: taskmanager.PullRequestLink{
		ID:    linkPRProvider + ":org/repo#7",
		Title: "Pull request repo#7",
		URL:   "https://pr.example/org/repo/7",
	}}}
	got := w.fake.LinkCalls()
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("links = %+v, want %+v", got, want)
	}
}

func TestRecordedPullRequestWithoutCardIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	m := w.milestone(t, w.initiative(t, "Init"), "Mile")
	w.recordPR(t, m)

	w.mustNotify(t, event.PullRequestRecorded, m)

	if err := w.st.SaveCard(t.Context(), taskmanager.Record{Kind: domain.KindMilestone, EntityID: m, Provider: providerName}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.PullRequestRecorded, m)

	if n := len(w.fake.LinkCalls()); n != 0 {
		t.Errorf("%d link calls", n)
	}
	wantOps(t, w.fake.Calls())
	if r := w.record(t, domain.KindMilestone, m); r.Key != "" {
		t.Errorf("record = %+v", r)
	}
}

func TestClearedBeforeDeliveryIsSkipped(t *testing.T) {
	t.Parallel()
	w, m := linkWorld(t)
	w.recordPR(t, m)
	if _, err := w.svc.ClearMilestonePullRequest(t.Context(), m); err != nil {
		t.Fatal(err)
	}

	w.mustNotify(t, event.PullRequestRecorded, m)

	if n := len(w.fake.LinkCalls()); n != 0 {
		t.Errorf("%d link calls", n)
	}
}

func TestLinkFailureIsRetried(t *testing.T) {
	t.Parallel()
	w, m := linkWorld(t)
	w.recordPR(t, m)
	w.fake.FailNext(fake.OpLink, errors.New("tracker down"))

	err := w.notify(t, event.PullRequestRecorded, m)

	if err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want the cause", err)
	}
	r := w.record(t, domain.KindMilestone, m)
	if !strings.Contains(r.LastError, "tracker down") || r.Key == "" {
		t.Errorf("record = %+v", r)
	}

	w.mustNotify(t, event.PullRequestRecorded, m)
	if n := len(w.fake.LinkCalls()); n != 2 {
		t.Errorf("%d link calls, want 2", n)
	}
	if r := w.record(t, domain.KindMilestone, m); r.LastError != "" {
		t.Errorf("LastError after retry = %q", r.LastError)
	}
}

func TestProviderWithoutLinkerIsSkipped(t *testing.T) {
	t.Parallel()
	w, m := linkWorld(t)
	w.recordPR(t, m)
	n, err := cards.New(cards.Notifier{
		Store: w.st, Source: w.svc, ProviderName: providerName,
		Provider: func() (taskmanager.Provider, error) { return plainProvider{w.fake}, nil },
		Config:   config.TaskManagerConfig{Provider: providerName, CardKinds: allKinds},
		Now:      w.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := n.Notify(t.Context(), ev(event.PullRequestRecorded, m)); err != nil {
		t.Fatal(err)
	}

	if c := len(w.fake.LinkCalls()); c != 0 {
		t.Errorf("%d link calls", c)
	}
}

func TestTaskAndInitiativeEventsNeverLink(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Task")
	w.mustNotify(t, event.TaskCreated, task)
	w.recordPR(t, m)

	for _, typ := range []event.Type{event.InitiativeCreated, event.InitiativeUpdated, event.MilestoneUpdated, event.TaskUpdated, event.TaskStatusChanged} {
		id := map[domain.Kind]int64{domain.KindInitiative: i, domain.KindMilestone: m, domain.KindTask: task}[typ.Kind()]
		w.mustNotify(t, typ, id)
	}
	w.mustNotify(t, event.PullRequestCleared, m)

	if n := len(w.fake.LinkCalls()); n != 0 {
		t.Errorf("%d link calls", n)
	}
}
