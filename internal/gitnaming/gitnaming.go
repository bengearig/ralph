// Package gitnaming renders the branch names and commit subjects ralph's git
// settings describe.
package gitnaming

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"github.com/bengearig/ralph/internal/domain"
)

const (
	branchKey = "git.branch_template"
	commitKey = "git.commit_template"
)

// keyField is what makes a template use a card key.
const keyField = ".CardKey"

// Ref identifies an initiative or milestone to a template. CardKey is the
// recorded card key, or empty.
type Ref struct {
	ID, Slug, Title, CardKey string
}

// CardKeyPrefix is the card key followed by '-', or empty without a key.
func (r Ref) CardKeyPrefix() string {
	if r.CardKey == "" {
		return ""
	}
	return r.CardKey + "-"
}

// TaskRef identifies a task to a template. CardKey is the key of the task's
// card, or of its milestone's when it has none, or empty.
type TaskRef struct {
	ID, Title, CardKey string
}

// CardKeyPrefix is the card key in square brackets followed by a space, or
// empty without a key.
func (t TaskRef) CardKeyPrefix() string {
	if t.CardKey == "" {
		return ""
	}
	return "[" + t.CardKey + "] "
}

// KeyLookup reads card keys from ralph's own records.
type KeyLookup interface {
	CardKey(ctx context.Context, kind domain.Kind, id int64) (string, error)
}

func usesKey(tmpl string) bool { return strings.Contains(tmpl, keyField) }

// lookupKey returns the key recorded for the resource displayed as id, or ""
// when there is none, the lookup fails or id is not an ID of kind.
func lookupKey(ctx context.Context, l KeyLookup, kind domain.Kind, id string) string {
	if l == nil {
		return ""
	}
	n, err := domain.ParseID(kind, id)
	if err != nil {
		return ""
	}
	key, err := l.CardKey(ctx, kind, n)
	if err != nil {
		return ""
	}
	return key
}

// isTaskID reports whether id is a task ID, as the refs of a one-off carry.
func isTaskID(id string) bool {
	_, err := domain.ParseID(domain.KindTask, id)
	return err == nil && strings.Contains(id, "-")
}

// LookupMilestoneBranch is MilestoneBranch with the initiative's and the
// milestone's card keys read through l. A recorded branch is returned without
// a lookup. For a one-off both refs carry its task ID and the key is the
// task's. The loop, `pr create` and the drift check all name branches
// through it.
func LookupMilestoneBranch(ctx context.Context, l KeyLookup, tmpl string, initiative, milestone Ref, recorded string) (string, error) {
	if recorded != "" {
		return recorded, nil
	}
	if usesKey(tmpl) {
		iKind, mKind := domain.KindInitiative, domain.KindMilestone
		if isTaskID(initiative.ID) && isTaskID(milestone.ID) {
			iKind, mKind = domain.KindTask, domain.KindTask
		}
		initiative.CardKey = lookupKey(ctx, l, iKind, initiative.ID)
		milestone.CardKey = lookupKey(ctx, l, mKind, milestone.ID)
	}
	return BranchName(tmpl, initiative, milestone)
}

// LookupTask returns the task with its card key read through l.
func LookupTask(ctx context.Context, l KeyLookup, task TaskRef) TaskRef {
	task.CardKey = lookupKey(ctx, l, domain.KindTask, task.ID)
	return task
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
// git branch name. When the template uses a card key and a key is empty, the
// stray separators it leaves are removed; when the name rendered with keys is
// not valid, it is rendered again with every key empty.
func BranchName(tmpl string, initiative, milestone Ref) (string, error) {
	t, err := parse(branchKey, tmpl)
	if err != nil {
		return "", err
	}
	keyed := usesKey(tmpl)
	name, err := renderBranch(t, keyed, initiative, milestone)
	if err != nil {
		return "", err
	}
	verr := validateBranch(name)
	if verr != nil && keyed && (initiative.CardKey != "" || milestone.CardKey != "") {
		initiative.CardKey, milestone.CardKey = "", ""
		plain, err := renderBranch(t, keyed, initiative, milestone)
		if err != nil {
			return "", err
		}
		if validateBranch(plain) == nil {
			return plain, nil
		}
		name, verr = plain, validateBranch(plain)
	}
	if verr != nil {
		return "", fmt.Errorf("%s produced %q: %w", branchKey, name, verr)
	}
	return name, nil
}

func renderBranch(t *template.Template, keyed bool, initiative, milestone Ref) (string, error) {
	name, err := render(branchKey, t, branchData{initiative, milestone})
	if err != nil {
		return "", err
	}
	if keyed && (initiative.CardKey == "" || milestone.CardKey == "") {
		name = tidyBranch(name)
	}
	return name, nil
}

// tidyBranch removes the leading '-', '_' and '.' of each path component, the
// components left empty, and repeated '-'.
func tidyBranch(name string) string {
	var parts []string
	for _, part := range strings.Split(name, "/") {
		if part = strings.TrimLeft(part, "-_."); part != "" {
			parts = append(parts, part)
		}
	}
	name = strings.Join(parts, "/")
	for strings.Contains(name, "--") {
		name = strings.ReplaceAll(name, "--", "-")
	}
	return name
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
// to "<task ID>: <task title>" when the template renders nothing. When the
// template uses a card key and the task has none, the first line is tidied.
func CommitMessage(tmpl string, task TaskRef, initiative, milestone Ref) (string, error) {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return "", err
	}
	return commitMessage(t, usesKey(tmpl), task, initiative, milestone)
}

func commitMessage(t *template.Template, keyed bool, task TaskRef, initiative, milestone Ref) (string, error) {
	msg, err := render(commitKey, t, commitData{task, initiative, milestone})
	if err != nil {
		return "", err
	}
	if keyed && task.CardKey == "" {
		msg = tidyFirstLine(msg)
	}
	if msg == "" {
		msg = task.ID + ": " + task.Title
	}
	return msg, nil
}

// tidyFirstLine removes empty '[]' and '()' pairs from the first line,
// collapses its spaces and trims its leading space, '-' and ':'.
func tidyFirstLine(msg string) string {
	first, rest, multi := strings.Cut(msg, "\n")
	for strings.Contains(first, "[]") || strings.Contains(first, "()") {
		first = strings.NewReplacer("[]", "", "()", "").Replace(first)
	}
	for strings.Contains(first, "  ") {
		first = strings.ReplaceAll(first, "  ", " ")
	}
	first = strings.TrimLeft(first, " -:")
	if multi {
		return strings.TrimSpace(first + "\n" + rest)
	}
	return first
}

// CommitSubject renders the subject git reports for a task's commit: the first
// paragraph of the message, its lines joined by spaces. It returns "" when the
// template fails.
func CommitSubject(tmpl string, task TaskRef, initiative, milestone Ref) string {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return ""
	}
	return subject(t, usesKey(tmpl), task, initiative, milestone)
}

func subject(t *template.Template, keyed bool, task TaskRef, initiative, milestone Ref) string {
	msg, err := commitMessage(t, keyed, task, initiative, milestone)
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
// subjects a task's commit may carry, or nil when there are none: the one
// rendered with the task's card key and, when the template uses a key and the
// task has one, the one rendered without it, which commits made before the
// card existed carry.
func Subjects(tmpl string, initiative, milestone Ref) (func(TaskRef) []string, error) {
	t, err := parse(commitKey, tmpl)
	if err != nil {
		return nil, err
	}
	keyed := usesKey(tmpl)
	return func(task TaskRef) []string {
		var out []string
		if s := subject(t, keyed, task, initiative, milestone); s != "" {
			out = append(out, s)
		}
		if keyed && task.CardKey != "" {
			task.CardKey = ""
			if s := subject(t, keyed, task, initiative, milestone); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}, nil
}
