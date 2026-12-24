package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func openTestApp(t *testing.T, e *planEnv) *app {
	t.Helper()
	a, err := openApp(context.Background(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func TestWorkHelperExactlyOne(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Init")
	e.mustRun("milestone", "create", "I-1", "Mile")
	e.mustRun("task", "quick", "Fix it")
	a := openTestApp(t, e)
	ctx := context.Background()

	for _, tc := range [][2]string{{"M-1", "T-1"}, {"", ""}} {
		_, _, err := a.work(ctx, tc[0], tc[1])
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--milestone") || !strings.Contains(err.Error(), "--task") {
			t.Errorf("work(%q, %q) err = %v, want ErrInvalid naming both flags", tc[0], tc[1], err)
		}
	}
	if w, _, err := a.work(ctx, "M-1", ""); err != nil || w.DisplayID != "M-1" || w.OneOff {
		t.Errorf("work milestone = %+v, %v", w, err)
	}
	if w, _, err := a.work(ctx, "", "T-1"); err != nil || w.DisplayID != "T-1" || !w.OneOff {
		t.Errorf("work task = %+v, %v", w, err)
	}
	if w, _, err := a.workArg(ctx, "m-1"); err != nil || w.DisplayID != "M-1" {
		t.Errorf("workArg = %+v, %v", w, err)
	}
}

func TestWorkHelperUsesImplicitServiceForOneOff(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Init")
	e.mustRun("milestone", "create", "I-1", "Mile")
	e.mustRun("task", "quick", "Fix it")
	a := openTestApp(t, e)
	ctx := context.Background()

	w, one, err := a.work(ctx, "", "T-1")
	if err != nil {
		t.Fatal(err)
	}
	if one == a {
		t.Fatal("one-off returned the same app")
	}
	mid := domain.FormatID(domain.KindMilestone, w.MilestoneID)
	if _, err := a.local.svc.GetMilestone(ctx, w.MilestoneID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("plain service err = %v, want ErrNotFound for %s", err, mid)
	}
	if _, err := one.application.GetMilestone(ctx, w.MilestoneID); err != nil {
		t.Errorf("implicit service: %v", err)
	}

	_, same, err := a.work(ctx, "M-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if same != a {
		t.Error("a real milestone must keep the same app")
	}
}
