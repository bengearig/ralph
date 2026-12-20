package ci

import (
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/gitnaming"
)

func loadRepositoryConfig(t *testing.T) *config.Config {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(config.Sources{ProjectFile: config.ProjectPath(root), Environ: []string{}})
	if err != nil {
		t.Fatalf("loading the repository's project config: %v", err)
	}
	return l.Config
}

func TestRepositoryConfigLoads(t *testing.T) {
	t.Parallel()
	loadRepositoryConfig(t)
}

func TestRepositoryConfigValues(t *testing.T) {
	t.Parallel()
	cfg := loadRepositoryConfig(t)
	if cfg.PR.Provider != "github" {
		t.Errorf("pr.provider = %q, want github", cfg.PR.Provider)
	}
	if cfg.PR.Draft {
		t.Error("pr.draft = true, want false")
	}
	if cfg.PR.GitHub.TokenEnv != "RALPH_GITHUB_TOKEN_FOR_RALPH" {
		t.Errorf("pr.github.token_env = %q, want RALPH_GITHUB_TOKEN_FOR_RALPH", cfg.PR.GitHub.TokenEnv)
	}
	if !cfg.Git.CommitCardTrailer {
		t.Error("git.commit_card_trailer = false, want true")
	}
	task := gitnaming.TaskRef{ID: "T-12", Title: "Add the thing"}
	msg, err := gitnaming.CommitMessage(cfg.Git.CommitTemplate, task, gitnaming.Ref{}, gitnaming.Ref{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "T-12: Add the thing"; msg != want {
		t.Errorf("commit message = %q, want %q", msg, want)
	}
	milestone := gitnaming.Ref{ID: "M-7", Slug: "add-semantic-search", Title: "Add semantic search"}
	branch, err := gitnaming.BranchName(cfg.Git.BranchTemplate, gitnaming.Ref{}, milestone)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ralph/M-7-add-semantic-search"; branch != want {
		t.Errorf("branch name = %q, want %q", branch, want)
	}
}
