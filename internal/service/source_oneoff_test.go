package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func linkHidden(t *testing.T, env indexedEnv, hiddenInitiative int64, number int) {
	t.Helper()
	src := sourceInput(hiddenInitiative)
	src.IssueNumber = number
	if err := env.st.CreateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSource(t *testing.T) {
	t.Parallel()
	f := newWorkFixture(t)
	env := f.env
	ctx := t.Context()
	tid := oneOff(t, env, "Fix it")
	is, _ := implicitRows(t, env.st, env.svc.projectID)
	hidden := is[0].ID
	realID := mustID(t, domain.KindInitiative, f.initiative.ID)

	got, err := env.svc.ResolveSource(ctx, f.initiative.ID)
	if want := (SourceTarget{InitiativeID: realID, Display: f.initiative.ID}); err != nil || got != want {
		t.Errorf("I-n = %+v, %v; want %+v", got, err, want)
	}

	taskID := domain.FormatID(domain.KindTask, tid)
	got, err = env.svc.ResolveSource(ctx, taskID)
	if want := (SourceTarget{InitiativeID: hidden, TaskID: tid, Display: taskID}); err != nil || got != want {
		t.Errorf("T-n of a one-off = %+v, %v; want %+v", got, err, want)
	}

	_, err = env.svc.ResolveSource(ctx, f.task)
	wantMsg := f.task + " is not a one-off task; use its initiative " + f.initiative.ID
	if !errors.Is(err, domain.ErrInvalid) || err == nil || !strings.Contains(err.Error(), wantMsg) {
		t.Errorf("T-n of a real milestone = %v, want ErrInvalid containing %q", err, wantMsg)
	}

	if _, err := env.svc.ResolveSource(ctx, domain.FormatID(domain.KindInitiative, hidden)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("hidden I-n = %v, want ErrNotFound", err)
	}

	for _, bad := range []string{"M-1", "D-1", "x"} {
		_, err := env.svc.ResolveSource(ctx, bad)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "I-<number>") || !strings.Contains(err.Error(), "T-<number>") {
			t.Errorf("ResolveSource(%q) = %v, want ErrInvalid naming both forms", bad, err)
		}
	}
}

func TestTaskViewCarriesSourceOfOneOff(t *testing.T) {
	t.Parallel()
	f := newWorkFixture(t)
	env := f.env
	ctx := t.Context()
	linked := oneOff(t, env, "Linked")
	plain := oneOff(t, env, "Plain")
	is, _ := implicitRows(t, env.st, env.svc.projectID)
	for _, i := range is {
		if i.Title == "Linked" {
			linkHidden(t, env, i.ID, 7)
		}
	}
	src, err := env.st.GetInitiativeSource(ctx, mustHidden(t, is, "Linked"))
	if err != nil {
		t.Fatal(err)
	}
	src.DriftFlaggedAt = sourceTime
	if err := env.st.UpdateInitiativeSource(ctx, &src); err != nil {
		t.Fatal(err)
	}

	v, err := env.svc.GetTask(ctx, linked)
	if err != nil {
		t.Fatal(err)
	}
	if v.Source == nil || !v.Source.Drift || v.Source.Number != 7 || v.Source.Repository != "widgets" {
		t.Fatalf("Source = %+v, want the link with drift", v.Source)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"source":{`) || strings.Contains(string(raw), "initiative_id") {
		t.Errorf("json = %s, want a source and no initiative ID", raw)
	}

	listed, err := env.svc.ListTasks(ctx, TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, lv := range listed {
		switch lv.ID {
		case domain.FormatID(domain.KindTask, linked):
			if lv.Source == nil {
				t.Errorf("listed linked one-off has no source")
			}
		default:
			if lv.Source != nil {
				t.Errorf("%s lists a source: %+v", lv.ID, lv.Source)
			}
		}
	}

	for name, id := range map[string]int64{"one-off without a link": plain, "normal task": mustID(t, domain.KindTask, f.task)} {
		v, err := env.svc.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Source != nil {
			t.Errorf("%s: Source = %+v, want nil", name, v.Source)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"source"`) {
			t.Errorf("%s: json = %s, want no source key", name, raw)
		}
	}
}

func mustHidden(t *testing.T, is []domain.Initiative, title string) int64 {
	t.Helper()
	for _, i := range is {
		if i.Title == title {
			return i.ID
		}
	}
	t.Fatalf("no hidden initiative %q", title)
	return 0
}
