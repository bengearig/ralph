package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

const fakeShow = `{"Project":{"Name":"demo"},"Storage":{"Path":"/work/demo/.ralph/ralph.db"},
"Loop":{"MaxIterations":50,"CommitTrailer":true,"BranchTemplate":"ralph/{{.Milestone.Slug}}"},
"Harness":{"ClaudeCode":{"MaxBudgetUSD":0,"ExtraArgs":["--a","b"]}},
"Init":{"Ignore":[]},"Misc":{"Dir":"/work/demo/sub","Empty":{},"None":null}}`

func fakeConfigBinary(t *testing.T, show string) string {
	t.Helper()
	return writeScript(t, "fakeconfig", "case \"$1\" in\nversion) echo 'fake 3.1 (abc)'; exit 0;;\nesac\n"+
		"[ \"$1\" = --project-dir ] && [ \"$3\" = config ] && [ \"$4\" = show ] && [ \"$5\" = --json ] || exit 1\n"+
		"cat <<'EOF'\n"+show+"\nEOF\n")
}

func TestConfigInventory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	show := strings.ReplaceAll(fakeShow, "/work/demo", dir)
	inv, err := collectConfig(t.Context(), fakeConfigBinary(t, show), dir, hostEnv())
	if err != nil {
		t.Fatal(err)
	}
	if inv.BinaryVersion != "fake 3.1 (abc)" {
		t.Errorf("version = %q", inv.BinaryVersion)
	}
	want := []struct{ key, typ, value string }{
		{"harness.claude_code.extra_args", "array", `["--a","b"]`},
		{"harness.claude_code.max_budget_usd", "number", `0`},
		{"init.ignore", "array", `[]`},
		{"loop.branch_template", "string", `"ralph/{{.Milestone.Slug}}"`},
		{"loop.commit_trailer", "boolean", `true`},
		{"loop.max_iterations", "number", `50`},
		{"misc.dir", "string", `null`},
		{"misc.empty", "object", `{}`},
		{"misc.none", "null", `null`},
		{"project.name", "string", `null`},
		{"storage.path", "string", `null`},
	}
	if len(inv.Keys) != len(want) {
		t.Fatalf("keys = %+v", inv.Keys)
	}
	for i, w := range want {
		got := inv.Keys[i]
		if got.Key != w.key || got.Type != w.typ || string(got.Value) != w.value {
			t.Errorf("key %d = %s %s %s, want %s %s %s", i, got.Key, got.Type, got.Value, w.key, w.typ, w.value)
		}
	}
}

func TestConfigInventoryOutFile(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "config.json")
	bin := fakeConfigBinary(t, `{"A":{"BaseURL":"x"}}`)
	var stderr bytes.Buffer
	args := []string{"config", "--binary", bin, "--project-dir", t.TempDir(), "--out", out}
	if code := run(t.Context(), args, nil, &stderr, hostEnv()); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	inv, err := readConfig(out)
	if err != nil || len(inv.Keys) != 1 || inv.Keys[0].Key != "a.base_url" {
		t.Errorf("inventory = %+v, %v", inv, err)
	}
	if code := run(t.Context(), []string{"config", "--binary", bin}, nil, &stderr, nil); code != 2 {
		t.Errorf("missing flags exit %d", code)
	}
}

func TestConfigInventoryFailure(t *testing.T) {
	t.Parallel()
	if _, err := collectConfig(t.Context(), fakeConfigBinary(t, `not json`), t.TempDir(), hostEnv()); err == nil {
		t.Error("invalid JSON is accepted")
	}
	failing := writeScript(t, "failing", "echo 'no project' >&2\nexit 1\n")
	if _, err := collectConfig(t.Context(), failing, t.TempDir(), hostEnv()); err == nil || !strings.Contains(err.Error(), "no project") {
		t.Errorf("err = %v", err)
	}
}

func TestSnakeCase(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"BaseURL": "base_url", "MaxBudgetUSD": "max_budget_usd", "PR": "pr", "UI": "ui",
		"StoreID": "store_id", "GitHub": "github", "IN_PROGRESS": "in_progress", "claude_code": "claude_code", "ClaudeCode": "claude_code",
	} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func cfg(keys ...configKey) configInventory { return configInventory{Keys: keys} }

func ck(key, typ, value string) configKey {
	return configKey{Key: key, Type: typ, Value: json.RawMessage(value)}
}

func TestDiffConfigRows(t *testing.T) {
	t.Parallel()
	poc := cfg(
		ck("a.same", "string", `"x"`),
		ck("a.only_poc", "number", `1`),
		ck("a.default", "number", `1`),
		ck("a.type", "string", `"1"`),
		ck("a.renamed", "boolean", `true`),
		ck("a.dir", "string", `".ralph/ralph.db"`),
		ck("a.machine", "string", `null`),
		ck("a.list", "array", `[".ralph/x","y"]`),
	)
	next := cfg(
		ck("a.same", "string", `"x"`),
		ck("a.only_new", "number", `2`),
		ck("a.default", "number", `2`),
		ck("a.type", "number", `1`),
		ck("b.moved", "boolean", `true`),
		ck("a.dir", "string", `".ralph-next/ralph.db"`),
		ck("a.machine", "string", `null`),
		ck("a.list", "array", `[".ralph-next/x","y"]`),
	)
	got := diffConfig(poc, next, renameMap{"config:a.renamed": "config:b.moved"})
	want := []row{
		{Key: "config:a.default default", Kind: kindChanged, PoC: "1", New: "2"},
		{Key: "config:a.only_new", Kind: kindOnlyNew, New: "number 2"},
		{Key: "config:a.only_poc", Kind: kindOnlyPoC, PoC: "number 1"},
		{Key: "config:a.type type", Kind: kindChanged, PoC: "string", New: "number"},
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	bare := diffConfig(poc, next, renameMap{"config:a.renamed": "b.moved"})
	if len(bare) != len(want) {
		t.Errorf("bare rename rows = %+v", bare)
	}
	if len(diffConfig(poc, next, nil)) != len(want)+2 {
		t.Error("without the map the rename gives two rows")
	}
}

func TestCheckAcceptsConfigRows(t *testing.T) {
	t.Parallel()
	rows := []row{
		{Key: "config:a.only_poc", Kind: kindOnlyPoC},
		{Key: "config:a.default default", Kind: kindChanged},
	}
	header := "| Key | Kind | PoC | New | Status | Reference |\n| --- | --- | --- | --- | --- | --- |\n"
	line := func(key, status, ref string) string {
		return "| `" + key + "` | kind | poc | new | " + status + " | " + ref + " |\n"
	}
	base := header + line("config:a.only_poc", "planned", "M-3") + line("config:a.default default", "gap", "T-9")
	extra := line("config-validate:loop.max_iterations", "gap", "T-9") +
		line("config-env:RALPH_LOOP__MAX_ITERATIONS", "renamed", "D-2") + line("config-layer:global", "added", "")
	docs := map[string]string{"config.md": base + extra}
	if problems := checkDocuments(rows, docs, true); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	bad := map[string]string{"config.md": base + line("config-env:X", "planned", "soon")}
	if problems := checkDocuments(rows, bad, false); len(problems) != 1 || !strings.Contains(problems[0], "needs a reference") {
		t.Errorf("status: %v", problems)
	}
	dup := map[string]string{"config.md": base + extra + line("config-layer:global", "added", "")}
	if problems := checkDocuments(rows, dup, false); len(problems) != 1 || !strings.Contains(problems[0], "duplicate") {
		t.Errorf("duplicate: %v", problems)
	}
	stale := map[string]string{"config.md": base + line("config:a.gone", "added", "")}
	if problems := checkDocuments(rows, stale, false); len(problems) != 1 || !strings.Contains(problems[0], "stale") {
		t.Errorf("stale: %v", problems)
	}
}
