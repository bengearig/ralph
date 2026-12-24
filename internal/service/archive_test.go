package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

type guardCall struct {
	Action, Target string
	Milestones     []int64
}

func guardedService(t *testing.T, refuse error) (*Service, *[]guardCall) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	var calls []guardCall
	svc, err := New(st, Options{
		ProjectID: implicit.Project.ID,
		LoopGuard: func(_ context.Context, _ store.Store, action, target string, ms []int64) error {
			calls = append(calls, guardCall{action, target, ms})
			return refuse
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, &calls
}

func TestArchiveInitiativeRequiresDocumentChoice(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	withDocs := newInitiative(t, svc, "With")
	newDocument(t, svc, DocumentInput{InitiativeID: withDocs, Kind: domain.DocDesign, Title: "A"})
	newDocument(t, svc, DocumentInput{InitiativeID: withDocs, Kind: domain.DocNote, Title: "B"})

	if _, err := svc.ArchiveInitiative(ctx, withDocs, DocumentChoice{}); !errors.Is(err, ErrDocumentChoiceRequired) {
		t.Fatalf("err = %v, want ErrDocumentChoiceRequired", err)
	}
	v, err := svc.GetInitiative(ctx, withDocs)
	if err != nil {
		t.Fatal(err)
	}
	if v.ArchivedAt != "" {
		t.Error("initiative archived despite refusal")
	}
	docs, err := svc.ListDocuments(ctx, DocumentFilter{InitiativeID: withDocs})
	if err != nil || len(docs) != 2 {
		t.Fatalf("documents = %v, %v", docs, err)
	}

	without := newInitiative(t, svc, "Without")
	av, err := svc.ArchiveInitiative(ctx, without, DocumentChoice{})
	if err != nil {
		t.Fatal(err)
	}
	if av.ArchivedAt == "" || len(av.PromotedDocuments) != 0 {
		t.Errorf("view = %+v", av)
	}
}

func TestArchiveInitiativeChoices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("all", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := projectService(t)
		i := newInitiative(t, svc, "One")
		a := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocDesign, Title: "A"})
		b := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocNote, Title: "B"})
		v, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{All: true})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(v.PromotedDocuments, []string{a.ID, b.ID}) {
			t.Errorf("promoted = %v", v.PromotedDocuments)
		}
		for _, d := range []DocumentView{a, b} {
			got, err := svc.GetDocument(ctx, docID(t, d))
			if err != nil {
				t.Fatal(err)
			}
			if got.InitiativeID != "" || got.OriginInitiativeID != v.ID || got.Archived {
				t.Errorf("%s = %+v", d.ID, got)
			}
		}
	})

	t.Run("ids", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := projectService(t)
		i := newInitiative(t, svc, "One")
		a := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocDesign, Title: "A"})
		b := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocNote, Title: "B"})
		v, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{IDs: []int64{docID(t, b), docID(t, b)}})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(v.PromotedDocuments, []string{b.ID}) {
			t.Errorf("promoted = %v", v.PromotedDocuments)
		}
		gotA, _ := svc.GetDocument(ctx, docID(t, a))
		gotB, _ := svc.GetDocument(ctx, docID(t, b))
		if gotA.InitiativeID == "" || !gotA.Archived || gotB.InitiativeID != "" {
			t.Errorf("a = %+v, b = %+v", gotA, gotB)
		}
	})

	t.Run("none", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := projectService(t)
		i := newInitiative(t, svc, "One")
		a := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocDesign, Title: "A"})
		v, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{None: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(v.PromotedDocuments) != 0 {
			t.Errorf("promoted = %v", v.PromotedDocuments)
		}
		docs, err := svc.ListDocuments(ctx, DocumentFilter{})
		if err != nil || len(docs) != 0 {
			t.Errorf("visible documents = %v, %v", docs, err)
		}
		got, _ := svc.GetDocument(ctx, docID(t, a))
		if !got.Archived {
			t.Errorf("document = %+v", got)
		}
	})

	t.Run("foreign or unknown", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := projectService(t)
		i := newInitiative(t, svc, "One")
		other := newInitiative(t, svc, "Other")
		mine := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocDesign, Title: "A"})
		foreign := newDocument(t, svc, DocumentInput{InitiativeID: other, Kind: domain.DocDesign, Title: "F"})
		for _, ids := range [][]int64{{docID(t, foreign)}, {999}, {docID(t, mine), docID(t, foreign)}} {
			if _, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{IDs: ids}); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("ids %v: err = %v, want ErrInvalid", ids, err)
			}
		}
		v, _ := svc.GetInitiative(ctx, i)
		got, _ := svc.GetDocument(ctx, docID(t, mine))
		if v.ArchivedAt != "" || got.InitiativeID != v.ID {
			t.Errorf("state changed: %+v, %+v", v, got)
		}
	})

	t.Run("slug clash", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := projectService(t)
		i := newInitiative(t, svc, "One")
		first := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocDesign, Title: "Shape"})
		second := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocNote, Title: "Other"})
		newDocument(t, svc, DocumentInput{Kind: domain.DocNote, Title: "Other"})
		_, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{All: true})
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("err = %v, want ErrConflict", err)
		}
		want := "cannot promote " + second.ID + ": another project-wide document already uses the slug \"other\"; promote " + second.ID + " on its own with a new slug, then archive again"
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want it to contain %q", err, want)
		}
		v, _ := svc.GetInitiative(ctx, i)
		got, _ := svc.GetDocument(ctx, docID(t, first))
		if v.ArchivedAt != "" || got.InitiativeID != v.ID {
			t.Errorf("state changed: %+v, %+v", v, got)
		}
	})
}

func TestArchiveEffects(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	ctx := t.Context()
	i, m := taskMilestone(t, svc)
	task := readyTask(t, svc, m, "T")
	other := newInitiative(t, svc, "Other")

	v, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListInitiatives(ctx, ListOptions{})
	if err != nil || len(list) != 1 || list[0].ID != "I-2" {
		t.Fatalf("list = %v, %v (other %d)", list, err, other)
	}
	all, err := svc.ListInitiatives(ctx, ListOptions{IncludeArchived: true})
	if err != nil || len(all) != 2 || all[0].ArchivedAt != v.ArchivedAt || v.ArchivedAt == "" {
		t.Fatalf("all = %v, %v", all, err)
	}
	if ms, err := svc.ListMilestones(ctx, i, ListOptions{}); err != nil || len(ms) != 0 {
		t.Errorf("milestones = %v, %v", ms, err)
	}
	mv, err := svc.GetMilestone(ctx, m)
	if err != nil || !mv.Archived {
		t.Errorf("milestone = %+v, %v", mv, err)
	}
	tv, err := svc.GetTask(ctx, task)
	if err != nil || !tv.Archived {
		t.Errorf("task = %+v, %v", tv, err)
	}

	refused := func() {
		t.Helper()
		checks := map[string]error{}
		_, checks["CreateMilestone"] = svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: i, Title: "N"})
		_, checks["CreateTask"] = svc.CreateTask(ctx, TaskInput{MilestoneID: m, Title: "N"})
		_, checks["UpdateTask"] = svc.UpdateTask(ctx, task, TaskPatch{Title: strPtr("x")})
		_, checks["SetTaskStatus"] = svc.SetTaskStatus(ctx, task, domain.StatusInProgress, "")
		_, checks["AddTaskNote"] = svc.AddTaskNote(ctx, task, domain.NoteGeneral, "n")
		_, checks["CreateDocument"] = svc.CreateDocument(ctx, DocumentInput{InitiativeID: i, Kind: domain.DocNote, Title: "D"})
		for name, err := range checks {
			if !errors.Is(err, ErrArchived) {
				t.Errorf("%s: err = %v, want ErrArchived", name, err)
			}
		}
	}
	refused()

	if _, err := svc.UnarchiveInitiative(ctx, i); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: i, Title: "N"}); err != nil {
		t.Errorf("CreateMilestone after unarchive: %v", err)
	}
	if _, err := svc.AddTaskNote(ctx, task, domain.NoteGeneral, "n"); err != nil {
		t.Errorf("AddTaskNote after unarchive: %v", err)
	}
	if tv, _ := svc.GetTask(ctx, task); tv.Archived {
		t.Error("task still archived")
	}
}

func TestArchiveIsIdempotentAndGuarded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, calls := guardedService(t, nil)
	i := newInitiative(t, svc, "One")
	m1 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: i, Title: "A"}))
	m2 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: i, Title: "B"}))

	first, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{})
	if err != nil {
		t.Fatal(err)
	}
	want := []guardCall{{"archive", "I-1", []int64{m1, m2}}}
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("guard calls = %+v, want %+v", *calls, want)
	}
	second, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{})
	if err != nil || second.ArchivedAt != first.ArchivedAt || len(*calls) != 1 {
		t.Errorf("second archive = %+v, %v, calls %d", second, err, len(*calls))
	}
	if _, err := svc.UnarchiveInitiative(ctx, i); err != nil {
		t.Fatal(err)
	}
	if got := (*calls)[1]; got.Action != "unarchive" || got.Target != "I-1" || !slices.Equal(got.Milestones, []int64{m1, m2}) {
		t.Errorf("unarchive call = %+v", got)
	}
	if _, err := svc.UnarchiveInitiative(ctx, i); err != nil || len(*calls) != 2 {
		t.Errorf("second unarchive: %v, calls %d", err, len(*calls))
	}

	refuse := errors.New("loop running")
	rsvc, _ := guardedService(t, refuse)
	ri := newInitiative(t, rsvc, "R")
	if _, err := rsvc.ArchiveInitiative(ctx, ri, DocumentChoice{}); !errors.Is(err, refuse) {
		t.Errorf("archive err = %v", err)
	}
	if v, _ := rsvc.GetInitiative(ctx, ri); v.ArchivedAt != "" {
		t.Error("archived despite guard")
	}
	// Archive directly through the store to test unarchive refusal.
	if err := rsvc.Store().SetInitiativeArchived(ctx, ri, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := rsvc.UnarchiveInitiative(ctx, ri); !errors.Is(err, refuse) {
		t.Errorf("unarchive err = %v", err)
	}
	if v, _ := rsvc.GetInitiative(ctx, ri); v.ArchivedAt == "" {
		t.Error("unarchived despite guard")
	}
}

func TestArchiveDocument(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	d := newDocument(t, svc, DocumentInput{Kind: domain.DocNote, Title: "Doc"})
	id := docID(t, d)

	v, err := svc.ArchiveDocument(ctx, id)
	if err != nil || !v.Archived || v.ArchivedAt == "" {
		t.Fatalf("archive = %+v, %v", v, err)
	}
	if docs, _ := svc.ListDocuments(ctx, DocumentFilter{}); len(docs) != 0 {
		t.Errorf("listed %v", docs)
	}
	if docs, _ := svc.ListDocuments(ctx, DocumentFilter{IncludeArchived: true}); len(docs) != 1 {
		t.Errorf("include archived listed %v", docs)
	}
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Title: strPtr("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("update err = %v", err)
	}
	again, err := svc.ArchiveDocument(ctx, id)
	if err != nil || again.ArchivedAt != v.ArchivedAt {
		t.Errorf("second archive = %+v, %v", again, err)
	}
	un, err := svc.UnarchiveDocument(ctx, id)
	if err != nil || un.Archived || un.ArchivedAt != "" {
		t.Errorf("unarchive = %+v, %v", un, err)
	}
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Title: strPtr("x")}); err != nil {
		t.Errorf("update after unarchive: %v", err)
	}

	i := newInitiative(t, svc, "One")
	in := newDocument(t, svc, DocumentInput{InitiativeID: i, Kind: domain.DocNote, Title: "In"})
	inID := docID(t, in)
	if _, err := svc.ArchiveDocument(ctx, inID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveInitiative(ctx, i, DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	un, err = svc.UnarchiveDocument(ctx, inID)
	if err != nil || !un.Archived || un.ArchivedAt != "" {
		t.Errorf("unarchive in archived initiative = %+v, %v", un, err)
	}
}

func TestArchiveIsProjectScoped(t *testing.T) {
	t.Parallel()
	st, mine, theirs := twoWorlds(t)
	ctx := t.Context()
	svc := newService(t, st, theirs.project.ID)

	if _, err := svc.ArchiveInitiative(ctx, mine.initiative.ID, DocumentChoice{All: true}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ArchiveInitiative: %v", err)
	}
	if _, err := svc.UnarchiveInitiative(ctx, mine.initiative.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UnarchiveInitiative: %v", err)
	}
	for _, d := range []domain.Document{mine.initDoc, mine.projectDoc} {
		if _, err := svc.ArchiveDocument(ctx, d.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ArchiveDocument: %v", err)
		}
		if _, err := svc.UnarchiveDocument(ctx, d.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("UnarchiveDocument: %v", err)
		}
	}
	got, err := newService(t, st, mine.project.ID).GetInitiative(ctx, mine.initiative.ID)
	if err != nil || got.ArchivedAt != "" {
		t.Errorf("initiative changed: %+v, %v", got, err)
	}
}
