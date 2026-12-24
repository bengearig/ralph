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
	"github.com/bengearig/ralph/internal/store/sqlite"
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
			In:           strings.NewReader(""),
			Out:          &out,
			Err:          &errOut,
			Environ:      append([]string{}, environ...),
			WorkDir:      project,
			ConfigDir:    func() (string, error) { return cfgDir, nil },
			StoreOptions: []sqlite.Option{sqlite.WithoutSync()},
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

func TestConfigSteps(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	if err := e.run("config", "steps"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(e.out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	if got, want := strings.Fields(lines[0]), []string{"STEP", "HARNESS", "MODEL"}; !slices.Equal(got, want) {
		t.Errorf("header = %v, want %v", got, want)
	}
	if got, want := strings.Fields(lines[1]), []string{"loop", "claude_code", "(harness", "default)"}; !slices.Equal(got, want) {
		t.Errorf("row = %v, want %v", got, want)
	}

	type row struct {
		Step    string  `json:"step"`
		Harness string  `json:"harness"`
		Model   *string `json:"model"`
	}
	decode := func() []row {
		t.Helper()
		if err := e.run("config", "steps", "--json"); err != nil {
			t.Fatal(err)
		}
		var rows []row
		if err := json.Unmarshal(e.out.Bytes(), &rows); err != nil {
			t.Fatalf("invalid JSON %q: %v", e.out.String(), err)
		}
		if len(rows) != 1 || rows[0].Step != "loop" || rows[0].Harness != "claude_code" {
			t.Fatalf("rows = %+v", rows)
		}
		return rows
	}
	if m := decode()[0].Model; m != nil {
		t.Errorf("model = %q, want absent", *m)
	}

	e.writeProject(t, "embeddings: {provider: none}\nsteps:\n  loop:\n    model: m1\n")
	if err := e.run("config", "steps"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(strings.Split(e.out.String(), "\n")[1]); !slices.Equal(got, []string{"loop", "claude_code", "m1"}) {
		t.Errorf("row = %v", got)
	}
	if m := decode()[0].Model; m == nil || *m != "m1" {
		t.Errorf("model = %v, want m1", m)
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	if err := e.run("config", "validate"); err != nil {
		t.Fatal(err)
	}
	if got := e.out.String(); got != "configuration is valid\n" {
		t.Errorf("output = %q", got)
	}
	if err := e.run("config", "validate", "--json"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(e.out.String()); got != `{"valid":true}` {
		t.Errorf("output = %q", got)
	}

	for name, tc := range map[string]struct{ content, want string }{
		"bad value":   {"embeddings: {provider: none}\nlog: {level: loud}\n", "log.level"},
		"unknown key": {"embeddings: {provider: none}\nbogus_key: 1\n", "unknown setting"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newConfigEnv(t)
			e.writeProject(t, tc.content)
			err := e.run("config", "validate")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(e.out.String(), "configuration is valid") {
				t.Errorf("stdout = %q", e.out.String())
			}
		})
	}
}

func TestConfigHelp(t *testing.T) {
	t.Parallel()
	e := newConfigEnv(t)
	if err := e.run("config", "--help"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"path", "show", "steps", "validate"} {
		if !strings.Contains(e.out.String(), "  "+want+" ") {
			t.Errorf("help %q lacks %q", e.out.String(), want)
		}
	}
}

func TestConfigShowsRemoteSettingsWithoutTheKey(t *testing.T) {
	t.Parallel()
	const key = "ralph_abcdefgh_secretsecretsecretsecretsecret"
	e := newConfigEnv(t, "RALPH_API_KEY="+key)
	e.writeProject(t, "remote:\n  url: https://ralph.example\n  project: alpha\n")

	for _, args := range [][]string{{"config", "show"}, {"config", "show", "--json"}, {"config", "validate"}} {
		if err := e.run(args...); err != nil {
			t.Fatal(err)
		}
		if out := e.out.String() + e.errOut.String(); strings.Contains(out, key) {
			t.Errorf("%v shows the key:\n%s", args, out)
		}
	}
	if err := e.run("config", "show", "--json"); err != nil {
		t.Fatal(err)
	}
	var shown config.Config
	if err := json.Unmarshal(e.out.Bytes(), &shown); err != nil {
		t.Fatal(err)
	}
	if r := shown.Remote; r.URL != "https://ralph.example" || r.Project != "alpha" || r.KeyEnv != "RALPH_API_KEY" || !r.PushAfterTask {
		t.Errorf("remote = %+v", r)
	}

	e.writeProject(t, "remote:\n  url: https://user:hunter2@ralph.example\n  project: alpha\n")
	for _, args := range [][]string{{"config", "show"}, {"config", "validate"}} {
		err := e.run(args...)
		if err == nil || !strings.Contains(err.Error(), "remote.url") {
			t.Fatalf("%v: err = %v", args, err)
		}
		if out := err.Error() + e.out.String() + e.errOut.String(); strings.Contains(out, "hunter2") {
			t.Errorf("%v repeats the URL's secret:\n%s", args, out)
		}
	}
}
