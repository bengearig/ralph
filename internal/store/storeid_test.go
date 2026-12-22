package store_test

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

const testStoreIDAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func TestGenerateStoreID(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 200 {
		id, err := store.GenerateStoreID()
		if err != nil {
			t.Fatal(err)
		}
		if len(id) != 3 {
			t.Fatalf("id %q has length %d", id, len(id))
		}
		for _, c := range id {
			if !strings.ContainsRune(testStoreIDAlphabet, c) {
				t.Fatalf("id %q has character %q outside the alphabet", id, c)
			}
		}
		seen[id] = true
	}
	if len(seen) < 20 {
		t.Errorf("only %d distinct values in 200", len(seen))
	}
}

func TestStoreIDNotCreatedByRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	if _, err := store.StoreID(ctx, s); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("StoreID error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetMeta(ctx, store.StoreIDMetaKey); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetMeta error = %v, want ErrNotFound", err)
	}
}

func TestEnsureStoreIDIsStable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	first, err := store.EnsureStoreID(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if first == "" {
		t.Fatal("empty identifier")
	}
	second, err := store.EnsureStoreID(ctx, s)
	if err != nil || second != first {
		t.Errorf("second = %q, %v; want %q", second, err, first)
	}
	read, err := store.StoreID(ctx, s)
	if err != nil || read != first {
		t.Errorf("StoreID = %q, %v; want %q", read, err, first)
	}
	meta, err := s.GetMeta(ctx, store.StoreIDMetaKey)
	if err != nil || meta != first {
		t.Errorf("GetMeta = %q, %v; want %q", meta, err, first)
	}
}

func TestEnsureStoreIDRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ralph.db")
	handles := []store.Store{openProjectStore(t, path), openProjectStore(t, path)}
	const workers = 8
	ids := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i], errs[i] = store.EnsureStoreID(ctx, handles[i%len(handles)])
		}()
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if ids[i] == "" || ids[i] != ids[0] {
			t.Errorf("worker %d got %q, worker 0 got %q", i, ids[i], ids[0])
		}
	}
}

func TestEnsureStoreIDRollsBackWithTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	boom := errors.New("boom")
	err := s.InTx(ctx, func(tx store.Store) error {
		if _, err := store.EnsureStoreID(ctx, tx); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx error = %v, want boom", err)
	}
	if _, err := store.StoreID(ctx, s); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("StoreID after rollback = %v, want ErrNotFound", err)
	}
	id, err := store.EnsureStoreID(ctx, s)
	if err != nil || id == "" {
		t.Errorf("EnsureStoreID = %q, %v", id, err)
	}
}

func TestEnsureFreeStoreID(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	taken := map[string]bool{"aaa": true, "bbb": true}
	for _, tc := range []struct {
		name      string
		stored    string
		generated []string
		genErr    error
		want      string
		wantErr   string
		wantCalls int
	}{
		{name: "first free", generated: []string{"aaa", "bbb", "ccc", "ddd"}, want: "ccc", wantCalls: 3},
		{name: "stored and taken", stored: "aaa", generated: []string{"ccc"}, want: "aaa"},
		{name: "all taken", generated: []string{"aaa"}, wantErr: "no free store identifier", wantCalls: 100},
		{name: "generator error", genErr: boom, wantErr: "boom", wantCalls: 1},
		{name: "generator error after taken", generated: []string{"aaa"}, genErr: boom, wantErr: "boom", wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := newProjectStore(t)
			if tc.stored != "" {
				if _, err := s.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, tc.stored); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			// The last value repeats, unless genErr follows the values.
			generate := func() (string, error) {
				calls++
				if calls > len(tc.generated) && tc.genErr != nil {
					return "", tc.genErr
				}
				return tc.generated[min(calls, len(tc.generated))-1], nil
			}

			got, err := store.EnsureFreeStoreID(ctx, s, generate, taken)

			if calls != tc.wantCalls {
				t.Errorf("generator called %d times, want %d", calls, tc.wantCalls)
			}
			kept, keptErr := store.StoreID(ctx, s)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != "" {
					t.Errorf("EnsureFreeStoreID = %q, %v; want an error with %q", got, err, tc.wantErr)
				}
				if tc.genErr != nil && !errors.Is(err, tc.genErr) {
					t.Errorf("error = %v, want %v", err, tc.genErr)
				}
				if !errors.Is(keptErr, store.ErrNotFound) {
					t.Errorf("StoreID = %q, %v; want nothing stored", kept, keptErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("EnsureFreeStoreID = %q, %v; want %q", got, err, tc.want)
			}
			if keptErr != nil || kept != tc.want {
				t.Errorf("StoreID = %q, %v; want %q", kept, keptErr, tc.want)
			}
		})
	}
}

func TestEnsureStoreIDAvoiding(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name           string
		stored         string
		taken          []string
		takenErr       error
		nilTaken       bool
		generated      []string
		want           string
		wantCalls      int
		wantTakenCalls int
	}{
		{name: "stored reads nothing", stored: "aaa", generated: []string{"ccc"}, want: "aaa"},
		{name: "taken skipped", taken: []string{"aaa"}, generated: []string{"aaa", "bbb"}, want: "bbb", wantCalls: 2, wantTakenCalls: 1},
		{name: "taken error", takenErr: boom, generated: []string{"ccc"}, wantTakenCalls: 1},
		{name: "nil taken", nilTaken: true, generated: []string{"aaa"}, want: "aaa", wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := newProjectStore(t)
			if tc.stored != "" {
				if _, err := s.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, tc.stored); err != nil {
					t.Fatal(err)
				}
			}
			calls, takenCalls := 0, 0
			generate := func() (string, error) {
				calls++
				return tc.generated[min(calls, len(tc.generated))-1], nil
			}
			taken := func() (map[string]bool, error) {
				takenCalls++
				ids := map[string]bool{}
				for _, id := range tc.taken {
					ids[id] = true
				}
				return ids, tc.takenErr
			}
			if tc.nilTaken {
				taken = nil
			}

			got, err := store.EnsureStoreIDAvoiding(ctx, s, generate, taken)

			if calls != tc.wantCalls || takenCalls != tc.wantTakenCalls {
				t.Errorf("generator, taken called %d, %d times; want %d, %d", calls, takenCalls, tc.wantCalls, tc.wantTakenCalls)
			}
			kept, keptErr := store.StoreID(ctx, s)
			if tc.takenErr != nil {
				if !errors.Is(err, tc.takenErr) || got != "" {
					t.Errorf("EnsureStoreIDAvoiding = %q, %v; want %v", got, err, tc.takenErr)
				}
				if !errors.Is(keptErr, store.ErrNotFound) {
					t.Errorf("StoreID = %q, %v; want nothing stored", kept, keptErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("EnsureStoreIDAvoiding = %q, %v; want %q", got, err, tc.want)
			}
			if keptErr != nil || kept != tc.want {
				t.Errorf("StoreID = %q, %v; want %q", kept, keptErr, tc.want)
			}
		})
	}
}
