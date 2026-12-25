package plansync

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// Direction says which way a difference has to travel.
type Direction string

// The directions of a difference. A diverged file changed on both sides.
const (
	DirectionExport   Direction = "export"
	DirectionImport   Direction = "import"
	DirectionDiverged Direction = "diverged"
)

// State says what the changed side did to a file.
type State string

// The states of a difference.
const (
	StateAdded    State = "added"
	StateChanged  State = "changed"
	StateDeleted  State = "deleted"
	StateDiverged State = "diverged"
)

// StatusItem is one difference between the plan files and the database.
type StatusItem struct {
	Kind      planfile.Kind `json:"kind"`
	Path      string        `json:"path"`
	Title     string        `json:"title"`
	State     State         `json:"state"`
	Direction Direction     `json:"direction"`
}

// StatusReport says how the plan files and the database differ. InSync means
// there is nothing to export, import or reconcile, and Exists that the
// directory holds a plan. Stale lists the stores whose exports the files lack,
// when the files differ, and then neither direction is to be followed.
type StatusReport struct {
	Dir      string                          `json:"dir"`
	InSync   bool                            `json:"in_sync"`
	Exists   bool                            `json:"exists"`
	ToExport int                             `json:"to_export"`
	ToImport int                             `json:"to_import"`
	Diverged int                             `json:"diverged"`
	Counts   map[State]map[planfile.Kind]int `json:"counts"`
	Items    []StatusItem                    `json:"items"`
	Stale    []StaleStore                    `json:"stale"`
}

// Status compares the files of dir, the sync base and the database, and writes
// to none of them. A one-off's hidden initiative and milestone, with their
// source and cards, are reported as part of its task.
func Status(ctx context.Context, st store.Store, projectID int64, dir string) (StatusReport, error) {
	report := StatusReport{Dir: dir, Counts: map[State]map[planfile.Kind]int{}, Items: []StatusItem{}, Stale: []StaleStore{}}
	var err error
	if report.Exists, err = planfile.Exists(dir); err != nil {
		return report, err
	}
	onDisk, err := planfile.ReadDir(dir)
	if err != nil {
		return report, err
	}
	counters, err := planfile.ReadCounters(dir)
	if err != nil {
		return report, err
	}
	var all sides
	var seen map[string]int64
	err = st.InTx(ctx, func(tx store.Store) error {
		c := &collector{ctx: ctx, st: tx, projectID: projectID}
		if err := c.collect(); err != nil {
			return err
		}
		rows, err := tx.ListSyncBase(ctx, projectID)
		if err != nil {
			return err
		}
		all = compareSides(c.plan.Files, onDisk, rows)
		seen, _, err = counterRows(rows)
		return err
	})
	if err != nil {
		return report, err
	}

	for _, item := range (statusPlan{all}).items() {
		report.Items = append(report.Items, item)
		switch item.Direction {
		case DirectionExport:
			report.ToExport++
		case DirectionImport:
			report.ToImport++
		case DirectionDiverged:
			report.Diverged++
		}
		if report.Counts[item.State] == nil {
			report.Counts[item.State] = map[planfile.Kind]int{}
		}
		report.Counts[item.State][item.Kind]++
	}
	report.InSync = len(report.Items) == 0
	if all.differ() {
		report.Stale = behindStores(seen, counters)
	}
	return report, nil
}

// text is one side of a file, which may not have it.
type text struct {
	data    string
	present bool
}

type statusPlan struct{ sides }

// texts returns the file in the database, in the directory and in the base.
func (p statusPlan) texts(id fileID) (local, disk, base text) {
	if f, ok := p.local[id]; ok {
		local = text{string(f.Data), true}
	}
	if f, ok := p.disk[id]; ok {
		disk = text{string(f.Data), true}
	}
	if b, ok := p.base[id]; ok {
		base = text{b, true}
	}
	return local, disk, base
}

// difference compares the three texts; ok is false when the file is in sync.
func (p statusPlan) difference(id fileID) (state State, dir Direction, ok bool) {
	local, disk, base := p.texts(id)
	var changed text
	switch {
	case disk == local:
		return "", "", false
	case disk == base:
		dir, changed = DirectionExport, local
	case local == base:
		dir, changed = DirectionImport, disk
	default:
		return StateDiverged, DirectionDiverged, true
	}
	switch {
	case !base.present:
		return StateAdded, dir, true
	case !changed.present:
		return StateDeleted, dir, true
	}
	return StateChanged, dir, true
}

// record decodes the first of the texts that is a valid file, or returns nil.
func record(kind planfile.Kind, texts ...text) planfile.Record {
	for _, t := range texts {
		if !t.present {
			continue
		}
		if r, err := planfile.Decode(kind, []byte(t.data)); err == nil {
			return r
		}
	}
	return nil
}

// current is the resource as the database has it, or else as last seen.
func (p statusPlan) current(kind planfile.Kind, key string) planfile.Record {
	local, disk, base := p.texts(fileID{kind, key})
	return record(kind, local, disk, base)
}

func (p statusPlan) hiddenInitiative(stableID string) string {
	if i, ok := p.current(planfile.KindInitiative, stableID).(planfile.Initiative); ok && i.Implicit {
		return stableID
	}
	return ""
}

func (p statusPlan) hiddenMilestone(stableID string) string {
	if m, ok := p.current(planfile.KindMilestone, stableID).(planfile.Milestone); ok {
		return p.hiddenInitiative(m.Initiative)
	}
	return ""
}

// oneOff returns the stable ID of the hidden initiative of the one-off the file
// belongs to, or the empty string when the file is reported on its own.
func (p statusPlan) oneOff(id fileID) string {
	switch r := p.current(id.kind, id.key).(type) {
	case planfile.Initiative:
		return p.hiddenInitiative(id.key)
	case planfile.Milestone:
		return p.hiddenInitiative(r.Initiative)
	case planfile.Task:
		return p.hiddenMilestone(r.Milestone)
	case planfile.Source:
		return p.hiddenInitiative(r.Initiative)
	case planfile.Card:
		switch planfile.Kind(r.CardKind) {
		case planfile.KindInitiative:
			return p.hiddenInitiative(r.Owner)
		case planfile.KindMilestone:
			return p.hiddenMilestone(r.Owner)
		}
	}
	return ""
}

// title names the file, preferring the side that holds the change.
func (p statusPlan) title(id fileID, dir Direction) string {
	local, disk, base := p.texts(id)
	if dir == DirectionImport {
		local, disk = disk, local
	}
	var title string
	switch r := record(id.kind, local, disk, base).(type) {
	case planfile.Initiative:
		title = r.Title
	case planfile.Milestone:
		title = r.Title
	case planfile.Task:
		title = r.Title
	case planfile.Document:
		title = r.Title
	case planfile.Note:
		title = "note"
		if t, ok := p.current(planfile.KindTask, r.Task).(planfile.Task); ok {
			title = "note on " + t.Title
		}
	case planfile.Card:
		title = r.Provider + " card " + r.CardKey
	case planfile.Source:
		title = fmt.Sprintf("%s issue %s/%s#%d", r.Provider, r.Namespace, r.Repository, r.IssueNumber)
	}
	return strings.Join(strings.Fields(title), " ")
}

type oneOffDifference struct {
	state State
	dir   Direction
	task  *fileID
}

func (p statusPlan) items() []StatusItem {
	var out []StatusItem
	oneOffs := map[string]*oneOffDifference{}
	tasks := map[string]fileID{}
	for _, id := range p.order {
		group := p.oneOff(id)
		if group != "" && id.kind == planfile.KindTask {
			tasks[group] = id
		}
		state, dir, differs := p.difference(id)
		if !differs {
			continue
		}
		if group == "" {
			out = append(out, StatusItem{Kind: id.kind, Path: id.path(), Title: p.title(id, dir), State: state, Direction: dir})
			continue
		}
		d := oneOffs[group]
		if d == nil {
			d = &oneOffDifference{state: StateChanged, dir: dir}
			oneOffs[group] = d
		}
		if d.dir != dir {
			d.dir = DirectionDiverged
		}
		if id.kind == planfile.KindTask {
			d.state, d.task = state, &id
		}
	}
	for group, d := range oneOffs {
		item := StatusItem{Kind: planfile.KindTask, Title: "a one-off task", State: d.state, Direction: d.dir}
		if d.dir == DirectionDiverged {
			item.State = StateDiverged
		}
		id, found := tasks[group]
		if d.task != nil {
			id, found = *d.task, true
		}
		if found {
			item.Path, item.Title = id.path(), p.title(id, d.dir)
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b StatusItem) int {
		return cmp.Or(cmp.Compare(kindIndex(a.Kind), kindIndex(b.Kind)), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Title, b.Title))
	})
	return out
}
