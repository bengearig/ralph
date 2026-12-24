package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

const reconcileCanceled = "    canceled_status: Cancelled\n"

// newCardsReconcileEnv is a jira project with I-1, whose tracker holds two
// orphans and two cards ralph owns or ignores.
func newCardsReconcileEnv(t *testing.T, jiraExtra string) *syncEnv {
	t.Helper()
	e := newProjectEnv(t, jiraProject+jiraExtra)
	fk := fake.New()
	fk.SetOpenCards([]taskmanager.CardCandidate{
		{Key: "PROJ-12", URL: "https://example.atlassian.net/browse/PROJ-12", Summary: "T-90: Gone", Status: "To Do"},
		{Key: "PROJ-13", Summary: "No ralph ID here", Status: "To Do"},
		{Key: "PROJ-14", Summary: "I-1: Alpha", Status: "To Do"},
		{Key: "PROJ-15", Summary: "M-91: Also gone", Status: "To Do"},
	})
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return fk, nil }
	s := &syncEnv{planEnv: e, b: b, fk: fk}
	s.mustRun("initiative", "create", "Alpha")
	return s
}

func (s *syncEnv) reconcile(args ...string) (string, error) {
	s.t.Helper()
	s.out.Reset()
	s.errOut.Reset()
	err := s.exec(append([]string{"cards", "reconcile"}, args...))
	return s.out.String(), err
}

func (s *syncEnv) statusCalls() int {
	n := 0
	for _, c := range s.fk.Calls() {
		if c.Op == fake.OpSetStatus {
			n++
		}
	}
	return n
}

func TestCardsReconcileDryRun(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	out, err := s.reconcile()
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	want := "orphans 2, cancelled 0, skipped 2, failed 0\n" +
		"orphan PROJ-12: T-90: Gone\n" +
		"skipped PROJ-13: summary has no ralph ID\n" +
		"skipped PROJ-14: I-1 exists in ralph without this card\n" +
		"orphan PROJ-15: M-91: Also gone\n"
	if out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
	if n := s.statusCalls(); n != 0 {
		t.Errorf("status calls = %d, want none", n)
	}
	if s.errOut.Len() != 0 {
		t.Errorf("standard error = %q, want none", s.errOut.String())
	}
}

func TestCardsReconcileApply(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	out, err := s.reconcile("--apply", "--created-after", "2026-01-02")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.HasPrefix(out, "orphans 0, cancelled 2, skipped 2, failed 0\n") ||
		!strings.Contains(out, "cancelled PROJ-12: T-90: Gone\n") || !strings.Contains(out, "cancelled PROJ-15: M-91: Also gone\n") {
		t.Errorf("out = %q", out)
	}
	if got := s.errOut.String(); got != "cancelled PROJ-12: T-90: Gone\ncancelled PROJ-15: M-91: Also gone\n" {
		t.Errorf("progress = %q, want one line per orphan", got)
	}
	if n := s.statusCalls(); n != 2 {
		t.Errorf("status calls = %d, want 2", n)
	}
	searches := s.fk.Searches()
	if len(searches) != 1 || searches[0].CreatedAfter.Format("2006-01-02") != "2026-01-02" {
		t.Errorf("searches = %+v", searches)
	}
}

func TestCardsReconcileApplyNeedsScope(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	out, err := s.reconcile("--apply")
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "created-after") || out != "" {
		t.Errorf("out = %q, err = %v, want an error naming created-after", out, err)
	}
	if n := s.statusCalls(); n != 0 {
		t.Errorf("status calls = %d, want none", n)
	}
}

func TestCardsReconcileApplyNeedsCanceledStatus(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, "")
	out, err := s.reconcile("--apply", "--created-after", "2026-01-02")
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "canceled_status") || out != "" {
		t.Errorf("out = %q, err = %v, want an error naming canceled_status", out, err)
	}
	if n := s.statusCalls(); n != 0 {
		t.Errorf("status calls = %d, want none", n)
	}
}

func TestCardsReconcileApplyFailureExitsThree(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	s.fk.FailNext(fake.OpSetStatus, errors.New("boom"))
	out, err := s.reconcile("--apply", "--created-after", "2026-01-02")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want needs a human", err)
	}
	if !strings.HasPrefix(out, "orphans 0, cancelled 1, skipped 2, failed 1\n") || !strings.Contains(out, "failed PROJ-12: boom\n") {
		t.Errorf("out = %q, want the report", out)
	}
}

func TestCardsReconcileJSON(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	s.fk.SetOpenCards([]taskmanager.CardCandidate{
		{Key: "PROJ-12", URL: "https://example.atlassian.net/browse/PROJ-12", Summary: "T-90: Gone", Status: "To Do"},
		{Key: "PROJ-16", Summary: "[zz] T-91: Elsewhere", Status: "In Progress"},
	})
	var got cards.ReconcileReport
	s.mustJSON2(&got, "cards", "reconcile")
	if got.Orphans != 1 || got.Skipped != 1 || len(got.Items) != 2 {
		t.Fatalf("report = %+v", got)
	}
	orphan := cards.ReconcileItem{Outcome: cards.ReconcileOrphan, Key: "PROJ-12", URL: "https://example.atlassian.net/browse/PROJ-12", ID: "T-90", Summary: "T-90: Gone", Status: "To Do"}
	if got.Items[0] != orphan {
		t.Errorf("orphan = %+v, want %+v", got.Items[0], orphan)
	}
	skipped := cards.ReconcileItem{Outcome: cards.ReconcileSkipped, Key: "PROJ-16", ID: "T-91", Store: "zz", Summary: "[zz] T-91: Elsewhere", Status: "In Progress", Reason: "belongs to store zz"}
	if got.Items[1] != skipped {
		t.Errorf("skipped = %+v, want %+v", got.Items[1], skipped)
	}
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(s.out.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"store", "reason"} {
		if _, ok := raw.Items[0][k]; ok {
			t.Errorf("orphan carries %q, want it omitted when empty", k)
		}
		if _, ok := raw.Items[1][k]; !ok {
			t.Errorf("skipped item lacks %q", k)
		}
	}
}

func TestCardsReconcileMalformedDate(t *testing.T) {
	t.Parallel()
	for _, date := range []string{"2026-13-40", "01/02/2026"} {
		t.Run(date, func(t *testing.T) {
			t.Parallel()
			s := newCardsReconcileEnv(t, reconcileCanceled)
			out, err := s.reconcile("--created-after", date)
			if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "--created-after") || !strings.Contains(err.Error(), "YYYY-MM-DD") || out != "" {
				t.Errorf("out = %q, err = %v, want an error naming the flag and layout", out, err)
			}
			if got := len(s.fk.Searches()); got != 0 {
				t.Errorf("searches = %d, want none", got)
			}
		})
	}
}

func TestCardsReconcileNeedsLabels(t *testing.T) {
	t.Parallel()
	s := newCardsReconcileEnv(t, reconcileCanceled)
	s.fk.FailNext(fake.OpSearch, errors.New("task_manager.jira.labels must name at least one label"))
	out, err := s.reconcile()
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "labels") || out != "" {
		t.Errorf("out = %q, err = %v, want an error naming labels", out, err)
	}
}

func TestCardsReconcileWithoutProvider(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) {
		t.Error("the provider was built with task_manager.provider none")
		return nil, errors.New("unexpected")
	}
	err := b.execute(t.Context(), []string{"cards", "reconcile"})
	if err == nil || !strings.Contains(err.Error(), "task_manager.provider") || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("err = %v, want one naming task_manager.provider", err)
	}
}

func TestCardsReconcileLeavesAnotherProjectsCards(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	checkout := func(slug string) *planEnv {
		e := newPostgresCheckout(t, db, slug)
		writeFile(t, config.ProjectPath(e.rt.WorkDir), "storage:\n  driver: postgres\n  postgres:\n    project: "+slug+
			"\nembeddings:\n  provider: none\n"+jiraProject+reconcileCanceled)
		return e
	}
	theirs, own := checkout("theirs"), checkout("own")
	theirs.mustRun("db", "migrate")
	theirs.mustRun("init", "--no-harness")
	theirs.mustRun("initiative", "create", "Theirs")
	own.mustRun("init", "--no-harness")

	fk := fake.New()
	fk.SetOpenCards([]taskmanager.CardCandidate{
		{Key: "PROJ-1", Summary: "I-1: Theirs", Status: "To Do"},
		{Key: "PROJ-2", Summary: "T-90: Gone", Status: "To Do"},
	})
	b := newBuilder(own.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return fk, nil }
	s := &syncEnv{planEnv: own, b: b, fk: fk}

	out, err := s.reconcile("--apply", "--created-after", "2026-01-02")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if want := "orphans 0, cancelled 1, skipped 0, failed 0\ncancelled PROJ-2: T-90: Gone\n"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
	if n := s.statusCalls(); n != 1 {
		t.Errorf("status calls = %d, want only the own orphan's", n)
	}
}
