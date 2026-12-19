package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestStatusText(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if out := e.mustRun("status"); !strings.Contains(out, "no initiatives") {
		t.Errorf("empty status = %q, want \"no initiatives\"", out)
	}

	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("initiative", "create", "Beta")
	e.mustRun("milestone", "create", "I-1", "First")
	e.mustRun("milestone", "create", "I-1", "Second", "--depends-on", "M-1")
	e.mustRun("milestone", "create", "I-1", "Third", "--depends-on", "M-1,M-2")
	e.mustRun("milestone", "create", "I-2", "Solo")
	for _, title := range []string{"a", "b", "c", "d", "e"} {
		e.mustRun("task", "create", "M-1", title, "--description", "d", "--criteria", "c")
	}
	e.mustRun("task", "status", "T-1", "TODO")
	e.mustRun("task", "status", "T-2", "TODO")
	e.mustRun("task", "status", "T-3", "TODO")
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		e.mustRun("task", "status", id, "IN_PROGRESS")
	}
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		e.mustRun("task", "status", id, "DONE", "--reason", "ok")
	}
	e.mustRun("task", "status", "T-4", "TODO")
	e.mustRun("task", "status", "T-5", "TODO")
	svc := e.service()
	for _, title := range []string{"Design", "Notes"} {
		if _, err := svc.CreateDocument(context.Background(), service.DocumentInput{
			InitiativeID: 1, Kind: domain.DocDesign, Title: title, Body: "body",
		}); err != nil {
			t.Fatal(err)
		}
	}

	var view service.StatusView
	e.mustJSON(&view, "status")
	status := map[string]string{}
	for _, i := range view.Initiatives {
		for _, m := range i.Milestones {
			status[m.ID] = m.Status
		}
	}

	out := e.mustRun("status")
	for _, want := range []string{
		"I-1 Alpha  (5 tasks: 3 DONE, 2 TODO)",
		"I-2 Beta  (0 tasks)",
		"  M-1 [" + status["M-1"] + "] First  (5 tasks: 3 DONE, 2 TODO)",
		"  M-2 [" + status["M-2"] + "] Second  depends on M-1  (0 tasks)",
		"  M-3 [" + status["M-3"] + "] Third  depends on M-1, M-2  (0 tasks)",
		"  M-4 [" + status["M-4"] + "] Solo  (0 tasks)",
		"  documents: 2",
		"  documents: 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status output lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "I-1 ") > strings.Index(out, "I-2 ") {
		t.Errorf("initiatives out of order:\n%s", out)
	}
}

func TestStatusFilters(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("initiative", "create", "Beta")
	e.mustRun("milestone", "create", "I-2", "Solo")

	out := e.mustRun("status", "--initiative", "i-2")
	if !strings.Contains(out, "I-2 Beta") || strings.Contains(out, "Alpha") {
		t.Errorf("filtered status = %q", out)
	}

	e.mustRun("initiative", "archive", "I-1", "--promote", "none")
	if out := e.mustRun("status"); strings.Contains(out, "Alpha") {
		t.Errorf("status shows the archived initiative:\n%s", out)
	}
	if out := e.mustRun("status", "--archived"); !strings.Contains(out, "I-1 Alpha") {
		t.Errorf("status --archived lacks the archived initiative:\n%s", out)
	}

	_, err := e.run("status", "--initiative", "I-9")
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative: err = %v, want ErrNotFound", err)
	}

	var view service.StatusView
	e.mustJSON(&view, "status", "--archived")
	if len(view.Initiatives) != 2 || view.Initiatives[0].ID != "I-1" || view.Initiatives[1].Milestones[0].ID != "M-1" {
		t.Errorf("view = %+v", view)
	}
	e.mustJSON(&view, "status", "--initiative", "I-2")
	if len(view.Initiatives) != 1 || view.Initiatives[0].Title != "Beta" {
		t.Errorf("filtered view = %+v", view)
	}
}
