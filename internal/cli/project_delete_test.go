package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestServerProjectDelete(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("project", "create", "Alpha")
	e.mustRun("project", "create", "Beta")
	e.mustRun("principal", "add", "bob")
	e.mustRun("grant", "set", "bob", "alpha", "read")

	refused := func(target error, message string, args ...string) {
		t.Helper()
		err := e.run(append([]string{"project", "delete"}, args...)...)
		assertExitOne(t, err)
		if !errors.Is(err, target) || !strings.Contains(err.Error(), message) || e.out != "" {
			t.Errorf("delete %v: %v, output %q", args, err, e.out)
		}
	}
	refused(store.ErrConflict, "archive it first", "alpha", "--confirm", "alpha")
	refused(store.ErrConflict, "archive it first", "alpha", "--confirm", "alpha", "--dry-run")
	e.mustRun("project", "archive", "alpha")
	for _, args := range [][]string{
		{"alpha"},
		{"alpha", "--dry-run"},
		{"alpha", "--confirm", ""},
		{"alpha", "--confirm", "beta"},
		{"alpha", "--confirm", "beta", "--dry-run"},
	} {
		refused(domain.ErrInvalid, "repeating the project's slug", args...)
	}
	refused(store.ErrNotFound, "no project has that slug", "gamma", "--confirm", "gamma")
	if err := e.run("project", "delete"); err == nil {
		t.Error("delete without a slug succeeded")
	}

	if out := e.mustRun("project", "delete", "alpha", "--confirm", "alpha", "--dry-run"); out != "Would delete P-1: 1 grants\n" {
		t.Errorf("dry run output = %q", out)
	}
	want := service.DeleteView{ID: "P-1", Kind: "project", Deleted: map[string]int{"grants": 1}}
	var preview service.DeleteView
	e.mustJSON(&preview, "project", "delete", "alpha", "--confirm", "alpha", "--dry-run")
	if !reflect.DeepEqual(preview, want) {
		t.Errorf("dry run = %+v, want %+v", preview, want)
	}
	if strings.Contains(e.errOut, "project deleted") {
		t.Errorf("a dry run logged a delete: %q", e.errOut)
	}

	if out := e.mustRun("project", "delete", "alpha", "--confirm", "alpha"); out != "Deleted P-1: 1 grants\n" {
		t.Errorf("output = %q", out)
	}
	for _, part := range []string{"project deleted", "project=alpha", "server CLI"} {
		if !strings.Contains(e.errOut, part) {
			t.Errorf("log lacks %q: %q", part, e.errOut)
		}
	}
	refused(store.ErrNotFound, "no project has that slug", "alpha", "--confirm", "alpha")
	if out := e.mustRun("project", "list"); strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Errorf("list = %q", out)
	}
	if out := e.mustRun("grant", "list"); strings.Contains(out, "alpha") {
		t.Errorf("grants = %q", out)
	}
	if out := e.mustRun("principal", "list"); !strings.Contains(out, "bob") {
		t.Errorf("principals = %q", out)
	}

	var reused service.ProjectView
	e.mustJSON(&reused, "project", "create", "Alpha")
	if reused.Slug != "alpha" || reused.ID == "P-1" || reused.ArchivedAt != "" {
		t.Errorf("reused the slug as %+v", reused)
	}
	e.mustRun("project", "archive", "alpha")
	var done service.DeleteView
	e.mustJSON(&done, "project", "delete", "alpha", "--confirm", "alpha")
	if done.ID != reused.ID || done.Kind != "project" || len(done.Deleted) != 0 {
		t.Errorf("deleted an empty project as %+v", done)
	}
}
