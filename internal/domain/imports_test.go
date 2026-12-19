package domain

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParseImportStatus(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]ImportStatus{
		"pending":  ImportPending,
		" DONE ":   ImportDone,
		"Skipped":  ImportSkipped,
		"deferred": ImportDeferred,
	} {
		got, err := ParseImportStatus(in)
		if err != nil || got != want {
			t.Errorf("ParseImportStatus(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "queued"} {
		_, err := ParseImportStatus(in)
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("ParseImportStatus(%q) error = %v, want ErrInvalid", in, err)
		}
		for _, s := range ImportStatuses() {
			if !strings.Contains(err.Error(), string(s)) {
				t.Errorf("error %q does not list %s", err, s)
			}
		}
	}
}

func TestImportStatusesAndRelations(t *testing.T) {
	t.Parallel()
	wantStatuses := []ImportStatus{ImportPending, ImportDone, ImportSkipped, ImportDeferred}
	if got := ImportStatuses(); !slices.Equal(got, wantStatuses) {
		t.Errorf("ImportStatuses() = %v, want %v", got, wantStatuses)
	}
	wantRelations := []ImportRelation{ImportCreated, ImportUpdated, ImportDecision}
	if got := ImportRelations(); !slices.Equal(got, wantRelations) {
		t.Errorf("ImportRelations() = %v, want %v", got, wantRelations)
	}
}

func TestValidateImportPath(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"a.md", "docs/a b.md", "docs/sub/a.md"} {
		if err := ValidateImportPath(p); err != nil {
			t.Errorf("ValidateImportPath(%q) = %v, want nil", p, err)
		}
	}
	for _, p := range []string{"", ".", "..", "../a.md", "/a.md", "docs//a.md", "docs/./a.md", "docs/", "a\\b.md", "a\x00b.md"} {
		err := ValidateImportPath(p)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateImportPath(%q) = %v, want ErrInvalid", p, err)
			continue
		}
		if want := "import path " + strconv.Quote(p) + " must be clean, project-relative and slash-separated"; !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateImportPath(%q) error %q lacks %q", p, err, want)
		}
	}
}

func TestImportValidate(t *testing.T) {
	t.Parallel()
	ok := Import{Path: "a.md", Status: ImportPending}
	if err := ok.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	for name, im := range map[string]Import{
		"path":     {Path: "/a.md", Status: ImportPending},
		"status":   {Path: "a.md", Status: "queued"},
		"no state": {Path: "a.md"},
		"size":     {Path: "a.md", Status: ImportDone, Size: -1},
	} {
		if err := im.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate() = %v, want ErrInvalid", name, err)
		}
	}
}
