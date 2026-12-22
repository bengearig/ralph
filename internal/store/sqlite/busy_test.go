package sqlite

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const busyMessage = "the database is busy: another process is writing to it; try again"

// openPair opens one new database twice. Each store has its own connection
// pool, so SQLite locks them against each other as it does two processes.
func openPair(t *testing.T, second ...Option) (a, b *Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ralph.db")
	a = openStore(t, path)
	b, err := Open(t.Context(), path, append([]Option{WithoutSync()}, second...)...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return a, b
}

func assertBusy(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrBusy) || !strings.Contains(err.Error(), busyMessage) {
		t.Errorf("%s: err = %v, want store.ErrBusy saying %q", what, err, busyMessage)
	}
}

func TestTwoStoresOneFileSeeEachOthersWrites(t *testing.T) {
	t.Parallel()
	a, b := openPair(t)
	ctx := t.Context()
	p := domain.Project{Slug: "proj", Name: "Project"}
	if err := a.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if got, err := b.GetProject(ctx, p.ID); err != nil || got.Slug != p.Slug {
		t.Fatalf("second store reads %q, %v, want %q", got.Slug, err, p.Slug)
	}
	i := domain.Initiative{ProjectID: p.ID, Slug: "init", Title: "Initiative"}
	if err := b.CreateInitiative(ctx, &i); err != nil {
		t.Fatal(err)
	}
	m := createMilestone(t, a, i.ID, "m", 1)

	const each = 20
	stores := []*Store{a, b}
	created := make([][]domain.Task, len(stores))
	var wg sync.WaitGroup
	for n, s := range stores {
		wg.Go(func() {
			for k := range each {
				task := domain.Task{MilestoneID: m.ID, Title: fmt.Sprintf("task %d-%d", n, k), Status: domain.StatusProposed, Position: k + 1}
				if err := s.CreateTask(ctx, &task); err != nil {
					t.Errorf("CreateTask: %v", err)
					return
				}
				created[n] = append(created[n], task)
			}
		})
	}
	wg.Wait()

	titles := map[int64]string{}
	for _, tasks := range created {
		var last int64
		for _, task := range tasks {
			if task.ID <= last {
				t.Errorf("ID %d follows %d, want increasing", task.ID, last)
			}
			last = task.ID
			titles[task.ID] = task.Title
		}
	}
	if len(titles) != each*len(stores) {
		t.Fatalf("%d distinct IDs, want %d", len(titles), each*len(stores))
	}
	for _, s := range stores {
		got, err := s.ListTasks(ctx, store.TaskFilter{ProjectID: p.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(titles) {
			t.Fatalf("listed %d tasks, want %d", len(got), len(titles))
		}
		for _, task := range got {
			if task.Title != titles[task.ID] {
				t.Errorf("task %d = %q, want %q", task.ID, task.Title, titles[task.ID])
			}
		}
	}
}

func TestBusyWriteReturnsErrBusy(t *testing.T) {
	t.Parallel()
	a, b := openPair(t, WithBusyTimeout(20*time.Millisecond))
	ctx := t.Context()
	p := domain.Project{Slug: "waiting", Name: "Waiting"}

	err := a.InTx(ctx, func(tx store.Store) error {
		if _, err := tx.SetMetaIfAbsent(ctx, "holder", "a"); err != nil {
			return err
		}
		assertBusy(t, "plain statement", b.CreateProject(ctx, &p))
		_, err := b.SetMetaIfAbsent(ctx, "other", "b")
		assertBusy(t, "transaction", err)
		var key string
		assertBusy(t, "returning row", b.q.QueryRowContext(ctx,
			`INSERT INTO store_meta (key, value) VALUES ('row', 'b') RETURNING key`).Scan(&key))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CreateProject(ctx, &p); err != nil {
		t.Fatalf("CreateProject after the commit: %v", err)
	}
	if _, err := b.SetMetaIfAbsent(ctx, "other", "b"); err != nil {
		t.Fatalf("SetMetaIfAbsent after the commit: %v", err)
	}
}

func TestOpenTakesNoWriteLock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	a := openStore(t, path)
	ctx := t.Context()
	committed := domain.Project{Slug: "committed", Name: "Committed"}
	if err := a.CreateProject(ctx, &committed); err != nil {
		t.Fatal(err)
	}
	err := a.InTx(ctx, func(tx store.Store) error {
		pending := domain.Project{Slug: "pending", Name: "Pending"}
		if err := tx.CreateProject(ctx, &pending); err != nil {
			return err
		}
		b, err := Open(ctx, path, WithoutSync(), WithBusyTimeout(0))
		if err != nil {
			t.Errorf("Open while another store writes: %v", err)
			return nil
		}
		defer func() { _ = b.Close() }()
		if got, err := b.ListProjects(ctx); err != nil || len(got) != 1 || got[0].Slug != committed.Slug {
			t.Errorf("listed %+v, %v, want the committed project only", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBusyMessageUnchangedForOtherErrors(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	ctx := t.Context()
	first := domain.Project{Slug: "proj", Name: "Project"}
	if err := s.CreateProject(ctx, &first); err != nil {
		t.Fatal(err)
	}
	again := domain.Project{Slug: "proj", Name: "Project"}
	err := s.CreateProject(ctx, &again)
	if !errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrBusy) {
		t.Fatalf("err = %v, want store.ErrConflict only", err)
	}
	if want := `creating project "proj": conflict`; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}

	const insert = `INSERT INTO store_meta (key, value) VALUES ('k', NULL)`
	_, direct := s.db.ExecContext(ctx, insert)
	_, mapped := s.q.ExecContext(ctx, insert)
	if direct == nil || mapped == nil || mapped.Error() != direct.Error() {
		t.Errorf("err = %v, want the driver's %v", mapped, direct)
	}
}

func TestReadsNotBlockedByWriter(t *testing.T) {
	t.Parallel()
	a, b := openPair(t, WithBusyTimeout(0))
	ctx := t.Context()
	committed := domain.Project{Slug: "committed", Name: "Committed"}
	if err := a.CreateProject(ctx, &committed); err != nil {
		t.Fatal(err)
	}
	err := a.InTx(ctx, func(tx store.Store) error {
		pending := domain.Project{Slug: "pending", Name: "Pending"}
		if err := tx.CreateProject(ctx, &pending); err != nil {
			return err
		}
		if got, err := b.GetProject(ctx, committed.ID); err != nil || got.Slug != committed.Slug {
			t.Errorf("read %q, %v, want %q", got.Slug, err, committed.Slug)
		}
		if got, err := b.ListProjects(ctx); err != nil || len(got) != 1 {
			t.Errorf("listed %+v, %v, want the committed project only", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.ListProjects(ctx); err != nil || len(got) != 2 {
		t.Errorf("after the commit listed %+v, %v, want both projects", got, err)
	}
}
