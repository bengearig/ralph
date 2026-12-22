package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// PlanAction says what ApplyPlan does to a resource.
type PlanAction string

// The actions of a plan resource.
const (
	PlanAdd    PlanAction = "add"
	PlanUpdate PlanAction = "update"
	PlanDelete PlanAction = "delete"
)

// PlanResource is one change of a merged plan.
type PlanResource struct {
	Kind planfile.Kind
	// StableID is the key of the resource's plan file.
	StableID string
	Action   PlanAction
	// Record is the new or merged record; a delete needs none.
	Record planfile.Record
	// Fields names the fields an update changes.
	Fields []string
}

// PlanApply is the input of ApplyPlan.
type PlanApply struct {
	Resources []PlanResource
}

// Applied is a change ApplyPlan made, or found already made. Ref is the
// display ID, empty for a card, a source and a one-off's hidden resources.
type Applied struct {
	Kind     planfile.Kind
	StableID string
	Ref      string
	Action   PlanAction
}

// Rename is a slug that was taken: From is the incoming one.
type Rename struct {
	Kind     planfile.Kind
	StableID string
	From, To string
}

// Refusal is a delete a guard refused.
type Refusal struct {
	Kind     planfile.Kind
	StableID string
	Ref      string
	Reason   string
}

// PlanApplyResult is the outcome of ApplyPlan.
type PlanApplyResult struct {
	Applied []Applied
	Renamed []Rename
	Refused []Refusal
}

// ApplyPlan applies the changes of a merged plan in one transaction, recording
// the events each change would record if a person made it. Changes to archived
// resources are applied, task statuses are set directly, and slugs and
// dependencies are judged against the state the whole plan ends in. A delete
// that a guard refuses is reported in the result; any other failure changes
// nothing. A card of a resource that does not exist is skipped.
func (s *Service) ApplyPlan(ctx context.Context, in PlanApply) (PlanApplyResult, error) {
	var res PlanApplyResult
	err := s.InTx(ctx, func(tx *Service) error {
		a := &planApplier{ctx: ctx, tx: tx.WithImplicit()}
		a.tx.shownSlugs = map[string]string{}
		plain := *a.tx
		plain.implicitOK = false
		a.plain = &plain
		if err := a.run(in); err != nil {
			return err
		}
		res = a.res
		return nil
	})
	if err != nil {
		return PlanApplyResult{}, err
	}
	return res, nil
}

// applyOrder is the order of adds and updates; deletes of the kinds that hold
// each other run in reverse.
var applyOrder = []planfile.Kind{
	planfile.KindInitiative, planfile.KindMilestone, planfile.KindTask, planfile.KindNote,
	planfile.KindDocument, planfile.KindSource, planfile.KindCard,
}

type planEntry struct {
	PlanResource
	has map[string]bool
}

func (e *planEntry) path() string { return e.Kind.Dir() + "/" + e.StableID + ".md" }

func (e *planEntry) fail(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", e.path(), err)
}

// changes reports whether the entry adds the resource or names one of the fields.
func (e *planEntry) changes(fields ...string) bool {
	return e.Action == PlanAdd || slices.ContainsFunc(fields, func(f string) bool { return e.has[f] })
}

func (e *planEntry) createdAt() time.Time {
	switch r := e.Record.(type) {
	case planfile.Initiative:
		return r.CreatedAt.Time
	case planfile.Milestone:
		return r.CreatedAt.Time
	case planfile.Task:
		return r.CreatedAt.Time
	case planfile.Note:
		return r.CreatedAt.Time
	case planfile.Document:
		return r.CreatedAt.Time
	}
	return time.Time{}
}

type planApplier struct {
	ctx context.Context
	// tx sees one-offs' hidden resources; plain does not, for the validation a
	// person's input gets.
	tx, plain *Service

	writes  map[planfile.Kind][]*planEntry
	deletes map[planfile.Kind][]*planEntry

	// The stored resources by stable ID, kept current as changes are written.
	initiatives map[string]domain.Initiative
	milestones  map[string]domain.Milestone
	tasks       map[string]domain.Task
	notes       map[string]domain.TaskNote
	documents   map[string]domain.Document
	repos       map[string]int64
	// hidden holds the IDs of the implicit initiatives.
	hidden       map[int64]bool
	dependencies map[int64][]int64

	// slugs holds the final slug of each resource whose slug or scope changes,
	// by stable ID.
	slugs            map[string]string
	milestoneChanges []*milestoneChange
	// converted holds the IDs of one-offs' initiatives that become ordinary.
	converted map[int64]bool
	// later records the events that need the tasks in place.
	later []func() error
	res   PlanApplyResult
}

func (a *planApplier) run(in PlanApply) error {
	if err := a.load(); err != nil {
		return err
	}
	if err := a.sort(in); err != nil {
		return err
	}
	if err := a.planSlugs(); err != nil {
		return err
	}
	if err := a.placeholders(); err != nil {
		return err
	}
	steps := []func() error{
		a.applyInitiatives,
		a.applyMilestones,
		a.applyDependencies,
		a.applyTasks,
		a.runLater,
		a.applyNotes,
		a.applyDocuments,
		a.applySources,
		a.applyCards,
		a.applyDeletes,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (a *planApplier) runLater() error {
	for _, record := range a.later {
		if err := record(); err != nil {
			return err
		}
	}
	return nil
}

func (a *planApplier) load() error {
	s := a.tx
	a.initiatives = map[string]domain.Initiative{}
	a.milestones = map[string]domain.Milestone{}
	a.tasks = map[string]domain.Task{}
	a.notes = map[string]domain.TaskNote{}
	a.documents = map[string]domain.Document{}
	a.repos = map[string]int64{}
	a.hidden = map[int64]bool{}
	a.converted = map[int64]bool{}

	initiatives, err := s.store.ListInitiatives(a.ctx, store.InitiativeFilter{ProjectID: s.projectID})
	if err != nil {
		return err
	}
	for _, i := range initiatives {
		a.initiatives[i.StableID] = i
		a.hidden[i.ID] = i.Implicit
	}
	milestones, err := s.store.ListMilestones(a.ctx, store.MilestoneFilter{ProjectID: s.projectID})
	if err != nil {
		return err
	}
	for _, m := range milestones {
		a.milestones[m.StableID] = m
	}
	tasks, err := s.store.ListTasks(a.ctx, store.TaskFilter{ProjectID: s.projectID})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		a.tasks[t.StableID] = t
		notes, err := s.store.ListTaskNotes(a.ctx, t.ID)
		if err != nil {
			return err
		}
		for _, n := range notes {
			a.notes[n.StableID] = n
		}
	}
	documents, err := s.store.ListDocuments(a.ctx, store.DocumentFilter{ProjectID: s.projectID})
	if err != nil {
		return err
	}
	for _, d := range documents {
		a.documents[d.StableID] = d
	}
	repos, err := s.store.ListRepositories(a.ctx, s.projectID)
	if err != nil {
		return err
	}
	for _, r := range repos {
		a.repos[r.Name] = r.ID
	}
	a.dependencies, err = s.store.ListMilestoneDependencies(a.ctx, s.projectID, 0)
	return err
}

// sort checks the input and splits it by action and kind, each in order of
// creation time and then stable ID, which is the order display IDs are given.
func (a *planApplier) sort(in PlanApply) error {
	a.writes = map[planfile.Kind][]*planEntry{}
	a.deletes = map[planfile.Kind][]*planEntry{}
	seen := map[string]bool{}
	for _, r := range in.Resources {
		e := &planEntry{PlanResource: r, has: map[string]bool{}}
		if !slices.Contains(applyOrder, r.Kind) {
			return e.fail(fmt.Errorf("%w: cannot apply a %q", domain.ErrInvalid, r.Kind))
		}
		if key := e.path(); seen[key] {
			return e.fail(fmt.Errorf("%w: the plan changes it twice", domain.ErrInvalid))
		} else {
			seen[key] = true
		}
		switch r.Action {
		case PlanDelete:
			a.deletes[r.Kind] = append(a.deletes[r.Kind], e)
			continue
		case PlanAdd, PlanUpdate:
		default:
			return e.fail(fmt.Errorf("%w: unknown action %q", domain.ErrInvalid, r.Action))
		}
		if err := a.checkRecord(e); err != nil {
			return e.fail(err)
		}
		a.writes[r.Kind] = append(a.writes[r.Kind], e)
	}
	order := func(x, y *planEntry) int {
		return cmp.Or(x.createdAt().Compare(y.createdAt()), strings.Compare(x.StableID, y.StableID))
	}
	for _, list := range a.writes {
		slices.SortFunc(list, order)
	}
	for _, list := range a.deletes {
		slices.SortFunc(list, order)
	}
	return nil
}

func (a *planApplier) checkRecord(e *planEntry) error {
	var ok bool
	switch e.Kind {
	case planfile.KindInitiative:
		_, ok = e.Record.(planfile.Initiative)
	case planfile.KindMilestone:
		_, ok = e.Record.(planfile.Milestone)
	case planfile.KindTask:
		_, ok = e.Record.(planfile.Task)
	case planfile.KindNote:
		_, ok = e.Record.(planfile.Note)
	case planfile.KindDocument:
		_, ok = e.Record.(planfile.Document)
	case planfile.KindSource:
		_, ok = e.Record.(planfile.Source)
	case planfile.KindCard:
		_, ok = e.Record.(planfile.Card)
	}
	if !ok || e.Record.Key() != e.StableID {
		return fmt.Errorf("%w: an %s needs its %s record", domain.ErrInvalid, e.Action, e.Kind)
	}
	names := planfile.Fields(e.Record)
	for _, f := range e.Fields {
		if !slices.ContainsFunc(names, func(n planfile.Field) bool { return n.Name == f }) {
			return fmt.Errorf("%w: a %s has no field %q", domain.ErrInvalid, e.Kind, f)
		}
		e.has[f] = true
	}

	var exists bool
	switch e.Kind {
	case planfile.KindInitiative:
		_, exists = a.initiatives[e.StableID]
	case planfile.KindMilestone:
		_, exists = a.milestones[e.StableID]
	case planfile.KindTask:
		_, exists = a.tasks[e.StableID]
	case planfile.KindNote:
		_, exists = a.notes[e.StableID]
	case planfile.KindDocument:
		_, exists = a.documents[e.StableID]
	default:
		// Sources and cards have no identity of their own.
		return nil
	}
	switch {
	case e.Action == PlanAdd && exists:
		return fmt.Errorf("%w: it is added but already exists", store.ErrConflict)
	case e.Action == PlanUpdate && !exists:
		return fmt.Errorf("%w: it is updated but does not exist", store.ErrNotFound)
	}
	return nil
}

func unresolvedRef(field, stableID string) error {
	return fmt.Errorf("%w: %s %s is not in this plan", store.ErrNotFound, field, stableID)
}

func (a *planApplier) initiativeRef(field, stableID string) (domain.Initiative, error) {
	i, ok := a.initiatives[stableID]
	if !ok {
		return domain.Initiative{}, unresolvedRef(field, stableID)
	}
	return i, nil
}

// optionalInitiativeRef is nil for an empty stable ID.
func (a *planApplier) optionalInitiativeRef(field, stableID string) (*int64, error) {
	if stableID == "" {
		return nil, nil
	}
	i, err := a.initiativeRef(field, stableID)
	if err != nil {
		return nil, err
	}
	return &i.ID, nil
}

func (a *planApplier) milestoneRef(field, stableID string) (domain.Milestone, error) {
	m, ok := a.milestones[stableID]
	if !ok {
		return domain.Milestone{}, unresolvedRef(field, stableID)
	}
	return m, nil
}

func (a *planApplier) taskRef(field, stableID string) (domain.Task, error) {
	t, ok := a.tasks[stableID]
	if !ok {
		return domain.Task{}, unresolvedRef(field, stableID)
	}
	return t, nil
}

// repositoryRef is nil for the primary repository, which has no name in a file.
func (a *planApplier) repositoryRef(name string) (*int64, error) {
	if name == "" {
		return nil, nil
	}
	id, ok := a.repos[name]
	if !ok {
		return nil, fmt.Errorf("%w: repository %q is not bound to this project", store.ErrNotFound, name)
	}
	return &id, nil
}

// applied adds the entry to the result. ref is dropped for hidden resources.
func (a *planApplier) applied(e *planEntry, ref string) {
	a.res.Applied = append(a.res.Applied, Applied{Kind: e.Kind, StableID: e.StableID, Ref: ref, Action: e.Action})
}

func (a *planApplier) initiativeDisplay(i domain.Initiative) string {
	if a.hidden[i.ID] {
		return ""
	}
	return domain.FormatID(domain.KindInitiative, i.ID)
}

func (a *planApplier) milestoneDisplay(m domain.Milestone) string {
	if a.hidden[m.InitiativeID] {
		return ""
	}
	return domain.FormatID(domain.KindMilestone, m.ID)
}
