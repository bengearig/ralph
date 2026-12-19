package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
)

func runInitCmd(t *testing.T, rt Runtime, out *bytes.Buffer, args ...string) []string {
	t.Helper()
	out.Reset()
	if err := Execute(context.Background(), rt, append([]string{"init"}, args...)); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")[1:]
}

func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var got []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err == nil {
			got = append(got, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestInitCreatesProject(t *testing.T) {
	t.Parallel()
	rt, out, errOut := testRuntime(t)
	rows := runInitCmd(t, rt, out)
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.HasSuffix(r, "created") {
			t.Errorf("row %q, want created", r)
		}
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}

	cfgPath := filepath.Join(rt.WorkDir, names.ProjectDir, "config.yaml")
	body, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			t.Errorf("config line %q is not a comment", l)
		}
	}
	if !strings.HasPrefix(string(body), "# "+names.Binary+" configuration; uncomment a line to change it.\n") {
		t.Errorf("config starts %q", body)
	}
	loaded, err := config.Load(config.Sources{ProjectFile: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.Config, defaults.Config) {
		t.Errorf("config = %+v, want the defaults %+v", loaded.Config, defaults.Config)
	}

	if _, err := os.Stat(filepath.Join(rt.WorkDir, names.ProjectDir, "ralph.db")); err != nil {
		t.Errorf("database: %v", err)
	}
	ignore, err := os.ReadFile(filepath.Join(rt.WorkDir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(ignore), ignoreLine+"\n"); got != 1 {
		t.Errorf(".gitignore = %q, want the ignore line once", ignore)
	}
}

func TestInitIsIdempotent(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	gitignore := filepath.Join(rt.WorkDir, ".gitignore")
	if err := os.WriteFile(gitignore, []byte("/bin/\nnode_modules"), 0o644); err != nil {
		t.Fatal(err)
	}
	runInitCmd(t, rt, out)

	cfgPath := filepath.Join(rt.WorkDir, names.ProjectDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("loop:\n  stall_threshold: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := runInitCmd(t, rt, out)
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.HasSuffix(r, "unchanged") {
			t.Errorf("row %q, want unchanged", r)
		}
	}
	if body, _ := os.ReadFile(cfgPath); string(body) != "loop:\n  stall_threshold: 5\n" {
		t.Errorf("config = %q, want it untouched", body)
	}
	ignore, _ := os.ReadFile(gitignore)
	if want := "/bin/\nnode_modules\n" + ignoreLine + "\n"; string(ignore) != want {
		t.Errorf(".gitignore = %q, want %q", ignore, want)
	}

	rows = runInitCmd(t, rt, out, "--force")
	if !strings.HasSuffix(rows[1], "updated") || !strings.HasPrefix(rows[1], filepath.Join(names.ProjectDir, "config.yaml")) {
		t.Errorf("config row = %q, want updated", rows[1])
	}
	if body, _ := os.ReadFile(cfgPath); !bytes.Equal(body, config.Template()) {
		t.Errorf("config = %q, want the template", body)
	}
}

func TestInitDryRun(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	before := listTree(t, rt.WorkDir)
	rows := runInitCmd(t, rt, out, "--dry-run")
	if after := listTree(t, rt.WorkDir); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed: %q -> %q", before, after)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.Contains(r, "would be created") {
			t.Errorf("row %q, want 'would be created'", r)
		}
	}

	runInitCmd(t, rt, out)
	for _, r := range runInitCmd(t, rt, out, "--dry-run") {
		if !strings.Contains(r, "would be unchanged") {
			t.Errorf("row %q, want 'would be unchanged'", r)
		}
	}
}

func TestInitJSON(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"init", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Path, Action string }
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	if dec.More() || len(rows) != 4 {
		t.Fatalf("rows = %v from %q, want one array of four", rows, out.String())
	}
	for _, r := range rows {
		if r.Path == "" || r.Action != "created" {
			t.Errorf("row = %+v", r)
		}
	}
}

func TestInitProjectDirFlag(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	target := filepath.Join(t.TempDir(), "sub")
	runInitCmd(t, rt, out, "--project-dir", target)
	if _, err := os.Stat(filepath.Join(target, names.ProjectDir, "ralph.db")); err != nil {
		t.Error(err)
	}
}
