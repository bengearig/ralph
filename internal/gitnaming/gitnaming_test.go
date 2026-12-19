package gitnaming

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

var (
	sso   = Ref{ID: "I-1", Slug: "sso", Title: "Single sign-on"}
	login = Ref{ID: "M-2", Slug: "login", Title: "Login"}
	task  = TaskRef{ID: "T-3", Title: "Add route"}
)

const defaultBranch = "ralph/{{.Milestone.Slug}}"

func TestBranchName(t *testing.T) {
	t.Parallel()
	good := []struct{ tmpl, want string }{
		{"{{.Initiative.Slug}}/{{.Milestone.ID}}-{{.Milestone.Slug}}", "sso/M-2-login"},
		{defaultBranch, "ralph/login"},
		{"  ralph/{{.Milestone.Slug}}\n", "ralph/login"},
	}
	for _, tc := range good {
		got, err := BranchName(tc.tmpl, sso, login)
		if err != nil || got != tc.want {
			t.Errorf("BranchName(%q) = %q, %v; want %q", tc.tmpl, got, err, tc.want)
		}
	}

	invalid := []string{"", "a b", "-x", "/x", "x/", "x.lock", "x.", "a..b", "a//b", "a@{b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", `a\b`, "a/.hidden", "a\x01b", "a\x7fb"}
	for _, out := range invalid {
		_, err := BranchName("{{`"+out+"`}}", sso, login)
		if err == nil {
			t.Errorf("BranchName rendering %q: want an error", out)
			continue
		}
		if !strings.Contains(err.Error(), "git.branch_template") || !strings.Contains(err.Error(), "produced "+strconv.Quote(out)) {
			t.Errorf("BranchName rendering %q: error %q does not name the key and quote the result", out, err)
		}
	}
	if validateBranch(" x") == nil {
		t.Error(`validateBranch(" x"): want an error`)
	}

	for name, tmpl := range map[string]string{"unknown field": "{{.Milestone.Nope}}", "syntax error": "{{.Milestone.Slug"} {
		_, err := BranchName(tmpl, sso, login)
		if err == nil || !strings.Contains(err.Error(), "git.branch_template") {
			t.Errorf("%s: err = %v, want one naming git.branch_template", name, err)
		}
	}
}

func TestMilestoneBranch(t *testing.T) {
	t.Parallel()
	got, err := MilestoneBranch("{{.Milestone.Slug", sso, login, "custom/branch")
	if err != nil || got != "custom/branch" {
		t.Errorf("recorded = %q, %v", got, err)
	}
	got, err = MilestoneBranch(defaultBranch, sso, login, "")
	if err != nil || got != "ralph/login" {
		t.Errorf("derived = %q, %v", got, err)
	}
	if _, err = MilestoneBranch("{{.Milestone.Slug", sso, login, ""); err == nil {
		t.Error("invalid template without a recorded name: want an error")
	}
}

func TestCommitMessageAndSubject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, tmpl, message, subject string
	}{
		{"default", "{{.Task.ID}}: {{.Task.Title}}", "T-3: Add route", "T-3: Add route"},
		{"body", "{{.Milestone.ID}} {{.Task.ID}}: {{.Task.Title}}\n\nBody for {{.Initiative.Slug}}", "M-2 T-3: Add route\n\nBody for sso", "M-2 T-3: Add route"},
		{"multi-line subject", "  {{.Task.ID}}  \n{{.Task.Title}}\n\nbody", "T-3  \nAdd route\n\nbody", "T-3 Add route"},
		{"empty", "{{if false}}x{{end}}", "T-3: Add route", "T-3: Add route"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			msg, err := CommitMessage(tc.tmpl, task, sso, login)
			if err != nil || msg != tc.message {
				t.Errorf("CommitMessage = %q, %v; want %q", msg, err, tc.message)
			}
			if got := CommitSubject(tc.tmpl, task, sso, login); got != tc.subject {
				t.Errorf("CommitSubject = %q, want %q", got, tc.subject)
			}
		})
	}

	const failing = "{{.Task.Nope}}"
	if _, err := CommitMessage(failing, task, sso, login); err == nil || !strings.Contains(err.Error(), "git.commit_template") {
		t.Errorf("render failure: err = %v, want one naming git.commit_template", err)
	}
	if got := CommitSubject(failing, task, sso, login); got != "" {
		t.Errorf("CommitSubject on a failing template = %q, want empty", got)
	}
	if _, err := CommitMessage("{{.Task.ID", task, sso, login); err == nil || !strings.Contains(err.Error(), "git.commit_template") {
		t.Errorf("syntax error: err = %v, want one naming git.commit_template", err)
	}
}

func TestSubjects(t *testing.T) {
	t.Parallel()
	subjects, err := Subjects("{{.Task.ID}}: {{.Task.Title}}", sso, login)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := subjects(task), []string{"T-3: Add route"}; !slices.Equal(got, want) {
		t.Errorf("subjects = %q, want %q", got, want)
	}
	if _, err := Subjects("{{.Task.ID", sso, login); err == nil {
		t.Error("invalid template: want an error")
	}
	failing, err := Subjects("{{.Task.Nope}}", sso, login)
	if err != nil {
		t.Fatal(err)
	}
	if got := failing(task); got != nil {
		t.Errorf("failing template = %q, want nil", got)
	}
}
