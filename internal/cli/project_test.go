package cli

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestProjectShow(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	var v service.ProjectView
	e.mustJSON(&v, "project", "show")
	if v.Name != filepath.Base(e.rt.WorkDir) || len(v.Repositories) != 1 {
		t.Fatalf("project = %+v", v)
	}
	r := v.Repositories[0]
	if r.Name != v.Name || !r.Primary || r.RemoteURL != "" || r.BaseBranch != "main" {
		t.Errorf("repository = %+v", r)
	}

	out := e.mustRun("project", "show")
	for _, want := range []string{v.Name, v.Slug, r.ID, "main", "*"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output lacks %q:\n%s", want, out)
		}
	}

	var raw map[string]json.RawMessage
	e.mustJSON(&raw, "project", "show")
	var repos []map[string]json.RawMessage
	if err := json.Unmarshal(raw["repositories"], &repos); err != nil {
		t.Fatal(err)
	}
	if got, want := keysOf(raw), []string{"id", "name", "repositories", "slug"}; !reflect.DeepEqual(got, want) {
		t.Errorf("project keys = %v, want %v", got, want)
	}
	if got, want := keysOf(repos[0]), []string{"base_branch", "id", "name", "primary", "remote_url"}; !reflect.DeepEqual(got, want) {
		t.Errorf("repository keys = %v, want %v", got, want)
	}
}

func keysOf(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestProjectRepo(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	var v service.RepositoryView
	e.mustJSON(&v, "project", "repo", "add", "web", "--remote-url", "git@example.com:w.git")
	if v.Name != "web" || v.Primary || v.BaseBranch != "main" || v.RemoteURL != "git@example.com:w.git" {
		t.Errorf("added = %+v", v)
	}
	if out := e.mustRun("project", "repo", "add", "api", "--base-branch", "trunk", "--primary"); !strings.Contains(out, "api") {
		t.Errorf("add output = %q", out)
	}

	var list []service.RepositoryView
	e.mustJSON(&list, "project", "repo", "list")
	if len(list) != 3 || list[0].Name != "api" || !list[0].Primary || list[0].BaseBranch != "trunk" {
		t.Fatalf("list = %+v, want api primary first", list)
	}
	for _, r := range list[1:] {
		if r.Primary {
			t.Errorf("%+v still primary", r)
		}
	}
	if out := e.mustRun("project", "repo", "list"); strings.Contains(out, "Name:") || !strings.Contains(out, "web") {
		t.Errorf("list output = %q, want the table only", out)
	}

	e.mustJSON(&v, "project", "repo", "update", "web", "--name", "site", "--base-branch", "dev")
	if v.Name != "site" || v.BaseBranch != "dev" || v.RemoteURL != "git@example.com:w.git" {
		t.Errorf("updated by name = %+v", v)
	}
	e.mustJSON(&v, "project", "repo", "update", v.ID, "--remote-url", "")
	if v.RemoteURL != "" || v.Name != "site" {
		t.Errorf("updated by ID = %+v", v)
	}
	e.mustRun("project", "repo", "update", "api", "--remote-url", "https://example.com/api.git")
	if out := e.mustRun("project", "show"); !strings.Contains(out, "https://example.com/api.git") || !strings.Contains(out, "trunk") {
		t.Errorf("show lacks the updated fields:\n%s", out)
	}
	if _, err := e.run("project", "repo", "update", "site"); err == nil {
		t.Error("update without flags succeeded")
	}

	e.mustJSON(&v, "project", "repo", "primary", "site")
	if !v.Primary || v.Name != "site" {
		t.Errorf("primary = %+v", v)
	}
	e.mustJSON(&list, "project", "repo", "list")
	if list[0].Name != "site" || list[1].Primary || list[2].Primary {
		t.Errorf("list after primary = %+v", list)
	}

	out := e.mustRun("project", "repo", "remove", "api", "--yes")
	if !strings.Contains(out, "Removed") {
		t.Errorf("remove output = %q", out)
	}
	e.mustJSON(&list, "project", "repo", "list")
	if len(list) != 2 {
		t.Errorf("list after remove = %+v", list)
	}

	_, err := e.run("project", "repo", "remove", "site", "--yes")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "primary repository") {
		t.Errorf("remove primary: err = %v", err)
	}
}

func TestProjectRepoRefusesCredentials(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("project", "repo", "add", "web", "--remote-url", "https://example.com/web.git")
	var before, after []service.RepositoryView
	e.mustJSON(&before, "project", "repo", "list")

	const remote = "https://s3cr3t-token@example.com/app.git"
	for _, args := range [][]string{
		{"project", "repo", "add", "app", "--remote-url", remote},
		{"project", "repo", "update", "web", "--remote-url", remote},
	} {
		out, err := e.run(args...)
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%v: err = %v, want ErrInvalid", args[:3], err)
			continue
		}
		if printed := out + e.errOut.String() + err.Error(); strings.Contains(printed, "s3cr3t") {
			t.Errorf("%v printed the token: %s", args[:3], printed)
		}
	}
	e.mustJSON(&after, "project", "repo", "list")
	if !slices.Equal(after, before) {
		t.Errorf("repositories = %+v, want %+v", after, before)
	}
}

func TestProjectRepoReferencedRemoval(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("project", "repo", "add", "web")
	e.mustRun("milestone", "create", "I-1", "Uses web")
	a, err := openApp(context.Background(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	}()
	proj, err := a.local.svc.GetProject(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var webID int64
	for _, r := range proj.Repositories {
		if r.Name == "web" {
			webID, _ = parseID(domain.KindRepository, r.ID)
		}
	}
	m, err := a.local.st.GetMilestone(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	m.RepositoryID = &webID
	if err := a.local.st.UpdateMilestone(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	_, err = e.run("project", "repo", "remove", "web", "--yes")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "M-1") {
		t.Errorf("remove referenced: err = %v, want ErrConflict naming M-1", err)
	}
}

func TestProjectRepoArgumentResolution(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	var pv service.ProjectView
	e.mustJSON(&pv, "project", "show")
	project := pv.Repositories[0].Name
	for _, arg := range []string{"nope", "R-99", "99"} {
		for _, cmd := range []string{"update", "remove", "primary"} {
			args := []string{"project", "repo", cmd, arg}
			switch cmd {
			case "update":
				args = append(args, "--name", "z")
			case "remove":
				args = append(args, "--yes")
			}
			if _, err := e.run(args...); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%v: err = %v, want ErrNotFound", args, err)
			}
		}
	}

	// A repository named like the first repository's ID resolves by ID, not by name.
	var v service.RepositoryView
	e.mustJSON(&v, "project", "repo", "add", "R-1")
	e.mustJSON(&v, "project", "repo", "update", "R-1", "--base-branch", "by-id")
	var list []service.RepositoryView
	e.mustJSON(&list, "project", "repo", "list")
	for _, r := range list {
		switch {
		case r.ID == "R-1" && r.BaseBranch != "by-id":
			t.Errorf("R-1 not updated by ID: %+v", r)
		case r.ID != "R-1" && r.BaseBranch == "by-id":
			t.Errorf("updated by name instead of ID: %+v", r)
		}
	}
	e.mustJSON(&v, "project", "repo", "update", project, "--base-branch", "by-name")
	if v.ID != "R-1" {
		t.Errorf("project name resolved to %+v", v)
	}
}
