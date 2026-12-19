package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

func planningFixture(t *testing.T) (*Store, domain.Project, domain.Initiative) {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	p := domain.Project{Slug: "proj", Name: "Project"}
	if err := s.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	i := domain.Initiative{ProjectID: p.ID, Slug: "init", Title: "Initiative"}
	if err := s.CreateInitiative(t.Context(), &i); err != nil {
		t.Fatal(err)
	}
	return s, p, i
}

func createMilestone(t *testing.T, s *Store, initiativeID int64, slug string, position int) domain.Milestone {
	t.Helper()
	m := domain.Milestone{InitiativeID: initiativeID, Slug: slug, Title: slug, Position: position}
	if err := s.CreateMilestone(t.Context(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTimestampsRoundTripInUTC(t *testing.T) {
	t.Parallel()
	s, _, i := planningFixture(t)
	zone := time.FixedZone("UTC+5", 5*60*60)
	at := time.Date(2026, 3, 4, 15, 6, 7, 123456789, zone)
	if err := s.SetInitiativeArchived(t.Context(), i.ID, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetInitiative(t.Context(), i.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ArchivedAt.Equal(at) {
		t.Errorf("ArchivedAt = %v, want %v", got.ArchivedAt, at)
	}
	if got.ArchivedAt.Location() != time.UTC {
		t.Errorf("ArchivedAt location = %v, want UTC", got.ArchivedAt.Location())
	}
}

func TestDeleteInitiativeRemovesChildren(t *testing.T) {
	t.Parallel()
	s, _, i := planningFixture(t)
	a := createMilestone(t, s, i.ID, "a", 1)
	b := createMilestone(t, s, i.ID, "b", 2)
	if err := s.SetMilestoneDependencies(t.Context(), b.ID, []int64{a.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteInitiative(t.Context(), i.ID); err != nil {
		t.Fatal(err)
	}
	var milestones, edges int
	err := s.db.QueryRowContext(t.Context(), `SELECT
		(SELECT COUNT(*) FROM milestones WHERE initiative_id = ?),
		(SELECT COUNT(*) FROM milestone_dependencies WHERE milestone_id IN (?, ?) OR depends_on_id IN (?, ?))`,
		i.ID, a.ID, b.ID, a.ID, b.ID).Scan(&milestones, &edges)
	if err != nil {
		t.Fatal(err)
	}
	if milestones != 0 || edges != 0 {
		t.Errorf("%d milestones and %d dependency rows remain, want 0 and 0", milestones, edges)
	}
}
