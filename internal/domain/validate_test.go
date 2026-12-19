package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("a", 40)
	one := int64(1)
	validMilestone := func() Milestone {
		return Milestone{Slug: "m", Title: "M", Position: 1}
	}
	validTask := func() Task {
		return Task{Title: "T", Status: StatusTodo, Position: 1}
	}
	validDoc := func() Document {
		return Document{Slug: "d", Title: "D", Kind: DocDesign}
	}
	type validator interface{ Validate() error }
	cases := []struct {
		name  string
		v     validator
		field string // empty means the value must pass
	}{
		{"project ok", Project{Slug: "p", Name: "P"}, ""},
		{"project slug", Project{Slug: "P x", Name: "P"}, "Slug"},
		{"project name", Project{Slug: "p", Name: " "}, "Name"},

		{"repository ok", Repository{Name: "r", BaseBranch: "main"}, ""},
		{"repository name", Repository{BaseBranch: "main"}, "Name"},
		{"repository branch", Repository{Name: "r"}, "BaseBranch"},

		{"initiative ok", Initiative{Slug: "i", Title: "I"}, ""},
		{"initiative slug", Initiative{Slug: "", Title: "I"}, "Slug"},
		{"initiative title", Initiative{Slug: "i"}, "Title"},

		{"milestone ok", validMilestone(), ""},
		{"milestone ok with pr", func() Milestone {
			m := validMilestone()
			m.Git = MilestoneGit{BaseCommit: commit, HeadCommit: commit}
			m.PullRequest = PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 1}
			return m
		}(), ""},
		{"milestone slug", func() Milestone { m := validMilestone(); m.Slug = "A"; return m }(), "Slug"},
		{"milestone title", func() Milestone { m := validMilestone(); m.Title = ""; return m }(), "Title"},
		{"milestone position", func() Milestone { m := validMilestone(); m.Position = 0; return m }(), "Position"},
		{"milestone base", func() Milestone { m := validMilestone(); m.Git.BaseCommit = "xyz"; return m }(), "Git.BaseCommit"},
		{"milestone head", func() Milestone { m := validMilestone(); m.Git.HeadCommit = "xyz"; return m }(), "Git.HeadCommit"},
		{"milestone pr provider", func() Milestone {
			m := validMilestone()
			m.PullRequest = PullRequestRecord{Namespace: "o", Repository: "r", Number: 1}
			return m
		}(), "PullRequest.Provider"},
		{"milestone pr namespace", func() Milestone {
			m := validMilestone()
			m.PullRequest = PullRequestRecord{Provider: "g", Repository: "r", Number: 1}
			return m
		}(), "PullRequest.Namespace"},
		{"milestone pr repository", func() Milestone {
			m := validMilestone()
			m.PullRequest = PullRequestRecord{Provider: "g", Namespace: "o", Number: 1}
			return m
		}(), "PullRequest.Repository"},
		{"milestone pr number", func() Milestone {
			m := validMilestone()
			m.PullRequest = PullRequestRecord{Provider: "g", Namespace: "o", Repository: "r"}
			return m
		}(), "PullRequest.Number"},

		{"task ok", validTask(), ""},
		{"task ok blocked", func() Task {
			k := validTask()
			k.Status, k.BlockedReason, k.Commit = StatusBlocked, "why", commit
			return k
		}(), ""},
		{"task title", func() Task { k := validTask(); k.Title = ""; return k }(), "Title"},
		{"task status", func() Task { k := validTask(); k.Status = "NOPE"; return k }(), "Status"},
		{"task position", func() Task { k := validTask(); k.Position = 0; return k }(), "Position"},
		{"task failures", func() Task { k := validTask(); k.FailureCount = -1; return k }(), "FailureCount"},
		{"task blocked reason", func() Task { k := validTask(); k.Status = StatusBlocked; return k }(), "BlockedReason"},
		{"task commit", func() Task { k := validTask(); k.Commit = "ABC"; return k }(), "Commit"},

		{"note ok", TaskNote{Kind: NoteIteration, Body: "b"}, ""},
		{"note kind", TaskNote{Kind: "X", Body: "b"}, "Kind"},
		{"note body", TaskNote{Kind: NoteGeneral, Body: " "}, "Body"},

		{"document ok", validDoc(), ""},
		{"document ok promoted", func() Document { d := validDoc(); d.OriginInitiativeID = &one; return d }(), ""},
		{"document slug", func() Document { d := validDoc(); d.Slug = "a--b"; return d }(), "Slug"},
		{"document title", func() Document { d := validDoc(); d.Title = ""; return d }(), "Title"},
		{"document kind", func() Document { d := validDoc(); d.Kind = "memo"; return d }(), "Kind"},
		{"document kind unnormalized", func() Document { d := validDoc(); d.Kind = "Design"; return d }(), "Kind"},
		{"document origin", func() Document {
			d := validDoc()
			d.InitiativeID, d.OriginInitiativeID = &one, &one
			return d
		}(), "OriginInitiativeID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.v.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate() = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error %q does not name %s", err, tc.field)
			}
		})
	}
}
