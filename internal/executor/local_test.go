package executor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
)

func initRepo(t *testing.T) string {
	t.Helper()
	requireGit(t)
	dir := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	top, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return top
}

func TestLocalOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("root", func(t *testing.T) {
		t.Parallel()
		top := initRepo(t)
		ws, err := NewLocal(top, &fakeHarness{}).Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := ws.Repo(); got.Dir != top || got.Exclude != names.ProjectDir {
			t.Errorf("Repo = %+v, want Dir %q Exclude %q", got, top, names.ProjectDir)
		}
		if err := ws.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
	})

	t.Run("subdirectory", func(t *testing.T) {
		t.Parallel()
		top := initRepo(t)
		sub := filepath.Join(top, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		ws, err := NewLocal(sub, &fakeHarness{}).Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := "sub/" + names.ProjectDir
		if got := ws.Repo(); got.Dir != top || got.Exclude != want {
			t.Errorf("Repo = %+v, want Dir %q Exclude %q", got, top, want)
		}
		if err := ws.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
	})

	t.Run("outside", func(t *testing.T) {
		t.Parallel()
		requireGit(t)
		_, err := NewLocal(t.TempDir(), &fakeHarness{}).Open(ctx)
		if !errors.Is(err, git.ErrNotGitRepo) {
			t.Errorf("err = %v, want ErrNotGitRepo", err)
		}
	})
}

func TestLocalRunSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	events := []harness.Event{{Kind: harness.EventText, Text: "hi"}, {Kind: harness.EventTool, Text: "task_get"}}
	cases := []struct {
		name   string
		result harness.Result
		err    error
	}{
		{"result", harness.Result{SessionID: "s1", Completed: true, Turns: 3, Summary: "ok"}, nil},
		{"tools unavailable", harness.Result{ExitCode: 1}, harness.ErrToolsUnavailable},
		{"cancelled", harness.Result{}, context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := initRepo(t)
			f := &fakeHarness{events: events, result: tc.result, err: tc.err}
			ws, err := NewLocal(top, f).Open(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ws.Close() }()

			var transcript bytes.Buffer
			var got []harness.Event
			res, err := ws.RunSession(ctx, Session{
				Step:       config.StepLoop,
				Model:      "m",
				Prompt:     "do it",
				Env:        []string{"A=1"},
				Transcript: &transcript,
				OnEvent:    func(e harness.Event) { got = append(got, e) },
			})
			if !errors.Is(err, tc.err) {
				t.Errorf("err = %v, want %v", err, tc.err)
			}
			if res != tc.result {
				t.Errorf("result = %+v, want %+v", res, tc.result)
			}
			req := f.got
			if req.Step != "loop" || req.Model != "m" || req.Prompt != "do it" || req.WorkDir != top {
				t.Errorf("request = %+v", req)
			}
			if !reflect.DeepEqual(req.Env, []string{"A=1"}) {
				t.Errorf("Env = %q", req.Env)
			}
			if req.Transcript != &transcript {
				t.Errorf("Transcript is not the session's writer")
			}
			if !reflect.DeepEqual(got, events) {
				t.Errorf("events = %v, want %v", got, events)
			}
		})
	}
}
