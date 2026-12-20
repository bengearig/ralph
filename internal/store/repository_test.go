package store_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type repoFixture struct {
	st         store.Store
	project    domain.Project
	initiative domain.Initiative
	milestone  domain.Milestone
}

func newRepoFixture(t *testing.T) repoFixture {
	t.Helper()
	ctx := t.Context()
	s, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	f := repoFixture{st: s}
	f.project = domain.Project{Slug: "proj", Name: "Project"}
	if err := s.CreateProject(ctx, &f.project); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	f.initiative = domain.Initiative{ProjectID: f.project.ID, Slug: "init", Title: "Initiative", Brief: "Brief"}
	if err := s.CreateInitiative(ctx, &f.initiative); err != nil {
		t.Fatalf("CreateInitiative: %v", err)
	}
	f.milestone = domain.Milestone{InitiativeID: f.initiative.ID, Slug: "mile", Title: "Milestone", Position: 1}
	if err := s.CreateMilestone(ctx, &f.milestone); err != nil {
		t.Fatalf("CreateMilestone: %v", err)
	}
	return f
}

func (f repoFixture) addRepository(t *testing.T, name string) domain.Repository {
	t.Helper()
	r := domain.Repository{
		ProjectID:  f.project.ID,
		Name:       name,
		RemoteURL:  "https://example.com/" + name + ".git",
		BaseBranch: "main",
	}
	if err := f.st.CreateRepository(t.Context(), &r); err != nil {
		t.Fatalf("CreateRepository %s: %v", name, err)
	}
	return r
}

func TestMilestoneRepositoryDefaultsToPrimary(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	first := f.addRepository(t, "first")
	second := f.addRepository(t, "second")

	got, err := store.MilestoneRepository(t.Context(), f.st, f.milestone)
	if err != nil {
		t.Fatalf("MilestoneRepository: %v", err)
	}
	if got.ID != first.ID || !got.Primary {
		t.Fatalf("got repository %d (primary %v), want primary %d", got.ID, got.Primary, first.ID)
	}

	if err := f.st.SetPrimaryRepository(t.Context(), second.ID); err != nil {
		t.Fatalf("SetPrimaryRepository: %v", err)
	}
	got, err = store.MilestoneRepository(t.Context(), f.st, f.milestone)
	if err != nil {
		t.Fatalf("MilestoneRepository after move: %v", err)
	}
	if got.ID != second.ID || !got.Primary {
		t.Fatalf("got repository %d (primary %v), want new primary %d", got.ID, got.Primary, second.ID)
	}
}

func TestMilestoneRepositoryExplicit(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.addRepository(t, "first")
	other := f.addRepository(t, "other")

	f.milestone.RepositoryID = &other.ID
	if err := f.st.UpdateMilestone(t.Context(), &f.milestone); err != nil {
		t.Fatalf("UpdateMilestone: %v", err)
	}

	got, err := store.MilestoneRepository(t.Context(), f.st, f.milestone)
	if err != nil {
		t.Fatalf("MilestoneRepository: %v", err)
	}
	if got.ID != other.ID || got.Primary {
		t.Fatalf("got repository %d (primary %v), want non-primary %d", got.ID, got.Primary, other.ID)
	}
}

func TestMilestoneRepositoryNoPrimary(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)

	_, err := store.MilestoneRepository(t.Context(), f.st, f.milestone)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), f.project.Slug) {
		t.Fatalf("error %q does not name project slug %q", err, f.project.Slug)
	}
}

func TestMilestoneRepositoryMissingInitiative(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.addRepository(t, "first")

	m := f.milestone
	m.InitiativeID = f.initiative.ID + 1000
	_, err := store.MilestoneRepository(t.Context(), f.st, m)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}
