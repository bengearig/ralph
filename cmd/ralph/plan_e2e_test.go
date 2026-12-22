package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
)

// oneOffParents are the display IDs of the one-off's implicit initiative and
// milestone, which follow the initiative and milestones the plan creates.
var oneOffParents = regexp.MustCompile(`\b(I-2|M-3)\b`)

// quiet runs the binary, requires the exit code and that neither stream shows a
// hidden ID, and returns both.
func (p *e2eProject) quiet(want int, args ...string) e2eResult {
	p.t.Helper()
	r := p.run(args...)
	if r.code != want {
		p.t.Fatalf("%v: exit code %d, want %d\nstdout: %s\nstderr: %s", args, r.code, want, r.out, r.errOut)
	}
	for name, text := range map[string]string{"stdout": r.out, "stderr": r.errOut} {
		if id := oneOffParents.FindString(text); id != "" {
			p.t.Errorf("%v: %s shows hidden ID %s:\n%s", args, name, id, text)
		}
	}
	return r
}

func (p *e2eProject) planDir() string {
	return filepath.Join(p.dir, names.ProjectDir, "plan")
}

// planStamps returns the modification time of every plan file.
func (p *e2eProject) planStamps() map[string]time.Time {
	p.t.Helper()
	out := map[string]time.Time{}
	err := filepath.WalkDir(p.planDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = info.ModTime()
		return nil
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

// listing decodes the JSON output of a command without the update times, which
// the plan files do not carry.
func (p *e2eProject) listing(args ...string) any {
	p.t.Helper()
	var v any
	if err := json.Unmarshal([]byte(p.quiet(0, append(args, "--json")...).out), &v); err != nil {
		p.t.Fatalf("%v: %v", args, err)
	}
	var strip func(any)
	strip = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			delete(v, "updated_at")
			for _, e := range v {
				strip(e)
			}
		case []any:
			for _, e := range v {
				strip(e)
			}
		}
	}
	strip(v)
	return v
}

// checkOneOffParents fails unless the ID file gives the implicit initiative and
// milestone the IDs that oneOffParents looks for.
func checkOneOffParents(t *testing.T, dir string) {
	t.Helper()
	files, err := planfile.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	display := map[string]string{}
	hidden := map[string]bool{}
	var milestones []planfile.Milestone
	for _, f := range files {
		r, err := planfile.DecodeFile(f)
		if err != nil {
			t.Fatal(err)
		}
		switch r := r.(type) {
		case planfile.IDFile:
			for _, e := range r.Entries {
				display[e.StableID] = e.Display
			}
		case planfile.Initiative:
			hidden[r.StableID] = r.Implicit
		case planfile.Milestone:
			milestones = append(milestones, r)
		}
	}
	var got []string
	for id, implicit := range hidden {
		if implicit {
			got = append(got, display[id])
		}
	}
	for _, m := range milestones {
		if hidden[m.Initiative] {
			got = append(got, display[m.StableID])
		}
	}
	if !slices.Equal(got, []string{"I-2", "M-3"}) {
		t.Fatalf("the one-off's parents are %v, want I-2 and M-3", got)
	}
}

func TestPlanExportRebuildEndToEnd(t *testing.T) {
	t.Parallel()
	one := newE2EProject(t)
	for _, args := range [][]string{
		{"initiative", "create", "Share plans", "--brief", "Share the plan between clones."},
		{"doc", "create", "Transport", "--kind", "decision", "--initiative", "I-1", "--body", "Files in git."},
		{"doc", "create", "Glossary", "--kind", "reference", "--body", "Terms."},
		{"milestone", "create", "I-1", "Export", "--description", "Write the files."},
		{"milestone", "create", "I-1", "Import", "--depends-on", "M-1"},
		{"task", "create", "M-1", "Format", "--description", "Define it.", "--criteria", "It round-trips."},
		{"task", "create", "M-1", "Writer", "--description", "Write it.", "--criteria", "Files appear."},
		{"task", "create", "M-1", "Report"},
		{"task", "create", "M-2", "Reader", "--description", "Read it.", "--criteria", "It loads."},
		{"task", "create", "M-2", "Merge", "--description", "Merge it.", "--criteria", "It merges."},
		{"task", "status", "T-1", "TODO"},
		{"task", "status", "T-2", "TODO"},
		{"task", "status", "T-2", "IN_PROGRESS"},
		{"task", "status", "T-2", "DONE"},
		{"task", "status", "T-4", "TODO"},
		{"task", "status", "T-4", "IN_PROGRESS"},
		{"task", "status", "T-4", "BLOCKED", "--reason", "Waiting for the format."},
		{"task", "status", "T-5", "CANCELLED"},
		{"task", "note", "T-1", "Start with the codec."},
		{"task", "note", "T-1", "Half done.", "--kind", "ITERATION"},
		{"task", "note", "T-3", "Needs detail.", "--kind", "KICKBACK"},
		{"task", "quick", "Fix login bug", "--description", "Fix it.", "--criteria", "Login works."},
	} {
		one.quiet(0, args...)
	}

	one.quiet(0, "plan", "export")
	checkOneOffParents(t, one.planDir())
	for _, kind := range []planfile.Kind{
		planfile.KindInitiative, planfile.KindMilestone, planfile.KindTask, planfile.KindNote,
		planfile.KindDocument, planfile.KindIDs,
	} {
		if found, err := filepath.Glob(filepath.Join(one.planDir(), kind.Dir(), "*.md")); err != nil || len(found) == 0 {
			t.Errorf("no %s files under %s: %v", kind, one.planDir(), err)
		}
	}
	one.quiet(0, "plan", "status", "--check")
	before := one.planStamps()
	if out := one.quiet(0, "plan", "export").out; !strings.Contains(out, "0 added, 0 changed, 0 removed") {
		t.Errorf("second export:\n%s", out)
	}
	if after := one.planStamps(); !reflect.DeepEqual(before, after) {
		t.Errorf("the second export touched files: %v, then %v", before, after)
	}

	ids, err := filepath.Glob(filepath.Join(one.planDir(), planfile.KindIDs.Dir(), "*.md"))
	if err != nil || len(ids) != 1 {
		t.Fatalf("ID files = %v, %v", ids, err)
	}
	source := strings.TrimSuffix(filepath.Base(ids[0]), ".md")

	two := newE2EProject(t)
	if err := os.CopyFS(two.planDir(), os.DirFS(one.planDir())); err != nil {
		t.Fatal(err)
	}
	two.quiet(0, "plan", "rebuild")
	two.quiet(0, "plan", "status", "--check")
	for _, args := range [][]string{
		{"status"}, {"initiative", "list"}, {"milestone", "list"}, {"task", "list"}, {"doc", "list"},
		{"task", "show", "T-1"}, {"task", "show", "T-6"},
	} {
		want, got := one.listing(args...), two.listing(args...)
		if args[0] == "task" && args[1] == "show" {
			shown, ok := got.(map[string]any)
			origins := []any{map[string]any{"store": source, "id": args[2]}}
			if !ok || !reflect.DeepEqual(shown["origin_ids"], origins) {
				t.Errorf("%v of the rebuilt clone lacks %v: %v", args, origins, got)
			}
			delete(shown, "origin_ids")
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%v differs:\n%v\nrebuilt:\n%v", args, want, got)
		}
	}
	status, ok := two.listing("status").(map[string]any)
	if !ok {
		t.Fatal("status is not an object")
	}
	for _, key := range []string{"initiatives", "one_off_tasks"} {
		if list, ok := status[key].([]any); !ok || len(list) != 1 {
			t.Errorf("status %s = %v, want one", key, status[key])
		}
	}

	two.quiet(0, "task", "update", "T-1", "--title", "Format, revised")
	if out := two.quiet(0, "plan", "status").out; !strings.Contains(out, "1 to export, 0 to import, 0 diverged") {
		t.Errorf("status after the edit:\n%s", out)
	}
	var report struct {
		Changed struct {
			Keys map[planfile.Kind][]string `json:"keys"`
		} `json:"changed"`
	}
	if err := json.Unmarshal([]byte(two.quiet(0, "plan", "export", "--json").out), &report); err != nil {
		t.Fatal(err)
	}
	keys := report.Changed.Keys[planfile.KindTask]
	if len(keys) != 1 || len(report.Changed.Keys) != 1 {
		t.Fatalf("changed = %v, want one task", report.Changed.Keys)
	}
	rel := planfile.KindTask.Dir() + "/" + keys[0] + ".md"
	data, err := os.ReadFile(filepath.Join(two.planDir(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(one.planDir(), filepath.FromSlash(rel)), data, 0o644); err != nil {
		t.Fatal(err)
	}

	if out := one.quiet(3, "plan", "status", "--check").out; !strings.Contains(out, "0 to export, 1 to import, 0 diverged") ||
		!strings.Contains(out, rel) {
		t.Errorf("status of the copied file:\n%s", out)
	}
	if r := one.quiet(3, "plan", "export"); !strings.Contains(r.errOut, rel) {
		t.Errorf("the refusal does not name %s:\n%s", rel, r.errOut)
	}
	if kept, err := os.ReadFile(filepath.Join(one.planDir(), filepath.FromSlash(rel))); err != nil || string(kept) != string(data) {
		t.Errorf("the refused export changed %s: %v", rel, err)
	}
}
