package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cmd(path, args, long string, flags ...cliFlag) command {
	return command{Path: path, Short: path + " short", Args: args, Long: long, Flags: flags}
}

func keys(rows []row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Key
	}
	return out
}

func findRow(t *testing.T, rows []row, key string) row {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row %q in %v", key, keys(rows))
	return row{}
}

func TestDiffRows(t *testing.T) {
	t.Parallel()
	str := func(name string) cliFlag { return cliFlag{Name: name, Type: "string", Scope: scopeLocal} }
	same := cmd("same", "<id>", "Same.\n\nExit codes: 0 on success.", str("a"))
	poc := inventory{Commands: []command{
		same,
		cmd("gone", "", ""),
		cmd("flags", "", "",
			str("only-poc"),
			cliFlag{Name: "kind", Type: "string", Scope: scopeLocal},
			cliFlag{Name: "dflt", Type: "int", Default: "1", Scope: scopeLocal},
			cliFlag{Name: "short", Type: "bool", Shorthand: "s", Scope: scopeLocal},
			cliFlag{Name: "scope", Type: "bool", Scope: scopeLocal},
		),
		cmd("args", "<id>", ""),
		cmd("codes", "", "Long.\n\nExit codes: 0 on success."),
	}}
	next := inventory{Commands: []command{
		same,
		cmd("fresh", "", ""),
		cmd("flags", "", "",
			str("only-new"),
			cliFlag{Name: "kind", Type: "int", Scope: scopeLocal},
			cliFlag{Name: "dflt", Type: "int", Default: "2", Scope: scopeLocal},
			cliFlag{Name: "short", Type: "bool", Shorthand: "t", Scope: scopeLocal},
			cliFlag{Name: "scope", Type: "bool", Scope: scopeGlobal},
		),
		cmd("args", "<id> <name>", ""),
		cmd("codes", "", "Long.\n\nExit codes: 0 on success, 3 when a person is needed."),
	}}
	rows := diffInventories(poc, next, nil)

	want := map[string]string{
		"cli:gone":                    kindOnlyPoC,
		"cli:fresh":                   kindOnlyNew,
		"cli:flags --only-poc":        kindOnlyPoC,
		"cli:flags --only-new":        kindOnlyNew,
		"cli:flags --kind type":       kindChanged,
		"cli:flags --dflt default":    kindChanged,
		"cli:flags --short shorthand": kindChanged,
		"cli:flags --scope scope":     kindChanged,
		"cli:args args":               kindChanged,
		"cli:codes exit-codes":        kindChanged,
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %v, want keys %v", keys(rows), want)
	}
	for key, kind := range want {
		if got := findRow(t, rows, key); got.Kind != kind {
			t.Errorf("%s kind = %q, want %q", key, got.Kind, kind)
		}
	}
	if r := findRow(t, rows, "cli:flags --dflt default"); r.PoC != "1" || r.New != "2" {
		t.Errorf("default row = %+v", r)
	}
	if r := findRow(t, rows, "cli:flags --scope scope"); r.PoC != scopeLocal || r.New != scopeGlobal {
		t.Errorf("scope row = %+v", r)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i-1].Key >= rows[i].Key {
			t.Errorf("rows not sorted: %q before %q", rows[i-1].Key, rows[i].Key)
		}
	}
	for _, k := range keys(rows) {
		if strings.HasPrefix(k, "cli:same") {
			t.Errorf("identical command has row %q", k)
		}
	}
}

func TestDiffNormalisesNames(t *testing.T) {
	t.Parallel()
	poc := inventory{Commands: []command{cmd("init", "[ralph]", "Creates .ralph/ and runs ralph.\n\nExit codes: 0 when ralph is happy.",
		cliFlag{Name: "dir", Type: "string", Default: ".ralph/", Scope: scopeLocal, Description: "ralph dir"},
		cliFlag{Name: "bin", Type: "string", Default: "ralph", Scope: scopeLocal},
	)}}
	next := inventory{Commands: []command{cmd("init", "[ralph-next]", "Creates .ralph-next/ and runs ralph-next.\n\nExit codes: 0 when ralph-next is happy.",
		cliFlag{Name: "dir", Type: "string", Default: ".ralph-next/", Scope: scopeLocal, Description: "ralph-next dir"},
		cliFlag{Name: "bin", Type: "string", Default: "ralph-next", Scope: scopeLocal},
	)}}
	if rows := diffInventories(poc, next, nil); len(rows) != 0 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestDiffMap(t *testing.T) {
	t.Parallel()
	f := func(name string) cliFlag { return cliFlag{Name: name, Type: "string", Scope: scopeLocal} }
	poc := inventory{Commands: []command{cmd("task get", "", "", f("archived")), cmd("task list", "", "")}}
	next := inventory{Commands: []command{cmd("task show", "", "", f("include-archived")), cmd("task list", "", "")}}

	if rows := diffInventories(poc, next, nil); len(rows) != 2 {
		t.Fatalf("without a map: %v", keys(rows))
	}

	path := filepath.Join(t.TempDir(), "map.json")
	if err := os.WriteFile(path, []byte(`{"task get": "task show", "task get --archived": "task show --include-archived"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	renames, err := loadRenameMap(path)
	if err != nil {
		t.Fatal(err)
	}
	if rows := diffInventories(poc, next, renames); len(rows) != 0 {
		t.Errorf("with the map: %+v", rows)
	}

	if _, err := loadRenameMap(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("a missing map file is accepted")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`[1]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRenameMap(bad); err == nil {
		t.Error("a malformed map file is accepted")
	}
}

func TestWriteRows(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	rows := []row{{Key: "cli:x", Kind: kindChanged, PoC: "a|b", New: "multi\nline"}}
	if err := writeRows(&buf, rows); err != nil {
		t.Fatal(err)
	}
	want := "| Key | Kind | PoC | New | Status | Reference |\n| --- | --- | --- | --- | --- | --- |\n| `cli:x` | changed | a\\|b | multi line |  |  |\n"
	if buf.String() != want {
		t.Errorf("table = %q, want %q", buf.String(), want)
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	rows := []row{
		{Key: "cli:a", Kind: kindOnlyPoC},
		{Key: "cli:b --x", Kind: kindOnlyNew},
		{Key: "cli:c args", Kind: kindChanged},
	}
	line := func(key, status, ref string) string {
		return "| `" + key + "` | kind | poc | new | " + status + " | " + ref + " |\n"
	}
	header := "| Key | Kind | PoC | New | Status | Reference |\n| --- | --- | --- | --- | --- | --- |\n"
	good := header + line("cli:a", "planned", "M-3") + line("cli:b --x", "added", "") + line("cli:c args", "gap", "T-9")

	cases := []struct {
		name  string
		docs  map[string]string
		final bool
		want  string
	}{
		{name: "complete", docs: map[string]string{"a.md": good}},
		{name: "final complete", docs: map[string]string{"a.md": good}, final: true},
		{name: "split over files", docs: map[string]string{
			"a.md": header + line("cli:a", "dropped", "D-2") + line("cli:b --x", "renamed", "I-1"),
			"b.md": header + line("cli:c args", "gap", ""),
		}},
		{name: "missing", docs: map[string]string{"a.md": header + line("cli:a", "planned", "T-1") + line("cli:b --x", "added", "")}, want: "cli:c args: missing"},
		{name: "duplicate", docs: map[string]string{"a.md": good + line("cli:a", "planned", "M-3")}, want: "cli:a: duplicate"},
		{name: "duplicate across files", docs: map[string]string{"a.md": good, "b.md": header + line("cli:b --x", "added", "")}, want: "cli:b --x: duplicate"},
		{name: "unknown status", docs: map[string]string{"a.md": strings.Replace(good, "added", "later", 1)}, want: "cli:b --x: status \"later\""},
		{name: "empty status", docs: map[string]string{"a.md": strings.Replace(good, "gap | T-9", " | T-9", 1)}, want: "cli:c args: status \"\""},
		{name: "planned without a reference", docs: map[string]string{"a.md": strings.Replace(good, "planned | M-3", "planned | soon", 1)}, want: "cli:a: status planned needs a reference"},
		{name: "stale", docs: map[string]string{"a.md": good + line("cli:old", "dropped", "D-1")}, want: "cli:old: stale"},
		{name: "gap without a task", docs: map[string]string{"a.md": strings.Replace(good, "gap | T-9", "gap | D-9", 1)}, final: true, want: "cli:c args: status gap needs a task"},
		{name: "gap without a task passes before final", docs: map[string]string{"a.md": strings.Replace(good, "gap | T-9", "gap | ", 1)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			problems := checkDocuments(rows, c.docs, c.final)
			if c.want == "" {
				if len(problems) != 0 {
					t.Errorf("problems = %v", problems)
				}
				return
			}
			if len(problems) != 1 || !strings.HasPrefix(problems[0], c.want) {
				t.Errorf("problems = %q, want one starting %q", problems, c.want)
			}
		})
	}
}

func TestRunDiffCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	poc := write("poc.json", `{"binary_version":"x","commands":[{"path":"gone","short":"s","args":"","long":"","flags":[]}]}`)
	next := write("new.json", `{"binary_version":"y","commands":[]}`)

	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"diff", "--poc", poc, "--new", next}, &out, &errOut, nil); code != 0 {
		t.Fatalf("diff exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "| `cli:gone` | only-poc | s |  |  |  |") {
		t.Errorf("output = %q", out.String())
	}

	failing := write("failing.md", "no table\n")
	out.Reset()
	errOut.Reset()
	code := run(t.Context(), []string{"diff", "--check", failing, "--poc", poc, "--new", next}, &out, &errOut, nil)
	if code != 1 || !strings.Contains(errOut.String(), "cli:gone: missing") {
		t.Errorf("check exit %d: %q", code, errOut.String())
	}

	passing := write("passing.md", "| `cli:gone` | only-poc | s |  | dropped | D-4 |\n")
	errOut.Reset()
	if code := run(t.Context(), []string{"diff", "--poc", poc, "--new", next, "--check", passing}, &out, &errOut, nil); code != 0 {
		t.Errorf("passing check exit %d: %q", code, errOut.String())
	}

	if code := run(t.Context(), []string{"diff", "--poc", poc}, &out, &errOut, nil); code != 2 {
		t.Errorf("missing --new exit %d", code)
	}
	if code := run(t.Context(), []string{"cli"}, &out, &errOut, nil); code != 2 {
		t.Errorf("cli without flags exit %d", code)
	}
	if code := run(t.Context(), []string{"bogus"}, &out, &errOut, nil); code != 2 {
		t.Errorf("unknown command exit %d", code)
	}
	if code := run(t.Context(), []string{"diff", "--poc", filepath.Join(dir, "absent"), "--new", next}, &out, &errOut, nil); code != 1 {
		t.Errorf("unreadable inventory exit %d", code)
	}
}
