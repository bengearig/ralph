package cli

import (
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/plansync"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/version"
)

func treeFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		got[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestConnectedClonePlanExportMatchesALocalExport(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	st := e.server.open()
	project, err := st.GetProjectBySlug(t.Context(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	remoteDir := filepath.Join(e.dir, ".ralph", "plan")
	// Files that both exports must keep or add to.
	for rel, content := range map[string]string{
		".gitattributes": "*.png binary",
		"FORMAT":         "1\n",
		"notes.txt":      "mine",
		"ids/other.md":   "another clone's",
	} {
		for _, dir := range []string{local, remoteDir} {
			path := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	syncBase := func() []store.SyncBaseRow {
		t.Helper()
		rows, err := st.ListSyncBase(t.Context(), project.ID)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	export := func() {
		t.Helper()
		base := syncBase()
		e.ok("plan", "export")
		if got := syncBase(); !slices.Equal(got, base) {
			t.Errorf("the connected export changed the sync base: %v", got)
		}
		if _, err := plansync.Export(t.Context(), st, project.ID, local, plansync.ExportOptions{}); err != nil {
			t.Fatal(err)
		}
		want, got := treeFiles(t, local), treeFiles(t, remoteDir)
		// Only an export that records a base counts.
		maps.DeleteFunc(want, func(p, _ string) bool { return strings.HasPrefix(p, "counters/") })
		if !maps.Equal(want, got) {
			t.Errorf("the directories differ:\nlocal  %v\nserver %v", want, got)
		}
	}

	e.ok("initiative", "create", "Widgets", "--brief", "Make widgets.")
	e.ok("milestone", "create", "I-1", "Build them")
	e.ok("task", "create", "M-1", "First widget")
	e.ok("task", "create", "M-1", "Second widget")
	e.ok("task", "note", "T-1", "from a connected clone")
	export()
	if got := treeFiles(t, remoteDir)[".gitattributes"]; got != "*.png binary\n* -text\n" {
		t.Errorf(".gitattributes = %q", got)
	}

	e.ok("task", "update", "T-1", "--description", "Changed.")
	e.ok("task", "delete", "T-2", "--yes")
	before := treeFiles(t, remoteDir)
	wantOutput(t, e.ok("plan", "export", "--dry-run"), "would change tasks/", "would remove tasks/")
	if after := treeFiles(t, remoteDir); !maps.Equal(before, after) {
		t.Errorf("the dry run wrote:\nbefore %v\nafter  %v", before, after)
	}
	export()
	after := treeFiles(t, remoteDir)
	if len(after) != len(before)-1 || maps.Equal(before, after) {
		t.Errorf("nothing was pruned:\nbefore %v\nafter  %v", before, after)
	}

	// A file edited here is replaced, as nothing imports it.
	paths := slices.Sorted(maps.Keys(after))
	task := paths[slices.IndexFunc(paths, func(p string) bool { return strings.HasPrefix(p, "tasks/") })]
	e.write(".ralph/plan/"+task, "edited\n")
	wantOutput(t, e.ok("plan", "export"), "changed "+task)
	if got := treeFiles(t, remoteDir); !maps.Equal(after, got) {
		t.Errorf("the edit was kept:\nwant %v\ngot  %v", after, got)
	}
	e.noDatabase()
}

func TestConnectedClonePlanExportRefusesAHostilePath(t *testing.T) {
	t.Parallel()
	outside := filepath.ToSlash(filepath.Join(t.TempDir(), "escaped.md"))
	for name, hostile := range map[string]string{
		"absolute":    outside,
		"parent":      "../escaped.md",
		"nested":      "tasks/../../../escaped.md",
		"backslashes": `tasks/..\..\escaped.md`,
		"attributes":  ".gitattributes",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := connectedEnv(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(version.Header, connectBuild.Version)
				_, _ = w.Write([]byte(`{"files":[{"path":"ids/abc.md","content":"x"},{"path":` +
					strconv.Quote(hostile) + `,"content":"x"}]}`))
			}))
			t.Cleanup(srv.Close)
			e.rt.Environ = append(e.rt.Environ, "RALPH_REMOTE__URL="+srv.URL)
			if err := remote.NewApprovals(e.configDir).Add(srv.URL, "RALPH_API_KEY"); err != nil {
				t.Fatal(err)
			}
			before := e.files()

			_, err := e.command("plan", "export")
			if err == nil || !strings.Contains(err.Error(), "not of a plan") {
				t.Fatalf("export: %v", err)
			}
			if after := e.files(); !maps.Equal(before, after) {
				t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
			}
			for _, path := range []string{outside, filepath.Join(filepath.Dir(e.dir), "escaped.md")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("%s: %v", path, err)
				}
			}
		})
	}
}
