package service

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

func jsonKeys(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func wantKeys(t *testing.T, name string, got map[string]any, want ...string) {
	t.Helper()
	slices.Sort(want)
	if keys := sortedKeys(got); !reflect.DeepEqual(keys, want) {
		t.Errorf("%s JSON keys = %v, want %v", name, keys, want)
	}
}

func TestViews(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("UTC+5", 5*60*60)
	created := time.Date(2026, 3, 4, 15, 6, 7, 0, zone)
	const createdUTC = "2026-03-04T10:06:07Z"

	t.Run("initiative", func(t *testing.T) {
		t.Parallel()
		i := domain.Initiative{ID: 3, Slug: "init", Title: "Init", Brief: "brief", CreatedAt: created, UpdatedAt: created}
		m := jsonKeys(t, initiativeView(i))
		wantKeys(t, "initiative", m, "id", "slug", "title", "brief", "created_at", "updated_at")
		if m["id"] != "I-3" || m["created_at"] != createdUTC {
			t.Errorf("id = %v, created_at = %v", m["id"], m["created_at"])
		}
		i.ArchivedAt = created
		v := initiativeView(i)
		v.PromotedDocuments = []string{"D-1"}
		wantKeys(t, "archived initiative", jsonKeys(t, v), "id", "slug", "title", "brief", "created_at", "updated_at", "archived_at", "promoted_documents")
		if v.ArchivedAt != createdUTC {
			t.Errorf("archived_at = %q", v.ArchivedAt)
		}
	})

	t.Run("milestone", func(t *testing.T) {
		t.Parallel()
		ms := domain.Milestone{ID: 2, InitiativeID: 1, Slug: "ms", Title: "MS", Description: "d", Position: 2, CreatedAt: created, UpdatedAt: created}
		tasks := []domain.Task{{Status: domain.StatusDone}, {Status: domain.StatusDone}, {Status: domain.StatusTodo}}
		v := milestoneView(ms, tasks, false, false)
		m := jsonKeys(t, v)
		wantKeys(t, "milestone", m, "id", "initiative_id", "slug", "title", "description", "position", "status", "task_counts", "created_at", "updated_at")
		if m["id"] != "M-2" || m["initiative_id"] != "I-1" || m["created_at"] != createdUTC {
			t.Errorf("ids/time = %v %v %v", m["id"], m["initiative_id"], m["created_at"])
		}
		if v.Status != domain.MilestoneInProgress {
			t.Errorf("status = %q, want %q", v.Status, domain.MilestoneInProgress)
		}
		if want := map[string]int{"DONE": 2, "TODO": 1}; !reflect.DeepEqual(v.TaskCounts, want) {
			t.Errorf("task_counts = %v, want %v", v.TaskCounts, want)
		}
		if empty := milestoneView(ms, nil, false, false); empty.Status != domain.MilestoneEmpty || len(empty.TaskCounts) != 0 {
			t.Errorf("empty milestone = %+v", empty)
		}

		ms.Git = domain.MilestoneGit{Branch: "b", BaseCommit: "c1", HeadCommit: "c2"}
		ms.PullRequest = domain.PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 7}
		full := milestoneView(ms, tasks, true, false)
		full.DependsOn = []string{"M-1"}
		m = jsonKeys(t, full)
		wantKeys(t, "full milestone", m, "id", "initiative_id", "slug", "title", "description", "position", "status", "task_counts",
			"depends_on", "branch", "base_commit", "head_commit", "created_at", "updated_at", "archived", "pull_request")
		wantKeys(t, "pull request", m["pull_request"].(map[string]any), "provider", "namespace", "repository", "number")
		full.PullRequest.URL = "https://example.test/pr/7"
		wantKeys(t, "pull request with url", jsonKeys(t, full)["pull_request"].(map[string]any), "provider", "namespace", "repository", "number", "url")
	})

	t.Run("task", func(t *testing.T) {
		t.Parallel()
		task := domain.Task{ID: 12, MilestoneID: 4, Title: "T", Description: "d", AcceptanceCriteria: "a", Status: domain.StatusInProgress, Position: 1, CreatedAt: created, UpdatedAt: created}
		v := taskView(task, nil, false, false)
		m := jsonKeys(t, v)
		wantKeys(t, "task", m, "id", "milestone_id", "title", "description", "acceptance_criteria", "status", "allowed_next", "position", "failure_count", "created_at", "updated_at")
		if m["id"] != "T-12" || m["milestone_id"] != "M-4" || m["updated_at"] != createdUTC {
			t.Errorf("ids/time = %v %v %v", m["id"], m["milestone_id"], m["updated_at"])
		}
		var want []string
		for _, s := range domain.StatusInProgress.AllowedNext() {
			want = append(want, string(s))
		}
		if !reflect.DeepEqual(v.AllowedNext, want) {
			t.Errorf("allowed_next = %v, want %v", v.AllowedNext, want)
		}
		if done := taskView(domain.Task{Status: domain.StatusDone}, nil, false, false); done.AllowedNext == nil || len(done.AllowedNext) != 0 {
			t.Errorf("terminal allowed_next = %#v, want empty non-nil", done.AllowedNext)
		}

		task.BlockedReason, task.Commit, task.FailureCount = "why", "abc", 2
		notes := []domain.TaskNote{{ID: 5, Kind: domain.NoteIteration, Body: "b", CreatedAt: created}}
		m = jsonKeys(t, taskView(task, notes, true, false))
		wantKeys(t, "full task", m, "id", "milestone_id", "title", "description", "acceptance_criteria", "status", "allowed_next", "position", "failure_count",
			"blocked_reason", "commit", "notes", "created_at", "updated_at", "archived")
		note := m["notes"].([]any)[0].(map[string]any)
		wantKeys(t, "note", note, "id", "kind", "body", "created_at")
		if note["id"] != "N-5" || note["kind"] != "ITERATION" || note["created_at"] != createdUTC {
			t.Errorf("note = %v", note)
		}
	})

	t.Run("document", func(t *testing.T) {
		t.Parallel()
		d := domain.Document{ID: 9, Kind: domain.DocDecision, Slug: "s", Title: "T", Body: "body", CreatedAt: created, UpdatedAt: created}
		m := jsonKeys(t, documentView(d, false, false))
		wantKeys(t, "document", m, "id", "kind", "slug", "title", "created_at", "updated_at")
		if m["id"] != "D-9" || m["kind"] != "decision" {
			t.Errorf("id/kind = %v %v", m["id"], m["kind"])
		}

		initiative, origin := int64(1), int64(2)
		d.InitiativeID, d.OriginInitiativeID, d.ArchivedAt = &initiative, &origin, created
		v := documentView(d, true, false)
		wantKeys(t, "full document", jsonKeys(t, v), "id", "initiative_id", "origin_initiative_id", "kind", "slug", "title", "body", "created_at", "updated_at", "archived_at", "archived")
		if v.InitiativeID != "I-1" || v.OriginInitiativeID != "I-2" || v.ArchivedAt != createdUTC || !v.Archived {
			t.Errorf("view = %+v", v)
		}
		d.ArchivedAt = time.Time{}
		if v := documentView(d, false, true); !v.Archived || v.ArchivedAt != "" {
			t.Errorf("document of an archived initiative = %+v", v)
		}
	})

	t.Run("status and delete", func(t *testing.T) {
		t.Parallel()
		status := StatusView{Initiatives: []InitiativeStatus{{ID: "I-1", Title: "T", TaskCounts: map[string]int{}, Milestones: []MilestoneView{}}}}
		m := jsonKeys(t, status)
		wantKeys(t, "status", m, "initiatives", "one_off_tasks")
		wantKeys(t, "initiative status", m["initiatives"].([]any)[0].(map[string]any), "id", "title", "task_counts", "milestones", "documents")

		wantKeys(t, "delete", jsonKeys(t, DeleteView{ID: "T-1", Kind: "task", Deleted: map[string]int{"tasks": 1}}), "id", "kind", "deleted")
		wantKeys(t, "delete with dependents", jsonKeys(t, DeleteView{ID: "M-1", Kind: "milestone", Deleted: map[string]int{}, Dependents: []string{"M-5 depends on M-1"}}), "id", "kind", "deleted", "dependents")
	})
}
