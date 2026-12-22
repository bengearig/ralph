package gitnaming

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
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

func keyed(r Ref, key string) Ref { r.CardKey = key; return r }

func TestDefaultTemplatesUnchanged(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"", "ABC-1"} {
		branch, err := BranchName(defaultBranch, keyed(sso, key), keyed(login, key))
		if err != nil || branch != "ralph/login" {
			t.Errorf("key %q: branch = %q, %v", key, branch, err)
		}
		tk := task
		tk.CardKey = key
		msg, err := CommitMessage("{{.Task.ID}}: {{.Task.Title}}", tk, keyed(sso, key), keyed(login, key))
		if err != nil || msg != "T-3: Add route" {
			t.Errorf("key %q: message = %q, %v", key, msg, err)
		}
	}
	odd := TaskRef{ID: "T-3", Title: "- [] (x)"}
	if msg, _ := CommitMessage("{{.Task.ID}}: {{.Task.Title}}", odd, sso, login); msg != "T-3: - [] (x)" {
		t.Errorf("a template without a key was altered: %q", msg)
	}
}

func TestBranchWithKeyFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		tmpl, withKey, without string
	}{
		{"{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", "ABC-12-login", "login"},
		{"{{.Initiative.CardKey}}/{{.Milestone.Slug}}", "ABC-12/login", "login"},
		{"{{.Milestone.CardKey}}_{{.Milestone.Slug}}", "ABC-12_login", "login"},
		{"x/{{.Milestone.CardKey}}.{{.Milestone.Slug}}", "x/ABC-12.login", "x/login"},
		{"{{.Milestone.CardKey}}--{{.Milestone.Slug}}", "ABC-12--login", "login"},
	}
	for _, tc := range tests {
		got, err := BranchName(tc.tmpl, keyed(sso, "ABC-12"), keyed(login, "ABC-12"))
		if err != nil || got != tc.withKey {
			t.Errorf("%q with a key = %q, %v; want %q", tc.tmpl, got, err, tc.withKey)
		}
		got, err = BranchName(tc.tmpl, sso, login)
		if err != nil || got != tc.without {
			t.Errorf("%q without a key = %q, %v; want %q", tc.tmpl, got, err, tc.without)
		}
	}
}

func TestBranchInvalidWithKeyFallsBackToEmptyKeys(t *testing.T) {
	t.Parallel()
	got, err := BranchName("{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", sso, keyed(login, "A B"))
	if err != nil || got != "login" {
		t.Errorf("= %q, %v; want login", got, err)
	}
	if _, err := BranchName("{{.Milestone.CardKey}}~", sso, keyed(login, "ABC-1")); err == nil || !strings.Contains(err.Error(), "git.branch_template") {
		t.Errorf("invalid even without keys: err = %v", err)
	}
	if _, err := BranchName("a b/{{.Milestone.Slug}}", sso, login); err == nil {
		t.Error("a template without a key must still fail validation")
	}
}

func TestRecordedBranchWins(t *testing.T) {
	t.Parallel()
	got, err := MilestoneBranch("{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", sso, keyed(login, "ABC-12"), "ralph/login")
	if err != nil || got != "ralph/login" {
		t.Errorf("MilestoneBranch = %q, %v", got, err)
	}
	l := fakeKeys{"M-2": "ABC-12"}
	got, err = LookupMilestoneBranch(t.Context(), l, "{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", sso, login, "ralph/login")
	if err != nil || got != "ralph/login" {
		t.Errorf("LookupMilestoneBranch = %q, %v", got, err)
	}
	got, err = LookupMilestoneBranch(t.Context(), l, "{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", sso, login, "")
	if err != nil || got != "ABC-12-login" {
		t.Errorf("without a recorded branch = %q, %v", got, err)
	}
}

type fakeKeys map[string]string

func (f fakeKeys) CardKey(_ context.Context, kind domain.Kind, id int64) (string, error) {
	if f["error"] != "" {
		return "", errors.New(f["error"])
	}
	return f[domain.FormatID(kind, id)], nil
}

func TestLookupFailureGivesEmptyKeys(t *testing.T) {
	t.Parallel()
	got, err := LookupMilestoneBranch(t.Context(), fakeKeys{"error": "boom"}, "{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", sso, login, "")
	if err != nil || got != "login" {
		t.Errorf("= %q, %v; want login", got, err)
	}
	if got := LookupTask(t.Context(), fakeKeys{"error": "boom"}, task); got.CardKey != "" {
		t.Errorf("task key = %q", got.CardKey)
	}
	if got := LookupTask(t.Context(), fakeKeys{"T-3": "ABC-5"}, task); got.CardKey != "ABC-5" {
		t.Errorf("task key = %q", got.CardKey)
	}
	if got := LookupTask(t.Context(), nil, task); got.CardKey != "" {
		t.Errorf("task key without a lookup = %q", got.CardKey)
	}
}

func TestCommitWithKeyFields(t *testing.T) {
	t.Parallel()
	with, without := task, task
	with.CardKey = "ABC-12"
	const prefixed = "{{.Task.CardKeyPrefix}}{{.Task.ID}}: {{.Task.Title}}"
	if got, err := CommitMessage(prefixed, with, sso, login); err != nil || got != "[ABC-12] T-3: Add route" {
		t.Errorf("with a key = %q, %v", got, err)
	}
	if got, err := CommitMessage(prefixed, without, sso, login); err != nil || got != "T-3: Add route" {
		t.Errorf("without a key = %q, %v", got, err)
	}
	tests := []struct{ tmpl, want string }{
		{"[{{.Task.CardKey}}] {{.Task.ID}}", "T-3"},
		{"({{.Task.CardKey}}) - {{.Task.ID}}", "T-3"},
		{"{{.Task.CardKey}}: {{.Task.ID}}\n\nbody [] stays", "T-3\n\nbody [] stays"},
		{"{{.Task.CardKey}}  {{.Task.ID}}   {{.Task.Title}}", "T-3 Add route"},
		{"{{.Task.CardKey}}", "T-3: Add route"},
	}
	for _, tc := range tests {
		if got, err := CommitMessage(tc.tmpl, without, sso, login); err != nil || got != tc.want {
			t.Errorf("%q = %q, %v; want %q", tc.tmpl, got, err, tc.want)
		}
	}
	if got := CommitSubject("[{{.Task.CardKey}}] {{.Task.ID}}", with, sso, login); got != "[ABC-12] T-3" {
		t.Errorf("subject = %q", got)
	}
}

func TestSubjectsTriesWithAndWithoutKey(t *testing.T) {
	t.Parallel()
	subjects, err := Subjects("{{.Task.CardKeyPrefix}}{{.Task.ID}}: {{.Task.Title}}", sso, login)
	if err != nil {
		t.Fatal(err)
	}
	with := task
	with.CardKey = "ABC-12"
	if got, want := subjects(with), []string{"[ABC-12] T-3: Add route", "T-3: Add route"}; !slices.Equal(got, want) {
		t.Errorf("with a key = %q, want %q", got, want)
	}
	if got, want := subjects(task), []string{"T-3: Add route"}; !slices.Equal(got, want) {
		t.Errorf("without a key = %q, want %q", got, want)
	}
	plain, err := Subjects("{{.Task.ID}}: {{.Task.Title}}", sso, login)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plain(with), []string{"T-3: Add route"}; !slices.Equal(got, want) {
		t.Errorf("a template without a key = %q, want %q", got, want)
	}
}

func TestBranchForOneOffRefs(t *testing.T) {
	t.Parallel()
	ref := Ref{ID: "T-12", Slug: "t-12-fix-login-bug", Title: "Fix login bug"}
	for _, tc := range []struct{ tmpl, want string }{
		{defaultBranch, "ralph/t-12-fix-login-bug"},
		{"x/{{.Milestone.ID}}", "x/T-12"},
		{"x/{{.Initiative.Slug}}", "x/t-12-fix-login-bug"},
	} {
		got, err := LookupMilestoneBranch(t.Context(), nil, tc.tmpl, ref, ref, "")
		if err != nil || got != tc.want {
			t.Errorf("%q = %q, %v; want %q", tc.tmpl, got, err, tc.want)
		}
	}
}

func TestOneOffCardKeyFromTask(t *testing.T) {
	t.Parallel()
	ref := Ref{ID: "T-12", Slug: "t-12-fix", Title: "Fix"}
	l := fakeKeys{"T-12": "ABC-9", "M-12": "WRONG-1", "I-12": "WRONG-2"}
	got, err := LookupMilestoneBranch(t.Context(), l, "{{.Initiative.CardKeyPrefix}}{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", ref, ref, "")
	if err != nil || got != "ABC-9-ABC-9-t-12-fix" {
		t.Errorf("= %q, %v", got, err)
	}
	got, err = LookupMilestoneBranch(t.Context(), fakeKeys{"M-12": "WRONG-1"}, "{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}", ref, ref, "")
	if err != nil || got != "t-12-fix" {
		t.Errorf("without a task key = %q, %v", got, err)
	}
}

func TestInitiativeBranch(t *testing.T) {
	t.Parallel()
	const (
		byDefault = "ralph/initiative/{{.Initiative.Slug}}"
		custom    = "i/{{.Initiative.CardKeyPrefix}}{{.Initiative.Slug}}"
	)
	tests := []struct {
		name, tmpl, key, want string
	}{
		{"default", byDefault, "ABC-12", "ralph/initiative/sso"},
		{"card key", custom, "ABC-12", "i/ABC-12-sso"},
		{"no card key", custom, "", "i/sso"},
		{"separators of an empty key", "{{.Initiative.CardKey}}_{{.Initiative.Slug}}", "", "sso"},
		{"key that makes an invalid name", custom, "A B", "i/sso"},
	}
	for _, tc := range tests {
		got, err := InitiativeBranchName(tc.tmpl, keyed(sso, tc.key))
		if err != nil || got != tc.want {
			t.Errorf("%s: InitiativeBranchName = %q, %v; want %q", tc.name, got, err, tc.want)
		}
		got, err = LookupInitiativeBranch(t.Context(), fakeKeys{"I-1": tc.key}, tc.tmpl, sso, "")
		if err != nil || got != tc.want {
			t.Errorf("%s: LookupInitiativeBranch = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}

	got, err := LookupInitiativeBranch(t.Context(), nil, "{{.Initiative.Slug", sso, "custom/branch")
	if err != nil || got != "custom/branch" {
		t.Errorf("recorded = %q, %v", got, err)
	}

	for name, tmpl := range map[string]string{
		"invalid result":   "a b/{{.Initiative.Slug}}",
		"milestone data":   "{{.Milestone.Slug}}",
		"unparseable":      "{{.Initiative.Slug",
		"renders as empty": "{{.Initiative.CardKey}}",
	} {
		_, err := InitiativeBranchName(tmpl, sso)
		if err == nil || !strings.Contains(err.Error(), "git.initiative_branch_template") {
			t.Errorf("%s: err = %v, want one naming git.initiative_branch_template", name, err)
		}
	}
}
