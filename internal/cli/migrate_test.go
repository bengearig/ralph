package cli

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/migrate"
	"github.com/bengearig/ralph/internal/migrate/migratetest"
	"github.com/bengearig/ralph/internal/service"
)

func targetState(e *planEnv) string {
	e.t.Helper()
	var b strings.Builder
	for _, args := range [][]string{
		{"initiative", "list", "--archived", "--json"},
		{"doc", "list", "--archived", "--json"},
		{"task", "list", "--archived", "--json"},
		{"status", "--json"},
	} {
		b.WriteString(e.mustRun(args...))
	}
	return b.String()
}

func execSource(t *testing.T, path, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func TestMigratePocDryRun(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	before := targetState(e)

	out, err := e.run("migrate", "poc", "--from", src, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"source: " + src + " (schema version 13)",
		"dry run: nothing was written",
		"TABLE", "SOURCE", "TARGET",
		"initiatives", "milestone_dependencies", "import_documents", "store_meta",
		"warnings (1):", "tasks 4: task is IN_PROGRESS in the source",
		"result: ok",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "next:") || strings.Contains(out, "differences (") {
		t.Errorf("dry run output has a next step or differences:\n%s", out)
	}
	if after := targetState(e); after != before {
		t.Errorf("target changed:\nbefore %s\nafter %s", before, after)
	}
}

func TestMigratePoc(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)

	out := e.mustRun("migrate", "poc", "--from", src)
	for _, want := range []string{
		"result: ok", "warnings (1):",
		"next: run \"ralph-next index --rebuild\" to build the search index; search finds nothing until then\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "dry run") {
		t.Errorf("output mentions a dry run:\n%s", out)
	}
	var row struct{ Name, Source, Target string }
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "tasks" {
			row.Name, row.Source, row.Target = f[0], f[1], f[2]
		}
	}
	if row.Source != "8" || row.Target != "8" {
		t.Errorf("tasks row = %+v, want 8 and 8", row)
	}

	var initiative service.InitiativeView
	e.mustJSON(&initiative, "initiative", "show", "I-3")
	if initiative.Title != "Legacy work" || initiative.ArchivedAt == "" {
		t.Errorf("I-3 = %+v", initiative)
	}
	var task service.TaskView
	e.mustJSON(&task, "task", "show", "T-9")
	if task.Title != "Remove the old code" || task.Status != "DONE" {
		t.Errorf("T-9 = %+v", task)
	}
	if got := e.mustRun("task", "show", "T-5"); !strings.Contains(got, "needs a decision") {
		t.Errorf("T-5 = %s", got)
	}
	if got := e.mustRun("doc", "show", "D-6"); !strings.Contains(got, "Long design") {
		t.Errorf("D-6 = %s", got)
	}
	if got := e.mustRun("milestone", "show", "M-4"); !strings.Contains(got, "Old cleanup") {
		t.Errorf("M-4 = %s", got)
	}
	if got := e.mustRun("task", "list"); !strings.Contains(got, "Plan the cutover") {
		t.Errorf("task list = %s", got)
	}
	if got := e.mustRun("status"); !strings.Contains(got, "Reach parity") {
		t.Errorf("status = %s", got)
	}

	before := targetState(e)
	_, err := e.run("migrate", "poc", "--from", src)
	if err == nil || !strings.Contains(err.Error(), "target project already holds") {
		t.Errorf("second migrate error = %v, want the target-not-empty error", err)
	}
	if after := targetState(e); after != before {
		t.Error("second migrate changed the target")
	}
}

func TestMigratePocJSON(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)

	out := e.mustRun("migrate", "poc", "--from", src, "--json")
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	var r migrate.Report
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if dec.More() {
		t.Errorf("output holds more than one document: %q", out)
	}
	if r.Source != src || r.SchemaVersion != 13 || r.DryRun || !r.OK || r.TargetProject == "" {
		t.Errorf("report = %+v", r)
	}
	if len(r.Tables) != 9 || r.Tables[0].Name != "initiatives" || r.Tables[0].Source != 2 || r.Tables[0].Target != 2 || r.Tables[8].Name != "store_meta" {
		t.Errorf("tables = %+v", r.Tables)
	}
	if len(r.Warnings) != 1 || r.Warnings[0].Table != "tasks" || r.Warnings[0].ID != 4 {
		t.Errorf("warnings = %+v", r.Warnings)
	}
	if len(r.Differences) != 0 {
		t.Errorf("differences = %+v", r.Differences)
	}
	for _, key := range []string{`"dry_run"`, `"target_project"`, `"schema_version"`, `"differences": []`} {
		if !strings.Contains(out, key) {
			t.Errorf("output lacks %s:\n%s", key, out)
		}
	}
}

func TestMigratePocErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, e *planEnv) []string
		want  string
	}{
		{"missing from", func(*testing.T, *planEnv) []string { return nil }, "required flag"},
		{"missing file", func(t *testing.T, _ *planEnv) []string {
			return []string{"--from", t.TempDir() + "/none.db"}
		}, "does not exist"},
		{"schema version 12", func(t *testing.T, _ *planEnv) []string {
			src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
			execSource(t, src, `DELETE FROM schema_migrations WHERE version <> 12`)
			return []string{"--from", src}
		}, "schema version 12"},
		{"non-empty target", func(t *testing.T, e *planEnv) []string {
			e.mustRun("initiative", "create", "Existing")
			return []string{"--from", migratetest.PoCDatabase(t, migratetest.SeedPlan)}
		}, "target project already holds 1 initiative"},
		{"unmappable row", func(t *testing.T, _ *planEnv) []string {
			src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
			execSource(t, src, `UPDATE tasks SET created_at = 'yesterday' WHERE id = 3`)
			return []string{"--from", src}
		}, "tasks id 3"},
	}
	for _, tt := range tests {
		for _, dry := range []bool{false, true} {
			name := tt.name
			if dry {
				name += " dry run"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := newPlanEnv(t)
				args := append([]string{"migrate", "poc"}, tt.setup(t, e)...)
				if dry {
					args = append(args, "--dry-run")
				}
				before := targetState(e)
				out, err := e.run(args...)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("error = %v, want it to contain %q", err, tt.want)
				}
				if out != "" {
					t.Errorf("stdout = %q, want empty", out)
				}
				if after := targetState(e); after != before {
					t.Error("target changed")
				}
			})
		}
	}
}

func TestMigratePocNoProject(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		err := Execute(t.Context(), rt, append([]string{"migrate", "poc", "--from", src}, extra...))
		if err == nil || !strings.Contains(err.Error(), "init") {
			t.Errorf("error = %v, want one telling the user to run init", err)
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestMigratePocRefusesCardData(t *testing.T) {
	t.Parallel()
	for _, dry := range []bool{false, true} {
		e := newPlanEnv(t)
		src := migratetest.PoCDatabase(t, migratetest.SeedPlanWithCards)
		before := targetState(e)
		args := []string{"migrate", "poc", "--from", src}
		if dry {
			args = append(args, "--dry-run")
		}
		out, err := e.run(args...)
		if err == nil {
			t.Fatalf("dry=%v: want an error", dry)
		}
		for _, want := range []string{"source holds card data", "4 card records", "initiative 1 has a parent card", "initiative 1 has a sprint"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("dry=%v: error %q lacks %q", dry, err, want)
			}
		}
		if out != "" {
			t.Errorf("dry=%v: stdout = %q, want empty", dry, out)
		}
		if after := targetState(e); after != before {
			t.Errorf("dry=%v: target changed", dry)
		}
	}
}

func TestMigrateHelp(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	out := e.mustRun("migrate", "poc", "--help")
	for _, want := range []string{"--from", "--dry-run"} {
		if !strings.Contains(out, want) {
			t.Errorf("poc help lacks %q:\n%s", want, out)
		}
	}
	if parent := e.mustRun("migrate", "--help"); !strings.Contains(parent, "poc") {
		t.Errorf("migrate help lacks poc:\n%s", parent)
	}
}
