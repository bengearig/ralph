package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
)

// planPath is the plan directory as git names it.
const planPath = names.ProjectDir + "/plan"

// clone returns a second clone of the project's remote, with its own database.
func (p *e2eProject) clone() *e2eProject {
	p.t.Helper()
	root := filepath.Dir(p.dir)
	c := *p
	c.dir = filepath.Join(root, "clone")
	p.git(root, "clone", "-q", filepath.Join(root, "remote.git"), c.dir)
	c.git(c.dir, "config", "user.name", "Other")
	c.git(c.dir, "config", "user.email", "other@example.com")
	c.quiet(0, "init")
	return &c
}

func (p *e2eProject) planChanges() string {
	p.t.Helper()
	return p.git(p.dir, "status", "--porcelain", "--", planPath)
}

func (p *e2eProject) commitPlan() {
	p.t.Helper()
	p.git(p.dir, "add", "-A", "--", planPath)
	if p.planChanges() != "" {
		p.git(p.dir, "commit", "-q", "-m", "plan")
	}
}

func (p *e2eProject) push() {
	p.t.Helper()
	p.git(p.dir, "push", "-q", "origin", "main")
}

// pull merges the remote's commits, which must go through without a conflict.
func (p *e2eProject) pull() {
	p.t.Helper()
	if changes := p.planChanges(); changes != "" {
		p.t.Fatalf("the plan files are not clean before the pull:\n%s", changes)
	}
	p.git(p.dir, "pull", "-q", "--no-rebase", "--no-edit", "origin", "main")
}

// takeTheirs pulls into a git conflict on one plan file and settles it with the
// remote's version.
func (p *e2eProject) takeTheirs() {
	p.t.Helper()
	p.git(p.dir, "fetch", "-q", "origin")
	cmd := exec.CommandContext(p.t.Context(), "git", "-C", p.dir, "merge", "--no-edit", "origin/main")
	cmd.Env = p.env
	out, err := cmd.CombinedOutput()
	if code, runErr := exitCodeOf(err); runErr != nil || code != 1 {
		p.t.Fatalf("git merge: exit code %d, %v, want a conflict\n%s", code, runErr, out)
	}
	files := strings.Fields(p.git(p.dir, "diff", "--name-only", "--diff-filter=U"))
	if len(files) != 1 || !strings.HasPrefix(files[0], planPath+"/"+planfile.KindTask.Dir()+"/") {
		p.t.Fatalf("conflicted files = %v, want one task file", files)
	}
	p.git(p.dir, "checkout", "--theirs", "--", files[0])
	p.git(p.dir, "add", "--", files[0])
	p.git(p.dir, "commit", "-q", "--no-edit")
}

// publish exports and commits the plan, and returns the names of the ID files
// the export added.
func (p *e2eProject) publish() []string {
	p.t.Helper()
	var report struct {
		Added struct {
			Keys map[planfile.Kind][]string `json:"keys"`
		} `json:"added"`
	}
	if err := json.Unmarshal([]byte(p.quiet(0, "plan", "export", "--json").out), &report); err != nil {
		p.t.Fatal(err)
	}
	p.commitPlan()
	return report.Added.Keys[planfile.KindIDs]
}

// importAndPublish imports what was pulled and publishes the merged plan.
func (p *e2eProject) importAndPublish() {
	p.t.Helper()
	p.quiet(0, "plan", "import")
	p.publish()
	p.quiet(0, "plan", "status", "--check")
}

// displayIDs maps the display IDs of the clone's ID file to stable IDs.
func (p *e2eProject) displayIDs(key string) map[string]string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.planDir(), planfile.KindIDs.Dir(), key+".md"))
	if err != nil {
		p.t.Fatal(err)
	}
	r, err := planfile.Decode(planfile.KindIDs, data)
	if err != nil {
		p.t.Fatal(err)
	}
	ids, ok := r.(planfile.IDFile)
	if !ok {
		p.t.Fatalf("%s is not an ID file", key)
	}
	out := map[string]string{}
	for _, e := range ids.Entries {
		out[e.Display] = e.StableID
	}
	return out
}

func (p *e2eProject) planContents() map[string]string {
	p.t.Helper()
	out := map[string]string{}
	for path := range p.planStamps() {
		data, err := os.ReadFile(path)
		if err != nil {
			p.t.Fatal(err)
		}
		out[path] = string(data)
	}
	return out
}

func (p *e2eProject) task(id string) map[string]any {
	p.t.Helper()
	task, ok := p.listing("task", "show", id).(map[string]any)
	if !ok {
		p.t.Fatalf("task %s is not an object", id)
	}
	return task
}

func wantSamePlan(t *testing.T, a, b *e2eProject) {
	t.Helper()
	for _, args := range [][]string{
		{"status"}, {"initiative", "list"}, {"milestone", "list"}, {"task", "list"}, {"doc", "list"},
	} {
		if want, got := a.listing(args...), b.listing(args...); !reflect.DeepEqual(want, got) {
			t.Errorf("%v differs:\n%v\nin the clone:\n%v", args, want, got)
		}
	}
}

// sharedPlan returns two clones that hold the same plan, with a one-off, and the
// name of the first one's ID file.
func sharedPlan(t *testing.T) (a, b *e2eProject, idsA string) {
	t.Helper()
	a = newE2EProject(t)
	for _, args := range [][]string{
		{"initiative", "create", "Share plans", "--brief", "Share the plan between clones."},
		{"milestone", "create", "I-1", "Sync", "--description", "Keep clones alike."},
		{"milestone", "create", "I-1", "Later", "--depends-on", "M-1"},
		{"doc", "create", "Transport", "--kind", "decision", "--initiative", "I-1", "--body", "Files in git."},
		{"task", "create", "M-1", "Format", "--description", "Define it.", "--criteria", "It round-trips."},
		{"task", "create", "M-1", "Writer", "--description", "Write it.", "--criteria", "Files appear."},
		{"task", "create", "M-1", "Reader", "--description", "Read it.", "--criteria", "It loads."},
		{"task", "status", "T-2", "TODO"},
		{"task", "status", "T-2", "IN_PROGRESS"},
		{"task", "quick", "Fix login bug", "--description", "Fix it.", "--criteria", "Login works."},
	} {
		a.quiet(0, args...)
	}
	added := a.publish()
	if len(added) != 1 {
		t.Fatalf("ID files added = %v, want one", added)
	}
	checkOneOffParents(t, a.planDir())
	a.push()

	b = a.clone()
	b.quiet(0, "plan", "rebuild")
	b.quiet(0, "plan", "status", "--check")
	return a, b, added[0]
}

func TestPlanTwoClonesConverge(t *testing.T) {
	t.Parallel()
	t.Run("edits on both sides", func(t *testing.T) {
		t.Parallel()
		a, b, idsA := sharedPlan(t)

		a.quiet(0, "task", "update", "T-1", "--title", "Format, revised")
		a.quiet(0, "task", "create", "M-1", "Report", "--description", "Report it.", "--criteria", "It is listed.")
		a.publish()
		earlierA := a.displayIDs(idsA)
		a.push()

		b.quiet(0, "task", "update", "T-3", "--description", "Read every file.")
		b.quiet(0, "task", "status", "T-2", "DONE")
		b.quiet(0, "task", "update", "T-4", "--title", "Fix the login bug")
		added := b.publish()
		if len(added) != 1 || added[0] == idsA {
			t.Fatalf("the clone's ID files added = %v, want its own", added)
		}
		idsB := added[0]
		earlierB := b.displayIDs(idsB)
		b.pull()
		b.importAndPublish()
		b.push()

		a.pull()
		a.importAndPublish()
		a.push()
		b.pull()
		b.importAndPublish()

		a.quiet(0, "plan", "status", "--check")
		wantSamePlan(t, a, b)
		for _, p := range []*e2eProject{a, b} {
			for id, want := range map[string]map[string]any{
				"T-1": {"title": "Format, revised"},
				"T-2": {"status": "DONE"},
				"T-3": {"description": "Read every file."},
				"T-4": {"title": "Fix the login bug"},
				"T-5": {"title": "Report"},
			} {
				got := p.task(id)
				for field, value := range want {
					if got[field] != value {
						t.Errorf("%s: %s %s = %v, want %v", p.dir, id, field, got[field], value)
					}
				}
			}
		}
		for _, c := range []struct {
			p       *e2eProject
			key     string
			earlier map[string]string
		}{{a, idsA, earlierA}, {b, idsB, earlierB}} {
			now := c.p.displayIDs(c.key)
			for display, stable := range c.earlier {
				if now[display] != stable {
					t.Errorf("%s: %s now names %q, was %q", c.p.dir, display, now[display], stable)
				}
			}
		}
	})

	t.Run("both edit one description, settled in git", func(t *testing.T) {
		t.Parallel()
		a, b, _ := sharedPlan(t)

		a.quiet(0, "task", "update", "T-1", "--description", "Define it in A.")
		a.publish()
		a.push()
		b.quiet(0, "task", "update", "T-1", "--description", "Define it in B.")
		b.publish()
		b.takeTheirs()

		r := b.quiet(0, "plan", "import")
		if !strings.Contains(r.out, "~ task T-1") || !strings.Contains(r.out, "0 conflicts") {
			t.Errorf("import output:\n%s", r.out)
		}
		b.publish()
		b.quiet(0, "plan", "status", "--check")
		if got := b.task("T-1")["description"]; got != "Define it in A." {
			t.Errorf("description = %v", got)
		}
	})

	t.Run("both edit one description, not yet exported", func(t *testing.T) {
		t.Parallel()
		a, b, _ := sharedPlan(t)

		a.quiet(0, "task", "update", "T-1", "--description", "Define it in A.")
		a.publish()
		a.push()
		b.quiet(0, "task", "update", "T-1", "--description", "Define it in B.")
		b.pull()

		r := b.quiet(3, "plan", "import")
		if !strings.Contains(r.out, "! task T-1") || !strings.Contains(r.out, "--take theirs|ours T-1") {
			t.Errorf("import output:\n%s", r.out)
		}
		if got := b.task("T-1")["description"]; got != "Define it in B." {
			t.Errorf("description after the conflict = %v", got)
		}
		b.quiet(0, "plan", "import", "--take", "theirs", "T-1")
		b.publish()
		b.quiet(0, "plan", "status", "--check")
		if got := b.task("T-1")["description"]; got != "Define it in A." {
			t.Errorf("description = %v", got)
		}
	})

	t.Run("export before import", func(t *testing.T) {
		t.Parallel()
		a, b, _ := sharedPlan(t)

		a.quiet(0, "task", "update", "T-1", "--title", "Format, revised")
		a.publish()
		a.push()
		b.pull()

		before, stamps := b.planContents(), b.planStamps()
		b.quiet(3, "plan", "export")
		if !reflect.DeepEqual(before, b.planContents()) || !reflect.DeepEqual(stamps, b.planStamps()) {
			t.Error("the refused export changed the plan files")
		}
		if changes := b.planChanges(); changes != "" {
			t.Errorf("the refused export left changes:\n%s", changes)
		}
		b.importAndPublish()
		if got := b.task("T-1")["title"]; got != "Format, revised" {
			t.Errorf("title = %v", got)
		}
	})
}
