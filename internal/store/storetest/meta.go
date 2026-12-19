package storetest

import (
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

var metaCases = []Case{
	{
		Name:   "get-an-absent-key-gives-not-found",
		Covers: []string{"GetMeta"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetMeta(t.Context(), unique("storetest.absent"))
			wantErr(t, "GetMeta", err, store.ErrNotFound)
		},
	},
	{
		Name:   "set-if-absent-keeps-the-first-value",
		Covers: []string{"SetMetaIfAbsent", "GetMeta"},
		Run: func(t *testing.T, st store.Store) {
			key := unique("storetest.key")
			kept, err := st.SetMetaIfAbsent(t.Context(), key, "first")
			noErr(t, "SetMetaIfAbsent first", err)
			if kept != "first" {
				t.Fatalf("kept = %q, want %q", kept, "first")
			}

			kept, err = st.SetMetaIfAbsent(t.Context(), key, "second")
			noErr(t, "SetMetaIfAbsent second", err)
			if kept != "first" {
				t.Fatalf("kept = %q after a second set, want %q", kept, "first")
			}

			got, err := st.GetMeta(t.Context(), key)
			noErr(t, "GetMeta", err)
			if got != "first" {
				t.Fatalf("GetMeta = %q, want %q", got, "first")
			}
		},
	},
	{
		Name:   "keys-are-independent",
		Covers: []string{"SetMetaIfAbsent", "GetMeta"},
		Run: func(t *testing.T, st store.Store) {
			a, b := unique("storetest.a"), unique("storetest.b")
			_, err := st.SetMetaIfAbsent(t.Context(), a, "alpha")
			noErr(t, "SetMetaIfAbsent a", err)
			kept, err := st.SetMetaIfAbsent(t.Context(), b, "beta")
			noErr(t, "SetMetaIfAbsent b", err)
			if kept != "beta" {
				t.Fatalf("kept = %q, want %q", kept, "beta")
			}
			got, err := st.GetMeta(t.Context(), a)
			noErr(t, "GetMeta a", err)
			if got != "alpha" {
				t.Fatalf("GetMeta a = %q, want %q", got, "alpha")
			}
		},
	},
	{
		Name:   "concurrent-set-if-absent-agree-on-one-value",
		Covers: []string{"SetMetaIfAbsent", "GetMeta"},
		Run: func(t *testing.T, st store.Store) {
			key := unique("storetest.race")
			const writers = 4
			kept := make([]string, writers)
			errs := make([]error, writers)
			var wg sync.WaitGroup
			for n := range writers {
				wg.Go(func() {
					kept[n], errs[n] = st.SetMetaIfAbsent(t.Context(), key, unique("value"))
				})
			}
			wg.Wait()

			got, err := st.GetMeta(t.Context(), key)
			noErr(t, "GetMeta", err)
			for n := range writers {
				noErr(t, "SetMetaIfAbsent", errs[n])
				if kept[n] != got {
					t.Errorf("writer %d was told %q, the kept value is %q", n, kept[n], got)
				}
			}
		},
	},
}
