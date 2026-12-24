package planfile

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/bengearig/ralph/internal/domain"
)

// ErrInvalid marks a plan file or a record that does not follow the format.
var ErrInvalid = errors.New("invalid plan file")

// Kind names a kind of plan file.
type Kind string

// The kinds of plan file, in layout order.
const (
	KindInitiative Kind = "initiative"
	KindMilestone  Kind = "milestone"
	KindTask       Kind = "task"
	KindNote       Kind = "note"
	KindDocument   Kind = "document"
	KindCard       Kind = "card"
	KindSource     Kind = "source"
	KindIDs        Kind = "ids"
)

// Kinds returns every kind in layout order.
func Kinds() []Kind {
	return []Kind{KindInitiative, KindMilestone, KindTask, KindNote, KindDocument, KindCard, KindSource, KindIDs}
}

var kindDirs = map[Kind]string{
	KindInitiative: "initiatives",
	KindMilestone:  "milestones",
	KindTask:       "tasks",
	KindNote:       "notes",
	KindDocument:   "documents",
	KindCard:       "cards",
	KindSource:     "sources",
	KindIDs:        "ids",
}

// Dir returns the name of the directory that holds files of the kind, or the
// empty string for an unknown kind.
func (k Kind) Dir() string { return kindDirs[k] }

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { _, ok := kindDirs[k]; return ok }

func (k Kind) order() int {
	for i, v := range Kinds() {
		if v == k {
			return i
		}
	}
	return len(kindDirs)
}

// hasStableKey reports whether files of the kind are named by a stable ID.
func (k Kind) hasStableKey() bool {
	switch k {
	case KindInitiative, KindMilestone, KindTask, KindNote, KindDocument, KindSource:
		return true
	}
	return false
}

// Record is the content of one plan file.
type Record interface {
	Kind() Kind
	Key() string
	// Path returns the file's path under dir.
	Path(dir string) string
}

func recordPath(dir string, r Record) string {
	return path.Join(dir, r.Kind().Dir(), r.Key()+".md")
}

func relPath(k Kind, key string) string { return k.Dir() + "/" + key + ".md" }

// ParsePath returns the kind and key of the plan file at a path relative to the
// plan directory, slash separated.
func ParsePath(p string) (Kind, string, error) {
	dir, name, _ := strings.Cut(p, "/")
	key, isMarkdown := strings.CutSuffix(name, ".md")
	for _, k := range Kinds() {
		if k.Dir() == dir && isMarkdown {
			if err := checkKey(k, key); err != nil {
				return "", "", fmt.Errorf("%q: %w", p, err)
			}
			return k, key, nil
		}
	}
	return "", "", fmt.Errorf("%w: %q is not the path of a plan file", ErrInvalid, p)
}

func fieldErr(field, format string, args ...any) error {
	return fmt.Errorf("%w: field %q: %s", ErrInvalid, field, fmt.Sprintf(format, args...))
}

func checkStableID(field, v string, optional bool) error {
	if optional && v == "" {
		return nil
	}
	if err := domain.ValidStableID(v); err != nil {
		return fieldErr(field, "%v", err)
	}
	return nil
}

// safeName reports whether s can be a file name inside a plan directory.
func safeName(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.ContainsAny(s, `/\`) {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// checkKey reports whether key can name a file of the kind.
func checkKey(k Kind, key string) error {
	if !k.Valid() {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, k)
	}
	if k.hasStableKey() {
		if err := domain.ValidStableID(key); err != nil {
			return fmt.Errorf("%w: %s key: %w", ErrInvalid, k, err)
		}
		return nil
	}
	if !safeName(key) {
		return fmt.Errorf("%w: %s key %q is not a usable file name", ErrInvalid, k, key)
	}
	return nil
}
