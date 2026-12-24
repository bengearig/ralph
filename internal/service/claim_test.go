package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/store"
)

// claimedService is a service whose loop guard is the claims of its project, as
// a server's are.
func claimedService(t *testing.T) *Service {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, Options{ProjectID: implicit.Project.ID, LoopGuard: ClaimGuard})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func claimFor(t *testing.T, svc *Service, milestoneID int64, holder string) ClaimView {
	t.Helper()
	v, err := svc.ClaimMilestone(t.Context(), milestoneID, ClaimInput{Holder: holder, Host: "host-" + holder})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func wantClaimed(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrClaimed) || !errors.Is(err, looplock.ErrLoopRunning) {
		t.Errorf("%s = %v, want ErrClaimed and ErrLoopRunning", what, err)
	}
}

func TestClaimAndRelease(t *testing.T) {
	t.Parallel()
	svc := claimedService(t)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)

	first := claimFor(t, svc, ms, "a")
	if first.Work != domain.FormatID(domain.KindMilestone, ms) || first.Holder != "a" || first.StartedAt.IsZero() {
		t.Errorf("claim = %+v", first)
	}
	claimFor(t, svc, ms, "a")

	_, err := svc.ClaimMilestone(ctx, ms, ClaimInput{Holder: "b", Host: "other"})
	wantClaimed(t, "claim by another", err)
	if err == nil || !strings.Contains(err.Error(), "on host host-a since ") {
		t.Errorf("error = %v, want the holder's host and start", err)
	}
	_, err = svc.ReleaseClaim(ctx, ms, "b")
	wantClaimed(t, "release by another", err)
	if _, err := svc.ReleaseClaim(ctx, ms, " "); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("release by nobody = %v, want ErrInvalid", err)
	}
	if claims, err := svc.ListClaims(ctx); err != nil || len(claims) != 1 || claims[0].Holder != "a" {
		t.Fatalf("claims = %+v, %v", claims, err)
	}

	released, err := svc.ReleaseClaim(ctx, ms, "a")
	if err != nil || released == nil || released.Holder != "a" {
		t.Fatalf("release = %+v, %v", released, err)
	}
	if released, err = svc.ReleaseClaim(ctx, ms, "a"); err != nil || released != nil {
		t.Errorf("release again = %+v, %v, want nothing", released, err)
	}

	claimFor(t, svc, ms, "b")
	if released, err = svc.ForceReleaseClaim(ctx, ms); err != nil || released == nil || released.Holder != "b" {
		t.Errorf("force release = %+v, %v", released, err)
	}
	if released, err = svc.ForceReleaseClaim(ctx, ms); err != nil || released != nil {
		t.Errorf("force release again = %+v, %v, want nothing", released, err)
	}
}

func TestClaimRefusals(t *testing.T) {
	t.Parallel()
	svc := claimedService(t)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)

	if _, err := svc.ClaimMilestone(ctx, ms+100, ClaimInput{Holder: "a", Host: "h"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone = %v, want ErrNotFound", err)
	}
	if _, err := svc.ClaimMilestone(ctx, ms, ClaimInput{Host: "h"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("no holder = %v, want ErrInvalid", err)
	}
	if _, err := svc.ForceReleaseClaim(ctx, ms+100); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("force release of an unknown milestone = %v, want ErrNotFound", err)
	}
	if _, err := svc.ArchiveInitiative(ctx, in, DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClaimMilestone(ctx, ms, ClaimInput{Holder: "a", Host: "h"}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived initiative = %v, want ErrArchived", err)
	}
}

func TestClaimRefusesDeleteAndArchive(t *testing.T) {
	t.Parallel()
	svc := claimedService(t)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "T")
	claimFor(t, svc, ms, "a")

	for what, try := range map[string]func(context.Context) error{
		"delete task": func(ctx context.Context) error {
			_, err := svc.DeleteTask(ctx, task, true)
			return err
		},
		"delete milestone": func(ctx context.Context) error {
			_, err := svc.DeleteMilestone(ctx, ms, true)
			return err
		},
		"delete initiative": func(ctx context.Context) error {
			_, err := svc.DeleteInitiative(ctx, in, true)
			return err
		},
		"preview": func(ctx context.Context) error {
			_, err := svc.PreviewDelete(ctx, domain.KindMilestone, ms, true)
			return err
		},
		"archive": func(ctx context.Context) error {
			_, err := svc.ArchiveInitiative(ctx, in, DocumentChoice{})
			return err
		},
	} {
		wantClaimed(t, what, try(ctx))
	}

	if _, err := svc.ForceReleaseClaim(ctx, ms); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveInitiative(ctx, in, DocumentChoice{}); err != nil {
		t.Errorf("archive after the release: %v", err)
	}
	if _, err := svc.DeleteInitiative(ctx, in, true); err != nil {
		t.Errorf("delete after the release: %v", err)
	}
}

func TestClaimOfAOneOff(t *testing.T) {
	t.Parallel()
	svc := claimedService(t)
	ctx := t.Context()
	_, id := newOneOff(t, svc, "Busy")
	work, err := svc.ResolveWork(ctx, domain.FormatID(domain.KindTask, id))
	if err != nil {
		t.Fatal(err)
	}
	if got := claimFor(t, svc, work.MilestoneID, "a"); got.Work != work.DisplayID {
		t.Errorf("work = %s, want %s", got.Work, work.DisplayID)
	}

	_, err = svc.ConvertOneOff(ctx, id, ConvertInput{})
	wantClaimed(t, "convert", err)
	_, err = svc.DeleteTask(ctx, id, true)
	wantClaimed(t, "delete", err)

	if _, err := svc.ReleaseClaim(ctx, work.MilestoneID, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteTask(ctx, id, true); err != nil {
		t.Errorf("delete after the release: %v", err)
	}
}
