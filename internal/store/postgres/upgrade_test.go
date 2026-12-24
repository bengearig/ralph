package postgres

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

func TestUpgradeWaitsForWritersOnlyWithChangesToMake(t *testing.T) {
	t.Parallel()
	url, schema := postgrestest.Schema(t)
	if _, err := Upgrade(t.Context(), url, []int{3}, false, migrateOptions(schema)...); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, url, schema)
	short := testOptions(schema, WithLockTimeout(100*time.Millisecond))
	err := s.inTx(t.Context(), func(*Store) error {
		same, err := Upgrade(t.Context(), url, []int{3, 3}, false, short...)
		if err != nil || len(same.Applied)+len(same.Created)+len(same.Dropped) != 0 {
			t.Errorf("with nothing to do: %+v, %v", same, err)
		}
		changed, err := Upgrade(t.Context(), url, []int{4}, false, short...)
		if !errors.Is(err, store.ErrBusy) || len(changed.Created)+len(changed.Dropped) != 0 {
			t.Errorf("with a change to make: %+v, %v, want store.ErrBusy", changed, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeKeepsTheMigrationsWhenAnIndexFails(t *testing.T) {
	t.Parallel()
	url, schema := postgrestest.Schema(t)
	// pgvector indexes at most 2000 dimensions.
	done, err := Upgrade(t.Context(), url, []int{3, 2001}, false, migrateOptions(schema)...)
	if err == nil || !strings.Contains(err.Error(), "updating the vector indexes") {
		t.Fatalf("err = %v", err)
	}
	if want := migrationNames(embeddedMigrations(t)); !slices.Equal(done.Applied, want) || len(done.Created) != 0 {
		t.Errorf("changes = %+v, want the migrations alone", done)
	}
	s := openStore(t, url, schema)
	if got := count(t, s, `SELECT COUNT(*) FROM pg_indexes WHERE schemaname = $1 AND indexname LIKE 'chunks_embedding%'`, schema); got != 0 {
		t.Errorf("%d vector indexes left by the failed step", got)
	}
}
