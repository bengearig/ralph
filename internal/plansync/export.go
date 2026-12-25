package plansync

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// ExportOptions changes what Export does. DryRun reports without writing and
// Force replaces files that hold changes the database has not imported, or that
// are older than the last sync.
// GenerateStoreID replaces store.GenerateStoreID when set.
type ExportOptions struct {
	DryRun, Force   bool
	GenerateStoreID func() (string, error)
}

// The reasons a file is not replaced by Export.
const (
	ReasonChanged = "changed in the files"
	ReasonNew     = "new in the files"
	ReasonRemoved = "removed from the files"
)

// ExportSet counts files and names their keys by kind.
type ExportSet struct {
	Count int                        `json:"count"`
	Keys  map[planfile.Kind][]string `json:"keys"`
}

func (s *ExportSet) add(k planfile.Kind, key string) {
	if s.Keys == nil {
		s.Keys = map[planfile.Kind][]string{}
	}
	s.Keys[k] = append(s.Keys[k], key)
	s.Count++
}

// Paths returns the paths of the files, relative to the plan directory, in
// layout order.
func (s ExportSet) Paths() []string {
	var out []string
	for _, k := range planfile.Kinds() {
		keys := slices.Clone(s.Keys[k])
		slices.Sort(keys)
		for _, key := range keys {
			out = append(out, k.Dir()+"/"+key+".md")
		}
	}
	return out
}

// Unimported is a file that holds a change the database has not imported.
type Unimported struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ExportReport says what Export did, or with DryRun or Refused what it would do.
type ExportReport struct {
	Dir        string       `json:"dir"`
	DryRun     bool         `json:"dry_run"`
	Refused    bool         `json:"refused"`
	Added      ExportSet    `json:"added"`
	Changed    ExportSet    `json:"changed"`
	Removed    ExportSet    `json:"removed"`
	Unchanged  ExportSet    `json:"unchanged"`
	Unimported []Unimported `json:"unimported"`
	// Stale lists the stores whose exports the files lack, when the files differ.
	Stale []StaleStore `json:"stale"`
	// CounterWritten is whether this store's counter file was written.
	CounterWritten bool `json:"-"`
}

// baseKind returns the name of the kind in the sync base.
func baseKind(k planfile.Kind) string {
	if k == planfile.KindNote {
		return "task_note"
	}
	return string(k)
}

type fileID struct {
	kind planfile.Kind
	key  string
}

func (id fileID) path() string { return id.kind.Dir() + "/" + id.key + ".md" }

// sides holds the resource files of the database, the plan directory and the
// sync base, and every file they name, in layout order.
type sides struct {
	local, disk map[fileID]planfile.File
	base        map[fileID]string
	order       []fileID
}

func compareSides(local, disk []planfile.File, baseRows []store.SyncBaseRow) sides {
	s := sides{local: map[fileID]planfile.File{}, disk: map[fileID]planfile.File{}, base: map[fileID]string{}}
	ids := map[fileID]bool{}
	for _, side := range []struct {
		files []planfile.File
		into  map[fileID]planfile.File
	}{{local, s.local}, {disk, s.disk}} {
		for _, f := range side.files {
			if f.Kind != planfile.KindIDs {
				side.into[fileID{f.Kind, f.Key}] = f
				ids[fileID{f.Kind, f.Key}] = true
			}
		}
	}
	for _, r := range baseRows {
		if isCounterKind(r.Kind) {
			continue
		}
		k := planfile.Kind(r.Kind)
		if r.Kind == "task_note" {
			k = planfile.KindNote
		}
		s.base[fileID{k, r.Key}] = r.Content
		ids[fileID{k, r.Key}] = true
	}
	for id := range ids {
		s.order = append(s.order, id)
	}
	slices.SortFunc(s.order, func(a, b fileID) int {
		return cmp.Or(cmp.Compare(kindIndex(a.kind), kindIndex(b.kind)), cmp.Compare(a.key, b.key))
	})
	return s
}

// SyncBase is the record of what the last export or import left in the plan
// files, and of the export counters.
type SyncBase interface {
	Rows(ctx context.Context) ([]store.SyncBaseRow, error)
	// Update saves rows and deletes gone, all or nothing.
	Update(ctx context.Context, rows []store.SyncBaseRow, gone []store.SyncBaseKey) error
}

// StoreSyncBase is the sync base of the project in st.
func StoreSyncBase(st store.Store, projectID int64) SyncBase {
	return storeSyncBase{st: st, projectID: projectID}
}

type storeSyncBase struct {
	st        store.Store
	projectID int64
}

func (b storeSyncBase) Rows(ctx context.Context) ([]store.SyncBaseRow, error) {
	return b.st.ListSyncBase(ctx, b.projectID)
}

func (b storeSyncBase) Update(ctx context.Context, rows []store.SyncBaseRow, gone []store.SyncBaseKey) error {
	return b.st.InTx(ctx, func(tx store.Store) error {
		if err := tx.SaveSyncBase(ctx, b.projectID, rows); err != nil {
			return err
		}
		return tx.DeleteSyncBase(ctx, b.projectID, gone)
	})
}

// Files returns the plan files of the project, as Collect does, first giving
// the store an identifier that is not in taken when it has none. A nil generate
// means store.GenerateStoreID.
func Files(ctx context.Context, st store.Store, projectID int64, generate func() (string, error),
	taken map[string]bool,
) (planfile.Plan, error) {
	if _, err := store.EnsureFreeStoreID(ctx, st, generate, taken); err != nil {
		return planfile.Plan{}, fmt.Errorf("this store has no identifier to name its ID file: %w", err)
	}
	return Collect(ctx, st, projectID)
}

// Export is ExportFrom for the project in st, which holds the sync base too.
// The store gets its identifier when it has none, even for a dry run.
func Export(ctx context.Context, st store.Store, projectID int64, dir string, opts ExportOptions) (ExportReport, error) {
	produce := func(ctx context.Context, taken map[string]bool) (planfile.Plan, error) {
		return Files(ctx, st, projectID, opts.GenerateStoreID, taken)
	}
	return ExportFrom(ctx, produce, StoreSyncBase(st, projectID), dir, opts)
}

// ExportFrom writes the plan that produce returns into dir. A resource file is
// replaced only when it still holds what base records, so a change made in the
// files and not imported is never lost without Force. This clone's ID file is
// always written; other ID files are left alone. produce is given the
// identifiers that name an ID file in dir, and opts.GenerateStoreID is not used.
// Stale files are not replaced either without Force, and this store's counter is
// raised when a resource file is.
// A nil base is for a plan that is never imported from the files: they are
// replaced and removed without those checks, no counter is read or written, and
// nothing is recorded.
func ExportFrom(ctx context.Context, produce func(context.Context, map[string]bool) (planfile.Plan, error),
	base SyncBase, dir string, opts ExportOptions,
) (ExportReport, error) {
	report := ExportReport{Dir: dir, DryRun: opts.DryRun, Stale: []StaleStore{}}
	onDisk, err := planfile.ReadDir(dir)
	if err != nil {
		return report, err
	}
	var counters map[string]int64
	if base != nil {
		if counters, err = planfile.ReadCounters(dir); err != nil {
			return report, err
		}
	}
	plan, err := produce(ctx, idFileKeys(onDisk))
	if err != nil {
		return report, err
	}
	var baseRows []store.SyncBaseRow
	if base != nil {
		if baseRows, err = base.Rows(ctx); err != nil {
			return report, err
		}
	}

	var own *planfile.File
	for _, f := range plan.Files {
		if f.Kind == planfile.KindIDs {
			own = &f
		}
	}
	all := compareSides(plan.Files, onDisk, baseRows)
	seen, issued, err := counterRows(baseRows)
	if err != nil {
		return report, err
	}
	behind := behindStores(seen, counters)
	differ := all.differ()
	if differ {
		report.Stale = behind
	}
	if len(report.Stale) > 0 && !opts.Force {
		report.Refused = true
		return report, nil
	}

	var final []planfile.File
	var staleBase []store.SyncBaseKey
	for _, id := range all.order {
		l, hasL := all.local[id]
		f, hasF := all.disk[id]
		b, hasB := all.base[id]
		fEqB := hasF && hasB && string(f.Data) == b
		fEqL := hasF && hasL && bytes.Equal(f.Data, l.Data)

		var reason string
		switch {
		case !hasF && !hasL:
			staleBase = append(staleBase, store.SyncBaseKey{Kind: baseKind(id.kind), Key: id.key})
			continue
		case fEqL:
			report.Unchanged.add(id.kind, id.key)
			final = append(final, f)
			continue
		case base == nil:
		case hasF && !hasB:
			reason = ReasonNew
		case hasF && !fEqB:
			reason = ReasonChanged
		case !hasF && hasB:
			reason = ReasonRemoved
		}
		if reason != "" {
			report.Unimported = append(report.Unimported, Unimported{Path: id.path(), Reason: reason})
			if !opts.Force {
				if hasF {
					final = append(final, f)
				}
				continue
			}
		}
		switch {
		case !hasL:
			report.Removed.add(id.kind, id.key)
		case hasF:
			report.Changed.add(id.kind, id.key)
			final = append(final, l)
		default:
			report.Added.add(id.kind, id.key)
			final = append(final, l)
		}
	}

	if len(report.Unimported) > 0 && !opts.Force {
		report.Refused = true
		report.Added, report.Changed, report.Removed = ExportSet{}, ExportSet{}, ExportSet{}
		return report, nil
	}
	resourcesMove := report.Added.Count+report.Changed.Count+report.Removed.Count > 0
	if own != nil {
		var cur []byte
		for _, f := range onDisk {
			if f.Kind == planfile.KindIDs && f.Key == own.Key {
				cur = f.Data
			}
		}
		switch {
		case cur == nil:
			report.Added.add(own.Kind, own.Key)
		case !bytes.Equal(cur, own.Data):
			report.Changed.add(own.Kind, own.Key)
		default:
			report.Unchanged.add(own.Kind, own.Key)
		}
		final = append(final, *own)
	}
	if opts.DryRun {
		return report, nil
	}

	now := time.Now().UTC()
	var rows []store.SyncBaseRow
	var gone []store.SyncBaseKey
	if base != nil && own != nil {
		id := own.Key
		high := max(issued[id], seen[id], counters[id])
		n := high
		// An import of stale files leaves seen below issued, and the number
		// last issued must not then name other files.
		if resourcesMove || high == 0 || seen[id] < issued[id] {
			n++
		}
		// Before the files, so that no failure leaves them changed under an old number.
		if n != counters[id] {
			if err := planfile.WriteCounter(dir, id, n); err != nil {
				return report, err
			}
			report.CounterWritten = true
		}
		rows = append(rows, counterRow(kindCounterIssued, id, n, now), counterRow(kindCounterSeen, id, n, now))
		if opts.Force || len(behind) > 0 && !differ {
			others := slices.DeleteFunc(storesOf(seen, counters), func(s string) bool { return s == id })
			accepted, dropped := seenChanges(others, counters, now)
			rows, gone = append(rows, accepted...), append(gone, dropped...)
		}
	}
	if _, err := planfile.WriteDir(dir, final); err != nil {
		return report, err
	}
	if base == nil {
		return report, nil
	}
	for _, f := range final {
		if f.Kind != planfile.KindIDs {
			rows = append(rows, store.SyncBaseRow{Kind: baseKind(f.Kind), Key: f.Key, Content: string(f.Data), SyncedAt: now})
		}
	}
	gone = append(gone, staleBase...)
	for k, keys := range report.Removed.Keys {
		for _, key := range keys {
			gone = append(gone, store.SyncBaseKey{Kind: baseKind(k), Key: key})
		}
	}
	if err := base.Update(ctx, rows, gone); err != nil {
		return report, fmt.Errorf("the plan files were written but the sync base was not saved: %w; run export again to repair it", err)
	}
	return report, nil
}

// idFileKeys returns the store identifiers that name an ID file.
func idFileKeys(files []planfile.File) map[string]bool {
	keys := map[string]bool{}
	for _, f := range files {
		if f.Kind == planfile.KindIDs {
			keys[f.Key] = true
		}
	}
	return keys
}

func kindIndex(k planfile.Kind) int {
	return slices.Index(planfile.Kinds(), k)
}
