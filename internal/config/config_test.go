package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
)

func TestValidateReportsEveryProblem(t *testing.T) {
	t.Parallel()
	c := &Config{Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "loud", Format: "xml"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}, UI: UIConfig{Progress: UIProgressAuto}, PR: PRConfig{Timeout: time.Second, BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic}}}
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
	c := &Config{Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "info", Format: "text"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}, UI: UIConfig{Progress: UIProgressAuto}, PR: PRConfig{Timeout: time.Second, BitbucketCloud: BitbucketCloudConfig{Auth: BitbucketAuthBasic}}}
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
