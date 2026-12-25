package plansync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/planmerge"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// The sides of a conflict that can be taken.
const (
	TakeTheirs = "theirs"
	TakeOurs   = "ours"
)

// ImportOptions changes what Import does. DryRun reports without writing.
// TakeTheirs and TakeOurs name resources in conflict by display ID, and All,
// empty or one of the sides, settles every other conflict. AllowStale imports
// files that are older than the last sync.
type ImportOptions struct {
	DryRun, AllowStale   bool
	TakeTheirs, TakeOurs []string
	All                  string
}

type takes struct {
	byRef map[string]string
	all   string
}

func (t takes) any() bool { return t.all != "" || len(t.byRef) > 0 }

func (t takes) of(ref string) string {
	if side, ok := t.byRef[ref]; ok && ref != "" {
		return side
	}
	return t.all
}

func (o ImportOptions) takes() (takes, error) {
	t := takes{byRef: map[string]string{}, all: o.All}
	if t.all != "" && t.all != TakeTheirs && t.all != TakeOurs {
		return takes{}, fmt.Errorf("%w: cannot take %q: want %s or %s", domain.ErrInvalid, t.all, TakeTheirs, TakeOurs)
	}
	for _, side := range []struct {
		name string
		ids  []string
	}{{TakeTheirs, o.TakeTheirs}, {TakeOurs, o.TakeOurs}} {
		for _, id := range side.ids {
			ref := strings.ToUpper(strings.TrimSpace(id))
			if was, ok := t.byRef[ref]; ok && was != side.name {
				return takes{}, fmt.Errorf("%w: %s cannot be taken from both sides", domain.ErrInvalid, ref)
			}
			t.byRef[ref] = side.name
		}
	}
	return t, nil
}

var errRollback = errors.New("rolled back")

// Import merges the plan files of dir into the project, matching resources by
// stable ID, moves the sync base to the files of everything that is settled and
// records the other clones' display IDs. It never writes a file. What it cannot
// merge is listed in the report's conflicts while everything else is applied.
// Stale files are refused as a whole without AllowStale, which the report says;
// a dry run still lists what they would change.
func Import(ctx context.Context, st store.Store, svc *service.Service, projectID int64, dir string, opts ImportOptions) (ImportReport, error) {
	report := ImportReport{Dir: dir, DryRun: opts.DryRun, Stale: []StaleStore{}}
	chosen, err := opts.takes()
	if err != nil {
		return report, err
	}
	im, err := readImport(projectID, dir)
	if err != nil {
		return report, err
	}
	behind, differ, err := im.behind(ctx, st)
	if err != nil {
		return report, err
	}
	if differ {
		report.Stale = behind
	}
	if len(report.Stale) > 0 && !opts.AllowStale {
		report.Refused = true
		if !opts.DryRun {
			return report, nil
		}
	}
	// Otherwise a counter only rises, as an export may have run since.
	accept := opts.AllowStale || len(behind) > 0 && !differ
	var refused map[fileID]bool
	if chosen.any() {
		// A refused delete is a conflict too, which only applying can tell.
		rehearsal, err := im.attempt(ctx, svc, takes{}, nil, true)
		if err != nil {
			return report, err
		}
		refused = rehearsal.refused
	}
	done, err := im.attempt(ctx, svc, chosen, refused, opts.DryRun)
	if err != nil {
		return report, err
	}
	report.Changes, report.Conflicts = done.changes, done.conflicts
	report.Unchanged, report.Notes = done.unchanged, done.notes
	if opts.DryRun {
		return report, nil
	}
	err = st.InTx(ctx, func(tx store.Store) error {
		rows, gone, err := im.seenCounters(ctx, tx, accept)
		if err != nil {
			return err
		}
		if err := tx.SaveSyncBase(ctx, projectID, append(rows, done.rows...)); err != nil {
			return err
		}
		if err := tx.DeleteSyncBase(ctx, projectID, append(gone, done.gone...)); err != nil {
			return err
		}
		numbers, err := localNumbers(ctx, tx, projectID)
		if err != nil {
			return err
		}
		return replaceOrigins(ctx, tx, projectID, im.ids, numbers)
	})
	if err != nil {
		return report, fmt.Errorf("the plan was imported but the sync base was not saved: %w; run import again to repair it", err)
	}
	return report, nil
}

// importer holds the files read from the plan directory.
type importer struct {
	projectID int64
	files     []planfile.File
	records   map[fileID]planfile.Record
	ids       []planfile.IDFile
	counters  map[string]int64
}

// behind returns the stores whose counter in the files is below the one seen,
// and then whether a resource file differs from the database.
func (im *importer) behind(ctx context.Context, st store.Store) (behind []StaleStore, differ bool, err error) {
	err = st.InTx(ctx, func(tx store.Store) error {
		rows, err := tx.ListSyncBase(ctx, im.projectID)
		if err != nil {
			return err
		}
		seen, _, err := counterRows(rows)
		if err != nil {
			return err
		}
		if behind = behindStores(seen, im.counters); len(behind) == 0 {
			return nil
		}
		c := &collector{ctx: ctx, st: tx, projectID: im.projectID}
		if err := c.collect(); err != nil {
			return err
		}
		differ = compareSides(c.plan.Files, im.files, rows).differ()
		return nil
	})
	return behind, differ, err
}

// seenCounters returns what records the counters of the imported files. accept
// takes them as they are, where otherwise a seen counter is never lowered.
func (im *importer) seenCounters(ctx context.Context, st store.Store, accept bool) ([]store.SyncBaseRow, []store.SyncBaseKey, error) {
	rows, err := st.ListSyncBase(ctx, im.projectID)
	if err != nil {
		return nil, nil, err
	}
	seen, _, err := counterRows(rows)
	if err != nil {
		return nil, nil, err
	}
	numbers := maps.Clone(im.counters)
	if !accept {
		for id, n := range seen {
			numbers[id] = max(n, numbers[id])
		}
	}
	saved, gone := seenChanges(storesOf(seen, im.counters), numbers, time.Now().UTC())
	return saved, gone, nil
}

func readImport(projectID int64, dir string) (*importer, error) {
	files, err := planfile.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	exists, err := planfile.Exists(dir)
	if err != nil {
		return nil, err
	}
	if !exists && len(files) == 0 {
		return nil, fmt.Errorf("%w: no plan files in %s: run \"%s plan export\" on the clone that has the plan, "+
			"or \"%s plan rebuild\" here when this database is empty", store.ErrNotFound, dir, names.Binary, names.Binary)
	}
	counters, err := planfile.ReadCounters(dir)
	if err != nil {
		return nil, err
	}
	im := &importer{projectID: projectID, files: files, records: map[fileID]planfile.Record{}, counters: counters}
	for _, f := range files {
		r, err := planfile.DecodeFile(f)
		if err != nil {
			return nil, err
		}
		if ids, ok := r.(planfile.IDFile); ok {
			im.ids = append(im.ids, ids)
			continue
		}
		im.records[fileID{f.Kind, f.Key}] = r
	}
	return im, nil
}

// attempted is the outcome of one pass of an import.
type attempted struct {
	changes   []Change
	conflicts []Conflict
	notes     []string
	unchanged int
	refused   map[fileID]bool
	rows      []store.SyncBaseRow
	gone      []store.SyncBaseKey
}

// attempt merges and applies in one transaction, which rollback undoes.
func (im *importer) attempt(ctx context.Context, svc *service.Service, chosen takes, refused map[fileID]bool, rollback bool) (attempted, error) {
	var out attempted
	err := svc.InTx(ctx, func(tx *service.Service) error {
		m, err := im.merge(ctx, tx.Store())
		if err != nil {
			return err
		}
		if err := m.take(chosen, refused); err != nil {
			return err
		}
		if err := m.resolve(); err != nil {
			return err
		}
		m.holdCycles(chosen)
		if err := m.checkTaken(chosen); err != nil {
			return err
		}
		res, err := tx.ApplyPlan(ctx, m.input())
		if err != nil {
			return err
		}
		out = m.outcome(res, rollback)
		if rollback {
			return errRollback
		}
		return nil
	})
	if err != nil && !errors.Is(err, errRollback) {
		return attempted{}, err
	}
	return out, nil
}

// merge merges every resource the database, the files or the sync base name.
func (im *importer) merge(ctx context.Context, st store.Store) (*merging, error) {
	c := &collector{ctx: ctx, st: st, projectID: im.projectID}
	if err := c.collect(); err != nil {
		return nil, err
	}
	rows, err := st.ListSyncBase(ctx, im.projectID)
	if err != nil {
		return nil, err
	}
	repos, err := st.ListRepositories(ctx, im.projectID)
	if err != nil {
		return nil, err
	}
	m := &merging{
		sides:     statusPlan{compareSides(c.plan.Files, im.files, rows)},
		byID:      map[fileID]*proposal{},
		repos:     map[string]bool{},
		repoNames: map[int64]string{},
		display:   map[fileID]string{},
		tasks:     map[string]fileID{},
	}
	for _, r := range repos {
		m.repos[r.Name] = true
		m.repoNames[r.ID] = r.Name
	}
	for _, e := range c.entries {
		m.display[fileID{e.Kind, e.StableID}] = e.Display
	}
	for _, id := range m.sides.order {
		p := &proposal{id: id, incoming: im.records[id]}
		if f, ok := m.sides.local[id]; ok {
			if p.local, err = planfile.DecodeFile(f); err != nil {
				return nil, err
			}
		}
		if text, ok := m.sides.base[id]; ok {
			if p.base, err = planfile.Decode(id.kind, []byte(text)); err != nil {
				return nil, fmt.Errorf("sync base of %s: %w", id.path(), err)
			}
		}
		m.byID[id] = p
		m.all = append(m.all, p)
		if id.kind == planfile.KindTask {
			if group := m.sides.oneOff(id); group != "" {
				m.tasks[group] = id
			}
		}
	}
	if err := m.checkReferences(); err != nil {
		return nil, err
	}
	for _, p := range m.all {
		m.propose(p)
	}
	return m, nil
}

// hidden returns the stable ID of the hidden initiative of a one-off's resource
// that is never named, or the empty string.
func (m *merging) hidden(id fileID) string {
	if id.kind == planfile.KindTask {
		return ""
	}
	return m.sides.oneOff(id)
}

// ref is the display ID a person knows the resource by.
func (m *merging) ref(id fileID) string {
	if m.hidden(id) != "" {
		return ""
	}
	return m.display[id]
}

func (m *merging) oneOffTask(id fileID) *OneOffTask {
	group := m.hidden(id)
	if group == "" {
		return nil
	}
	task, ok := m.tasks[group]
	if !ok {
		return &OneOffTask{Key: group, Title: "a one-off task"}
	}
	return &OneOffTask{Key: task.key, Ref: m.display[task], Title: m.sides.title(task, DirectionExport)}
}

func (m *merging) input() service.PlanApply {
	var in service.PlanApply
	for _, p := range m.all {
		if p.action == "" || p.blocker != nil {
			continue
		}
		in.Resources = append(in.Resources, service.PlanResource{
			Kind: p.id.kind, StableID: p.id.key, Action: p.action, Record: p.record, Fields: p.fields,
		})
	}
	return in
}

var changeActions = map[service.PlanAction]ChangeAction{
	service.PlanAdd: ActionAdd, service.PlanUpdate: ActionUpdate, service.PlanDelete: ActionDelete,
}

func (m *merging) outcome(res service.PlanApplyResult, rolledBack bool) attempted {
	out := attempted{refused: map[fileID]bool{}}
	refs := map[fileID]string{}
	applied := map[fileID]bool{}
	for _, a := range res.Applied {
		id := fileID{a.Kind, a.StableID}
		applied[id] = true
		ref := m.ref(id)
		// The ID an add gets is not kept when it is rolled back.
		if ref == "" && m.hidden(id) == "" && (!rolledBack || a.Action != service.PlanAdd) {
			ref = a.Ref
		}
		refs[id] = ref
		p := m.byID[id]
		c := Change{
			Kind: id.kind, Key: id.key, Ref: ref, Title: m.sides.title(id, DirectionImport),
			Action: changeActions[a.Action], OneOff: m.oneOffTask(id),
		}
		if a.Action == service.PlanUpdate {
			c.Fields = slices.Clone(p.fields)
		}
		out.changes = append(out.changes, c)
	}
	for _, r := range res.Refused {
		id := fileID{r.Kind, r.StableID}
		out.refused[id] = true
		out.conflicts = append(out.conflicts, Conflict{
			Kind: id.kind, Key: id.key, Ref: m.ref(id), Title: m.sides.title(id, DirectionExport),
			Reason: ConflictDeleteRefused, Detail: r.Reason, OneOff: m.oneOffTask(id),
		})
	}

	waiting := map[*proposal]int{}
	dropped := 0
	for _, p := range m.all {
		if p.blocker != nil {
			waiting[p.blocker]++
		}
		if p.dropped {
			dropped++
		}
	}
	now := time.Now().UTC()
	for _, p := range m.all {
		if p.reason != "" {
			out.conflicts = append(out.conflicts, Conflict{
				Kind: p.id.kind, Key: p.id.key, Ref: m.ref(p.id), Title: m.sides.title(p.id, DirectionExport),
				Reason: p.reason, Detail: m.detail(p, waiting[p]), Fields: p.clashes, OneOff: m.oneOffTask(p.id),
			})
		}
		if p.cycle != nil {
			out.conflicts = append(out.conflicts, m.cycleConflict(p, refs))
		}
		if p.reason != "" || p.cycle != nil {
			continue
		}
		if p.blocker != nil || p.action != "" && !applied[p.id] {
			continue
		}
		if p.action == "" && !p.dropped && (p.local != nil || p.incoming != nil) && m.hidden(p.id) == "" {
			out.unchanged++
		}
		base, hasBase := m.sides.base[p.id]
		file, hasFile := m.sides.disk[p.id]
		switch {
		case hasFile && (!hasBase || base != string(file.Data)):
			out.rows = append(out.rows, store.SyncBaseRow{Kind: baseKind(p.id.kind), Key: p.id.key, Content: string(file.Data), SyncedAt: now})
		case !hasFile && hasBase:
			out.gone = append(out.gone, store.SyncBaseKey{Kind: baseKind(p.id.kind), Key: p.id.key})
		}
	}

	for _, r := range res.Renamed {
		id := fileID{r.Kind, r.StableID}
		if m.hidden(id) != "" {
			continue
		}
		what := refs[id]
		if what == "" {
			what = m.ref(id)
		}
		if what == "" {
			what = fmt.Sprintf("%q", m.sides.title(id, DirectionImport))
		}
		out.notes = append(out.notes, fmt.Sprintf("the slug %q of %s %s was taken, so it is now %q", r.From, r.Kind, what, r.To))
	}
	if dropped > 0 {
		out.notes = append(out.notes, fmt.Sprintf(
			"incoming changes that need something kept deleted here were left out (%d); %s plan export removes them from the files",
			dropped, names.Binary))
	}
	return out
}

func (m *merging) detail(p *proposal, waiting int) string {
	var parts []string
	if p.reason == ConflictUnboundRepository {
		if r, ok := p.incoming.(planfile.Milestone); ok {
			parts = append(parts, fmt.Sprintf("bind the repository %q to this project, then import again", r.Repository))
		}
	}
	if p.incompleteTheirs {
		parts = append(parts, "the incoming task has no description or acceptance criteria, so fix the plan file or take ours")
	}
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("changes that depend on this wait for it (%d)", waiting))
	}
	return strings.Join(parts, "; ")
}

// cycleConflict reports a held back depends_on change. refs holds the IDs of
// what was applied, which a new milestone has no other of.
func (m *merging) cycleConflict(p *proposal, refs map[fileID]string) Conflict {
	ref := func(id fileID) string { return cmp.Or(refs[id], m.ref(id)) }
	var path []string
	for _, key := range append(slices.Clone(p.cycle), p.cycle[0]) {
		id := fileID{planfile.KindMilestone, key}
		path = append(path, cmp.Or(ref(id), fmt.Sprintf("%q", m.sides.title(id, DirectionImport))))
	}
	detail := "cycle " + strings.Join(path, " -> ")
	if p.forced {
		detail += "; remove the other dependency first, then import again"
	}
	return Conflict{
		Kind: p.id.kind, Key: p.id.key, Ref: ref(p.id), Title: m.sides.title(p.id, DirectionExport),
		Reason: ConflictDependencyCycle, Detail: detail, OneOff: m.oneOffTask(p.id),
		Fields: []FieldConflict{{
			Field:    fieldDependsOn,
			Local:    strings.Join(slices.Sorted(slices.Values(dependsOn(p.local))), "\n"),
			Incoming: strings.Join(slices.Sorted(slices.Values(dependsOn(p.incoming))), "\n"),
		}},
	}
}

func fieldConflicts(in []planmerge.FieldConflict) []FieldConflict {
	var out []FieldConflict
	for _, f := range in {
		out = append(out, FieldConflict(f))
	}
	return out
}
