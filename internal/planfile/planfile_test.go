package planfile

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	idA = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b"
	idB = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2c"
	idC = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2d"
	idD = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2e"
)

func at(h int) Time { return Time{time.Date(2026, 12, 21, h, 30, 15, 0, time.UTC)} }

func fullRecords() []Record {
	return []Record{
		Initiative{StableID: idA, Slug: "share-plans", Title: "Share: plans # between clones", ParentCard: "PROJ-1", Sprint: "Sprint 4", Implicit: true, CreatedAt: at(1), ArchivedAt: at(2), Brief: "Line one.\n\n---\n## Heading\nends\n\n"},
		Milestone{StableID: idB, Initiative: idA, Repository: "docs", Slug: "export", Title: "Export", Position: 3, DependsOn: []string{idC, idD}, PullRequest: PullRequest{Provider: "github", Namespace: "o", Repository: "r", Number: 7}, MergedAt: at(3), CreatedAt: at(4), Description: "Export the plan.\n"},
		Task{StableID: idC, Milestone: idB, Title: "Define the format", Status: domain.StatusBlocked, Position: 1, FailureCount: 2, BlockedReason: "needs\na human", CreatedAt: at(5), Description: "Do it.\n\n- a\n- b", AcceptanceCriteria: "Tests pass.\n"},
		Note{StableID: idD, Task: idC, NoteKind: domain.NoteIteration, CreatedAt: at(6), Text: "Progress: 50%\n\n\n"},
		Document{StableID: idA, Initiative: idB, OriginInitiative: idC, DocKind: domain.DocDecision, Slug: "d", Title: "A decision", ArchivedAt: at(7), CreatedAt: at(8), Body: "Body\n"},
		Card{CardKind: "task", Owner: idC, Provider: "jira", CardKey: "PROJ-12", URL: "https://example.atlassian.net/browse/PROJ-12", ParentKey: "PROJ-3"},
		Source{Initiative: idA, Provider: "github", Namespace: "o", Repository: "r", IssueNumber: 12, URL: "https://github.com/o/r/issues/12", SnapshotHash: "abc123", Revision: "2026-12-21T01:30:15Z", CheckedAt: at(9), DriftFlaggedAt: at(10), CreatedAt: at(11)},
		IDFile{Store: "k7q2", Entries: []IDEntry{
			{Kind: KindMilestone, Display: "M-36", StableID: idB},
			{Kind: KindTask, Display: "T-9", StableID: idC},
			{Kind: KindTask, Display: "T-12", StableID: idD},
		}},
	}
}

func emptyRecords() []Record {
	return []Record{
		Initiative{StableID: idA},
		Milestone{StableID: idB, Initiative: idA},
		Task{StableID: idC, Milestone: idB, Status: domain.StatusProposed},
		Note{StableID: idD, Task: idC, NoteKind: domain.NoteGeneral},
		Document{StableID: idA, DocKind: domain.DocNote},
		Card{CardKind: "initiative", Owner: idA, Provider: "jira"},
		Source{Initiative: idA},
		IDFile{Store: "ab"},
	}
}

func TestEncodeDecodeRoundTripEachKind(t *testing.T) {
	t.Parallel()
	for name, recs := range map[string][]Record{"full": fullRecords(), "empty": emptyRecords()} {
		for _, r := range recs {
			t.Run(name+"/"+string(r.Kind()), func(t *testing.T) {
				t.Parallel()
				data, err := Encode(r)
				if err != nil {
					t.Fatal(err)
				}
				got, err := Decode(r.Kind(), data)
				if err != nil {
					t.Fatalf("Decode: %v\n%s", err, data)
				}
				if !reflect.DeepEqual(got, r) {
					t.Errorf("round trip:\n got %#v\nwant %#v\n%s", got, r, data)
				}
				if again, _ := Encode(got); !bytes.Equal(again, data) {
					t.Errorf("re-encoding differs:\n%s\n%s", again, data)
				}
			})
		}
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	t.Parallel()
	for _, r := range fullRecords() {
		t.Run(string(r.Kind()), func(t *testing.T) {
			t.Parallel()
			a, err := Encode(r)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := Encode(r)
			if !bytes.Equal(a, b) {
				t.Fatal("two encodings differ")
			}
			golden := filepath.Join("testdata", string(r.Kind())+".md")
			if *update {
				if err := os.WriteFile(golden, a, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a, want) {
				t.Errorf("differs from %s:\n%s", golden, a)
			}
		})
	}
}

func TestEncodeSortsListsAndRefusesInvalid(t *testing.T) {
	t.Parallel()
	data, err := Encode(Milestone{StableID: idB, Initiative: idA, DependsOn: []string{idD, idC}})
	if err != nil {
		t.Fatal(err)
	}
	if i, j := bytes.Index(data, []byte(idC)), bytes.Index(data, []byte(idD)); i < 0 || j < i {
		t.Errorf("depends_on not sorted:\n%s", data)
	}
	if _, err := Encode(Task{StableID: idA, Milestone: idB, Status: "NOPE"}); err == nil {
		t.Error("an unknown status was encoded")
	}
	if _, err := Encode(&Task{}); err == nil {
		t.Error("a pointer record was encoded")
	}
}

func TestTaskBodyEscaping(t *testing.T) {
	t.Parallel()
	texts := []string{
		"",
		"## Description",
		"## Acceptance criteria",
		`\## Description`,
		`\\## Acceptance criteria`,
		"intro\n## Description\n\\## Description\n\\\\## Acceptance criteria\nend",
		"  ## Description",
		"## Description trailing",
		"ends in newlines\n\n\n",
		"\n\n## Acceptance criteria\n\n",
	}
	for _, d := range texts {
		for _, c := range texts {
			in := Task{StableID: idC, Milestone: idB, Status: domain.StatusTodo, Description: d, AcceptanceCriteria: c}
			data, err := Encode(in)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Decode(KindTask, data)
			if err != nil {
				t.Fatalf("Decode(%q, %q): %v", d, c, err)
			}
			if got.(Task).Description != d || got.(Task).AcceptanceCriteria != c {
				t.Errorf("round trip of %q, %q gave %q, %q\n%s", d, c, got.(Task).Description, got.(Task).AcceptanceCriteria, data)
			}
		}
	}
}

func TestDecodeRejects(t *testing.T) {
	t.Parallel()
	task, err := Encode(fullRecords()[2])
	if err != nil {
		t.Fatal(err)
	}
	note, _ := Encode(fullRecords()[3])
	replace := func(data []byte, old, new string) []byte {
		if !bytes.Contains(data, []byte(old)) {
			t.Fatalf("%q not in\n%s", old, data)
		}
		return bytes.Replace(data, []byte(old), []byte(new), 1)
	}
	tests := []struct {
		name string
		kind Kind
		data []byte
		want string
	}{
		{"unknown key", KindTask, replace(task, "position: 1\n", "position: 1\nextra: 1\n"), `"extra"`},
		{"repeated key", KindTask, replace(task, "position: 1\n", "position: 1\nposition: 1\n"), `"position"`},
		{"missing field", KindTask, replace(task, "failure_count: 2\n", ""), `"failure_count"`},
		{"malformed field", KindTask, replace(task, "position: 1\n", "position: one\n"), `"position"`},
		{"null field", KindTask, replace(task, "position: 1\n", "position:\n"), `"position"`},
		{"bad stable id", KindTask, replace(task, idC, "not-an-id"), `"stable_id"`},
		{"bad reference", KindTask, replace(task, "milestone: "+idB, "milestone: nope"), `"milestone"`},
		{"bad status", KindTask, replace(task, "status: BLOCKED", "status: WAITING"), `"status"`},
		{"bad note kind", KindNote, replace(note, "kind: ITERATION", "kind: iteration"), `"kind"`},
		{"bad time", KindTask, replace(task, "created_at: ", "created_at: yesterday #"), `"created_at"`},
		{"empty front matter", KindTask, []byte("---\n---\n\nx\n"), "empty"},
		{"blank front matter", KindTask, []byte("---\n\n---\n\nx\n"), "empty"},
		{"no opening delimiter", KindTask, []byte("stable_id: x\n"), "start"},
		{"no closing delimiter", KindTask, replace(task, "---\n\n## Description", "## Description"), "closing"},
		{"no blank line", KindNote, replace(note, "---\n\nProgress", "---\nProgress"), "body"},
		{"no final newline", KindNote, bytes.TrimSuffix(mustEncode(t, emptyRecords()[3]), []byte("\n")), "body"},
		{"no description heading", KindTask, replace(task, "## Description", "## Details"), "Description"},
		{"no criteria heading", KindTask, replace(task, "## Acceptance criteria", "## Criteria"), "Acceptance"},
		{"body on a bodiless kind", KindCard, append(mustEncode(t, fullRecords()[5]), "x\n"...), "no body"},
		{"unknown kind", Kind("thing"), task, "kind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Decode(tc.kind, tc.data)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Decode error = %v, want one naming %q", err, tc.want)
			}
		})
	}

	t.Run("name is not key", func(t *testing.T) {
		t.Parallel()
		f := File{Kind: KindTask, Key: idD, Path: relPath(KindTask, idD), Data: task}
		if _, err := DecodeFile(f); err == nil || !strings.Contains(err.Error(), "named") {
			t.Errorf("DecodeFile = %v", err)
		}
		f.Key = idC
		if _, err := DecodeFile(f); err != nil {
			t.Errorf("DecodeFile of the right name: %v", err)
		}
	})
}

func mustEncode(t *testing.T, r Record) []byte {
	t.Helper()
	data, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPathAndKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		r    Record
		key  string
		path string
	}{
		{Initiative{StableID: idA}, idA, "initiatives/" + idA + ".md"},
		{Milestone{StableID: idA}, idA, "milestones/" + idA + ".md"},
		{Task{StableID: idA}, idA, "tasks/" + idA + ".md"},
		{Note{StableID: idA}, idA, "notes/" + idA + ".md"},
		{Document{StableID: idA}, idA, "documents/" + idA + ".md"},
		{Card{CardKind: "milestone", Owner: idB, Provider: "jira"}, "milestone-" + idB + "-jira", "cards/milestone-" + idB + "-jira.md"},
		{Source{Initiative: idC}, idC, "sources/" + idC + ".md"},
		{IDFile{Store: "k7q2"}, "k7q2", "ids/k7q2.md"},
	}
	for _, tc := range tests {
		if got := tc.r.Key(); got != tc.key {
			t.Errorf("%s key = %q, want %q", tc.r.Kind(), got, tc.key)
		}
		if got := tc.r.Path("plan"); got != "plan/"+tc.path {
			t.Errorf("%s path = %q, want %q", tc.r.Kind(), got, "plan/"+tc.path)
		}
	}
	f, err := NewFile(Card{CardKind: "task", Owner: idB, Provider: "jira"})
	if err != nil || f.Path != "cards/task-"+idB+"-jira.md" || f.Key != "task-"+idB+"-jira" || f.Kind != KindCard {
		t.Errorf("NewFile = %+v, %v", f, err)
	}
	if _, err := NewFile(IDFile{Store: "../x"}); err == nil {
		t.Error("an ID file with a path in its store was accepted")
	}
}

func file(t *testing.T, r Record) File {
	t.Helper()
	f, err := NewFile(r)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWriteDirChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	keep := file(t, Task{StableID: idA, Milestone: idB, Status: domain.StatusTodo})
	edit := file(t, Task{StableID: idB, Milestone: idA, Status: domain.StatusTodo})
	drop := file(t, Note{StableID: idC, Task: idA, NoteKind: domain.NoteGeneral})
	ch, err := WriteDir(dir, []File{keep, edit, drop})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{keep.Path, edit.Path, drop.Path}; !slices.Equal(ch.Added, []string{"notes/" + idC + ".md", "tasks/" + idA + ".md", "tasks/" + idB + ".md"}) && !slices.Equal(ch.Added, want) {
		t.Errorf("added = %v", ch.Added)
	}
	if len(ch.Changed)+len(ch.Removed)+len(ch.Unchanged) != 0 {
		t.Errorf("first write changes = %+v", ch)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "FORMAT")); string(got) != "1\n" {
		t.Errorf("FORMAT = %q", got)
	}

	stray := filepath.Join(dir, "tasks", "README.txt")
	other := filepath.Join(dir, "elsewhere", "x.md")
	for _, p := range []string{stray, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	keepPath := filepath.Join(dir, filepath.FromSlash(keep.Path))
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(keepPath, old, old); err != nil {
		t.Fatal(err)
	}

	edit2 := file(t, Task{StableID: idB, Milestone: idA, Status: domain.StatusDone})
	add := file(t, Document{StableID: idD, DocKind: domain.DocNote})
	ch, err = WriteDir(dir, []File{add, edit2, keep})
	if err != nil {
		t.Fatal(err)
	}
	want := Changes{
		Added:     []string{add.Path},
		Changed:   []string{edit2.Path},
		Removed:   []string{drop.Path},
		Unchanged: []string{keep.Path},
	}
	if !reflect.DeepEqual(ch, want) {
		t.Errorf("changes = %+v, want %+v", ch, want)
	}
	if st, err := os.Stat(keepPath); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("unchanged file was rewritten: %v, %v", st, err)
	}
	for _, p := range []string{stray, other} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "mine" {
			t.Errorf("%s was touched: %q, %v", p, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(drop.Path))); !os.IsNotExist(err) {
		t.Errorf("removed file still exists: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(edit2.Path)))
	if err != nil || !bytes.Equal(got, edit2.Data) {
		t.Errorf("changed file = %q, %v", got, err)
	}
}

func TestWriteDirRefusesBadInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := file(t, Task{StableID: idA, Milestone: idB, Status: domain.StatusTodo})
	if _, err := WriteDir(dir, []File{f, f}); err == nil {
		t.Error("a duplicate was accepted")
	}
	if _, err := WriteDir(dir, []File{{Kind: KindTask, Key: "../escape"}}); err == nil {
		t.Error("a key with a path was accepted")
	}
	if _, err := WriteDir(dir, []File{{Kind: "thing", Key: idA}}); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestWriteDirNeverRemovesIDFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mine := file(t, IDFile{Store: "aa"})
	theirs := file(t, IDFile{Store: "bb", Entries: []IDEntry{{Kind: KindTask, Display: "T-1", StableID: idA}}})
	if _, err := WriteDir(dir, []File{mine, theirs}); err != nil {
		t.Fatal(err)
	}
	ch, err := WriteDir(dir, []File{mine})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Removed) != 0 || !slices.Equal(ch.Unchanged, []string{mine.Path}) {
		t.Errorf("changes = %+v", ch)
	}
	got, err := os.ReadFile(filepath.Join(dir, "ids", "bb.md"))
	if err != nil || !bytes.Equal(got, theirs.Data) {
		t.Errorf("the other clone's file = %q, %v", got, err)
	}
}

func TestWriteDirAtomic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range 2 {
		st := domain.StatusTodo
		if i == 1 {
			st = domain.StatusDone
		}
		if _, err := WriteDir(dir, []File{file(t, Task{StableID: idA, Milestone: idB, Status: st}), file(t, IDFile{Store: "aa"})}); err != nil {
			t.Fatal(err)
		}
	}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(d.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadDirSortedAndStrict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := []File{
		file(t, IDFile{Store: "aa"}),
		file(t, Document{StableID: idA, DocKind: domain.DocNote}),
		file(t, Task{StableID: idD, Milestone: idB, Status: domain.StatusTodo}),
		file(t, Task{StableID: idC, Milestone: idB, Status: domain.StatusTodo}),
		file(t, Initiative{StableID: idB}),
	}
	if _, err := WriteDir(dir, in); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"tasks/notes.txt", "elsewhere/" + idA + ".md", "tasks/sub/" + idA + ".md"} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range got {
		paths = append(paths, f.Path)
	}
	want := []string{
		"initiatives/" + idB + ".md",
		"tasks/" + idC + ".md",
		"tasks/" + idD + ".md",
		"documents/" + idA + ".md",
		"ids/aa.md",
	}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
	if got[1].Kind != KindTask || got[1].Key != idC || !bytes.Equal(got[1].Data, in[3].Data) {
		t.Errorf("file = %+v", got[1])
	}

	bad := filepath.Join(dir, "tasks", "not-an-id.md")
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDir(dir); err == nil || !strings.Contains(err.Error(), "not-an-id") {
		t.Errorf("a file not named by a stable ID: %v", err)
	}
}

func TestFormatFile(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, format string) string {
		t.Helper()
		dir := t.TempDir()
		if _, err := WriteDir(dir, []File{file(t, Initiative{StableID: idA})}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "FORMAT")
		if format == "" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, []byte(format), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	if _, err := ReadDir(setup(t, "1\n")); err != nil {
		t.Errorf("equal: %v", err)
	}
	if _, err := ReadDir(setup(t, "")); err == nil || !strings.Contains(err.Error(), "FORMAT") {
		t.Errorf("missing with files: %v", err)
	}
	if _, err := ReadDir(setup(t, "2\n")); err == nil || !strings.Contains(err.Error(), "upgrade ralph") {
		t.Errorf("higher: %v", err)
	}
	if _, err := ReadDir(setup(t, "one\n")); err == nil {
		t.Error("a malformed FORMAT was accepted")
	}
	if _, err := WriteDir(setup(t, "2\n"), nil); err == nil || !strings.Contains(err.Error(), "upgrade ralph") {
		t.Errorf("write over a higher format: %v", err)
	}

	empty := t.TempDir()
	if files, err := ReadDir(empty); err != nil || len(files) != 0 {
		t.Errorf("empty directory: %v, %v", files, err)
	}
	if files, err := ReadDir(filepath.Join(empty, "missing")); err != nil || len(files) != 0 {
		t.Errorf("missing directory: %v, %v", files, err)
	}
}

func TestWriteDirGitattributes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		have, want string
		absent     bool
	}{
		{name: "absent", absent: true, want: "* -text\n"},
		{name: "empty", have: "", want: "* -text\n"},
		{name: "holds the line", have: "*.png binary\n  * -text \t\r\n*.md diff", want: "*.png binary\n  * -text \t\r\n*.md diff"},
		{name: "other content", have: "* text eol=lf\n", want: "* text eol=lf\n* -text\n"},
		{name: "no trailing newline", have: "# mine\n*.md text", want: "# mine\n*.md text\n* -text\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, ".gitattributes")
			if !tc.absent {
				if err := os.WriteFile(path, []byte(tc.have), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			in := file(t, Initiative{StableID: idA})
			for i := range 2 {
				ch, err := WriteDir(dir, []File{in})
				if err != nil {
					t.Fatal(err)
				}
				listed := slices.Concat(ch.Added, ch.Changed, ch.Removed, ch.Unchanged)
				if !slices.Equal(listed, []string{in.Path}) {
					t.Errorf("write %d: changes = %+v", i, ch)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != tc.want {
					t.Errorf("write %d: .gitattributes = %q, %v, want %q", i, got, err, tc.want)
				}
			}
			got, err := ReadDir(dir)
			if err != nil || len(got) != 1 || got[0].Path != in.Path {
				t.Errorf("ReadDir = %+v, %v", got, err)
			}
		})
	}

	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".gitattributes"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteDir(dir, nil); err == nil {
			t.Error("a read error was ignored")
		}
	})

	t.Run("does not mark a plan", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* -text\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, err := Exists(dir); ok || err != nil {
			t.Errorf("Exists = %v, %v", ok, err)
		}
	})
}

func TestPlanSort(t *testing.T) {
	t.Parallel()
	var p Plan
	for _, r := range []Record{IDFile{Store: "aa"}, Task{StableID: idB, Milestone: idA, Status: domain.StatusTodo}, Task{StableID: idA, Milestone: idA, Status: domain.StatusTodo}, Initiative{StableID: idC}} {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	p.Sort()
	var keys []string
	for _, f := range p.Files {
		keys = append(keys, f.Key)
	}
	if want := []string{idC, idA, idB, "aa"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
}

func TestMultilineValueStartingWithSpaceRoundTrips(t *testing.T) {
	t.Parallel()
	const id = "00000000-0000-7000-8000-000000000001"
	for _, s := range []string{"\t\n", "\tfirst\n\tsecond", " first\n", "\nsecond", "\u2028first\n"} {
		in := Milestone{StableID: id, Initiative: id, Title: s, PullRequest: PullRequest{Provider: s}}
		data, err := Encode(in)
		if err != nil {
			t.Fatalf("Encode %q: %v", s, err)
		}
		out, err := Decode(KindMilestone, data)
		if err != nil {
			t.Fatalf("Decode %q: %v\n%s", s, err, data)
		}
		if got := out.(Milestone); got.Title != s || got.PullRequest.Provider != s {
			t.Errorf("got %q and %q, want %q", got.Title, got.PullRequest.Provider, s)
		}
	}
}

func TestStoreIDs(t *testing.T) {
	t.Parallel()
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not a plan file"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		missing bool
		files   []string
		want    []string
		wantErr bool
	}{
		{name: "missing directory", missing: true},
		{name: "missing ids", files: []string{"tasks/a.md"}},
		{name: "names listed", files: []string{"ids/abc.md", "ids/k7q2.md", "FORMAT"}, want: []string{"abc", "k7q2"}},
		{name: "others ignored", files: []string{"ids/abc.md", "ids/def.txt", "ids/.tmp-1", "ids/ghj.md/kmn.md"}, want: []string{"abc"}},
		{name: "ids is a file", files: []string{"ids"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tc.missing {
				dir = filepath.Join(dir, "plan")
			}
			for _, f := range tc.files {
				write(t, filepath.Join(dir, filepath.FromSlash(f)))
			}
			got, err := StoreIDs(dir)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("StoreIDs = %v, want an error", got)
				}
				return
			}
			want := map[string]bool{}
			for _, id := range tc.want {
				want[id] = true
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("StoreIDs = %v, %v; want %v", got, err, want)
			}
		})
	}
}
