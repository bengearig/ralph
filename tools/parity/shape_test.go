package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func flatten(t *testing.T, doc string) map[string]shapePath {
	t.Helper()
	v, err := parseJSONDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]shapePath)
	for _, p := range flattenShape(v) {
		out[p.Path] = p
	}
	return out
}

func wantPaths(t *testing.T, got map[string]shapePath, want map[string]string) {
	t.Helper()
	enc := make(map[string]string, len(got))
	for p, sp := range got {
		s := strings.Join(sp.Types, ",")
		if sp.Optional {
			s += "?"
		}
		enc[p] = s
	}
	if !reflect.DeepEqual(enc, want) {
		t.Errorf("paths = %v, want %v", enc, want)
	}
}

func TestShapeFlatten(t *testing.T) {
	t.Parallel()

	t.Run("nested objects", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `{"a": {"b": "x", "c": 1}, "d": true}`), map[string]string{
			".": "object", ".a": "object", ".a.b": "string", ".a.c": "number", ".d": "boolean",
		})
	})

	t.Run("arrays of objects merge keys and mark optional ones", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `{"n": [{"k": "a", "x": 1}, {"k": "b"}, {"k": "c", "y": {"z": 1}}]}`), map[string]string{
			".": "object", ".n": "array", ".n[]": "object", ".n[].k": "string",
			".n[].x": "number?", ".n[].y": "object?", ".n[].y.z": "number?",
		})
	})

	t.Run("optional keys in nested arrays", func(t *testing.T) {
		t.Parallel()
		got := flatten(t, `{"a": [{"b": [{"c": 1}, {}]}, {"b": [{"c": 2}]}]}`)
		if !got[".a[].b[].c"].Optional {
			t.Errorf("c is required: %+v", got[".a[].b[].c"])
		}
		if got[".a[].b"].Optional || got[".a[].b[]"].Optional {
			t.Errorf("b is optional: %+v", got)
		}
	})

	t.Run("mixed types for one key", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `[{"v": 1}, {"v": "s"}, {"v": null}, {"v": [1]}, {"v": 2}]`), map[string]string{
			".": "array", "[]": "object", "[].v": "array,null,number,string", "[].v[]": "number?",
		})
	})

	t.Run("null and an empty array", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `{"n": null, "e": [], "o": {}}`), map[string]string{
			".": "object", ".n": "null", ".e": "array", ".o": "object",
		})
	})

	t.Run("a top-level array", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `[{"id": 1}, {"id": 2, "name": "n"}]`), map[string]string{
			".": "array", "[]": "object", "[].id": "number", "[].name": "string?",
		})
	})

	t.Run("a top-level scalar", func(t *testing.T) {
		t.Parallel()
		wantPaths(t, flatten(t, `"x"`), map[string]string{".": "string"})
	})

	t.Run("paths are sorted", func(t *testing.T) {
		t.Parallel()
		v, _ := parseJSONDocument([]byte(`{"b": 1, "a": {"z": 1, "y": 2}}`))
		var got []string
		for _, p := range flattenShape(v) {
			got = append(got, p.Path)
		}
		if want := []string{".", ".a", ".a.y", ".a.z", ".b"}; !reflect.DeepEqual(got, want) {
			t.Errorf("paths = %v, want %v", got, want)
		}
	})
}

func TestParseJSONDocument(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "  \n", "not json", `{"a":1} {"b":2}`, `{"a":`} {
		if _, err := parseJSONDocument([]byte(bad)); err == nil {
			t.Errorf("%q parses", bad)
		}
	}
	if _, err := parseJSONDocument([]byte("{\"a\": 1}\n")); err != nil {
		t.Error(err)
	}
}

func shapeBinary(t *testing.T) (string, []string) {
	t.Helper()
	return buildFakeCLI(t), []string{"PATH=" + os.Getenv("PATH"), "RALPH_PROJECT_DIR=/leak", "HOME=/leak"}
}

func shapeByCommand(t *testing.T, inv shapeInventory, command string) commandShape {
	t.Helper()
	for _, s := range inv.Shapes {
		if s.Command == command {
			return s
		}
	}
	t.Fatalf("no shape for %q in %+v", command, inv.Shapes)
	return commandShape{}
}

func TestShapeCommandFakeCLI(t *testing.T) {
	t.Parallel()
	bin, parent := shapeBinary(t)
	inv, err := collectShapes(context.Background(), bin, "/proj", []string{"datalist", "data"}, parent)
	if err != nil {
		t.Fatal(err)
	}
	if want := "fakecli 1.0.0 env=clean"; inv.BinaryVersion != want {
		t.Errorf("binary_version = %q, want %q", inv.BinaryVersion, want)
	}
	if got := []string{inv.Shapes[0].Command, inv.Shapes[1].Command}; got[0] != "data" || got[1] != "datalist" {
		t.Errorf("not sorted by command: %v", got)
	}
	s := shapeByCommand(t, inv, "data")
	if s.ExitCode != 0 || s.Error != "" {
		t.Errorf("data = %+v", s)
	}
	got := make(map[string]shapePath)
	for _, p := range s.Paths {
		got[p.Path] = p
	}
	wantPaths(t, got, map[string]string{
		".": "object", ".id": "string", ".count": "number", ".done": "boolean", ".owner": "null",
		".meta": "object", ".meta.a": "object", ".meta.a.b": "string", ".tags": "array", ".mixed": "number",
		".notes": "array", ".notes[]": "object", ".notes[].kind": "string", ".notes[].body": "string?", ".notes[].extra": "boolean?",
	})
}

func TestShapeCommandFailure(t *testing.T) {
	t.Parallel()
	bin, parent := shapeBinary(t)
	dir := t.TempDir()
	cmds := filepath.Join(dir, "commands.txt")
	out := filepath.Join(dir, "shape.json")
	if err := os.WriteFile(cmds, []byte("fail\ntext\ndata\nabsent-command\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr strings.Builder
	code := run(t.Context(), []string{"shape", "--binary", bin, "--project-dir", dir, "--commands", cmds, "--out", out}, nil, &stderr, parent)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	inv, err := readShapes(out)
	if err != nil {
		t.Fatal(err)
	}
	if s := shapeByCommand(t, inv, "fail"); s.ExitCode != 3 || s.Error != "boom: it failed" || len(s.Paths) != 0 {
		t.Errorf("fail = %+v", s)
	}
	if s := shapeByCommand(t, inv, "text"); s.ExitCode != 0 || s.Error != "warning: plain text" || len(s.Paths) != 0 {
		t.Errorf("text = %+v", s)
	}
	if s := shapeByCommand(t, inv, "absent-command"); s.ExitCode != 1 || s.Error != "exit status 1" {
		t.Errorf("absent-command = %+v", s)
	}
	if s := shapeByCommand(t, inv, "data"); s.Error != "" || len(s.Paths) == 0 {
		t.Errorf("data = %+v", s)
	}
}

func TestShapeCommandFailureWithoutStderr(t *testing.T) {
	t.Parallel()
	_, parent := shapeBinary(t)
	r := runner{binary: filepath.Join(t.TempDir(), "absent"), env: minimalEnv(parent, t.TempDir()), cwd: t.TempDir()}
	s, err := shapeOf(t.Context(), r, "/p", "data")
	if err != nil {
		t.Fatal(err)
	}
	if s.ExitCode != -1 || s.Error == "" {
		t.Errorf("unstartable binary = %+v", s)
	}
}

func TestShapeEnvironment(t *testing.T) {
	t.Parallel()
	bin, parent := shapeBinary(t)
	inv, err := collectShapes(context.Background(), bin, "/proj", []string{"env"}, parent)
	if err != nil {
		t.Fatal(err)
	}
	s := shapeByCommand(t, inv, "env")
	if len(s.Paths) != 2 || s.Paths[1].Path != ".env_clean" {
		t.Errorf("env = %+v (RALPH_ variables, the real HOME or the working directory leaked)", s)
	}
}

func TestShapeCommandsFile(t *testing.T) {
	t.Parallel()

	t.Run("blank and comment lines are skipped", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "commands.txt")
		if err := os.WriteFile(path, []byte("# header\n\nstatus\n  \n  # indented comment\n  task show T-1  \n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := readCommands(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"status", "task show T-1"}; !reflect.DeepEqual(got, want) {
			t.Errorf("commands = %q, want %q", got, want)
		}
		if _, err := readCommands(filepath.Join(t.TempDir(), "absent")); err == nil {
			t.Error("a missing file is accepted")
		}
	})

	t.Run("arguments are split like a shell", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			line string
			want []string
		}{
			{`task show T-1`, []string{"task", "show", "T-1"}},
			{`a "b c" 'd e'`, []string{"a", "b c", "d e"}},
			{`a "x\"y" 'it"s' z\ w`, []string{"a", `x"y`, `it"s`, "z w"}},
			{`a "" b`, []string{"a", "", "b"}},
			{`a'b'"c"`, []string{"abc"}},
			{`a "\n"`, []string{"a", `\n`}},
		}
		for _, c := range cases {
			got, err := splitWords(c.line)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("splitWords(%q) = %q, %v; want %q", c.line, got, err, c.want)
			}
		}
		for _, bad := range []string{`a "b`, `a 'b`, `a\`} {
			if _, err := splitWords(bad); err == nil {
				t.Errorf("splitWords(%q) succeeds", bad)
			}
		}
	})

	t.Run("quoted arguments reach the binary", func(t *testing.T) {
		t.Parallel()
		bin, parent := shapeBinary(t)
		inv, err := collectShapes(context.Background(), bin, "/the dir", []string{`args "two words" 'single q'`}, parent)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, p := range inv.Shapes[0].Paths {
			paths = append(paths, p.Path)
		}
		want := []string{".", ".arg=single q", ".arg=two words", ".project_dir=/the dir"}
		if !reflect.DeepEqual(paths, want) {
			t.Errorf("paths = %q, want %q", paths, want)
		}
	})

	t.Run("a bad line is an error", func(t *testing.T) {
		t.Parallel()
		_, err := collectShapes(context.Background(), "unused", "/p", []string{`a "b`}, nil)
		if err == nil || !strings.Contains(err.Error(), "unterminated") {
			t.Errorf("error = %v", err)
		}
	})
}

func TestShapeUsage(t *testing.T) {
	t.Parallel()
	var stderr strings.Builder
	if code := run(t.Context(), []string{"shape", "--binary", "x"}, nil, &stderr, nil); code != 2 {
		t.Errorf("exit %d", code)
	}
	if code := run(t.Context(), []string{"shape", "--binary", "x", "--project-dir", "d", "--commands", filepath.Join(t.TempDir(), "absent"), "--out", "o"}, nil, &stderr, nil); code != 1 {
		t.Errorf("missing commands file exit %d", code)
	}
}

func TestShapeInventoryJSON(t *testing.T) {
	t.Parallel()
	inv := shapeInventory{BinaryVersion: "v", Shapes: []commandShape{{Command: "status", Paths: []shapePath{{Path: ".a", Types: []string{"string"}}}}}}
	path := filepath.Join(t.TempDir(), "s.json")
	if err := writeShapes(path, inv); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["binary_version"]; !ok {
		t.Errorf("keys = %v", raw)
	}
	got, err := readShapes(path)
	if err != nil || !reflect.DeepEqual(got, inv) {
		t.Errorf("round trip = %+v, %v", got, err)
	}
	if _, err := readShapes(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("a missing file is accepted")
	}
}
