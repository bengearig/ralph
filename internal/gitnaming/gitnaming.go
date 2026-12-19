// Package gitnaming renders the branch names and commit subjects ralph's git
// settings describe.
package gitnaming

import (
	"errors"
	"fmt"
	"strings"
	"text/template"
)

const (
	branchKey = "git.branch_template"
	commitKey = "git.commit_template"
)

// Ref identifies an initiative or milestone to a template.
type Ref struct {
	ID, Slug, Title string
}

// TaskRef identifies a task to a template.
type TaskRef struct {
	ID, Title string
}

type branchData struct {
	Initiative, Milestone Ref
}

type commitData struct {
	Task                  TaskRef
	Initiative, Milestone Ref
}

func parse(key, tmpl string) (*template.Template, error) {
	t, err := template.New(key).Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return t, nil
}

func render(key string, t *template.Template, data any) (string, error) {
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return strings.TrimSpace(b.String()), nil
}

// MilestoneBranch returns the milestone's recorded branch, or the one the
// template derives when none is recorded.
func MilestoneBranch(tmpl string, initiative, milestone Ref, recorded string) (string, error) {
	if recorded != "" {
		return recorded, nil
	}
	return BranchName(tmpl, initiative, milestone)
}

// BranchName renders the branch template and checks the result is a usable
// git branch name.
func BranchName(tmpl string, initiative, milestone Ref) (string, error) {
	t, err := parse(branchKey, tmpl)
	if err != nil {
		return "", err
	}
	name, err := render(branchKey, t, branchData{initiative, milestone})
	if err != nil {
		return "", err
	}
	if err := validateBranch(name); err != nil {
		return "", fmt.Errorf("%s produced %q: %w", branchKey, name, err)
	}
	return name, nil
}

// validateBranch applies the git check-ref-format rules that templates can
// plausibly violate.
func validateBranch(name string) error {
	switch {
	case name == "":
		return errors.New("branch name is empty")
	case strings.HasPrefix(name, "-"), strings.HasPrefix(name, "/"), strings.HasSuffix(name, "/"):
		return errors.New("branch name must not start with '-' or '/', or end with '/'")
	case strings.HasSuffix(name, ".lock"), strings.HasSuffix(name, "."):
		return errors.New("branch name must not end with '.lock' or '.'")
	case strings.Contains(name, ".."), strings.Contains(name, "//"), strings.Contains(name, "@{"):
		return errors.New("branch name must not contain '..', '//', or '@{'")
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r) {
			return fmt.Errorf("branch name contains invalid character %q", r)
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return errors.New("branch name components must not start with '.'")
		}
	}
	return nil
}

// CommitMessage renders the message the loop commits a task with, falling back
// to "<task ID>: <task title>" when the template renders nothing.
func CommitMessage(tmpl string, task TaskRef, initiative, milestone Ref) (string, error) {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return "", err
	}
	return commitMessage(t, task, initiative, milestone)
}

func commitMessage(t *template.Template, task TaskRef, initiative, milestone Ref) (string, error) {
	msg, err := render(commitKey, t, commitData{task, initiative, milestone})
	if err != nil {
		return "", err
	}
	if msg == "" {
		msg = task.ID + ": " + task.Title
	}
	return msg, nil
}

// CommitSubject renders the subject git reports for a task's commit: the first
// paragraph of the message, its lines joined by spaces. It returns "" when the
// template fails.
func CommitSubject(tmpl string, task TaskRef, initiative, milestone Ref) string {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return ""
	}
	return subject(t, task, initiative, milestone)
}

func subject(t *template.Template, task TaskRef, initiative, milestone Ref) string {
	msg, err := commitMessage(t, task, initiative, milestone)
	if err != nil {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(msg, "\n") {
		l = strings.TrimRight(l, " \t\r")
		if l == "" {
			break
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, " ")
}

// Subjects parses the commit template once and returns a function giving the
// subject a task's commit carries, as a one-element slice, or nil when the
// subject is empty.
func Subjects(tmpl string, initiative, milestone Ref) (func(TaskRef) []string, error) {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return nil, err
	}
	return func(task TaskRef) []string {
		if s := subject(t, task, initiative, milestone); s != "" {
			return []string{s}
		}
		return nil
	}, nil
}
