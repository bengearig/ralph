package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestCreateWithSlug(t *testing.T) {
	t.Parallel()
	taken := func(used ...string) func(string) error {
		return func(slug string) error {
			for _, u := range used {
				if u == slug {
					return store.ErrConflict
				}
			}
			return nil
		}
	}
	// record wraps create so the slug that was accepted is captured.
	run := func(requested, title, fallback string, create func(string) error) (string, error) {
		var got string
		err := createWithSlug(requested, title, fallback, func(slug string) error {
			if err := create(slug); err != nil {
				return err
			}
			got = slug
			return nil
		})
		return got, err
	}

	t.Run("requested slug is used as given", func(t *testing.T) {
		t.Parallel()
		got, err := run("my-slug", "Ignored", "x", taken())
		if err != nil || got != "my-slug" {
			t.Errorf("got %q, %v; want my-slug", got, err)
		}
	})
	t.Run("requested slug conflict is not retried", func(t *testing.T) {
		t.Parallel()
		_, err := run("my-slug", "Ignored", "x", taken("my-slug"))
		if !errors.Is(err, store.ErrConflict) {
			t.Errorf("error = %v, want ErrConflict", err)
		}
	})
	t.Run("invalid requested slug", func(t *testing.T) {
		t.Parallel()
		called := false
		err := createWithSlug("Not A Slug", "Title", "x", func(string) error { called = true; return nil })
		if !errors.Is(err, domain.ErrInvalid) || called {
			t.Errorf("error = %v, called = %v; want ErrInvalid and no create", err, called)
		}
	})
	t.Run("derived from the title with suffixes", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			used []string
			want string
		}{
			{nil, "hello-world"},
			{[]string{"hello-world"}, "hello-world-2"},
			{[]string{"hello-world", "hello-world-2"}, "hello-world-3"},
		} {
			got, err := run("", "Hello World", "x", taken(tc.used...))
			if err != nil || got != tc.want {
				t.Errorf("used %v: got %q, %v; want %q", tc.used, got, err, tc.want)
			}
		}
	})
	t.Run("fallback when the title has no slug", func(t *testing.T) {
		t.Parallel()
		got, err := run("", "###", "milestone", taken())
		if err != nil || got != "milestone" {
			t.Errorf("got %q, %v; want milestone", got, err)
		}
	})
	t.Run("stops after the attempt limit", func(t *testing.T) {
		t.Parallel()
		calls := 0
		err := createWithSlug("", "Stuck Title", "x", func(string) error { calls++; return store.ErrConflict })
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "Stuck Title") {
			t.Errorf("error = %v, want ErrConflict naming the title", err)
		}
		if calls != 100 {
			t.Errorf("create called %d times, want 100", calls)
		}
	})
	t.Run("another error returns at once", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		calls := 0
		err := createWithSlug("", "Title", "x", func(string) error { calls++; return boom })
		if !errors.Is(err, boom) || calls != 1 {
			t.Errorf("error = %v after %d calls, want boom after 1", err, calls)
		}
	})
}

func TestNextPosition(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	project := domain.Project{Slug: "proj", Name: "Project"}
	mustCreate(t, st.CreateProject(t.Context(), &project))
	svc := newService(t, st, project.ID)
	ctx := t.Context()

	i := domain.Initiative{ProjectID: project.ID, Slug: "init", Title: "Initiative"}
	mustCreate(t, st.CreateInitiative(ctx, &i))
	m := domain.Milestone{InitiativeID: i.ID, Slug: "first", Title: "First", Position: 1}
	mustCreate(t, st.CreateMilestone(ctx, &m))

	if got, err := svc.nextTaskPosition(ctx, m.ID); err != nil || got != 1 {
		t.Errorf("nextTaskPosition empty = %d, %v; want 1", got, err)
	}
	empty := domain.Initiative{ProjectID: project.ID, Slug: "empty", Title: "Empty"}
	mustCreate(t, st.CreateInitiative(ctx, &empty))
	if got, err := svc.nextMilestonePosition(ctx, empty.ID); err != nil || got != 1 {
		t.Errorf("nextMilestonePosition empty = %d, %v; want 1", got, err)
	}

	for _, pos := range []int{1, 4} {
		task := domain.Task{MilestoneID: m.ID, Title: "Task", Status: domain.StatusProposed, Position: pos}
		mustCreate(t, st.CreateTask(ctx, &task))
	}
	if got, err := svc.nextTaskPosition(ctx, m.ID); err != nil || got != 5 {
		t.Errorf("nextTaskPosition = %d, %v; want 5", got, err)
	}
	second := domain.Milestone{InitiativeID: i.ID, Slug: "second", Title: "Second", Position: 4}
	mustCreate(t, st.CreateMilestone(ctx, &second))
	if got, err := svc.nextMilestonePosition(ctx, i.ID); err != nil || got != 5 {
		t.Errorf("nextMilestonePosition = %d, %v; want 5", got, err)
	}
}
