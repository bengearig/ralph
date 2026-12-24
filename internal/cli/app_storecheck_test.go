package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/migrate"
	"github.com/bengearig/ralph/internal/migrate/migratetest"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/storecheck"
)

func (e *planEnv) recordPath() string {
	return storecheck.Path(filepath.Join(e.rt.WorkDir, names.ProjectDir))
}

func (e *planEnv) record() string {
	e.t.Helper()
	data, err := os.ReadFile(e.recordPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *planEnv) setStoragePath(db string) {
	e.t.Helper()
	path := config.ProjectPath(e.rt.WorkDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, fmt.Appendf(nil, "storage:\n  path: %q\n", db), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func storedID(t *testing.T, path string) string {
	t.Helper()
	id, err := store.StoreID(t.Context(), openStore(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestOpenAppRecordsStoreID(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if _, err := os.Stat(e.recordPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record after init: %v, want none", err)
	}
	e.mustRun("status")
	id := storedID(t, config.StoragePath(e.rt.WorkDir, &config.Config{}))
	if got := e.record(); got != id+"\n" {
		t.Errorf("record = %q, want %q", got, id)
	}
}

func TestOpenAppRefusesChangedStore(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("status")
	first := strings.TrimSpace(e.record())

	other := filepath.Join(t.TempDir(), "other.db")
	const otherID = "not-the-first"
	if _, err := openStore(t, other).SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, otherID); err != nil {
		t.Fatal(err)
	}
	e.setStoragePath(other)

	_, err := e.run("status")
	want := "this checkout last used store " + first + ", but " + other + " holds store " + otherID +
		"; if the change is intended, delete " + e.recordPath() + " and run the command again"
	if !errors.Is(err, storecheck.ErrStoreChanged) || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	// Any other error exits with code 1.
	var exit *errs.ExitError
	if errors.As(err, &exit) || errors.Is(err, errs.ErrNotImplemented) || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("err = %v, want exit code 1", err)
	}
	projects, err := openStore(t, other).ListProjects(t.Context())
	if err != nil || len(projects) != 0 {
		t.Errorf("projects in the refused database = %v, %v; want none", projects, err)
	}
	if got := strings.TrimSpace(e.record()); got != first {
		t.Errorf("record = %q, want it kept at %q", got, first)
	}

	if err := os.Remove(e.recordPath()); err != nil {
		t.Fatal(err)
	}
	e.mustRun("status")
	if got := e.record(); got != otherID+"\n" {
		t.Errorf("record = %q, want %q", got, otherID)
	}
}

func TestOpenAppStoreIDAvoidsIDFiles(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	planDir := config.PlanDir(e.rt.WorkDir, &config.Config{})
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "ids"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run("status"); err == nil || !strings.Contains(err.Error(), planDir) {
		t.Fatalf("err = %v, want one naming %s", err, planDir)
	}
	if _, err := os.Stat(e.recordPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("record: %v, want none", err)
	}
	st := openStore(t, config.StoragePath(e.rt.WorkDir, &config.Config{}))
	if id, err := store.StoreID(t.Context(), st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("store identifier = %q, %v; want none", id, err)
	}
}

func TestMigratePocUpdatesStoreRecord(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	e.mustRun("status")
	before := e.record()

	e.mustRun("migrate", "poc", "--from", src, "--dry-run")
	if got := e.record(); got != before {
		t.Errorf("record after a dry run = %q, want %q", got, before)
	}

	e.mustRun("migrate", "poc", "--from", src)
	after := e.record()
	id := storedID(t, config.StoragePath(e.rt.WorkDir, &config.Config{}))
	if after == before || after != id+"\n" {
		t.Errorf("record = %q (before %q), want %q", after, before, id)
	}
	e.mustRun("status")
}

func TestMigratePocStoreRecordWriteFails(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	src, err := migrate.Read(t.Context(), migratetest.PoCDatabase(t, migratetest.SeedPlan))
	if err != nil {
		t.Fatal(err)
	}
	a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if err := os.Remove(e.recordPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(e.recordPath(), 0o755); err != nil {
		t.Fatal(err)
	}

	err = a.migratePoc(t.Context(), src, false)
	want := "the plan was migrated, but its store identifier was not recorded; delete " + e.recordPath() + " before the next command"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	if out := e.out.String(); !strings.Contains(out, "result: ok") {
		t.Errorf("output lacks the report:\n%s", out)
	}
	if _, err := a.local.st.GetTask(t.Context(), 9); err != nil {
		t.Errorf("the migration was not kept: %v", err)
	}
}

func TestStoreRecordIgnoredByGit(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	rt, _, _ := testRuntime(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = rt.WorkDir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	initProject(t, rt)
	if err := Execute(context.Background(), rt, []string{"status"}); err != nil {
		t.Fatal(err)
	}
	record := names.ProjectDir + "/" + names.StoreIDFile
	if _, err := os.Stat(filepath.Join(rt.WorkDir, record)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{record, record + ".tmp-1"} {
		if out := git("check-ignore", "-v", path); !strings.HasPrefix(out, ".gitignore:") {
			t.Errorf("check-ignore %s = %q, want the project's .gitignore", path, out)
		}
	}
}

func TestTwoCheckoutsShareOneDatabase(t *testing.T) {
	t.Parallel()
	db := filepath.Join(t.TempDir(), "shared.db")
	checkout := func() *planEnv {
		t.Helper()
		rt, out, errOut := testRuntime(t)
		e := &planEnv{t: t, rt: rt, out: out, errOut: errOut}
		e.setStoragePath(db)
		initProject(t, rt)
		return e
	}
	first, second := checkout(), checkout()

	var created struct {
		ID string `json:"id"`
	}
	first.mustJSON(&created, "task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	if _, err := domain.ParseID(domain.KindTask, created.ID); err != nil {
		t.Fatal(err)
	}
	if got := second.mustRun("task", "list"); !strings.Contains(got, created.ID) || !strings.Contains(got, "Fix it") {
		t.Errorf("task list in the other checkout = %q", got)
	}
	id := storedID(t, db)
	for name, e := range map[string]*planEnv{"first": first, "second": second} {
		if got := e.record(); got != id+"\n" {
			t.Errorf("%s record = %q, want %q", name, got, id)
		}
	}
}

func TestSharedDatabaseSharesLoopLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "shared.db")
	checkout := func() *planEnv {
		t.Helper()
		rt, out, errOut := testRuntime(t)
		e := &planEnv{t: t, rt: rt, out: out, errOut: errOut}
		e.setStoragePath(db)
		initProject(t, rt)
		return e
	}
	first, second := checkout(), checkout()
	var created struct {
		ID          string `json:"id"`
		MilestoneID string `json:"milestone_id"`
	}
	first.mustJSON(&created, "task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	first.mustRun("task", "status", created.ID, "IN_PROGRESS")

	open := func(e *planEnv) *app {
		t.Helper()
		a, err := openApp(ctx, e.rt, globalFlags(t, e.rt))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Close() })
		return a
	}
	a, b := open(first), open(second)
	lockPath := config.LoopLockPath(first.rt.WorkDir, a.cfg)
	lock, err := looplock.Acquire(lockPath, "milestone "+created.MilestoneID, looplock.InCheckout(first.rt.WorkDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })

	holder, held, err := looplock.Probe(config.LoopLockPath(second.rt.WorkDir, b.cfg))
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Skip("locking is a no-op on this platform")
	}
	if holder.Checkout != first.rt.WorkDir {
		t.Errorf("holder = %+v, want checkout %s", holder, first.rt.WorkDir)
	}
	_, err = second.run("task", "delete", created.ID, "--force", "--yes")
	if !errors.Is(err, looplock.ErrLoopRunning) || !strings.Contains(err.Error(), first.rt.WorkDir) {
		t.Errorf("task delete = %v, want ErrLoopRunning naming %s", err, first.rt.WorkDir)
	}
	second.mustRun("task", "show", created.ID)
}

func TestDefaultDatabaseSharesLoopLock(t *testing.T) {
	t.Parallel()
	checkout := func(db string) *planEnv {
		t.Helper()
		rt, out, errOut := testRuntime(t)
		e := &planEnv{t: t, rt: rt, out: out, errOut: errOut}
		if db != "" {
			e.setStoragePath(db)
		}
		initProject(t, rt)
		return e
	}
	owner := checkout("")
	other := checkout(filepath.Join(owner.rt.WorkDir, names.ProjectDir, "ralph.db"))
	var created struct {
		ID          string `json:"id"`
		MilestoneID string `json:"milestone_id"`
	}
	owner.mustJSON(&created, "task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	owner.mustRun("task", "status", created.ID, "IN_PROGRESS")

	lockPath := func(e *planEnv) string {
		t.Helper()
		a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close() }()
		return config.LoopLockPath(e.rt.WorkDir, a.cfg)
	}
	for _, tc := range []struct {
		name           string
		holder, prober *planEnv
	}{
		{"held by the default checkout", owner, other},
		{"held by the pointing checkout", other, owner},
	} {
		lock, err := looplock.Acquire(lockPath(tc.holder), "milestone "+created.MilestoneID)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		_, held, probeErr := looplock.Probe(lockPath(tc.prober))
		_, deleteErr := tc.prober.run("task", "delete", created.ID, "--force", "--yes")
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
		if probeErr != nil {
			t.Fatalf("%s: %v", tc.name, probeErr)
		}
		if !held {
			t.Skip("locking is a no-op on this platform")
		}
		if !errors.Is(deleteErr, looplock.ErrLoopRunning) {
			t.Errorf("%s: task delete = %v, want ErrLoopRunning", tc.name, deleteErr)
		}
	}
	owner.mustRun("task", "show", created.ID)
}
