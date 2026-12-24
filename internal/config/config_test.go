package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
)

func validServer() ServerConfig {
	return ServerConfig{Listen: "127.0.0.1:0", ReadHeaderTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second, ShutdownTimeout: time.Second, MaxBodyBytes: 1, Processor: true}
}

func validRemote() RemoteConfig {
	return RemoteConfig{Timeout: time.Second}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	t.Parallel()
	c := &Config{Storage: StorageConfig{Driver: StorageDriverSQLite}, Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", InitiativeBranchTemplate: "ralph/initiative/{{.Initiative.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "loud", Format: "xml"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Processor: ProcessorConfig{Interval: time.Second, Auto: true, AutoTimeout: time.Second}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}, UI: UIConfig{Progress: UIProgressAuto}, TaskManager: TaskManagerConfig{Provider: TaskManagerNone, Timeout: time.Second}, IssueTracker: IssueTrackerConfig{Provider: IssueTrackerNone, Timeout: time.Second}, PR: PRConfig{Timeout: time.Second, BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic}}, Server: validServer(), Remote: validRemote()}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, want := range []string{
		"log.level", `"loud"`, "debug, info, warn, error",
		"log.format", `"xml"`, "text, json",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if lines := strings.Split(msg, "\n"); len(lines) != 2 {
		t.Errorf("want one problem per line, got %q", lines)
	}
}

func TestValidateAcceptsDefaults(t *testing.T) {
	t.Parallel()
	c := &Config{Storage: StorageConfig{Driver: StorageDriverSQLite}, Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", InitiativeBranchTemplate: "ralph/initiative/{{.Initiative.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "info", Format: "text"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Processor: ProcessorConfig{Interval: time.Second, Auto: true, AutoTimeout: time.Second}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}, UI: UIConfig{Progress: UIProgressAuto}, TaskManager: TaskManagerConfig{Provider: TaskManagerNone, Timeout: time.Second}, IssueTracker: IssueTrackerConfig{Provider: IssueTrackerNone, Timeout: time.Second}, PR: PRConfig{Timeout: time.Second, BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic}}, Server: validServer(), Remote: validRemote()}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStoragePath(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(string(filepath.Separator), "work", "proj")
	abs := filepath.Join(string(filepath.Separator), "var", "ralph.db")
	tests := []struct {
		name, path, want string
	}{
		{"empty", "", filepath.Join(dir, names.ProjectDir, "ralph.db")},
		{"relative", "data/plan.db", filepath.Join(dir, "data", "plan.db")},
		{"absolute", abs, abs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Storage: StorageConfig{Path: tc.path}}
			if got := StoragePath(dir, c); got != tc.want {
				t.Errorf("StoragePath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestStoreIdentity(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "project", names.ProjectDir, "ralph.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "project"), link); err != nil {
		t.Skip("symlinks are not available:", err)
	}
	for _, dir := range []string{filepath.Join(root, "project"), link} {
		if got := StoreIdentity(dir, &Config{}); got != db {
			t.Errorf("StoreIdentity(%q) = %q, want %q", dir, got, db)
		}
	}
}

func TestLoopLockPath(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := func(project string) string { return filepath.Join(root, project, names.ProjectDir) }
	dir := filepath.Join(root, "checkout")
	own := filepath.Join(stateDir("checkout"), "ralph.db")
	other := filepath.Join(stateDir("other"), "ralph.db")
	shared := filepath.Join(root, "data", "shared.db")
	for _, d := range []string{stateDir("checkout"), stateDir("other"), stateDir("fresh"), stateDir("linked"), filepath.Dir(shared)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{own, other, shared} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ownLock := filepath.Join(stateDir("checkout"), "loop.lock")
	otherLock := filepath.Join(stateDir("other"), "loop.lock")

	type testCase struct{ name, project, path, want string }
	tests := []testCase{
		{"unset", dir, "", ownLock},
		{"relative", dir, "../data/shared.db", shared + ".loop.lock"},
		{"absolute", dir, shared, shared + ".loop.lock"},
		{"own default database", dir, own, ownLock},
		{"another checkout's default database", dir, other, otherLock},
		{"missing database", dir, "../data/new.db", filepath.Join(root, "data", "new.db.loop.lock")},
		{"missing default database", filepath.Join(root, "fresh"), "", filepath.Join(stateDir("fresh"), "loop.lock")},
		{"missing directory", dir, "absent/plan.db", filepath.Join(dir, "absent", "plan.db.loop.lock")},
	}

	toDefault := filepath.Join(root, "to-default.db")
	toShared := filepath.Join(root, "to-shared.db")
	toData := filepath.Join(root, "to-data")
	linkErr := errors.Join(
		os.Symlink(other, toDefault),
		os.Symlink(shared, toShared),
		os.Symlink(filepath.Dir(shared), toData),
		os.Symlink(shared, filepath.Join(stateDir("linked"), "ralph.db")),
	)
	if linkErr == nil {
		tests = append(tests,
			testCase{"symlink to a default database", dir, toDefault, otherLock},
			testCase{"symlink to another file", dir, toShared, shared + ".loop.lock"},
			testCase{"default database is a symlink", filepath.Join(root, "linked"), "", shared + ".loop.lock"},
			testCase{"missing database in a symlinked directory", dir, filepath.Join(toData, "new.db"), filepath.Join(root, "data", "new.db.loop.lock")},
		)
	} else {
		t.Logf("skipping the symlink cases: %v", linkErr)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Storage: StorageConfig{Path: tc.path}}
			if got := LoopLockPath(tc.project, c); got != tc.want {
				t.Errorf("LoopLockPath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestLoopLockPathConnected(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, names.ProjectDir)
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Config{}
	c.Remote.URL, c.Storage.Path = "https://ralph.example.test", filepath.Join(t.TempDir(), "shared.db")

	if got, want := LoopLockPath(root, c), filepath.Join(state, "loop.lock"); got != want {
		t.Errorf("LoopLockPath = %q, want %q", got, want)
	}
}

func TestLoopLockPathPostgres(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "checkout")
	state := filepath.Join(dir, names.ProjectDir)
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(state, "loop.lock")
	other := filepath.Join(root, "other.db")

	type testCase struct{ name, project, path, want string }
	tests := []testCase{
		{"unset", dir, "", want},
		{"relative path is ignored", dir, "../other.db", want},
		{"absolute path is ignored", dir, other, want},
		{"missing state directory", filepath.Join(root, "fresh"), "", filepath.Join(root, "fresh", names.ProjectDir, "loop.lock")},
	}
	linked := filepath.Join(root, "linked")
	dbLinked := filepath.Join(root, "db-linked")
	if err := os.MkdirAll(filepath.Join(dbLinked, names.ProjectDir), 0o755); err != nil {
		t.Fatal(err)
	}
	linkErr := errors.Join(
		os.Symlink(dir, linked),
		os.Symlink(other, filepath.Join(dbLinked, names.ProjectDir, "ralph.db")),
	)
	if linkErr == nil {
		tests = append(tests,
			testCase{"symlinked project directory", linked, "", want},
			testCase{"leftover database symlink is ignored", dbLinked, "", filepath.Join(dbLinked, names.ProjectDir, "loop.lock")},
		)
	} else {
		t.Logf("skipping the symlink cases: %v", linkErr)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Storage: StorageConfig{Driver: StorageDriverPostgres, Path: tc.path}}
			if got := LoopLockPath(tc.project, c); got != tc.want {
				t.Errorf("LoopLockPath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestPlanDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	abs := filepath.Join(t.TempDir(), "plans")
	tests := []struct{ name, setting, want string }{
		{"unset", "", filepath.Join(dir, names.ProjectDir, "plan")},
		{"relative", "docs/plan", filepath.Join(dir, "docs", "plan")},
		{"absolute", abs, abs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Plan: PlanConfig{Dir: tc.setting}}
			if got := PlanDir(dir, c); got != tc.want {
				t.Errorf("PlanDir(%q) = %q, want %q", tc.setting, got, tc.want)
			}
		})
	}
}

func TestPlanDirSetting(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil || l.Config.Plan.Dir != ".ralph/plan" {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = Load(Sources{Environ: []string{"RALPH_PLAN__DIR=plans"}})
	if err != nil || l.Config.Plan.Dir != "plans" {
		t.Fatalf("environment: %+v, %v", l, err)
	}
	got := string(Template())
	for _, want := range []string{"\n# plan:\n", "\n#   dir: .ralph/plan\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("template lacks %q", want)
		}
	}
}

func TestProjectName(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(string(filepath.Separator), "work", "My Repo")
	tests := []struct {
		name, setting, want string
	}{
		{"empty", "", "My Repo"},
		{"blank", "   ", "My Repo"},
		{"trimmed", "  custom  ", "custom"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Project: ProjectConfig{Name: tc.setting}}
			if got := c.ProjectName(dir); got != tc.want {
				t.Errorf("ProjectName(%q) = %q, want %q", tc.setting, got, tc.want)
			}
		})
	}

	t.Run("project file", func(t *testing.T) {
		t.Parallel()
		file := writeFile(t, t.TempDir(), "project.yaml", "project:\n  name: From File\n")
		l, err := Load(Sources{ProjectFile: file})
		if err != nil {
			t.Fatal(err)
		}
		if got := l.Config.ProjectName(dir); got != "From File" {
			t.Errorf("ProjectName = %q, want %q", got, "From File")
		}
	})
}

func TestPRSettings(t *testing.T) {
	t.Parallel()
	load := func(file string, environ ...string) (*Loaded, error) {
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load("")
	if err != nil {
		t.Fatal(err)
	}
	want := PRConfig{
		Draft:          true,
		Timeout:        30 * time.Second,
		GitHub:         GitHubConfig{TokenEnv: "RALPH_GITHUB_TOKEN"},
		BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic, EmailEnv: "RALPH_BITBUCKET_EMAIL", TokenEnv: "RALPH_BITBUCKET_TOKEN"},
	}
	if l.Config.PR != want {
		t.Errorf("defaults = %+v, want %+v", l.Config.PR, want)
	}

	l, err = load("pr:\n  provider: bitbucket_cloud\n  draft: false\n  timeout: 5s\n  github:\n    owner: o\n    repo: r\n    token_env: GH\n  bitbucket_cloud:\n    workspace: w\n    repo_slug: s\n    auth: bearer\n    email_env: EM\n    token_env: BB\n")
	if err != nil {
		t.Fatal(err)
	}
	want = PRConfig{
		Provider:       PRBitbucketCloud,
		Timeout:        5 * time.Second,
		GitHub:         GitHubConfig{Owner: "o", Repo: "r", TokenEnv: "GH"},
		BitbucketCloud: BitbucketCloudConfig{Workspace: "w", RepoSlug: "s", Auth: BitbucketAuthBearer, EmailEnv: "EM", TokenEnv: "BB"},
	}
	if l.Config.PR != want {
		t.Errorf("file = %+v, want %+v", l.Config.PR, want)
	}

	l, err = load("pr:\n  provider: bitbucket_cloud\n  draft: true\n  timeout: 5s\n",
		"RALPH_PR__PROVIDER=github", "RALPH_PR__DRAFT=false", "RALPH_PR__TIMEOUT=2m", "RALPH_PR__GITHUB__OWNER=o", "RALPH_PR__GITHUB__REPO=r", "RALPH_PR__BITBUCKET_CLOUD__AUTH=bearer")
	if err != nil {
		t.Fatal(err)
	}
	pr := l.Config.PR
	if pr.Provider != PRGitHub || pr.Draft || pr.Timeout != 2*time.Minute || pr.GitHub.Owner != "o" || pr.BitbucketCloud.Auth != BitbucketAuthBearer {
		t.Errorf("env = %+v", pr)
	}
}

func TestPRValidation(t *testing.T) {
	t.Parallel()
	load := func(file string) error {
		_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", file)})
		return err
	}
	const both = "set both pr.github.owner and pr.github.repo, or neither"
	const bothBB = "set both pr.bitbucket_cloud.workspace and pr.bitbucket_cloud.repo_slug, or neither"
	tests := []struct {
		name, file, want string
	}{
		{"empty provider", "pr:\n  provider: \"\"\n", ""},
		{"unknown provider", "pr:\n  provider: gitlab\n", "pr.provider"},
		{"zero timeout", "pr:\n  timeout: 0s\n", "pr.timeout"},
		{"negative timeout", "pr:\n  timeout: -1s\n", "pr.timeout"},
		{"unknown auth", "pr:\n  bitbucket_cloud:\n    auth: digest\n", "pr.bitbucket_cloud.auth"},
		{"github blank token_env", "pr:\n  provider: github\n  github:\n    token_env: \"\"\n", "pr.github.token_env"},
		{"github ignores bitbucket email_env", "pr:\n  provider: github\n  bitbucket_cloud:\n    email_env: \"\"\n", ""},
		{"bitbucket basic blank email_env", "pr:\n  provider: bitbucket_cloud\n  bitbucket_cloud:\n    email_env: \"\"\n", "pr.bitbucket_cloud.email_env"},
		{"bitbucket bearer blank email_env", "pr:\n  provider: bitbucket_cloud\n  bitbucket_cloud:\n    auth: bearer\n    email_env: \"\"\n", ""},
		{"bitbucket blank token_env", "pr:\n  provider: bitbucket_cloud\n  bitbucket_cloud:\n    token_env: \"\"\n", "pr.bitbucket_cloud.token_env"},
		{"unselected provider blank token_env", "pr:\n  github:\n    token_env: \"\"\n", ""},
		{"owner only", "pr:\n  github:\n    owner: o\n", both},
		{"repo only", "pr:\n  github:\n    repo: r\n", both},
		{"owner and repo", "pr:\n  github:\n    owner: o\n    repo: r\n", ""},
		{"workspace only", "pr:\n  bitbucket_cloud:\n    workspace: w\n", bothBB},
		{"repo_slug only", "pr:\n  bitbucket_cloud:\n    repo_slug: s\n", bothBB},
		{"workspace and repo_slug", "pr:\n  bitbucket_cloud:\n    workspace: w\n    repo_slug: s\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := load(tc.file)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}

	t.Run("several problems", func(t *testing.T) {
		t.Parallel()
		err := load("pr:\n  provider: gitlab\n  timeout: 0s\n  github:\n    owner: o\n  bitbucket_cloud:\n    auth: digest\n    workspace: w\n")
		if err == nil {
			t.Fatal("want an error")
		}
		for _, want := range []string{"pr.provider", "pr.timeout", "pr.bitbucket_cloud.auth", both, bothBB} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q lacks %q", err, want)
			}
		}
	})
}

func TestUIProgressValidation(t *testing.T) {
	t.Parallel()
	for _, v := range []string{UIProgressAuto, UIProgressNever} {
		c := &Config{UI: UIConfig{Progress: v}}
		if err := c.Validate(); err != nil && strings.Contains(err.Error(), "ui.progress") {
			t.Errorf("%q: %v", v, err)
		}
	}
	c := &Config{UI: UIConfig{Progress: "always"}}
	err := c.Validate()
	if err == nil {
		t.Fatal("always: expected an error")
	}
	for _, want := range []string{"ui.progress", `"always"`, "auto, never"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestSteps(t *testing.T) {
	t.Parallel()
	got := Steps()
	if len(got) != 1 || got[0] != StepLoop {
		t.Errorf("Steps() = %v, want [loop]", got)
	}
}

func TestValidateHarnessNames(t *testing.T) {
	t.Parallel()
	valid := func() *Config {
		c := &Config{Storage: StorageConfig{Driver: StorageDriverSQLite}, Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", InitiativeBranchTemplate: "ralph/initiative/{{.Initiative.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "info", Format: "text"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Processor: ProcessorConfig{Interval: time.Second, Auto: true, AutoTimeout: time.Second}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}, UI: UIConfig{Progress: UIProgressAuto}, TaskManager: TaskManagerConfig{Provider: TaskManagerNone, Timeout: time.Second}, IssueTracker: IssueTrackerConfig{Provider: IssueTrackerNone, Timeout: time.Second}, PR: PRConfig{Timeout: time.Second, BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic}}, Server: validServer(), Remote: validRemote()}
		return c
	}
	const allowed = "allowed values: claude_code"
	tests := []struct {
		name string
		edit func(*Config)
		keys []string
	}{
		{"default", func(*Config) {}, nil},
		{"unknown default", func(c *Config) { c.Harness.Default = "nope" }, []string{"harness.default"}},
		{"blank default", func(c *Config) { c.Harness.Default = "" }, []string{"harness.default"}},
		{"unknown step", func(c *Config) { c.Steps.Loop.Harness = "nope" }, []string{"steps.loop.harness"}},
		{"blank step", func(c *Config) { c.Steps.Loop.Harness = "" }, nil},
		{"registered step", func(c *Config) { c.Steps.Loop.Harness = HarnessClaudeCode }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := valid()
			tt.edit(c)
			err := c.Validate()
			if tt.keys == nil {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range append(tt.keys, allowed) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
		})
	}

	t.Run("reported with other problems", func(t *testing.T) {
		t.Parallel()
		c := valid()
		c.Harness.Default = "nope"
		c.Log.Level = "loud"
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "harness.default") || !strings.Contains(err.Error(), "log.level") {
			t.Fatalf("err = %v, want both keys", err)
		}
	})
}

func TestTaskManagerDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	want := TaskManagerConfig{Provider: TaskManagerNone, Timeout: 30 * time.Second, CardKinds: []string{"initiative", "milestone"}, Jira: JiraConfig{
		EmailEnv:   "RALPH_JIRA_EMAIL",
		TokenEnv:   "RALPH_JIRA_TOKEN",
		IssueTypes: JiraIssueTypes{Initiative: "Epic", Milestone: "Task", Task: "Sub-task"},
		Labels:     []string{},
		StatusMap:  map[string][]string{"TODO": {"To Do"}, "IN_PROGRESS": {"In Progress"}, "DONE": {"Done"}},
		Sprint:     JiraSprint{When: SprintWhenCreated},
	}}
	if !reflect.DeepEqual(l.Config.TaskManager, want) {
		t.Errorf("defaults = %+v, want %+v", l.Config.TaskManager, want)
	}
}

func TestTaskManagerProviderValidation(t *testing.T) {
	t.Parallel()
	load := func(provider string) error {
		_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "task_manager:\n  provider: "+provider+"\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: PROJ\n")})
		return err
	}
	for _, ok := range []string{TaskManagerNone, TaskManagerJira} {
		if err := load(ok); err != nil {
			t.Errorf("%s: unexpected error: %v", ok, err)
		}
	}
	err := load("x")
	const want = `task_manager.provider: "x" is not valid; allowed values: none, jira`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want one containing %q", err, want)
	}
}

func TestTaskManagerTimeoutMustBePositive(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"0s", "-1s"} {
		_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "task_manager:\n  timeout: "+v+"\n")})
		if err == nil || !strings.Contains(err.Error(), "task_manager.timeout") {
			t.Errorf("%s: err = %v, want one naming task_manager.timeout", v, err)
		}
	}
}

func TestTaskManagerUnknownKeyIsRefused(t *testing.T) {
	t.Parallel()
	_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "task_manager:\n  bogus: 1\n")})
	if err == nil || !strings.Contains(err.Error(), "task_manager.bogus") {
		t.Errorf("err = %v, want one naming task_manager.bogus", err)
	}
}

func loadCardKinds(t *testing.T, yaml string) (*Loaded, error) {
	t.Helper()
	return Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", yaml)})
}

func TestCardKindsDefault(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	tm := l.Config.TaskManager
	if !reflect.DeepEqual(tm.CardKinds, []string{"initiative", "milestone"}) {
		t.Errorf("default = %q", tm.CardKinds)
	}
	for kind, want := range map[string]bool{"initiative": true, "milestone": true, "task": false} {
		if got := tm.HasCardKind(kind); got != want {
			t.Errorf("HasCardKind(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestCardKindsValidation(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"[initiative, milestone, task]", "[initiative]", "[]"} {
		if _, err := loadCardKinds(t, "task_manager:\n  card_kinds: "+ok+"\n"); err != nil {
			t.Errorf("%s: unexpected error: %v", ok, err)
		}
	}
	tests := []struct {
		list string
		want []string
	}{
		{"[milestone]", []string{"task_manager.card_kinds: milestone needs initiative to be listed too"}},
		{"[initiative, task]", []string{"task_manager.card_kinds: task needs milestone to be listed too"}},
		{"[task]", []string{"task_manager.card_kinds: task needs milestone to be listed too"}},
		{"[initiative, initiative]", []string{"task_manager.card_kinds: initiative is listed more than once"}},
		{"[epic]", []string{`task_manager.card_kinds: "epic" is not valid; allowed values: initiative, milestone, task`}},
		{"[epic, initiative, initiative, task]", []string{
			`"epic" is not valid`,
			"initiative is listed more than once",
			"task needs milestone to be listed too",
		}},
	}
	for _, tt := range tests {
		_, err := loadCardKinds(t, "task_manager:\n  card_kinds: "+tt.list+"\n")
		if err == nil {
			t.Errorf("%s: want an error", tt.list)
			continue
		}
		for _, want := range tt.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want one containing %q", tt.list, err, want)
			}
		}
	}
}

func TestCardKindsLaterLayerReplaces(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		list string
		want []string
	}{
		{"[initiative]", []string{"initiative"}},
		{"[]", []string{}},
	} {
		l, err := Load(Sources{ProjectFile: writeFile(t, t.TempDir(), "project.yaml", "task_manager:\n  card_kinds: "+tt.list+"\n")})
		if err != nil {
			t.Fatal(err)
		}
		if got := l.Config.TaskManager.CardKinds; len(got) != len(tt.want) || (len(got) > 0 && !reflect.DeepEqual(got, tt.want)) {
			t.Errorf("%s: card_kinds = %q, want %q", tt.list, got, tt.want)
		}
	}
}

func TestCardKindsValidatedWithoutProvider(t *testing.T) {
	t.Parallel()
	_, err := loadCardKinds(t, "task_manager:\n  provider: none\n  card_kinds: [task]\n")
	if err == nil || !strings.Contains(err.Error(), "task_manager.card_kinds: task needs milestone to be listed too") {
		t.Errorf("err = %v, want the parent message", err)
	}
}

func TestJiraDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	j := l.Config.TaskManager.Jira
	if j.BaseURL != "" || j.ProjectKey != "" {
		t.Errorf("base_url = %q, project_key = %q, want both empty", j.BaseURL, j.ProjectKey)
	}
	if j.EmailEnv != "RALPH_JIRA_EMAIL" || j.TokenEnv != "RALPH_JIRA_TOKEN" {
		t.Errorf("env names = %q, %q", j.EmailEnv, j.TokenEnv)
	}
	if want := (JiraIssueTypes{Initiative: "Epic", Milestone: "Task", Task: "Sub-task"}); j.IssueTypes != want {
		t.Errorf("issue types = %+v, want %+v", j.IssueTypes, want)
	}
	if j.Labels == nil || len(j.Labels) != 0 {
		t.Errorf("labels = %#v, want an empty list", j.Labels)
	}
}

func TestJiraValidation(t *testing.T) {
	t.Parallel()
	const valid = "  provider: jira\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: PROJ\n"
	if _, err := loadCardKinds(t, "task_manager:\n"+valid+"    labels: [ralph, team-x]\n"); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"empty base_url", "task_manager:\n  provider: jira\n  jira:\n    project_key: PROJ\n", []string{"task_manager.jira.base_url"}},
		{"ftp base_url", "task_manager:\n  provider: jira\n  jira:\n    base_url: ftp://example.com\n    project_key: PROJ\n", []string{"task_manager.jira.base_url"}},
		{"no host", "task_manager:\n  provider: jira\n  jira:\n    base_url: https://\n    project_key: PROJ\n", []string{"task_manager.jira.base_url"}},
		{"no scheme", "task_manager:\n  provider: jira\n  jira:\n    base_url: example.atlassian.net\n    project_key: PROJ\n", []string{"task_manager.jira.base_url"}},
		{"blank project_key", "task_manager:\n  provider: jira\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: \" \"\n", []string{"task_manager.jira.project_key"}},
		{"blank email_env", "task_manager:\n" + valid + "    email_env: \"\"\n", []string{"task_manager.jira.email_env"}},
		{"blank token_env", "task_manager:\n" + valid + "    token_env: \"\"\n", []string{"task_manager.jira.token_env"}},
		{"blank initiative type", "task_manager:\n" + valid + "    issue_types:\n      initiative: \"\"\n", []string{"task_manager.jira.issue_types.initiative"}},
		{"blank milestone type", "task_manager:\n" + valid + "    issue_types:\n      milestone: \"\"\n", []string{"task_manager.jira.issue_types.milestone"}},
		{"blank task type", "task_manager:\n" + valid + "    issue_types:\n      task: \"\"\n", []string{"task_manager.jira.issue_types.task"}},
		{"empty label", "task_manager:\n" + valid + "    labels: [\"\"]\n", []string{"task_manager.jira.labels"}},
		{"label with space", "task_manager:\n" + valid + "    labels: [\"a b\"]\n", []string{"task_manager.jira.labels", `"a b"`}},
		{"everything at once", "task_manager:\n  provider: jira\n  jira:\n    email_env: \"\"\n    token_env: \"\"\n    issue_types:\n      task: \"\"\n    labels: [\"a b\"]\n", []string{
			"task_manager.jira.base_url", "task_manager.jira.project_key", "task_manager.jira.email_env",
			"task_manager.jira.token_env", "task_manager.jira.issue_types.task", "task_manager.jira.labels",
		}},
	}
	for _, tt := range tests {
		_, err := loadCardKinds(t, tt.yaml)
		if err == nil {
			t.Errorf("%s: want an error", tt.name)
			continue
		}
		for _, want := range tt.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want one containing %q", tt.name, err, want)
			}
		}
	}
	if _, err := loadCardKinds(t, "task_manager:\n  provider: none\n  jira:\n    base_url: nonsense\n    token_env: \"\"\n    labels: [\"a b\"]\n"); err != nil {
		t.Errorf("provider none: jira settings were validated: %v", err)
	}
}

func loadStatusMap(t *testing.T, body string) (*Loaded, error) {
	t.Helper()
	return Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "task_manager:\n  provider: jira\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: PROJ\n"+body)})
}

func TestStatusMapDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	j := l.Config.TaskManager.Jira
	want := map[string][]string{"TODO": {"To Do"}, "IN_PROGRESS": {"In Progress"}, "DONE": {"Done"}}
	if !reflect.DeepEqual(j.StatusMap, want) {
		t.Errorf("status_map = %v, want %v", j.StatusMap, want)
	}
	if j.CanceledStatus != "" {
		t.Errorf("canceled_status = %q, want empty", j.CanceledStatus)
	}
}

func TestStatusMapMergesWithDefaults(t *testing.T) {
	t.Parallel()
	l, err := loadStatusMap(t, "    canceled_status: Cancelled\n    status_map:\n      BLOCKED: Blocked\n")
	if err != nil {
		t.Fatal(err)
	}
	j := l.Config.TaskManager.Jira
	want := map[string][]string{"TODO": {"To Do"}, "IN_PROGRESS": {"In Progress"}, "DONE": {"Done"}, "BLOCKED": {"Blocked"}}
	if !reflect.DeepEqual(j.StatusMap, want) {
		t.Errorf("status_map = %v, want %v", j.StatusMap, want)
	}
	if j.CanceledStatus != "Cancelled" {
		t.Errorf("canceled_status = %q", j.CanceledStatus)
	}

	l, err = loadStatusMap(t, "    status_map:\n      DONE: [In Review, Done]\n")
	if err != nil {
		t.Fatal(err)
	}
	want = map[string][]string{"TODO": {"To Do"}, "IN_PROGRESS": {"In Progress"}, "DONE": {"In Review", "Done"}}
	if got := l.Config.TaskManager.Jira.StatusMap; !reflect.DeepEqual(got, want) {
		t.Errorf("status_map = %v, want %v", got, want)
	}
}

func TestStatusMapBlankStopsMoves(t *testing.T) {
	t.Parallel()
	for _, v := range []string{`""`, "[]", `[""]`, `[" ", ""]`} {
		l, err := loadStatusMap(t, "    status_map:\n      TODO: "+v+"\n")
		if err != nil {
			t.Errorf("%s: %v", v, err)
			continue
		}
		for _, n := range l.Config.TaskManager.Jira.StatusMap["TODO"] {
			if strings.TrimSpace(n) != "" {
				t.Errorf("%s: TODO = %q, want blank", v, l.Config.TaskManager.Jira.StatusMap["TODO"])
			}
		}
		if got := l.Config.TaskManager.Jira.StatusMap["DONE"]; !reflect.DeepEqual(got, []string{"Done"}) {
			t.Errorf("%s: DONE = %q, want the default", v, got)
		}
	}
}

func TestStatusMapRefusesCancelledAndUnknownKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ body, want string }{
		{"      CANCELLED: Cancelled\n", "task_manager.jira.canceled_status"},
		{"      NOPE: Done\n", `"NOPE" is not a valid key`},
		{"      TODO: [To Do, \"\"]\n", "task_manager.jira.status_map.TODO: every status name must be non-empty"},
	} {
		_, err := loadStatusMap(t, "    status_map:\n"+tc.body)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want one containing %q", tc.body, err, tc.want)
		}
	}
}

func loadEstimate(t *testing.T, provider, body string) (*Loaded, error) {
	t.Helper()
	return Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "task_manager:\n  provider: "+provider+"\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: PROJ\n"+body)})
}

func TestOriginalEstimateDefaultsEmpty(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Config.TaskManager.Jira.OriginalEstimate; got != (JiraOriginalEstimate{}) {
		t.Errorf("original_estimate = %+v, want all empty", got)
	}
}

func TestOriginalEstimateValidation(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"5m", "2h", "1d 4h", "1w 2d 3h 4m"} {
		l, err := loadEstimate(t, "jira", "    original_estimate:\n      task: \""+ok+"\"\n")
		if err != nil {
			t.Errorf("%q: unexpected error: %v", ok, err)
			continue
		}
		if got := l.Config.TaskManager.Jira.OriginalEstimate.Task; got != ok {
			t.Errorf("task = %q, want %q", got, ok)
		}
	}
	for _, bad := range []string{"5", "1.5h", "1h30m", "5 m", "x"} {
		_, err := loadEstimate(t, "jira", "    original_estimate:\n      task: \""+bad+"\"\n")
		want := `task_manager.jira.original_estimate.task: "` + bad + `" is not a Jira duration such as 5m, 2h, or 1d 4h`
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want one containing %q", bad, err, want)
		}
	}
	_, err := loadEstimate(t, "jira", "    original_estimate:\n      initiative: x\n      milestone: 1.5h\n      task: \"5\"\n")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, kind := range []string{"initiative", "milestone", "task"} {
		if !strings.Contains(err.Error(), "task_manager.jira.original_estimate."+kind+":") {
			t.Errorf("err = %v, want it to name %s", err, kind)
		}
	}
	if _, err := loadEstimate(t, "none", "    original_estimate:\n      task: x\n"); err != nil {
		t.Errorf("provider none: estimates were validated: %v", err)
	}
}

func TestStoreIDNormalisedAndValidated(t *testing.T) {
	t.Parallel()
	l, err := loadCardKinds(t, "task_manager:\n  provider: none\n  store_id: \"  AB \"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Config.TaskManager.StoreID; got != "ab" {
		t.Errorf("store_id = %q, want ab", got)
	}
	for _, ok := range []string{`""`, "ab", "abcdef", "a1b2"} {
		if _, err := loadCardKinds(t, "task_manager:\n  provider: none\n  store_id: "+ok+"\n"); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"a", "abcdefg", "a-b"} {
		_, err := loadCardKinds(t, "task_manager:\n  provider: none\n  store_id: "+bad+"\n")
		if err == nil || !strings.Contains(err.Error(), "task_manager.store_id") {
			t.Errorf("%s: err = %v, want one naming task_manager.store_id", bad, err)
		}
	}
}

func TestAssignOnStartDefaultsFalse(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.TaskManager.Jira.AssignOnStart {
		t.Error("assign_on_start defaults to true, want false")
	}
}

func TestSprintDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := l.Config.TaskManager.Jira.Sprint, (JiraSprint{Board: 0, When: SprintWhenCreated}); got != want {
		t.Errorf("sprint = %+v, want %+v", got, want)
	}
}

func TestSprintValidation(t *testing.T) {
	t.Parallel()
	l, err := loadEstimate(t, "jira", "    sprint:\n      board: 12\n      when: started\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := l.Config.TaskManager.Jira.Sprint, (JiraSprint{Board: 12, When: SprintWhenStarted}); got != want {
		t.Errorf("sprint = %+v, want %+v", got, want)
	}
	for _, tt := range []struct{ name, body, want string }{
		{"negative board", "    sprint:\n      board: -1\n", "task_manager.jira.sprint.board: -1 is not valid"},
		{"unknown when with board off", "    sprint:\n      board: 0\n      when: later\n", `task_manager.jira.sprint.when: "later" is not valid`},
		{"empty when", "    sprint:\n      when: \"\"\n", "task_manager.jira.sprint.when:"},
	} {
		_, err := loadEstimate(t, "jira", tt.body)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want one containing %q", tt.name, err, tt.want)
		}
	}
	if _, err := loadEstimate(t, "none", "    sprint:\n      board: -1\n"); err != nil {
		t.Errorf("provider none: the sprint was validated: %v", err)
	}
}

func TestIssueTrackerDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	want := IssueTrackerConfig{Provider: IssueTrackerNone, Timeout: 30 * time.Second, WriteBack: true, GitHub: IssueTrackerGitHubConfig{TokenEnv: "RALPH_GITHUB_TOKEN"}}
	if !reflect.DeepEqual(l.Config.IssueTracker, want) {
		t.Errorf("defaults = %+v, want %+v", l.Config.IssueTracker, want)
	}
}

func TestIssueTrackerValidation(t *testing.T) {
	t.Parallel()
	load := func(yaml string) error {
		_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", yaml)})
		return err
	}
	tests := []struct {
		name, yaml, want string
	}{
		{"github with a token_env", "issue_tracker:\n  provider: github\n", ""},
		{"empty token_env", "issue_tracker:\n  provider: github\n  github:\n    token_env: \"\"\n", "issue_tracker.github.token_env"},
		{"unknown provider", "issue_tracker:\n  provider: x\n", `issue_tracker.provider: "x" is not valid; allowed values: none, github`},
		{"zero timeout", "issue_tracker:\n  timeout: 0s\n", "issue_tracker.timeout"},
		{"negative timeout", "issue_tracker:\n  timeout: -1s\n", "issue_tracker.timeout"},
		{"unknown key", "issue_tracker:\n  bogus: 1\n", "issue_tracker.bogus"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := load(tt.yaml)
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestWriteBackDefaultsTrue(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Config.IssueTracker.WriteBack {
		t.Error("write_back default = false, want true")
	}
}

func TestWritesBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		provider  string
		writeBack bool
		want      bool
	}{
		{"github on", IssueTrackerGitHub, true, true},
		{"github off", IssueTrackerGitHub, false, false},
		{"none on", IssueTrackerNone, true, false},
		{"none off", IssueTrackerNone, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := IssueTrackerConfig{Provider: tt.provider, WriteBack: tt.writeBack}
			if got := c.WritesBack(); got != tt.want {
				t.Errorf("WritesBack() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWriteBackFromFileAndEnvironment(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{ProjectFile: writeFile(t, t.TempDir(), "project.yaml", "issue_tracker:\n  write_back: false\n")})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.IssueTracker.WriteBack {
		t.Error("file: write_back = true, want false")
	}
	l, err = Load(Sources{Environ: []string{"RALPH_ISSUE_TRACKER__WRITE_BACK=false"}})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.IssueTracker.WriteBack {
		t.Error("environment: write_back = true, want false")
	}
}

func TestWriteBackRefusesNonBoolean(t *testing.T) {
	t.Parallel()
	_, err := Load(Sources{ProjectFile: writeFile(t, t.TempDir(), "project.yaml", "issue_tracker:\n  write_back: sometimes\n")})
	if err == nil || !strings.Contains(err.Error(), "write_back") {
		t.Errorf("err = %v, want one naming write_back", err)
	}
}
