package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
)

type configEnv struct {
	rt      Runtime
	out     *bytes.Buffer
	errOut  *bytes.Buffer
	project string
}

func newConfigEnv(t *testing.T, environ ...string) *configEnv {
	t.Helper()
	var out, errOut bytes.Buffer
	cfgDir := t.TempDir()
	project := t.TempDir()
	return &configEnv{
		rt: Runtime{
			In:        strings.NewReader(""),
			Out:       &out,
			Err:       &errOut,
			Environ:   append([]string{}, environ...),
			WorkDir:   project,
			ConfigDir: func() (string, error) { return cfgDir, nil },
		},
		out:     &out,
		errOut:  &errOut,
		project: project,
	}
}

func (e *configEnv) writeProject(t *testing.T, content string) string {
	t.Helper()
	path := config.ProjectPath(e.project)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *configEnv) run(args ...string) error {
	e.out.Reset()
	e.errOut.Reset()
	return Execute(context.Background(), e.rt, append(args, "--project-dir", e.project))
}

func TestConfigPathLists(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t, "PATH=/bin")
	project := e.writeProject(t, "log: {level: warn}\n")

	if err := e.run("config", "path"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(e.out.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("lines = %q", lines)
	}
	if lines[0] != "defaults present" {
		t.Errorf("defaults line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "global ") || !strings.HasSuffix(lines[1], " absent") {
		t.Errorf("global line = %q", lines[1])
	}
	if lines[2] != "project "+project+" present" {
		t.Errorf("project line = %q", lines[2])
	}
	if lines[len(lines)-1] != "flags absent" {
		t.Errorf("flags line = %q", lines[len(lines)-1])
	}

	if err := e.run("config", "path", "--json"); err != nil {
		t.Fatal(err)
	}
	var layers []config.Layer
	if err := json.Unmarshal(e.out.Bytes(), &layers); err != nil {
		t.Fatalf("invalid JSON %q: %v", e.out.String(), err)
	}
	var got []string
	for _, l := range layers {
		got = append(got, l.Name)
	}
	if want := []string{"defaults", "global", "project", "environment", "flags"}; !slices.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if !strings.HasSuffix(e.out.String(), "\n") {
		t.Errorf("JSON output lacks trailing newline")
	}
}

func TestConfigShowDefaults(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	if err := e.run("config", "show"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"level: info", "format: text"} {
		if !strings.Contains(e.out.String(), want) {
			t.Errorf("output %q lacks %q", e.out.String(), want)
		}
	}

	if err := e.run("config", "show", "--json"); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := json.Unmarshal(e.out.Bytes(), &cfg); err != nil {
		t.Fatalf("invalid JSON %q: %v", e.out.String(), err)
	}
	if cfg.Log.Level != "info" {
		t.Errorf("log.level = %q, want info", cfg.Log.Level)
	}
}

func TestConfigShowLayers(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	e.writeProject(t, "log: {level: warn}\n")
	check := func(args []string, want string) {
		t.Helper()
		if err := e.run(args...); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(e.out.String(), want) {
			t.Errorf("%v: output %q lacks %q", args, e.out.String(), want)
		}
	}
	check([]string{"config", "show"}, "level: warn")

	e.rt.Environ = []string{"RALPH_LOG__LEVEL=error"}
	check([]string{"config", "show"}, "level: error")
	check([]string{"config", "show", "--log-level", "debug"}, "level: debug")
}

func TestConfigShowRejectsBadFile(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	path := e.writeProject(t, "bogus_key: 1\n")
	err := e.run("config", "show")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{path, "bogus_key"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if e.out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", e.out.String())
	}
}

func TestLogsGoToStderr(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	if err := e.run("config", "show", "--log-level", "debug"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.errOut.String(), "config loaded") {
		t.Errorf("stderr = %q, want a config loaded record", e.errOut.String())
	}
	if strings.Contains(e.out.String(), "config loaded") {
		t.Errorf("stdout = %q contains a log record", e.out.String())
	}
}
