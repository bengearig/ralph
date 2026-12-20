package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

// syncEnv is a jira project with I-1 > M-1 > T-1 and I-2, whose cards a sync
// creates.
type syncEnv struct {
	*planEnv
	b  *builder
	fk *fake.Provider
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	e := newProjectEnv(t, jiraProject+"  card_kinds: [initiative, milestone, task]\n")
	fk := fake.New()
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return fk, nil }
	s := &syncEnv{planEnv: e, b: b, fk: fk}
	s.mustRun("initiative", "create", "Alpha")
	s.mustRun("initiative", "create", "Beta")
	s.mustRun("milestone", "create", "I-1", "First")
	s.mustRun("task", "create", "M-1", "Do it", "--description", "d", "--criteria", "c")
	return s
}

// exec runs args on a fresh builder, so flags do not carry over.
func (s *syncEnv) exec(args []string) error {
	b := newBuilder(s.rt)
	b.cardProvider = s.b.cardProvider
	return b.execute(s.t.Context(), args)
}

func (s *syncEnv) sync(args ...string) (string, error) {
	s.t.Helper()
	s.out.Reset()
	s.errOut.Reset()
	err := s.exec(append([]string{"cards", "sync"}, args...))
	return s.out.String(), err
}

func (s *syncEnv) mustSync(args ...string) string {
	s.t.Helper()
	out, err := s.sync(args...)
	if err != nil {
		s.t.Fatalf("cards sync %v: %v", args, err)
	}
	return out
}

func TestCardsSyncCreatesAndReports(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	out := s.mustSync()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[0] != "created 4, updated 0, in sync 0, skipped 0, failed 0" {
		t.Errorf("summary = %q", lines[0])
	}
	for _, id := range []string{"I-1", "M-1", "T-1", "I-2"} {
		prefix := "created " + id + " -> "
		found := false
		for _, l := range lines[1:] {
			if rest, ok := strings.CutPrefix(l, prefix); ok {
				found = true
				if key, url, ok := strings.Cut(rest, " "); !ok || key == "" || !strings.HasSuffix(url, "/browse/"+key) {
					t.Errorf("line %q lacks the key and URL", l)
				}
			}
		}
		if !found {
			t.Errorf("no created line for %s in %q", id, out)
		}
	}
	creates := 0
	for _, c := range s.fk.Calls() {
		if c.Op == fake.OpCreate {
			creates++
		}
	}
	if creates != 4 {
		t.Errorf("creates = %d, want 4", creates)
	}
	if again := s.mustSync(); again != "created 0, updated 0, in sync 4, skipped 0, failed 0\n" {
		t.Errorf("second sync = %q", again)
	}
}

func TestCardsSyncJSON(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	var got cards.SyncReport
	s.mustJSON2(&got, "cards", "sync")
	if got.Created != 4 || got.InSync != 0 || got.Failed != 0 || len(got.Items) != 4 {
		t.Fatalf("report = %+v", got)
	}
	for _, it := range got.Items {
		if it.Outcome != cards.ResultCreated || it.Key == "" || it.URL == "" {
			t.Errorf("item = %+v", it)
		}
	}
}

func (s *syncEnv) mustJSON2(into any, args ...string) {
	s.t.Helper()
	s.out.Reset()
	if err := s.exec(append(args, "--json")); err != nil {
		s.t.Fatalf("%v: %v", args, err)
	}
	if err := json.Unmarshal(s.out.Bytes(), into); err != nil {
		s.t.Fatalf("%v: invalid JSON %q: %v", args, s.out.String(), err)
	}
}

func TestCardsSyncVerboseListsInSync(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.mustSync()

	quiet := s.mustSync()
	if quiet != "created 0, updated 0, in sync 4, skipped 0, failed 0\n" {
		t.Errorf("text = %q, want only the summary", quiet)
	}
	var js cards.SyncReport
	s.mustJSON2(&js, "cards", "sync")
	if js.InSync != 4 || len(js.Items) != 0 {
		t.Errorf("json = %+v, want the count and no items", js)
	}

	verbose := s.mustSync("--verbose")
	if !strings.Contains(verbose, "\nin sync T-1 -> ") || strings.Count(verbose, "in sync ") != 5 {
		t.Errorf("verbose text = %q", verbose)
	}
	if progress := s.errOut.String(); strings.Count(progress, "in sync ") != 4 {
		t.Errorf("progress = %q, want one line per item", progress)
	}
	s.mustJSON2(&js, "cards", "sync", "--verbose")
	if len(js.Items) != 4 || js.Items[0].Outcome != cards.ResultInSync {
		t.Errorf("verbose json = %+v", js)
	}
}

func TestCardsSyncProgressOnlyWhenVerbose(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.mustSync()
	if s.errOut.Len() != 0 {
		t.Errorf("standard error = %q, want none", s.errOut.String())
	}
}

func TestCardsSyncFailureExitsThree(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.fk.FailNext(fake.OpCreate, errors.New("boom"))
	out, err := s.sync()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want needs a human", err)
	}
	if !strings.HasPrefix(out, "created 1, updated 0, in sync 0, skipped 0, failed 3\n") || !strings.Contains(out, "failed I-1: ") || !strings.Contains(out, "boom") {
		t.Errorf("out = %q, want the report", out)
	}
}

func TestCardsSyncOneInitiative(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	if out := s.mustSync("--initiative", "I-2"); !strings.HasPrefix(out, "created 1, ") || !strings.Contains(out, "created I-2 -> ") {
		t.Errorf("out = %q", out)
	}
	if out := s.mustSync("--initiative", "I-1"); !strings.HasPrefix(out, "created 3, ") {
		t.Errorf("out = %q", out)
	}
	_, err := s.sync("--initiative", "I-9")
	if err == nil || !strings.Contains(err.Error(), "I-9") {
		t.Errorf("err = %v, want one naming I-9", err)
	}
}

func TestCardsSyncArchived(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.mustRun("initiative", "archive", "I-2", "--promote", "none")
	_, err := s.sync("--initiative", "I-2")
	if err == nil || !strings.Contains(err.Error(), "I-2 is archived") || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("err = %v, want an archived error", err)
	}
	if out := s.mustSync("--initiative", "I-2", "--include-archived"); !strings.HasPrefix(out, "created 1, ") {
		t.Errorf("out = %q", out)
	}
	if out := s.mustSync(); !strings.HasPrefix(out, "created 3, ") {
		t.Errorf("without archived: %q", out)
	}
}

func TestCardsSyncWithoutProviderFails(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) {
		t.Error("the provider was built with task_manager.provider none")
		return nil, errors.New("unexpected")
	}
	err := b.execute(t.Context(), []string{"cards", "sync"})
	if err == nil || !strings.Contains(err.Error(), "task_manager.provider") || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("err = %v, want one naming task_manager.provider", err)
	}
}

func TestCardsSyncPreflightFailureIsAnError(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.fk.FailNext(fake.OpPreflight, errors.New("no such project"))
	out, err := s.sync()
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "no such project") || out != "" {
		t.Errorf("out = %q, err = %v", out, err)
	}
	if got := len(s.fk.Calls()); got != 0 {
		t.Errorf("provider calls = %d, want none", got)
	}
}
