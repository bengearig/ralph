package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestOwnershipHidesOtherProjects(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	ctx := t.Context()

	if _, err := svc.ownInitiative(ctx, a.initiative.ID); err != nil {
		t.Errorf("ownInitiative own: %v", err)
	}
	if _, _, err := svc.ownMilestone(ctx, a.milestone.ID); err != nil {
		t.Errorf("ownMilestone own: %v", err)
	}
	if _, _, _, err := svc.ownTask(ctx, a.task.ID); err != nil {
		t.Errorf("ownTask own: %v", err)
	}
	if _, err := svc.ownDocument(ctx, a.initDoc.ID); err != nil {
		t.Errorf("ownDocument initiative document own: %v", err)
	}
	if _, err := svc.ownDocument(ctx, a.projectDoc.ID); err != nil {
		t.Errorf("ownDocument project document own: %v", err)
	}
	if _, _, err := svc.ownNote(ctx, a.note.ID); err != nil {
		t.Errorf("ownNote own: %v", err)
	}

	const missing = 9999
	rows := []struct {
		what    string
		foreign int64
		get     func(id int64) error
	}{
		{"initiative", b.initiative.ID, func(id int64) error { _, err := svc.ownInitiative(ctx, id); return err }},
		{"milestone", b.milestone.ID, func(id int64) error { _, _, err := svc.ownMilestone(ctx, id); return err }},
		{"task", b.task.ID, func(id int64) error { _, _, _, err := svc.ownTask(ctx, id); return err }},
		{"document", b.initDoc.ID, func(id int64) error { _, err := svc.ownDocument(ctx, id); return err }},
		{"document", b.projectDoc.ID, func(id int64) error { _, err := svc.ownDocument(ctx, id); return err }},
		{"task note", b.note.ID, func(id int64) error { _, _, err := svc.ownNote(ctx, id); return err }},
	}
	for _, r := range rows {
		for _, id := range []int64{r.foreign, missing} {
			err := r.get(id)
			want := fmt.Sprintf("%s %d: not found", r.what, id)
			if !errors.Is(err, store.ErrNotFound) || err.Error() != want {
				t.Errorf("%s %d: error = %v, want store.ErrNotFound saying %q", r.what, id, err, want)
			}
		}
	}

	if err := svc.CheckInitiativeWritable(ctx, b.initiative.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CheckInitiativeWritable of another project: %v", err)
	}
	if err := svc.CheckMilestoneWritable(ctx, b.milestone.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CheckMilestoneWritable of another project: %v", err)
	}
}

func TestRequireWritable(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	project := domain.Project{Slug: "proj", Name: "Project"}
	mustCreate(t, st.CreateProject(t.Context(), &project))
	w := seedWorld(t, st, project)
	svc := newService(t, st, project.ID)
	ctx := t.Context()

	rows := []struct {
		name string
		kind domain.Kind
		id   int64
	}{
		{"initiative", domain.KindInitiative, w.initiative.ID},
		{"milestone", domain.KindMilestone, w.milestone.ID},
		{"task", domain.KindTask, w.task.ID},
		{"note", domain.KindNote, w.note.ID},
		{"initiative document", domain.KindDocument, w.initDoc.ID},
		{"project document", domain.KindDocument, w.projectDoc.ID},
	}
	for _, r := range rows {
		if err := svc.requireWritable(ctx, r.kind, r.id); err != nil {
			t.Errorf("%s unarchived: %v", r.name, err)
		}
	}
	if err := svc.CheckInitiativeWritable(ctx, w.initiative.ID); err != nil {
		t.Errorf("CheckInitiativeWritable unarchived: %v", err)
	}
	if err := svc.CheckMilestoneWritable(ctx, w.milestone.ID); err != nil {
		t.Errorf("CheckMilestoneWritable unarchived: %v", err)
	}

	mustCreate(t, st.SetInitiativeArchived(ctx, w.initiative.ID, time.Now()))
	id := domain.FormatID(domain.KindInitiative, w.initiative.ID)
	for _, r := range rows[:5] {
		err := svc.requireWritable(ctx, r.kind, r.id)
		if !errors.Is(err, ErrArchived) {
			t.Errorf("%s under an archived initiative: error = %v, want ErrArchived", r.name, err)
			continue
		}
		if !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "unarchive") {
			t.Errorf("%s: message %q lacks %q or \"unarchive\"", r.name, err, id)
		}
	}
	want := id + " is archived; unarchive it first (ralph initiative unarchive " + id + ")"
	if err := svc.requireWritable(ctx, domain.KindInitiative, w.initiative.ID); err == nil || err.Error() != want {
		t.Errorf("message = %v, want %q", err, want)
	}
	for name, err := range map[string]error{
		"CheckInitiativeWritable": svc.CheckInitiativeWritable(ctx, w.initiative.ID),
		"CheckMilestoneWritable":  svc.CheckMilestoneWritable(ctx, w.milestone.ID),
	} {
		if !errors.Is(err, ErrArchived) {
			t.Errorf("%s archived: error = %v, want ErrArchived", name, err)
		}
	}
	if err := svc.requireWritable(ctx, domain.KindDocument, w.projectDoc.ID); err != nil {
		t.Errorf("project document with an archived initiative: %v", err)
	}

	mustCreate(t, st.SetDocumentArchived(ctx, w.projectDoc.ID, time.Now()))
	err := svc.requireWritable(ctx, domain.KindDocument, w.projectDoc.ID)
	docID := domain.FormatID(domain.KindDocument, w.projectDoc.ID)
	if !errors.Is(err, ErrArchived) || !strings.Contains(err.Error(), docID) || !strings.Contains(err.Error(), "unarchive") {
		t.Errorf("archived project document: error = %v, want ErrArchived naming %s", err, docID)
	}

	if err := svc.requireWritable(ctx, domain.Kind("bogus"), 1); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unknown kind: %v", err)
	}
	if err := svc.requireWritable(ctx, domain.KindTask, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing task: %v", err)
	}
}
