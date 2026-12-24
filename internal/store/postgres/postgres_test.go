package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/store"
)

func TestConnectionSettings(t *testing.T) {
	t.Parallel()
	_, server, schema := migratedStore(t)
	sep := "?"
	if strings.Contains(server, "?") {
		sep = "&"
	}
	s := openStore(t, server+sep+"lock_timeout=1s&search_path=public&HNSW.Iterative_Scan=off&Lock_Timeout=2s&pool_max_conns=1"+
		"&default_transaction_isolation=serializable", schema)
	for setting, want := range map[string]string{
		"lock_timeout":                  "5s",
		"hnsw.iterative_scan":           "relaxed_order",
		"search_path":                   `"` + schema + `", public`,
		"default_transaction_isolation": "read committed",
	} {
		var got string
		if err := s.q.QueryRow(t.Context(), `SELECT current_setting($1)`, setting).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", setting, got, err, want)
		}
	}
	if got := s.pool.Config().MaxConns; got != minMaxConns {
		t.Errorf("MaxConns = %d, want %d", got, minMaxConns)
	}
}

func TestPoolIsNeverSmallerThanTwo(t *testing.T) {
	t.Parallel()
	s, err := connect(t.Context(), "postgres://localhost/db", WithMaxConns(1))
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Close()
	if got := s.pool.Config().MaxConns; got != minMaxConns {
		t.Errorf("MaxConns = %d, want %d", got, minMaxConns)
	}
}

func TestSchemaNameIsChecked(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", strings.Repeat("s", maxIdentifierBytes+1), "a\x00b"} {
		if _, err := connect(t.Context(), "postgres://localhost/db", WithSchema(name)); err == nil || !strings.Contains(err.Error(), "schema name") {
			t.Errorf("schema %q: err = %v", name, err)
		}
	}
}

func TestInTxCommitsAndRollsBack(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	if err := s.inTx(ctx, func(tx *Store) error { return setMeta(t, tx, "kept") }); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("failure")
	err := s.inTx(ctx, func(tx *Store) error {
		if err := setMeta(t, tx, "dropped"); err != nil {
			return err
		}
		return tx.inTx(ctx, func(inner *Store) error {
			if inner != tx {
				t.Error("a nested call did not join the transaction")
			}
			if err := setMeta(t, inner, "dropped too"); err != nil {
				return err
			}
			return failure
		})
	})
	if !errors.Is(err, failure) {
		t.Errorf("err = %v, want the function's", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not propagate")
			}
		}()
		_ = s.inTx(ctx, func(tx *Store) error {
			_ = setMeta(t, tx, "panicked")
			panic("boom")
		})
	}()
	// A rolled back transaction must have released the lock and its connection.
	if err := s.inTx(ctx, func(tx *Store) error { return setMeta(t, tx, "later") }); err != nil {
		t.Fatal(err)
	}
	if got, want := metaKeys(t, s), []string{"kept", "later"}; !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestInTxRollsBackWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	err := s.inTx(ctx, func(tx *Store) error {
		if err := setMeta(t, tx, "dropped"); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if err := s.inTx(t.Context(), func(*Store) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := metaKeys(t, s); len(got) != 0 {
		t.Errorf("keys = %v, want none", got)
	}
}

func TestCloseInsideATransactionIsAnError(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	err := s.inTx(t.Context(), func(tx *Store) error { return tx.Close() })
	if err == nil || !strings.Contains(err.Error(), "inside a transaction") {
		t.Errorf("err = %v", err)
	}
}

func TestASecondWriterGivesUpWithErrBusy(t *testing.T) {
	t.Parallel()
	const timeout = 200 * time.Millisecond
	a, url, schema := migratedStore(t)
	b := openStore(t, url, schema, WithLockTimeout(timeout))
	ctx := t.Context()
	err := a.inTx(ctx, func(tx *Store) error {
		if err := setMeta(t, tx, "first"); err != nil {
			return err
		}
		start := time.Now()
		err := b.inTx(ctx, func(*Store) error {
			t.Error("the second writer ran while the first held the lock")
			return nil
		})
		if waited := time.Since(start); waited < timeout {
			t.Errorf("gave up after %s, want at least %s", waited, timeout)
		}
		if !errors.Is(err, store.ErrBusy) || !strings.Contains(err.Error(), store.ErrBusy.Error()) {
			t.Errorf("err = %v, want store.ErrBusy", err)
		}
		if got := metaKeys(t, b); len(got) != 0 {
			t.Errorf("a read outside a transaction sees %v before the commit", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.inTx(ctx, func(tx *Store) error { return setMeta(t, tx, "second") }); err != nil {
		t.Errorf("after the first committed: %v", err)
	}
}

func TestASecondWriterWaitsForTheFirst(t *testing.T) {
	t.Parallel()
	a, url, schema := migratedStore(t)
	b := openStore(t, url, schema, WithLockTimeout(time.Minute))
	ctx := t.Context()
	done := make(chan error, 1)
	var seen []string
	err := a.inTx(ctx, func(tx *Store) error {
		if err := setMeta(t, tx, "first"); err != nil {
			return err
		}
		go func() {
			done <- b.inTx(ctx, func(second *Store) error {
				seen = metaKeys(t, second)
				return nil
			})
		}()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		deadline := time.After(30 * time.Second)
		for count(t, tx, `SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND (classid::bigint << 32 | objid::bigint) = hashtextextended($1, 0)`, writeLockKey(schema)) == 0 {
			select {
			case err := <-done:
				return errors.Join(errors.New("the second writer did not wait"), err)
			case <-deadline:
				return errors.New("the second writer never asked for the lock")
			case <-tick.C:
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if want := []string{"first"}; !slices.Equal(seen, want) {
		t.Errorf("the second writer read %v, want %v", seen, want)
	}
}

func TestAConflictInASavepointLeavesTheTransactionUsable(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	if err := setMeta(t, s, "taken"); err != nil {
		t.Fatal(err)
	}
	orphan := func(st *Store) error {
		_, err := st.q.Exec(ctx, `INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES ('n', 99, 'NOTE', '', '')`)
		return mapError(err, "adding a note", false)
	}
	err := s.inTx(ctx, func(tx *Store) error {
		err := tx.savepoint(ctx, func(sp *Store) error { return setMeta(t, sp, "taken") })
		if !errors.Is(err, store.ErrConflict) {
			t.Errorf("duplicate: err = %v, want store.ErrConflict", err)
		}
		if err := tx.savepoint(ctx, orphan); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("missing parent: err = %v, want store.ErrNotFound", err)
		}
		return tx.savepoint(ctx, func(sp *Store) error { return setMeta(t, sp, "retried") })
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.savepoint(ctx, func(st *Store) error {
		if st != s {
			t.Error("outside a transaction the savepoint did not run directly")
		}
		return setMeta(t, st, "direct")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := metaKeys(t, s), []string{"direct", "retried", "taken"}; !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestASwallowedFailureDoesNotCommit(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	if err := setMeta(t, s, "taken"); err != nil {
		t.Fatal(err)
	}
	err := s.inTx(t.Context(), func(tx *Store) error {
		_ = setMeta(t, tx, "taken")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "committing transaction") {
		t.Errorf("err = %v, want the commit to fail", err)
	}
}
