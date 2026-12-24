package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func initProject(t *testing.T, rt Runtime) {
	t.Helper()
	if err := Execute(context.Background(), rt, []string{"init"}); err != nil {
		t.Fatal(err)
	}
}

func TestLocalCommandsRefuseSeveralProjects(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	initProject(t, rt)
	createProjects(t, filepath.Join(rt.WorkDir, names.ProjectDir, "ralph.db"), "second")
	for _, command := range []string{"status", "init"} {
		err := Execute(context.Background(), rt, []string{command})
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "2 projects") {
			t.Errorf("%s: err = %v, want the refusal of several projects", command, err)
		}
	}
}

func globalFlags(t *testing.T, rt Runtime, args ...string) *pflag.FlagSet {
	t.Helper()
	flags := newBuilder(rt).root.PersistentFlags()
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	return flags
}

func TestStatusWhileAnotherProcessWrites(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	// init leaves no store identifier; the first open adds it.
	e.mustRun("status")
	writer := openStore(t, config.StoragePath(e.rt.WorkDir, &config.Config{}))
	e.rt.StoreOptions = append(e.rt.StoreOptions, sqlite.WithBusyTimeout(20*time.Millisecond))

	ctx := t.Context()
	err := writer.InTx(ctx, func(tx store.Store) error {
		if _, err := tx.SetMetaIfAbsent(ctx, "holder", "writer"); err != nil {
			return err
		}
		out, err := e.run("status")
		if err != nil {
			t.Errorf("status: %v", err)
		}
		if out != "no initiatives\n" {
			t.Errorf("status = %q", out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFindProjectDir(t *testing.T) {
	t.Parallel()
	t.Run("from a nested directory", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		root := rt.WorkDir
		if err := os.MkdirAll(filepath.Join(root, names.ProjectDir), 0o755); err != nil {
			t.Fatal(err)
		}
		nested := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		rt.WorkDir = nested
		got, err := findProjectDir(rt, "")
		if err != nil || got != root {
			t.Errorf("findProjectDir = %q, %v; want %q", got, err, root)
		}
	})
	t.Run("honors the flag", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		other := t.TempDir()
		if err := os.MkdirAll(filepath.Join(other, names.ProjectDir), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := findProjectDir(rt, other)
		if err != nil || got != other {
			t.Errorf("findProjectDir = %q, %v; want %q", got, err, other)
		}
	})
	t.Run("missing project", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		_, err := findProjectDir(rt, "")
		if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "init") {
			t.Errorf("err = %v, want ErrNotFound mentioning init", err)
		}
	})
	t.Run("flag naming a file", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		file := filepath.Join(rt.WorkDir, "file")
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := findProjectDir(rt, file); err == nil {
			t.Error("err = nil, want an error")
		}
	})
}

func TestOpenApp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("project named for the directory", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		initProject(t, rt)
		a, err := openApp(ctx, rt, globalFlags(t, rt))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close() }()
		if want := filepath.Base(rt.WorkDir); a.local.project.Project.Name != want {
			t.Errorf("project name = %q, want %q", a.local.project.Project.Name, want)
		}
		if _, err := a.local.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Brief", Brief: "Do the work"}); err != nil {
			t.Errorf("CreateInitiative: %v", err)
		}
		a2, err := openApp(ctx, rt, globalFlags(t, rt))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a2.Close() }()
		if a2.local.project.Project.ID != a.local.project.Project.ID {
			t.Errorf("second project ID = %d, want %d", a2.local.project.Project.ID, a.local.project.Project.ID)
		}
	})

	t.Run("project name from config", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		cfg := filepath.Join(rt.WorkDir, names.ProjectDir, "config.yaml")
		if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg, []byte("project:\n  name: Custom\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		a, err := openApp(ctx, rt, globalFlags(t, rt))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close() }()
		if a.local.project.Project.Name != "Custom" {
			t.Errorf("project name = %q, want Custom", a.local.project.Project.Name)
		}
	})
}

func TestOpenAppGuardsWhileLoopRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rt, _, _ := testRuntime(t)
	initProject(t, rt)
	a, err := openApp(ctx, rt, globalFlags(t, rt))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	ini, err := a.local.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Brief", Brief: "Do the work"})
	if err != nil {
		t.Fatal(err)
	}
	iniID, err := domain.ParseID(domain.KindInitiative, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := a.local.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: iniID, Title: "Milestone"})
	if err != nil {
		t.Fatal(err)
	}
	msID, err := domain.ParseID(domain.KindMilestone, ms.ID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.local.svc.CreateTask(ctx, service.TaskInput{MilestoneID: msID, Title: "Task"})
	if err != nil {
		t.Fatal(err)
	}
	taskID, err := domain.ParseID(domain.KindTask, task.ID)
	if err != nil {
		t.Fatal(err)
	}

	lock, err := looplock.Acquire(config.LoopLockPath(rt.WorkDir, a.cfg), "milestone "+ms.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.local.svc.DeleteTask(ctx, taskID, false); !errors.Is(err, looplock.ErrLoopRunning) {
		t.Fatalf("DeleteTask while locked = %v, want ErrLoopRunning", err)
	}
	if _, err := a.local.svc.GetTask(ctx, taskID); err != nil {
		t.Errorf("task gone after refused delete: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.local.svc.DeleteTask(ctx, taskID, false); err != nil {
		t.Errorf("DeleteTask after release: %v", err)
	}
}

func TestTakenStoreIDsReadsPlanDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, planDir, want string
	}{
		{name: "default", want: filepath.Join(names.ProjectDir, "plan")},
		{name: "configured", planDir: "tracked", want: "tracked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			projectDir := t.TempDir()
			cfg := &config.Config{Plan: config.PlanConfig{Dir: tc.planDir}}
			ids := filepath.Join(projectDir, tc.want, "ids")
			if err := os.MkdirAll(ids, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ids, "abc.md"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			read := takenStoreIDs(projectDir, cfg)
			if got, err := read(); err != nil || len(got) != 1 || !got["abc"] {
				t.Errorf("taken = %v, %v; want abc", got, err)
			}

			if err := os.RemoveAll(ids); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ids, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			planDir := filepath.Join(projectDir, tc.want)
			if got, err := read(); err == nil || !strings.Contains(err.Error(), planDir) {
				t.Errorf("taken = %v, %v; want an error naming %s", got, err, planDir)
			}
		})
	}
}
