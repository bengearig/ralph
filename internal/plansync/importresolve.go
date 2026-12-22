package plansync

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/planmerge"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// proposal is what an import means to do with one resource. A nil record is
// absent from that side.
type proposal struct {
	id                    fileID
	base, local, incoming planfile.Record

	// The write to make; none when action is empty.
	action service.PlanAction
	record planfile.Record
	fields []string

	// reason is set while the resource is in conflict.
	reason  ConflictReason
	clashes []FieldConflict
	taken   string
	// refused marks a delete the guards refuse.
	refused bool
	// blocker is the conflict a held back resource waits for.
	blocker *proposal
	// dropped marks an incoming change left out to keep a delete made here.
	dropped bool
	// cycle holds the milestones, from this one on, of the dependency cycle its
	// depends_on change would make, while that is a conflict. forced is set when
	// theirs was to be taken.
	cycle  []string
	forced bool
	// incompleteTheirs is set when theirs was to be taken of a task, and the
	// incoming one lacks text its status needs.
	incompleteTheirs bool
}

type merging struct {
	sides     statusPlan
	all       []*proposal
	byID      map[fileID]*proposal
	repos     map[string]bool
	repoNames map[int64]string
	display   map[fileID]string
	// tasks holds the task of each one-off by its hidden initiative.
	tasks map[string]fileID
	// takeAll is the side for conflicts that no display ID settles.
	takeAll string
	// conflicted holds the display IDs that a side can be taken of.
	conflicted map[string]bool
}

type planRef struct {
	field    string
	target   fileID
	optional bool
}

// references returns the resources a record names.
func references(r planfile.Record) []planRef {
	var out []planRef
	add := func(field string, kind planfile.Kind, key string, optional bool) {
		if key != "" {
			out = append(out, planRef{field, fileID{kind, key}, optional})
		}
	}
	switch v := r.(type) {
	case planfile.Milestone:
		add("initiative", planfile.KindInitiative, v.Initiative, false)
		for _, d := range v.DependsOn {
			add("depends_on", planfile.KindMilestone, d, true)
		}
	case planfile.Task:
		add("milestone", planfile.KindMilestone, v.Milestone, false)
	case planfile.Note:
		add("task", planfile.KindTask, v.Task, false)
	case planfile.Document:
		add("initiative", planfile.KindInitiative, v.Initiative, false)
		add("origin_initiative", planfile.KindInitiative, v.OriginInitiative, true)
	case planfile.Card:
		add("owner", planfile.Kind(v.CardKind), v.Owner, false)
	case planfile.Source:
		add("initiative", planfile.KindInitiative, v.Initiative, false)
	}
	return out
}

// owner returns the resource whose delete takes r with it.
func owner(r planfile.Record) (fileID, bool) {
	for _, ref := range references(r) {
		if !ref.optional {
			return ref.target, true
		}
	}
	return fileID{}, false
}

// attached reports whether the kind only follows its owner, and so never brings
// a deleted owner into conflict.
func attached(k planfile.Kind) bool { return k == planfile.KindCard || k == planfile.KindSource }

func sameFields(a, b planfile.Record) bool {
	return slices.Equal(planfile.Fields(a), planfile.Fields(b))
}

func differing(a, b planfile.Record) []string {
	var out []string
	theirs := planfile.Fields(b)
	for i, f := range planfile.Fields(a) {
		if f != theirs[i] {
			out = append(out, f.Name)
		}
	}
	return out
}

// checkReferences refuses a file that names a resource neither side has. A file
// that only waits for a delete made here to be exported is not read.
func (m *merging) checkReferences() error {
	for _, p := range m.all {
		if p.incoming == nil || p.local == nil && p.base != nil && sameFields(p.base, p.incoming) {
			continue
		}
		for _, ref := range references(p.incoming) {
			if q := m.byID[ref.target]; q == nil || q.local == nil && q.incoming == nil {
				return fmt.Errorf("%s: %w: %s %s is neither here nor in the plan files",
					p.id.path(), ErrUnresolved, ref.field, ref.target.key)
			}
		}
	}
	return nil
}

func pointer(r planfile.Record) *planfile.Record {
	if r == nil {
		return nil
	}
	return &r
}

// propose merges the three versions of the resource.
func (m *merging) propose(p *proposal) {
	res := planmerge.Merge(p.id.kind, pointer(p.base), pointer(p.local), pointer(p.incoming))
	switch res.Action {
	case planmerge.ActionAdd:
		p.action, p.record = service.PlanAdd, res.Merged
	case planmerge.ActionUpdate:
		p.action, p.record, p.fields = service.PlanUpdate, res.Merged, res.Changed
	case planmerge.ActionDelete:
		p.action = service.PlanDelete
	}
	p.reason, p.clashes = ConflictReason(res.Reason), fieldConflicts(res.Conflicts)
	holdIncomplete(p)
	if (p.action != "" || p.reason != "") && m.unbound(p) {
		m.holdUnbound(p)
	}
}

// incompleteHeld lists the task fields that keep their local values together.
var incompleteHeld = []string{"status", "description", "acceptance_criteria", "blocked_reason", "failure_count"}

// leavesIncomplete reports whether changing local to next leaves a task without
// text its status needs, unless it already is and loses none.
func leavesIncomplete(local, next planfile.Task) bool {
	incomplete := func(t planfile.Task) bool {
		needsText := t.Status == domain.StatusTodo || t.Status == domain.StatusInProgress || t.Status == domain.StatusBlocked
		return needsText && (t.Description == "" || t.AcceptanceCriteria == "")
	}
	return incomplete(next) && (!incomplete(local) ||
		next.Description == "" && local.Description != "" ||
		next.AcceptanceCriteria == "" && local.AcceptanceCriteria != "")
}

// holdIncomplete leaves the status and text of a task out of an update that
// would leave it incomplete, and makes that the task's conflict.
func holdIncomplete(p *proposal) {
	local, isTask := p.local.(planfile.Task)
	record, _ := p.record.(planfile.Task)
	if !isTask || p.action != service.PlanUpdate || !leavesIncomplete(local, record) {
		return
	}

	var clashes []FieldConflict
	incoming := planfile.Fields(p.incoming)
	for i, f := range planfile.Fields(local) {
		differs := f != incoming[i] && slices.Contains(incompleteHeld, f.Name)
		if differs || slices.ContainsFunc(p.clashes, func(c FieldConflict) bool { return c.Field == f.Name }) {
			clashes = append(clashes, FieldConflict{Field: f.Name, Local: f.Value, Incoming: incoming[i].Value})
		}
	}
	p.reason, p.clashes = ConflictIncompleteTask, clashes

	record.Status, record.Description, record.AcceptanceCriteria = local.Status, local.Description, local.AcceptanceCriteria
	record.BlockedReason, record.FailureCount = local.BlockedReason, local.FailureCount
	p.record = record
	p.fields = slices.DeleteFunc(slices.Clone(p.fields), func(f string) bool { return slices.Contains(incompleteHeld, f) })
	if len(p.fields) == 0 {
		p.action = ""
	}
}

func (m *merging) unbound(p *proposal) bool {
	r, ok := p.incoming.(planfile.Milestone)
	return ok && r.Repository != "" && !m.repos[r.Repository]
}

func (m *merging) holdUnbound(p *proposal) {
	p.action, p.record, p.fields = "", nil, nil
	p.reason, p.clashes = ConflictUnboundRepository, nil
	incoming, _ := p.incoming.(planfile.Milestone)
	if local, ok := p.local.(planfile.Milestone); ok && local.Repository != incoming.Repository {
		p.clashes = []FieldConflict{{Field: "repository", Local: local.Repository, Incoming: incoming.Repository}}
	}
}

// choiceRef is the display ID that settles the resource's conflict.
func (m *merging) choiceRef(id fileID) string {
	if group := m.hidden(id); group != "" {
		return m.display[m.tasks[group]]
	}
	return m.display[id]
}

// take applies the chosen sides to the resources in conflict, and refuses an ID
// that no resource here has.
func (m *merging) take(chosen takes, refused map[fileID]bool) error {
	m.conflicted = map[string]bool{}
	for _, p := range m.all {
		p.refused = refused[p.id] && p.action == service.PlanDelete
		if p.reason != "" || p.refused {
			m.conflicted[m.choiceRef(p.id)] = true
		}
	}
	known := map[string]bool{}
	for id := range m.display {
		known[m.ref(id)] = true
	}
	for _, ref := range slices.Sorted(maps.Keys(chosen.byRef)) {
		if ref == "" || !known[ref] {
			return fmt.Errorf("%w: no resource here has the ID %q; nothing was imported", store.ErrNotFound, ref)
		}
	}
	m.takeAll = chosen.all
	for _, p := range m.all {
		if p.reason == "" && !p.refused {
			continue
		}
		if side := chosen.of(m.choiceRef(p.id)); side != "" {
			m.settle(p, side)
		}
	}
	return nil
}

// checkTaken refuses an ID named for a resource that is not in conflict. It
// follows holdCycles, which finds conflicts of its own.
func (m *merging) checkTaken(chosen takes) error {
	for _, ref := range slices.Sorted(maps.Keys(chosen.byRef)) {
		if !m.conflicted[ref] {
			return fmt.Errorf("%w: %s is not in conflict, so there is nothing to take; nothing was imported", domain.ErrInvalid, ref)
		}
	}
	return nil
}

// holdCycles leaves out the depends_on changes that would make a dependency
// cycle. Those taken from ours are settled by that and go first, which may let
// the others through; the rest are conflicts.
func (m *merging) holdCycles(chosen takes) {
	for {
		deps := map[string][]string{}
		changing := map[string]*proposal{}
		for _, p := range m.all {
			if p.id.kind != planfile.KindMilestone {
				continue
			}
			// A deleted milestone stays with its local set: ApplyPlan sets the
			// dependencies before it deletes, and refuses to delete a milestone
			// that is still depended on. Otherwise it is on no cycle.
			sets := p.action == service.PlanAdd || p.action == service.PlanUpdate && slices.Contains(p.fields, fieldDependsOn)
			if sets && p.blocker == nil {
				deps[p.id.key], changing[p.id.key] = dependsOn(p.record), p
			} else if p.local != nil {
				deps[p.id.key] = dependsOn(p.local)
			}
		}

		var all, ours []*proposal
		cycles := map[*proposal][]string{}
		for _, cycle := range domain.Cycles(deps) {
			for i, key := range cycle {
				p := changing[key]
				if p == nil || cycles[p] != nil {
					continue
				}
				cycles[p] = slices.Concat(cycle[i:], cycle[:i])
				all = append(all, p)
				m.conflicted[m.choiceRef(p.id)] = true
				if chosen.of(m.choiceRef(p.id)) == TakeOurs {
					ours = append(ours, p)
				}
			}
		}
		switch {
		case len(ours) > 0:
			for _, p := range ours {
				holdDependencies(p)
			}
		case len(all) > 0:
			for _, p := range all {
				holdDependencies(p)
				p.cycle, p.forced = cycles[p], chosen.of(m.choiceRef(p.id)) == TakeTheirs
			}
		default:
			return
		}
	}
}

const fieldDependsOn = "depends_on"

func dependsOn(r planfile.Record) []string {
	m, _ := r.(planfile.Milestone)
	return m.DependsOn
}

// holdDependencies keeps the local dependencies of a milestone, none for a new
// one, in what is written.
func holdDependencies(p *proposal) {
	record, _ := p.record.(planfile.Milestone)
	record.DependsOn = dependsOn(p.local)
	p.record = record
	if p.action != service.PlanUpdate {
		return
	}
	p.fields = slices.DeleteFunc(slices.Clone(p.fields), func(f string) bool { return f == fieldDependsOn })
	if len(p.fields) == 0 {
		p.action = ""
	}
}

// settle takes one side of a conflict.
func (m *merging) settle(p *proposal, side string) {
	if side == TakeTheirs {
		if p.reason == ConflictUnboundRepository {
			return
		}
		local, here := p.local.(planfile.Task)
		incoming, there := p.incoming.(planfile.Task)
		if here && there && leavesIncomplete(local, incoming) {
			p.incompleteTheirs = true
			return
		}
	}
	p.taken, p.reason, p.clashes = side, "", nil
	switch {
	case side == TakeOurs:
		if p.refused {
			p.action = ""
		}
	case p.refused:
	case p.incoming == nil:
		p.action = service.PlanDelete
	case p.local == nil:
		m.restore(p)
	default:
		p.action, p.record, p.fields = service.PlanUpdate, p.incoming, differing(p.local, p.incoming)
		if len(p.fields) == 0 {
			p.action = ""
		}
	}
}

// pendingDelete reports whether the resource was deleted here and nothing else
// happened to it.
func pendingDelete(p *proposal) bool {
	return p.local == nil && p.incoming != nil && p.action == "" && p.reason == "" && p.taken == "" && p.blocker == nil
}

// restore brings back a resource deleted here, with what was deleted with it.
func (m *merging) restore(p *proposal) {
	p.action, p.record, p.fields = service.PlanAdd, p.incoming, nil
	if m.unbound(p) {
		p.taken = ""
		m.holdUnbound(p)
		return
	}
	for _, d := range m.all {
		if !pendingDelete(d) {
			continue
		}
		if o, ok := owner(d.incoming); ok && o == p.id {
			d.taken = TakeTheirs
			m.restore(d)
		}
	}
}

// resolve deals with the changes that need a resource that will not be there,
// and with the deletes that go with a delete not taken.
func (m *merging) resolve() error {
	for _, followers := range []bool{false, true} {
		for changed := true; changed; {
			changed = false
			for _, p := range m.all {
				if attached(p.id.kind) != followers || p.action == "" || p.blocker != nil {
					continue
				}
				if p.action == service.PlanDelete {
					changed = m.resolveDelete(p) || changed
					continue
				}
				moved, err := m.resolveWrite(p)
				if err != nil {
					return err
				}
				changed = changed || moved
			}
		}
	}
	return nil
}

func (m *merging) resolveDelete(p *proposal) bool {
	for id, ok := owner(p.local); ok; {
		q := m.byID[id]
		if q == nil || q.local == nil {
			return false
		}
		if q.incoming == nil {
			switch {
			case q.taken == TakeOurs:
				p.action, p.taken = "", TakeOurs
				return true
			case q.reason == ConflictDeletedThereChangedHere:
				p.blocker = q
				return true
			case q.blocker != nil:
				p.blocker = q.blocker
				return true
			}
		}
		id, ok = owner(q.local)
	}
	return false
}

// needs returns the references the write of p resolves.
func needs(p *proposal) []planRef {
	refs := references(p.record)
	if p.action == service.PlanAdd || attached(p.id.kind) {
		return refs
	}
	return slices.DeleteFunc(refs, func(r planRef) bool { return !slices.Contains(p.fields, r.field) })
}

func (m *merging) resolveWrite(p *proposal) (bool, error) {
	for _, ref := range needs(p) {
		q := m.byID[ref.target]
		if q == nil {
			return false, fmt.Errorf("%s: %w: %s %s is neither here nor in the plan files",
				p.id.path(), ErrUnresolved, ref.field, ref.target.key)
		}
		if q.local != nil || q.action == service.PlanAdd && q.blocker == nil {
			continue
		}
		if pendingDelete(q) {
			if attached(p.id.kind) {
				p.action = ""
				return true, nil
			}
			q.reason = ConflictDeletedHereChangedThere
			side := m.takeAll
			if p.taken == TakeTheirs {
				side = TakeTheirs
			}
			if side != "" {
				m.settle(q, side)
			}
			return true, nil
		}
		switch {
		case q.taken == TakeOurs:
			return true, m.leaveOut(p, ref)
		case q.blocker != nil:
			p.blocker = q.blocker
		case q.reason != "":
			p.blocker = q
		default:
			return false, fmt.Errorf("%s: %w: %s %s is not here",
				p.id.path(), ErrUnresolved, ref.field, ref.target.key)
		}
		return true, nil
	}
	return false, nil
}

// leaveOut removes from the write what needs a resource kept deleted here.
func (m *merging) leaveOut(p *proposal, ref planRef) error {
	p.dropped = true
	if ref.optional {
		var value string
		if r, ok := p.record.(planfile.Milestone); ok {
			rest := slices.DeleteFunc(slices.Clone(r.DependsOn), func(d string) bool { return d == ref.target.key })
			slices.Sort(rest)
			value = strings.Join(rest, "\n")
		}
		record, err := planfile.WithFields(p.record, []planfile.Field{{Name: ref.field, Value: value}})
		if err != nil {
			return fmt.Errorf("%s: %w", p.id.path(), err)
		}
		p.record = record
		if p.action != service.PlanUpdate || slices.Contains(differing(p.local, record), ref.field) {
			return nil
		}
	}
	if p.action == service.PlanUpdate {
		p.fields = slices.DeleteFunc(slices.Clone(p.fields), func(f string) bool { return f == ref.field })
		if len(p.fields) > 0 {
			return nil
		}
	}
	p.action, p.taken = "", TakeOurs
	return nil
}
