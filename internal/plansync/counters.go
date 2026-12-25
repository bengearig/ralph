package plansync

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// The kinds of the sync base rows that hold export counters, keyed by store
// identifier. They are not resources.
const (
	// kindCounterSeen is the highest counter of a store that the database has seen.
	kindCounterSeen = "counter_seen"
	// kindCounterIssued is the highest counter this store has written.
	kindCounterIssued = "counter_issued"
)

func isCounterKind(kind string) bool { return kind == kindCounterSeen || kind == kindCounterIssued }

func counterRows(rows []store.SyncBaseRow) (seen, issued map[string]int64, err error) {
	seen, issued = map[string]int64{}, map[string]int64{}
	for _, r := range rows {
		if !isCounterKind(r.Kind) {
			continue
		}
		n, err := strconv.ParseInt(r.Content, 10, 64)
		if err != nil {
			return nil, nil, fmt.Errorf("sync base: %s of store %s: %w", r.Kind, r.Key, err)
		}
		if r.Kind == kindCounterSeen {
			seen[r.Key] = n
		} else {
			issued[r.Key] = n
		}
	}
	return seen, issued, nil
}

func counterRow(kind, storeID string, n int64, at time.Time) store.SyncBaseRow {
	return store.SyncBaseRow{Kind: kind, Key: storeID, Content: strconv.FormatInt(n, 10), SyncedAt: at}
}

// seenChanges returns what sets the seen counter of each of the stores to the
// one in the files, removing the row of a store that has none there.
func seenChanges(stores []string, files map[string]int64, at time.Time) (rows []store.SyncBaseRow, gone []store.SyncBaseKey) {
	for _, id := range stores {
		if n := files[id]; n > 0 {
			rows = append(rows, counterRow(kindCounterSeen, id, n, at))
		} else {
			gone = append(gone, store.SyncBaseKey{Kind: kindCounterSeen, Key: id})
		}
	}
	return rows, gone
}

// storesOf returns the stores that either map names, sorted.
func storesOf(seen, files map[string]int64) []string {
	all := maps.Clone(seen)
	maps.Copy(all, files)
	return slices.Sorted(maps.Keys(all))
}

// StaleStore is a store whose counter in the plan files is below the one the
// database has seen, so the files lack an export of it.
type StaleStore struct {
	Store    string `json:"store"`
	Files    int64  `json:"files"`
	Database int64  `json:"database"`
}

// behindStores returns the stores whose counter in the files is below the seen
// one. The files are stale only if a resource file also differs.
func behindStores(seen, files map[string]int64) []StaleStore {
	out := []StaleStore{}
	for _, id := range slices.Sorted(maps.Keys(seen)) {
		if files[id] < seen[id] {
			out = append(out, StaleStore{Store: id, Files: files[id], Database: seen[id]})
		}
	}
	return out
}

// differ reports whether a resource file differs between the database and the
// plan directory.
func (s sides) differ() bool {
	return !maps.EqualFunc(s.local, s.disk, func(a, b planfile.File) bool { return bytes.Equal(a.Data, b.Data) })
}

// StaleNotice says that the plan files are stale, for which stores, and what to
// do; override names the way to go on regardless.
func StaleNotice(stale []StaleStore, override string) string {
	var b strings.Builder
	b.WriteString("the plan files are older than the last sync:")
	for _, s := range stale {
		fmt.Fprintf(&b, "\n  store %s: the files are at export %d, the database has seen %d", s.Store, s.Files, s.Database)
	}
	fmt.Fprintf(&b, "\nupdate the checkout (pull, or merge the branch with the newer plan), or %s", override)
	return b.String()
}
