package domain

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// ImportStatus is where an import record stands in the import queue.
type ImportStatus string

const (
	ImportPending  ImportStatus = "pending"
	ImportDone     ImportStatus = "done"
	ImportSkipped  ImportStatus = "skipped"
	ImportDeferred ImportStatus = "deferred"
)

// ImportStatuses returns every import status in a stable order.
func ImportStatuses() []ImportStatus {
	return []ImportStatus{ImportPending, ImportDone, ImportSkipped, ImportDeferred}
}

// ParseImportStatus accepts an import status case-insensitively.
func ParseImportStatus(s string) (ImportStatus, error) {
	st := ImportStatus(strings.ToLower(strings.TrimSpace(s)))
	names := make([]string, 0, len(ImportStatuses()))
	for _, known := range ImportStatuses() {
		if st == known {
			return st, nil
		}
		names = append(names, string(known))
	}
	return "", fmt.Errorf("%w: unknown import status %q (expected one of %s)", ErrInvalid, s, strings.Join(names, ", "))
}

// ImportRelation says how an import relates to a document it produced.
type ImportRelation string

const (
	ImportCreated  ImportRelation = "created"
	ImportUpdated  ImportRelation = "updated"
	ImportDecision ImportRelation = "decision"
)

// ImportRelations returns every import relation in a stable order.
func ImportRelations() []ImportRelation {
	return []ImportRelation{ImportCreated, ImportUpdated, ImportDecision}
}

// Import records a file queued for import, addressed by its project-relative
// Path within a project. It has no display ID and no stable ID. A zero
// ProcessedAt means the file has not been processed.
type Import struct {
	ID           int64
	ProjectID    int64
	Path         string
	Status       ImportStatus
	Content      string
	ContentHash  string
	Size         int64
	LastDoneHash string
	Note         string
	QueuedAt     time.Time
	ProcessedAt  time.Time
}

// ImportLink ties an import to a document it produced.
type ImportLink struct {
	DocumentID int64
	Relation   ImportRelation
	CreatedAt  time.Time
}

// Validate returns the first problem with im as an error wrapping ErrInvalid.
func (im Import) Validate() error {
	if err := ValidateImportPath(im.Path); err != nil {
		return err
	}
	if im.Size < 0 {
		return fmt.Errorf("%w: Size must not be negative, got %d", ErrInvalid, im.Size)
	}
	if !slices.Contains(ImportStatuses(), im.Status) {
		return fmt.Errorf("%w: Status %q is not a known import status", ErrInvalid, im.Status)
	}
	return nil
}

// ValidateImportPath requires a clean, project-relative, slash-separated path.
func ValidateImportPath(p string) error {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") ||
		p != path.Clean(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("%w: import path %q must be clean, project-relative and slash-separated", ErrInvalid, p)
	}
	return nil
}
