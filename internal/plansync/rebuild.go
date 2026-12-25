package plansync

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// RebuildOptions changes what Rebuild does. DryRun checks the files and the
// target without writing. GenerateStoreID replaces store.GenerateStoreID when
// set.
type RebuildOptions struct {
	DryRun          bool
	GenerateStoreID func() (string, error)
}

// The ways a rebuilt plan can differ from the files it was built from.
const (
	ReasonDiffers = "differs after the rebuild"
	ReasonLost    = "missing after the rebuild"
	ReasonExtra   = "added by the rebuild"
)

// RebuildDifference is a file the rebuilt database does not reproduce.
type RebuildDifference struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// RebuildReport says what Rebuild loaded, or with DryRun would load. OK is false
// when verification failed, and then nothing was written.
type RebuildReport struct {
	Dir         string                `json:"dir"`
	DryRun      bool                  `json:"dry_run"`
	Counts      map[planfile.Kind]int `json:"counts"`
	Warnings    []string              `json:"warnings"`
	Differences []RebuildDifference   `json:"differences"`
	OK          bool                  `json:"ok"`
}

var errNotReproduced = errors.New("the rebuilt plan differs from the files")

// Rebuild loads the plan files of dir into the project, which must hold no plan.
// Where files of one scope share a slug, the earliest resource keeps it and the
// others are loaded with a suffix, with a warning; the next export writes it.
// Files whose dependencies form a cycle are refused. The load is verified by
// collecting it again and comparing it with the files; a difference rolls it
// back and is listed in the report. It emits no events, creates no search chunks,
// sets the sync base to the files and counters read and records the other clones' display
// IDs. It also deletes the card records that outlived their resource, and warns
// of the cards they name.
//
// primaryRepositoryID only marks the primary repository in errors: a milestone
// of the primary repository names none.
func Rebuild(ctx context.Context, st store.Store, projectID, primaryRepositoryID int64, dir string, opts RebuildOptions) (RebuildReport, error) {
	report := RebuildReport{Dir: dir, DryRun: opts.DryRun, Warnings: []string{}, Differences: []RebuildDifference{}}
	files, err := planfile.ReadDir(dir)
	if err != nil {
		return report, err
	}
	if len(files) == 0 {
		return report, fmt.Errorf("no plan files in %s: %w", dir, store.ErrNotFound)
	}
	counters, err := planfile.ReadCounters(dir)
	if err != nil {
		return report, err
	}
	recs, err := decodePlan(files)
	if err != nil {
		return report, err
	}
	repos, err := st.ListRepositories(ctx, projectID)
	if err != nil {
		return report, err
	}
	renames := recs.renameSlugs()
	expected, err := reencoded(files, renames)
	if err != nil {
		return report, err
	}
	chosen := recs.chooseIDFile()
	numbers, err := recs.number(chosen)
	if err != nil {
		return report, err
	}
	b := snapshotBuilder{recs: recs, numbers: numbers, repos: repos, primaryID: primaryRepositoryID}
	snap, err := b.build(projectID)
	if err != nil {
		return report, err
	}
	if err := projectWritable(ctx, st, projectID); err != nil {
		return report, err
	}
	if err := store.CheckRestoreTarget(ctx, st, projectID); err != nil {
		return report, err
	}

	ownID, err := store.StoreID(ctx, st)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return report, err
	}
	report.Counts = recs.counts()
	report.Warnings = rebuildWarnings(recs, chosen, ownID, snap.Tasks)
	if opts.DryRun {
		restorer, err := asRestorer(st)
		if err != nil {
			return report, err
		}
		orphans, err := restorer.ListOrphanCards(ctx, projectID)
		if err != nil {
			return report, err
		}
		report.Warnings = append(report.Warnings, renameWarnings(renames)...)
		report.Warnings = append(report.Warnings, orphanWarnings(orphans, "would remove")...)
		report.OK = true
		return report, nil
	}

	report.OK = true
	var orphans []taskmanager.Record
	err = st.InTx(ctx, func(tx store.Store) error {
		// Again, as it may have been archived since.
		if err := projectWritable(ctx, tx, projectID); err != nil {
			return err
		}
		restorer, err := asRestorer(tx)
		if err != nil {
			return err
		}
		storeID, err := store.EnsureFreeStoreID(ctx, tx, opts.GenerateStoreID, idFileKeys(files))
		if err != nil {
			return err
		}
		if orphans, err = restorer.ListOrphanCards(ctx, projectID); err != nil {
			return err
		}
		if err := restorer.RestorePlan(ctx, snap); err != nil {
			return err
		}
		if err := replaceSyncBase(ctx, tx, projectID, storeID, files, counters); err != nil {
			return err
		}
		if err := replaceOrigins(ctx, tx, projectID, recs.ids, numbers.ids); err != nil {
			return err
		}
		rebuilt, err := Collect(ctx, tx, projectID)
		if err != nil {
			return fmt.Errorf("verifying the rebuilt plan: %w", err)
		}
		if diffs := compareFiles(expected, rebuilt.Files); len(diffs) > 0 {
			report.Differences = diffs
			return errNotReproduced
		}
		return nil
	})
	if errors.Is(err, errNotReproduced) {
		report.OK = false
		return report, nil
	}
	if err != nil {
		report.OK = false
		return report, err
	}
	report.Warnings = append(report.Warnings, renameWarnings(renames)...)
	report.Warnings = append(report.Warnings, orphanWarnings(orphans, "removed")...)
	return report, nil
}

func asRestorer(st store.Store) (store.Restorer, error) {
	r, ok := st.(store.Restorer)
	if !ok {
		return nil, errors.New("this store cannot restore a plan")
	}
	return r, nil
}

// orphanWarnings names the cards of the leftover records. Only a task is named
// by number: an initiative or milestone number may be that of a hidden one.
func orphanWarnings(orphans []taskmanager.Record, verb string) []string {
	var out []string
	for _, r := range orphans {
		if r.Key == "" {
			continue
		}
		owner := "a deleted " + string(r.Kind)
		if r.Kind == domain.KindTask {
			owner = domain.FormatID(r.Kind, r.EntityID)
		}
		out = append(out, fmt.Sprintf("%s the leftover %s card %s of %s; close it in the tracker if it is still open",
			verb, r.Provider, r.Key, owner))
	}
	return out
}

// replaceSyncBase makes the sync base hold exactly the resource files and the
// seen counters of the files. The issued counter of the store never goes down.
func replaceSyncBase(ctx context.Context, st store.Store, projectID int64, storeID string,
	files []planfile.File, counters map[string]int64,
) error {
	old, err := st.ListSyncBase(ctx, projectID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var rows []store.SyncBaseRow
	kept := map[store.SyncBaseKey]bool{}
	for _, f := range files {
		if f.Kind == planfile.KindIDs {
			continue
		}
		rows = append(rows, store.SyncBaseRow{Kind: baseKind(f.Kind), Key: f.Key, Content: string(f.Data), SyncedAt: now})
		kept[store.SyncBaseKey{Kind: baseKind(f.Kind), Key: f.Key}] = true
	}
	seen, issued, err := counterRows(old)
	if err != nil {
		return err
	}
	accepted, gone := seenChanges(storesOf(seen, counters), counters, now)
	rows = append(rows, accepted...)
	if n := counters[storeID]; n > 0 {
		rows = append(rows, counterRow(kindCounterIssued, storeID, max(n, issued[storeID]), now))
	}
	for _, r := range old {
		if k := (store.SyncBaseKey{Kind: r.Kind, Key: r.Key}); !kept[k] && !isCounterKind(r.Kind) {
			gone = append(gone, k)
		}
	}
	if err := st.DeleteSyncBase(ctx, projectID, gone); err != nil {
		return err
	}
	return st.SaveSyncBase(ctx, projectID, rows)
}

// compareFiles lists the resource files that read and rebuilt do not share byte
// for byte, in layout order. ID files are per clone and are not compared.
func compareFiles(read, rebuilt []planfile.File) []RebuildDifference {
	got := map[fileID][]byte{}
	for _, f := range rebuilt {
		if f.Kind != planfile.KindIDs {
			got[fileID{f.Kind, f.Key}] = f.Data
		}
	}
	var out []RebuildDifference
	for _, f := range read {
		if f.Kind == planfile.KindIDs {
			continue
		}
		id := fileID{f.Kind, f.Key}
		data, found := got[id]
		switch {
		case !found:
			out = append(out, RebuildDifference{Path: f.Path, Reason: ReasonLost})
		case !bytes.Equal(data, f.Data):
			out = append(out, RebuildDifference{Path: f.Path, Reason: ReasonDiffers})
		}
		delete(got, id)
	}
	for _, f := range rebuilt {
		if _, extra := got[fileID{f.Kind, f.Key}]; extra {
			out = append(out, RebuildDifference{Path: f.Path, Reason: ReasonExtra})
		}
	}
	return out
}

func rebuildWarnings(recs planRecords, chosen *planfile.IDFile, ownID string, tasks []domain.Task) []string {
	out := []string{}
	for _, f := range recs.ids {
		if f.Store == ownID {
			continue
		}
		w := pathOf(f) + " is the ID file of another clone"
		if chosen != nil && f.Store == chosen.Store {
			w += "; the display IDs are taken from it"
		}
		out = append(out, w)
	}
	byID := slices.SortedFunc(slices.Values(tasks), func(a, b domain.Task) int { return cmp.Compare(a.ID, b.ID) })
	for _, t := range byID {
		if t.Status == domain.StatusInProgress {
			out = append(out, domain.FormatID(domain.KindTask, t.ID)+
				" is IN_PROGRESS; it stays IN_PROGRESS, and the loop that held it is not running here")
		}
	}
	return out
}

// planRecords holds the decoded files, each kind in key order.
type planRecords struct {
	initiatives []planfile.Initiative
	milestones  []planfile.Milestone
	tasks       []planfile.Task
	notes       []planfile.Note
	documents   []planfile.Document
	cards       []planfile.Card
	sources     []planfile.Source
	ids         []planfile.IDFile
}

func decodePlan(files []planfile.File) (planRecords, error) {
	var p planRecords
	for _, f := range files {
		r, err := planfile.DecodeFile(f)
		if err != nil {
			return planRecords{}, err
		}
		switch v := r.(type) {
		case planfile.Initiative:
			p.initiatives = append(p.initiatives, v)
		case planfile.Milestone:
			p.milestones = append(p.milestones, v)
		case planfile.Task:
			p.tasks = append(p.tasks, v)
		case planfile.Note:
			p.notes = append(p.notes, v)
		case planfile.Document:
			p.documents = append(p.documents, v)
		case planfile.Card:
			p.cards = append(p.cards, v)
		case planfile.Source:
			p.sources = append(p.sources, v)
		case planfile.IDFile:
			p.ids = append(p.ids, v)
		default:
			return planRecords{}, fmt.Errorf("%s: %w: cannot load %T", f.Path, planfile.ErrInvalid, r)
		}
	}
	return p, nil
}

func (p planRecords) counts() map[planfile.Kind]int {
	return map[planfile.Kind]int{
		planfile.KindInitiative: len(p.initiatives),
		planfile.KindMilestone:  len(p.milestones),
		planfile.KindTask:       len(p.tasks),
		planfile.KindNote:       len(p.notes),
		planfile.KindDocument:   len(p.documents),
		planfile.KindCard:       len(p.cards),
		planfile.KindSource:     len(p.sources),
	}
}

// numberedKind is a kind of resource with display IDs.
type numberedKind struct {
	file   planfile.Kind
	domain domain.Kind
	table  string
}

var numberedKinds = []numberedKind{
	{planfile.KindInitiative, domain.KindInitiative, "initiatives"},
	{planfile.KindMilestone, domain.KindMilestone, "milestones"},
	{planfile.KindTask, domain.KindTask, "tasks"},
	{planfile.KindNote, domain.KindNote, "task_notes"},
	{planfile.KindDocument, domain.KindDocument, "documents"},
}

type created struct {
	stableID string
	at       time.Time
}

func (p planRecords) resources(k planfile.Kind) []created {
	var out []created
	switch k {
	case planfile.KindInitiative:
		for _, r := range p.initiatives {
			out = append(out, created{r.StableID, r.CreatedAt.Time})
		}
	case planfile.KindMilestone:
		for _, r := range p.milestones {
			out = append(out, created{r.StableID, r.CreatedAt.Time})
		}
	case planfile.KindTask:
		for _, r := range p.tasks {
			out = append(out, created{r.StableID, r.CreatedAt.Time})
		}
	case planfile.KindNote:
		for _, r := range p.notes {
			out = append(out, created{r.StableID, r.CreatedAt.Time})
		}
	case planfile.KindDocument:
		for _, r := range p.documents {
			out = append(out, created{r.StableID, r.CreatedAt.Time})
		}
	}
	return out
}

// chooseIDFile returns the ID file that covers the most resources, the one with
// the smallest store identifier among equals, or nil when there is none.
func (p planRecords) chooseIDFile() *planfile.IDFile {
	present := map[planfile.Kind]map[string]bool{}
	for _, k := range numberedKinds {
		present[k.file] = map[string]bool{}
		for _, r := range p.resources(k.file) {
			present[k.file][r.stableID] = true
		}
	}
	var best *planfile.IDFile
	most := -1
	for _, f := range p.ids {
		covered := map[string]bool{}
		for _, e := range f.Entries {
			if present[e.Kind][e.StableID] {
				covered[string(e.Kind)+"/"+e.StableID] = true
			}
		}
		if len(covered) > most || (len(covered) == most && f.Store < best.Store) {
			best, most = &f, len(covered)
		}
	}
	return best
}

// numbering is the display numbers of every resource by kind and stable ID, and
// the highest number used per table.
type numbering struct {
	ids     map[planfile.Kind]map[string]int64
	highest map[string]int64
}

// number gives each resource the number chosen has for it, and numbers the rest
// after the highest of their kind there, by creation time and then stable ID.
func (p planRecords) number(chosen *planfile.IDFile) (numbering, error) {
	n := numbering{ids: map[planfile.Kind]map[string]int64{}, highest: map[string]int64{}}
	for _, k := range numberedKinds {
		given, highest, err := idEntries(chosen, k)
		if err != nil {
			return numbering{}, err
		}
		ids := map[string]int64{}
		var rest []created
		for _, r := range p.resources(k.file) {
			if num, ok := given[r.stableID]; ok {
				ids[r.stableID] = num
			} else {
				rest = append(rest, r)
			}
		}
		slices.SortFunc(rest, func(a, b created) int {
			return cmp.Or(a.at.Compare(b.at), strings.Compare(a.stableID, b.stableID))
		})
		for _, r := range rest {
			highest++
			ids[r.stableID] = highest
		}
		n.ids[k.file], n.highest[k.table] = ids, highest
	}
	return n, nil
}

// idEntries returns the numbers f holds for the kind and the highest of them.
// Its errors name no initiative or milestone number, which may be a hidden one.
func idEntries(f *planfile.IDFile, k numberedKind) (map[string]int64, int64, error) {
	given := map[string]int64{}
	if f == nil {
		return given, 0, nil
	}
	used := map[int64]string{}
	var highest int64
	for _, e := range f.Entries {
		if e.Kind != k.file {
			continue
		}
		num, err := domain.ParseID(k.domain, e.Display)
		if err != nil || !strings.HasPrefix(e.Display, k.domain.Prefix()+"-") {
			return nil, 0, fmt.Errorf("%s: %w: the %s entry for %s does not hold a %s-<number> ID",
				pathOf(*f), planfile.ErrInvalid, k.file, e.StableID, k.domain.Prefix())
		}
		if first, dup := used[num]; dup {
			shown := ""
			if k.file != planfile.KindInitiative && k.file != planfile.KindMilestone {
				shown = " " + e.Display
			}
			return nil, 0, fmt.Errorf("%s: %w: two %s entries have the same number%s: %s and %s",
				pathOf(*f), planfile.ErrInvalid, k.file, shown, first, e.StableID)
		}
		if _, dup := given[e.StableID]; dup {
			return nil, 0, fmt.Errorf("%s: %w: two %s entries for %s", pathOf(*f), planfile.ErrInvalid, k.file, e.StableID)
		}
		used[num], given[e.StableID] = e.StableID, num
		highest = max(highest, num)
	}
	return given, highest, nil
}

func pathOf(r planfile.Record) string { return r.Path("") }

type snapshotBuilder struct {
	recs      planRecords
	numbers   numbering
	repos     []domain.Repository
	primaryID int64
}

func (b snapshotBuilder) ref(r planfile.Record, field string, kind planfile.Kind, stableID string) (int64, error) {
	id, ok := b.numbers.ids[kind][stableID]
	if !ok {
		return 0, fmt.Errorf("%s: %w: %s %s is not in the plan files", pathOf(r), ErrUnresolved, field, stableID)
	}
	return id, nil
}

func (b snapshotBuilder) optionalRef(r planfile.Record, field, stableID string) (*int64, error) {
	if stableID == "" {
		return nil, nil
	}
	id, err := b.ref(r, field, planfile.KindInitiative, stableID)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (b snapshotBuilder) repository(m planfile.Milestone) (*int64, error) {
	if m.Repository == "" {
		return nil, nil
	}
	var bound []string
	for _, r := range b.repos {
		if r.Name == m.Repository {
			id := r.ID
			return &id, nil
		}
		name := r.Name
		if r.ID == b.primaryID {
			name += " (primary)"
		}
		bound = append(bound, name)
	}
	return nil, fmt.Errorf("%s: %w: repository %q is not bound to this project; bound repositories: %s",
		pathOf(m), ErrUnresolved, m.Repository, strings.Join(bound, ", "))
}

func invalid(r planfile.Record, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", pathOf(r), err)
	}
	return nil
}

// build makes the snapshot. A file holds no update time, so each row's is its
// creation time.
func (b snapshotBuilder) build(projectID int64) (store.PlanSnapshot, error) {
	snap := store.PlanSnapshot{ProjectID: projectID, Sequences: b.numbers.highest}
	for _, step := range []func(*store.PlanSnapshot) error{
		b.initiatives, b.milestones, b.tasks, b.notes, b.documents, b.sources, b.cards,
	} {
		if err := step(&snap); err != nil {
			return store.PlanSnapshot{}, err
		}
	}
	return snap, nil
}

func (b snapshotBuilder) initiatives(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.initiatives {
		out := domain.Initiative{
			ID: b.numbers.ids[planfile.KindInitiative][r.StableID], StableID: r.StableID, ProjectID: snap.ProjectID,
			Slug: r.Slug, Title: r.Title, Brief: r.Brief, ParentCard: r.ParentCard, Sprint: r.Sprint, Implicit: r.Implicit,
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.CreatedAt.Time, ArchivedAt: r.ArchivedAt.Time,
		}
		if err := invalid(r, out.Validate()); err != nil {
			return err
		}
		snap.Initiatives = append(snap.Initiatives, out)
	}
	return nil
}

func (b snapshotBuilder) milestones(snap *store.PlanSnapshot) error {
	deps, paths := map[string][]string{}, map[string]string{}
	for _, r := range b.recs.milestones {
		initiative, err := b.ref(r, "initiative", planfile.KindInitiative, r.Initiative)
		if err != nil {
			return err
		}
		repo, err := b.repository(r)
		if err != nil {
			return err
		}
		out := domain.Milestone{
			ID: b.numbers.ids[planfile.KindMilestone][r.StableID], StableID: r.StableID, InitiativeID: initiative,
			RepositoryID: repo, Slug: r.Slug, Title: r.Title, Description: r.Description, Position: r.Position,
			PullRequest: domain.PullRequestRecord{
				Provider:   r.PullRequest.Provider,
				Namespace:  r.PullRequest.Namespace,
				Repository: r.PullRequest.Repository,
				Number:     r.PullRequest.Number,
			},
			MergedAt: r.MergedAt.Time, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.CreatedAt.Time,
		}
		if err := invalid(r, out.Validate()); err != nil {
			return err
		}
		snap.Milestones = append(snap.Milestones, out)
		deps[r.StableID], paths[r.StableID] = r.DependsOn, pathOf(r)

		seen := map[string]bool{}
		for _, stable := range r.DependsOn {
			on, err := b.ref(r, "dependency", planfile.KindMilestone, stable)
			if err != nil {
				return err
			}
			if stable == r.StableID || seen[stable] {
				return fmt.Errorf("%s: %w: depends_on names itself or one milestone twice", pathOf(r), planfile.ErrInvalid)
			}
			seen[stable] = true
			snap.Dependencies = append(snap.Dependencies, store.MilestoneDependency{
				MilestoneID: out.ID, DependsOnID: on, CreatedAt: r.CreatedAt.Time,
			})
		}
	}
	if cycles := domain.Cycles(deps); len(cycles) > 0 {
		var named []string
		for _, stable := range cycles[0] {
			named = append(named, paths[stable])
		}
		return fmt.Errorf("%w: dependency cycle %s; remove one of these depends_on entries",
			store.ErrConflict, strings.Join(append(named, named[0]), " -> "))
	}
	return nil
}

func (b snapshotBuilder) tasks(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.tasks {
		milestone, err := b.ref(r, "milestone", planfile.KindMilestone, r.Milestone)
		if err != nil {
			return err
		}
		out := domain.Task{
			ID: b.numbers.ids[planfile.KindTask][r.StableID], StableID: r.StableID, MilestoneID: milestone,
			Title: r.Title, Description: r.Description, AcceptanceCriteria: r.AcceptanceCriteria, Status: r.Status,
			Position: r.Position, FailureCount: r.FailureCount, BlockedReason: r.BlockedReason,
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.CreatedAt.Time,
		}
		if err := invalid(r, out.Validate()); err != nil {
			return err
		}
		snap.Tasks = append(snap.Tasks, out)
	}
	return nil
}

func (b snapshotBuilder) notes(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.notes {
		task, err := b.ref(r, "task", planfile.KindTask, r.Task)
		if err != nil {
			return err
		}
		out := domain.TaskNote{
			ID: b.numbers.ids[planfile.KindNote][r.StableID], StableID: r.StableID, TaskID: task,
			Kind: r.NoteKind, Body: r.Text, CreatedAt: r.CreatedAt.Time,
		}
		if err := invalid(r, out.Validate()); err != nil {
			return err
		}
		snap.Notes = append(snap.Notes, out)
	}
	return nil
}

func (b snapshotBuilder) documents(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.documents {
		initiative, err := b.optionalRef(r, "initiative", r.Initiative)
		if err != nil {
			return err
		}
		origin, err := b.optionalRef(r, "origin initiative", r.OriginInitiative)
		if err != nil {
			return err
		}
		out := domain.Document{
			ID: b.numbers.ids[planfile.KindDocument][r.StableID], StableID: r.StableID, ProjectID: snap.ProjectID,
			InitiativeID: initiative, OriginInitiativeID: origin, Kind: r.DocKind, Slug: r.Slug, Title: r.Title, Body: r.Body,
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.CreatedAt.Time, ArchivedAt: r.ArchivedAt.Time,
		}
		if err := invalid(r, out.Validate()); err != nil {
			return err
		}
		snap.Documents = append(snap.Documents, out)
	}
	return nil
}

func (b snapshotBuilder) sources(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.sources {
		initiative, err := b.ref(r, "initiative", planfile.KindInitiative, r.Initiative)
		if err != nil {
			return err
		}
		snap.Sources = append(snap.Sources, domain.InitiativeSource{
			InitiativeID: initiative, Provider: r.Provider, Namespace: r.Namespace, Repository: r.Repository,
			IssueNumber: r.IssueNumber, URL: r.URL, SnapshotHash: r.SnapshotHash, Revision: r.Revision,
			CheckedAt: r.CheckedAt.Time, DriftFlaggedAt: r.DriftFlaggedAt.Time,
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.CreatedAt.Time,
		})
	}
	return nil
}

func (b snapshotBuilder) cards(snap *store.PlanSnapshot) error {
	for _, r := range b.recs.cards {
		// planfile allows only the kinds that share their name with a domain kind.
		owner, err := b.ref(r, "owner", planfile.Kind(r.CardKind), r.Owner)
		if err != nil {
			return err
		}
		if r.CardKey == "" {
			return fmt.Errorf("%s: %w: card_key is empty", pathOf(r), planfile.ErrInvalid)
		}
		snap.Cards = append(snap.Cards, taskmanager.Record{
			Kind: domain.Kind(r.CardKind), EntityID: owner, Provider: r.Provider,
			Key: r.CardKey, URL: r.URL, ParentKey: r.ParentKey,
		})
	}
	return nil
}

func projectWritable(ctx context.Context, st store.Store, projectID int64) error {
	p, err := st.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	return service.ProjectWritable(p)
}
