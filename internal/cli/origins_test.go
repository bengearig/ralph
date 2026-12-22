package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/planfile"
)

// originEnv returns a clone with one resource of each kind that a show command
// prints, and another clone's ID file to import.
func originEnv(t *testing.T) (*planEnv, planfile.IDFile) {
	t.Helper()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Share")
	e.mustRun("milestone", "create", "I-1", "First milestone")
	e.mustRun("task", "create", "M-1", "Fix it")
	e.mustRun("doc", "create", "A design", "--kind", "design", "--body", "Text")
	e.mustRun("plan", "export")

	files := e.planFiles(".ralph/plan/ids")
	if len(files) != 1 {
		t.Fatalf("ID files = %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	r, err := planfile.Decode(planfile.KindIDs, data)
	if err != nil {
		t.Fatal(err)
	}
	own, ok := r.(planfile.IDFile)
	if !ok {
		t.Fatalf("%T", r)
	}
	other := planfile.IDFile{Store: "k7q2abcdefgh"}
	for _, entry := range own.Entries {
		prefix, num, _ := strings.Cut(entry.Display, "-")
		n, err := strconv.Atoi(num)
		if err != nil {
			t.Fatal(err)
		}
		entry.Display = prefix + "-" + strconv.Itoa(n+11)
		other.Entries = append(other.Entries, entry)
	}
	return e, other
}

func writeIDFile(t *testing.T, e *planEnv, f planfile.IDFile) string {
	t.Helper()
	path := filepath.Join(e.rt.WorkDir, filepath.FromSlash(f.Path(".ralph/plan")))
	data, err := planfile.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

var originShows = []struct{ noun, id, want string }{
	{"task", "T-1", "also T-12 in k7q2abcd"},
	{"milestone", "M-1", "also M-12 in k7q2abcd"},
	{"initiative", "I-1", "also I-12 in k7q2abcd"},
	{"doc", "D-1", "also D-12 in k7q2abcd"},
}

func TestShowPrintsOriginIDs(t *testing.T) {
	t.Parallel()
	e, other := originEnv(t)
	show := func(noun, id string) (text, asJSON string) {
		return e.mustRun(noun, "show", id), e.mustRun(noun, "show", id, "--json")
	}
	before := map[string][2]string{}
	for _, s := range originShows {
		text, asJSON := show(s.noun, s.id)
		if strings.Contains(text, "also ") || strings.Contains(asJSON, "origin_ids") {
			t.Errorf("%s without origin IDs:\n%s%s", s.noun, text, asJSON)
		}
		before[s.noun] = [2]string{text, asJSON}
	}

	path := writeIDFile(t, e, other)
	e.mustRun("plan", "import")
	for _, s := range originShows {
		text, _ := show(s.noun, s.id)
		lines := strings.SplitAfter(before[s.noun][0], "\n")
		want := strings.Join(slices.Insert(lines, 1, s.want+"\n"), "")
		if text != want {
			t.Errorf("%s show = %q, want %q", s.noun, text, want)
		}
		var got struct {
			OriginIDs []map[string]string `json:"origin_ids"`
		}
		e.mustJSON(&got, s.noun, "show", s.id)
		display := strings.Fields(s.want)[1]
		if len(got.OriginIDs) != 1 || got.OriginIDs[0]["store"] != other.Store || got.OriginIDs[0]["id"] != display {
			t.Errorf("%s origin_ids = %v", s.noun, got.OriginIDs)
		}
	}

	second := other
	second.Store = "m3n4"
	secondPath := writeIDFile(t, e, second)
	e.mustRun("plan", "import")
	if text, _ := show("task", "T-1"); !strings.Contains(text, "\nalso T-12 in k7q2abcd, T-12 in m3n4\n") {
		t.Errorf("two clones: %q", text)
	}

	for _, p := range []string{path, secondPath} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	e.mustRun("plan", "import")
	for _, s := range originShows {
		text, asJSON := show(s.noun, s.id)
		if was := before[s.noun]; text != was[0] || asJSON != was[1] {
			t.Errorf("%s show changed:\n%q\n%q\nwant %q\n%q", s.noun, text, asJSON, was[0], was[1])
		}
	}
}

func TestNoHiddenOriginIDs(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "One off")
	e.mustRun("plan", "export")
	data, err := os.ReadFile(e.planFiles(".ralph/plan/ids")[0])
	if err != nil {
		t.Fatal(err)
	}
	r, err := planfile.Decode(planfile.KindIDs, data)
	if err != nil {
		t.Fatal(err)
	}
	other, ok := r.(planfile.IDFile)
	if !ok {
		t.Fatalf("%T", r)
	}
	other.Store = "k7q2"
	if len(other.Entries) != 3 {
		t.Fatalf("entries = %+v, want the task and its hidden parents", other.Entries)
	}
	writeIDFile(t, e, other)
	imported := e.mustRun("plan", "import")

	out := e.mustRun("task", "show", "T-1")
	if !strings.Contains(out, "\nalso T-1 in k7q2\n") {
		t.Errorf("task show = %q", out)
	}
	out += imported + e.mustRun("task", "show", "T-1", "--json") + e.mustRun("status") + e.mustRun("status", "--json")
	for _, hidden := range []string{"I-1", "M-1"} {
		if strings.Contains(out, hidden) {
			t.Errorf("%s is printed:\n%s", hidden, out)
		}
	}
	for _, noun := range [][]string{{"initiative", "I-1"}, {"milestone", "M-1"}} {
		if shown, err := e.run(noun[0], "show", noun[1]); err == nil {
			t.Errorf("%s show of a hidden one = %q", noun[0], shown)
		}
	}
}
