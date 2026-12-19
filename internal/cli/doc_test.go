package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func docIDs(views []service.DocumentView) []string {
	ids := make([]string, len(views))
	for i, v := range views {
		ids[i] = v.ID
	}
	return ids
}

func TestDocLifecycle(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Ship it")
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "body.md"), []byte("# From file\n\ntext\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var d service.DocumentView
	e.mustJSON(&d, "doc", "create", "Project rules", "--kind", "decision", "--body", "inline body")
	if d.ID != "D-1" || d.Kind != "decision" || d.InitiativeID != "" || d.Slug != "project-rules" {
		t.Errorf("D-1 = %+v", d)
	}
	out := e.mustRun("doc", "create", "Design", "--kind", "design", "--initiative", "I-1", "--body-file", "body.md")
	for _, want := range []string{"D-2", "Design", "design", "I-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("create output %q lacks %q", out, want)
		}
	}
	e.rt.In = strings.NewReader("from stdin\n")
	e.mustJSON(&d, "doc", "create", "Stdin", "--kind", "reference", "--initiative", "1", "--slug", "stdin-doc", "--body-file", "-")
	if d.ID != "D-3" || d.Slug != "stdin-doc" || d.InitiativeID != "I-1" {
		t.Errorf("D-3 = %+v", d)
	}

	var list []service.DocumentView
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"D-1", "D-2", "D-3"}},
		{[]string{"--project"}, []string{"D-1"}},
		{[]string{"--initiative", "I-1"}, []string{"D-2", "D-3"}},
		{[]string{"--kind", "design"}, []string{"D-2"}},
		{[]string{"--initiative", "I-1", "--kind", "reference"}, []string{"D-3"}},
	} {
		e.mustJSON(&list, append([]string{"doc", "list"}, tc.args...)...)
		if got := docIDs(list); strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("list %v = %v, want %v", tc.args, got, tc.want)
		}
	}
	if out := e.mustRun("doc", "list"); !strings.Contains(out, "Project rules") || !strings.Contains(out, "project") {
		t.Errorf("list output = %q", out)
	}

	e.mustJSON(&d, "doc", "show", "d-2")
	if d.Body != "# From file\n\ntext" || d.Kind != "design" {
		t.Errorf("show = %+v", d)
	}
	out = e.mustRun("doc", "show", "D-1")
	if !strings.HasSuffix(out, "\ninline body\n") {
		t.Errorf("show output %q does not end with the body", out)
	}
	for _, want := range []string{"decision", "project", "project-rules"} {
		if !strings.Contains(out, want) {
			t.Errorf("show header %q lacks %q", out, want)
		}
	}

	e.mustJSON(&d, "doc", "update", "D-1", "--title", "Renamed", "--kind", "architecture", "--body", "new body")
	if d.Title != "Renamed" || d.Kind != "architecture" || d.Body != "new body" {
		t.Errorf("updated = %+v", d)
	}
	e.mustJSON(&d, "doc", "update", "D-1", "--title", "Renamed again")
	if d.Title != "Renamed again" || d.Kind != "architecture" || d.Body != "new body" {
		t.Errorf("title-only update changed other fields: %+v", d)
	}
	e.rt.In = strings.NewReader("body from stdin")
	e.mustJSON(&d, "doc", "update", "D-1", "--body-file", "-")
	if d.Body != "body from stdin" {
		t.Errorf("body = %q", d.Body)
	}
	if out := e.mustRun("doc", "update", "D-1", "--title", "Text mode"); !strings.Contains(out, "Text mode") {
		t.Errorf("update output = %q", out)
	}

	e.mustJSON(&d, "doc", "archive", "D-1")
	if !d.Archived || d.ArchivedAt == "" {
		t.Errorf("archived = %+v", d)
	}
	e.mustJSON(&list, "doc", "list")
	if got := docIDs(list); strings.Join(got, ",") != "D-2,D-3" {
		t.Errorf("list after archive = %v", got)
	}
	e.mustJSON(&list, "doc", "list", "--archived")
	if got := docIDs(list); strings.Join(got, ",") != "D-1,D-2,D-3" {
		t.Errorf("list --archived = %v", got)
	}
	e.mustJSON(&d, "doc", "unarchive", "D-1")
	if d.Archived || d.ArchivedAt != "" {
		t.Errorf("unarchived = %+v", d)
	}
	if out := e.mustRun("doc", "archive", "D-1"); !strings.Contains(out, "Archived") {
		t.Errorf("archive output = %q", out)
	}
	e.mustRun("doc", "unarchive", "D-1")

	var del service.DeleteView
	e.mustJSON(&del, "doc", "delete", "D-3", "--yes")
	if del.ID != "D-3" {
		t.Errorf("deleted = %+v", del)
	}
	if out := e.mustRun("doc", "delete", "D-2", "--yes"); !strings.Contains(out, "Deleted D-2") {
		t.Errorf("delete output = %q", out)
	}
	e.mustJSON(&list, "doc", "list")
	if got := docIDs(list); strings.Join(got, ",") != "D-1" {
		t.Errorf("list after delete = %v", got)
	}
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", e.errOut.String())
	}
}

func TestDocPromoteReturn(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Ship it")
	e.mustRun("doc", "create", "Notes", "--kind", "note", "--initiative", "I-1", "--body", "x")

	var d service.DocumentView
	e.mustJSON(&d, "doc", "promote", "D-1")
	if d.InitiativeID != "" || d.OriginInitiativeID != "I-1" {
		t.Errorf("promoted = %+v", d)
	}
	e.mustJSON(&d, "doc", "return", "D-1")
	if d.InitiativeID != "I-1" || d.OriginInitiativeID != "" {
		t.Errorf("returned = %+v", d)
	}

	e.mustRun("doc", "create", "Notes", "--kind", "note", "--body", "clash")
	_, err := e.run("doc", "promote", "D-1")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "D-2 already uses the slug") {
		t.Fatalf("err = %v, want the slug conflict", err)
	}
	e.mustJSON(&d, "doc", "promote", "D-1", "--slug", "notes-initiative")
	if d.InitiativeID != "" || d.OriginInitiativeID != "I-1" || d.Slug != "notes-initiative" {
		t.Errorf("promoted with slug = %+v", d)
	}
	if out := e.mustRun("doc", "return", "D-1"); !strings.Contains(out, "I-1") {
		t.Errorf("return output = %q", out)
	}
}

func TestDocErrors(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Ship it")
	e.mustRun("doc", "create", "Existing", "--kind", "design", "--body", "x")
	e.mustRun("doc", "archive", "D-1")
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "body.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
		is   error
		msg  string
	}{
		{"invalid kind", []string{"doc", "create", "T", "--kind", "bogus"}, domain.ErrInvalid, "bogus"},
		{"missing kind", []string{"doc", "create", "T"}, domain.ErrInvalid, "kind"},
		{"blank title", []string{"doc", "create", "  ", "--kind", "design"}, domain.ErrInvalid, "title"},
		{"missing initiative", []string{"doc", "create", "T", "--kind", "design", "--initiative", "I-9"}, store.ErrNotFound, "initiative 9"},
		{"archived update", []string{"doc", "update", "D-1", "--title", "x"}, service.ErrArchived, "doc unarchive D-1"},
		{"initiative id for document", []string{"doc", "show", "I-1"}, domain.ErrInvalid, "I-1"},
		{"initiative id for delete", []string{"doc", "delete", "I-1", "--yes"}, domain.ErrInvalid, "I-1"},
		{"initiative given a document id", []string{"doc", "list", "--initiative", "D-1"}, domain.ErrInvalid, "D-1"},
		{"body and body-file", []string{"doc", "create", "T", "--kind", "design", "--body", "x", "--body-file", "body.md"}, domain.ErrInvalid, "--body-file"},
		{"update body and body-file", []string{"doc", "update", "D-1", "--body", "x", "--body-file", "body.md"}, domain.ErrInvalid, "--body-file"},
		{"initiative and project", []string{"doc", "list", "--initiative", "I-1", "--project"}, domain.ErrInvalid, "--project"},
		{"update without flags", []string{"doc", "update", "D-1"}, domain.ErrInvalid, "--title"},
		{"invalid update kind", []string{"doc", "update", "D-1", "--kind", "bogus"}, domain.ErrInvalid, "bogus"},
		{"invalid list kind", []string{"doc", "list", "--kind", "bogus"}, domain.ErrInvalid, "bogus"},
		{"missing body file", []string{"doc", "create", "T", "--kind", "design", "--body-file", "absent.md"}, os.ErrNotExist, "body"},
		{"missing document", []string{"doc", "show", "D-9"}, store.ErrNotFound, "document 9"},
	} {
		_, err := e.run(tc.args...)
		if err == nil || !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want %v mentioning %q", tc.name, err, tc.is, tc.msg)
		}
	}
	var list []service.DocumentView
	e.mustJSON(&list, "doc", "list", "--archived")
	if len(list) != 1 {
		t.Errorf("list = %v, want only the setup document", docIDs(list))
	}
}

func TestDocDeleteFlow(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("doc", "create", "Doomed", "--kind", "note", "--body", "x")

	_, err := e.run("doc", "delete", "D-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err = %v, want a --yes hint", err)
	}
	assertDocCount := func(want int) {
		t.Helper()
		var list []service.DocumentView
		e.mustJSON(&list, "doc", "list", "--archived")
		if len(list) != want {
			t.Fatalf("documents = %v, want %d", docIDs(list), want)
		}
	}
	assertDocCount(1)

	if out := e.mustRun("doc", "delete", "D-1", "--dry-run"); !strings.Contains(out, "Would delete D-1") {
		t.Errorf("dry-run output = %q", out)
	}
	var v service.DeleteView
	e.mustJSON(&v, "doc", "delete", "D-1", "--dry-run")
	if v.ID != "D-1" {
		t.Errorf("dry-run view = %+v", v)
	}
	assertDocCount(1)

	e.mustRun("doc", "delete", "D-1", "--yes")
	assertDocCount(0)
}
