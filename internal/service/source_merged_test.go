package service

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
)

func TestIssueFullyMerged(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	ctx := t.Context()
	issue := testIssue()
	other := testIssue()
	other.Ref.Number = 99

	sourced := func(i issuetracker.Issue) int64 {
		t.Helper()
		v, err := svc.CreateInitiativeFromIssue(ctx, i)
		if err != nil {
			t.Fatal(err)
		}
		return parseID(t, v.ID)
	}
	milestone := func(in int64) int64 {
		t.Helper()
		return milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "M"}))
	}
	merge := func(m int64) {
		t.Helper()
		if _, err := svc.RecordMilestoneMerged(ctx, m, mergedTime); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, ref issuetracker.Ref, want bool) {
		t.Helper()
		got, err := svc.IssueFullyMerged(ctx, ref)
		if err != nil || got != want {
			t.Fatalf("%s: IssueFullyMerged = %v, %v; want %v", name, got, err, want)
		}
	}

	check("no initiative", issue.Ref, false)

	first := sourced(issue)
	check("no milestones", issue.Ref, false)
	m1, m2 := milestone(first), milestone(first)
	merge(m1)
	check("one unmerged", issue.Ref, false)
	merge(m2)
	check("all merged", issue.Ref, true)

	second := sourced(issue)
	check("second without milestones", issue.Ref, false)
	m3 := milestone(second)
	check("second unmerged", issue.Ref, false)
	merge(m3)
	check("both merged", issue.Ref, true)

	third := sourced(issue)
	milestone(third)
	check("third unmerged", issue.Ref, false)
	if _, err := svc.ArchiveInitiative(ctx, third, DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	check("unfinished archived ignored", issue.Ref, true)

	check("other issue", other.Ref, false)
	unfinished := sourced(other)
	milestone(unfinished)
	check("other issue unmerged", other.Ref, false)
	check("first issue unaffected", issue.Ref, true)

	for _, in := range []int64{first, second} {
		if _, err := svc.ArchiveInitiative(ctx, in, DocumentChoice{}); err != nil {
			t.Fatal(err)
		}
	}
	check("only archived remain", issue.Ref, false)
}

func TestIssueFullyMergedCountsOneOffs(t *testing.T) {
	t.Parallel()
	issue := testIssue()

	type env struct {
		t   *testing.T
		svc *Service
	}
	oneOff := func(e env) (task, milestone int64) {
		e.t.Helper()
		v, err := e.svc.CreateOneOffFromIssue(e.t.Context(), issue)
		if err != nil {
			e.t.Fatal(err)
		}
		w, err := e.svc.WithImplicit().ResolveWork(e.t.Context(), v.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		id, err := domain.ParseID(domain.KindTask, v.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		return id, w.MilestoneID
	}
	check := func(e env, name string, want bool) {
		e.t.Helper()
		got, err := e.svc.WithImplicit().IssueFullyMerged(e.t.Context(), issue.Ref)
		if err != nil || got != want {
			e.t.Fatalf("%s: IssueFullyMerged = %v, %v; want %v", name, got, err, want)
		}
	}
	merge := func(e env, m int64) {
		e.t.Helper()
		if _, err := e.svc.WithImplicit().RecordMilestoneMerged(e.t.Context(), m, mergedTime); err != nil {
			e.t.Fatal(err)
		}
	}
	newEnv := func(t *testing.T) env {
		svc, _, _ := taskSvc(t, 0)
		return env{t, svc}
	}

	t.Run("merged alone", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		_, m := oneOff(e)
		check(e, "unmerged", false)
		merge(e, m)
		check(e, "merged", true)
	})

	t.Run("with an unmerged initiative", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		_, m := oneOff(e)
		v, err := e.svc.CreateInitiativeFromIssue(t.Context(), issue)
		if err != nil {
			t.Fatal(err)
		}
		newMilestone(t, e.svc, MilestoneInput{InitiativeID: parseID(t, v.ID), Title: "M"})
		merge(e, m)
		check(e, "initiative unmerged", false)
	})

	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		task, _ := oneOff(e)
		if _, err := e.svc.WithImplicit().SetTaskStatus(t.Context(), task, domain.StatusCancelled, "dropped"); err != nil {
			t.Fatal(err)
		}
		check(e, "cancelled", false)
	})
}
