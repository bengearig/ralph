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
	c := &Config{Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "loud", Format: "xml"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}}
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
	c := &Config{Git: GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", CommitTemplate: "{{.Task.ID}}", Remote: "origin", StaleBase: "refuse"}, Log: LogConfig{Level: "info", Format: "text"}, Embeddings: EmbeddingsConfig{Provider: "ollama", Timeout: time.Second, Ollama: OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text"}, Chunk: ChunkConfig{MaxChars: 2000, OverlapChars: 200}}, Search: SearchConfig{Limit: 10}, Harness: HarnessConfig{Default: "claude_code", ClaudeCode: ClaudeCodeConfig{Binary: "claude"}}, Loop: LoopConfig{MaxIterations: 50}, Init: InitConfig{Update: "auto"}, Import: ImportConfig{MaxFileBytes: 1048576}}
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
