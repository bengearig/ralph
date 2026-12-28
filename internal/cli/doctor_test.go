package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
)

var doctorChecks = []string{"project.directory", "project.config", "git.version", "git.repository", "git.identity",
	"git.base-branch", "database.path", "database.schema", "database.project", "database.store-id",
	"server.api-key", "server.server", "server.repository", "server.unreported",
	"loop.harness", "loop.integration", "loop.mcp", "loop.gitignore", "services.pr", "services.issue-tracker",
	"services.task-manager", "services.webhooks", "services.embeddings", "delivery.deliveries", "delivery.index",
	"delivery.events"}

// doctorEnv is a runtime whose git sees no configuration but the repository's.
func doctorEnv(t *testing.T) *planEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	rt, out, errOut := testRuntime(t)
	home := t.TempDir()
	rt.ConfigDir = func() (string, error) { return home, nil }
	rt.Environ = doctorEnviron(t, home)
	return &planEnv{t: t, rt: rt, out: out, errOut: errOut}
}

// doctorEnviron has, ahead of the rest of PATH, the programs the loop runs, and
// turns embeddings off so that no check reaches the network.
func doctorEnviron(t *testing.T, home string) []string {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"claude", names.Binary} {
		writeProgram(t, filepath.Join(bin, name))
	}
	environ := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "RALPH_") || strings.HasPrefix(kv, "EMAIL=")
	})
	return append(environ, config.EnvVar("embeddings.provider")+"=none", "HOME="+home, "XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func writeProgram(t *testing.T, path string) {
	t.Helper()
	writeFile(t, path, "#!/bin/sh\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// initRepo makes dir a repository whose base branch the loop accepts.
func initRepo(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")
	publishMain(t, dir)
}

// publishMain commits to main and pushes it to a new origin.
func publishMain(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "base")
	remote := t.TempDir()
	gitIn(t, remote, "init", "-q", "--bare", "-b", "main")
	gitIn(t, dir, "remote", "add", "origin", remote)
	gitIn(t, dir, "push", "-q", "origin", "main")
}

// doctorRun runs doctor both ways, checks that they agree and returns the JSON
// report and the exit status.
func doctorRun(e *planEnv, args ...string) (doctor.Report, int) {
	e.t.Helper()
	status := func(err error) int {
		var exit *errs.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exit):
			return exit.Code
		}
		e.t.Fatalf("doctor: %v", err)
		return 0
	}
	out, err := e.run(append([]string{"doctor", "--json"}, args...)...)
	code := status(err)
	var report doctor.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		e.t.Fatalf("invalid JSON %q: %v", out, err)
	}
	text, err := e.run(append([]string{"doctor"}, args...)...)
	if got := status(err); got != code {
		e.t.Errorf("text exits %d, JSON %d", got, code)
	}
	if e.errOut.Len() != 0 {
		e.t.Errorf("stderr = %q, want empty", e.errOut)
	}

	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if got := strings.Fields(lines[0]); !slices.Equal(got, []string{"STATUS", "CHECK", "MESSAGE"}) {
		e.t.Errorf("header = %q", lines[0])
	}
	var rows, want []string
	for _, l := range lines[1 : len(lines)-2] {
		if !strings.HasPrefix(l, " ") {
			rows = append(rows, strings.Join(strings.Fields(l)[:2], " "))
		}
	}
	for _, c := range report.Checks {
		want = append(want, string(c.Status)+" "+c.ID)
		first, _, _ := strings.Cut(c.Message, "\n")
		if !strings.Contains(text, first) {
			e.t.Errorf("text %q lacks the message %q", text, first)
		}
		if c.Fix != "" && !strings.Contains(text, "  fix: "+c.Fix+"\n") {
			e.t.Errorf("text %q lacks the fix %q", text, c.Fix)
		}
		if group, _, _ := strings.Cut(c.ID, "."); c.Group != group {
			e.t.Errorf("%s: group = %q", c.ID, c.Group)
		}
	}
	if !slices.Equal(rows, want) {
		e.t.Errorf("text rows = %q, JSON %q", rows, want)
	}
	summary := strconv.Itoa(report.Failures) + " failure(s), " + strconv.Itoa(report.Warnings) + " warning(s)"
	if got := lines[len(lines)-1]; got != summary {
		e.t.Errorf("summary = %q, want %q", got, summary)
	}
	return report, code
}

func TestDoctorHealthyProject(t *testing.T) {
	t.Parallel()
	e := doctorEnv(t)
	initRepo(t, e.rt.WorkDir)
	initProject(t, e.rt)
	nested := filepath.Join(e.rt.WorkDir, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--project-dir", nested}} {
		report, code := doctorRun(e, args...)
		var ids []string
		for _, c := range report.Checks {
			ids = append(ids, c.ID)
			status := doctor.OK
			// Nothing but webhooks is configured among the services, and the
			// server checks are a connected clone's.
			if c.Group == "server" || c.Group == "services" && c.ID != "services.webhooks" {
				status = doctor.Skipped
			}
			if c.Status != status || c.Fix != "" || c.Message == "" {
				t.Errorf("%v: check = %+v, want %s", args, c, status)
			}
		}
		if code != 0 || report.Failures != 0 || report.Warnings != 0 || !slices.Equal(ids, doctorChecks) {
			t.Errorf("%v: exit %d, report %+v", args, code, report)
		}
	}
}

func TestDoctorFailures(t *testing.T) {
	t.Parallel()
	healthy := func(t *testing.T, e *planEnv) {
		initRepo(t, e.rt.WorkDir)
		initProject(t, e.rt)
	}
	configured := func(body string) func(*testing.T, *planEnv) {
		return func(t *testing.T, e *planEnv) {
			healthy(t, e)
			if err := os.WriteFile(config.ProjectPath(e.rt.WorkDir), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	const (
		ok      = doctor.OK
		failure = doctor.Failure
		skip    = doctor.Skipped
	)
	for name, c := range map[string]struct {
		setup func(*testing.T, *planEnv)
		args  []string
		// want holds the statuses in the order of doctorChecks.
		want []doctor.Status
		// says is in the message of the failed check.
		says string
	}{
		"no project directory": {
			setup: func(t *testing.T, e *planEnv) { initRepo(t, e.rt.WorkDir) },
			want:  []doctor.Status{failure, skip, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says:  "no " + names.ProjectDir + " directory found",
		},
		"project-dir that does not exist": {
			setup: healthy,
			args:  []string{"--project-dir", "absent"},
			want:  []doctor.Status{failure, skip, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says:  "absent",
		},
		"unknown setting": {
			setup: configured("nope: 1\n"),
			want:  []doctor.Status{ok, failure, ok, ok, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says:  `unknown setting "nope"`,
		},
		"invalid values": {
			setup: configured("log:\n  level: loud\n  format: xml\n"),
			want:  []doctor.Status{ok, failure, ok, ok, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says:  "log.format",
		},
		"invalid variable": {
			setup: func(t *testing.T, e *planEnv) {
				healthy(t, e)
				e.rt.Environ = append(e.rt.Environ, "RALPH_LOG__LEVEL=loud")
			},
			want: []doctor.Status{ok, failure, ok, ok, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says: "log.level",
		},
		"missing extra file": {
			setup: healthy,
			args:  []string{"--config", "absent.yaml"},
			want:  []doctor.Status{ok, failure, ok, ok, ok, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip, skip},
			says:  "absent.yaml",
		},
		"outside git": {
			setup: func(t *testing.T, e *planEnv) { initProject(t, e.rt) },
			want:  []doctor.Status{ok, ok, ok, failure, skip, skip, ok, ok, ok, ok, skip, skip, skip, skip, ok, ok, ok, ok, skip, skip, skip, ok, skip, ok, ok, ok},
			says:  "is not in a git work tree",
		},
		"no git identity": {
			setup: func(t *testing.T, e *planEnv) {
				gitIn(t, e.rt.WorkDir, "init", "-q", "-b", "main")
				gitIn(t, e.rt.WorkDir, "config", "user.useConfigOnly", "true")
				publishMain(t, e.rt.WorkDir)
				initProject(t, e.rt)
			},
			want: []doctor.Status{ok, ok, ok, ok, failure, ok, ok, ok, ok, ok, skip, skip, skip, skip, ok, ok, ok, ok, skip, skip, skip, ok, skip, ok, ok, ok},
			says: "git cannot tell who commits",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := doctorEnv(t)
			c.setup(t, e)
			report, code := doctorRun(e, c.args...)
			if code != 3 || report.Failures != 1 || report.Warnings != 0 {
				t.Errorf("exit %d, %d failure(s), %d warning(s)", code, report.Failures, report.Warnings)
			}
			var ids []string
			var got []doctor.Status
			for _, check := range report.Checks {
				ids = append(ids, check.ID)
				got = append(got, check.Status)
				switch check.Status {
				case doctor.Failure:
					if check.Fix == "" || !strings.Contains(check.Message, c.says) {
						t.Errorf("failure = %+v, want a fix and %q", check, c.says)
					}
				case doctor.Skipped:
					unconfigured := check.Group == "services" &&
						(strings.HasSuffix(check.Message, " is not set") || strings.HasSuffix(check.Message, " is none")) ||
						check.Group == "server" && strings.HasPrefix(check.Message, "remote.url is not set")
					if check.Fix != "" || !unconfigured && !strings.HasPrefix(check.Message, "needs ") {
						t.Errorf("skipped = %+v", check)
					}
				}
			}
			if !slices.Equal(ids, doctorChecks) || !slices.Equal(got, c.want) {
				t.Errorf("checks = %v %v, want %v", ids, got, c.want)
			}
		})
	}
}

// snapshot maps every path under the directories to its content, leaving out
// the files SQLite may create beside a database it only reads.
func snapshot(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".db-wal") || strings.HasSuffix(path, ".db-shm") {
				return nil
			}
			if d.IsDir() {
				files[path] = ""
				return nil
			}
			data, err := os.ReadFile(path)
			files[path] = string(data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestDoctorChangesNothing(t *testing.T) {
	t.Parallel()
	rt, out, errOut, _ := staleProject(t, "auto")
	rt.Environ = doctorEnviron(t, t.TempDir())
	initRepo(t, rt.WorkDir)
	configDir := t.TempDir()
	rt.ConfigDir = func() (string, error) { return configDir, nil }
	global := config.GlobalPath(configDir)
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("log:\n  level: warn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, rt.WorkDir, configDir)

	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		if _, stderr := runCmd(t, rt, out, errOut, args...); stderr != "" {
			t.Errorf("%v: stderr = %q, want empty", args, stderr)
		}
	}
	if after := snapshot(t, rt.WorkDir, configDir); !maps.Equal(before, after) {
		for path := range after {
			if before[path] != after[path] {
				t.Errorf("%s changed", path)
			}
		}
		t.Errorf("%d paths before, %d after", len(before), len(after))
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestDoctorThatCannotFinish(t *testing.T) {
	t.Parallel()
	e := doctorEnv(t)
	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		rt := e.rt
		rt.Out = failingWriter{}
		err := Execute(context.Background(), rt, args)
		var exit *errs.ExitError
		if err == nil || errors.As(err, &exit) || !strings.Contains(err.Error(), "disk full") {
			t.Errorf("%v: err = %v, want the write error", args, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Execute(ctx, e.rt, []string{"doctor"}); !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted", err)
	}
}
