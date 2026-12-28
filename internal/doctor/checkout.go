package doctor

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

const (
	checkProjectDirectory = "project.directory"
	checkProjectConfig    = "project.config"
	checkGitVersion       = "git.version"
	checkGitRepository    = "git.repository"
	checkGitIdentity      = "git.identity"
)

// Checkout is what the checks of a project's checkout read.
type Checkout struct {
	// ProjectDir finds the project directory; an error wrapping
	// store.ErrNotFound means there is none.
	ProjectDir func() (string, error)
	// LoadConfig loads and validates the configuration of the project in dir.
	LoadConfig func(dir string) error
	Git        Git
}

// Specs returns the checks of the checkout. They share what they find, so they
// are good for one run.
func (c Checkout) Specs() []Spec {
	var (
		dir     string
		gitRuns bool
		repo    git.Repo
	)
	return []Spec{
		{ID: checkProjectDirectory, Run: func(context.Context) Finding {
			found, err := c.ProjectDir()
			switch {
			case errors.Is(err, store.ErrNotFound):
				return failure(err.Error(), fmt.Sprintf("run %q", names.Binary+" init"))
			case err != nil:
				return failure(err.Error(), "name an existing directory with --project-dir")
			}
			dir = found
			return ok(dir)
		}},
		{ID: checkProjectConfig, Needs: []string{checkProjectDirectory}, Run: func(context.Context) Finding {
			if err := c.LoadConfig(dir); err != nil {
				return failure(err.Error(), fmt.Sprintf("edit the file, %s* variable or flag that sets what the message names",
					config.EnvPrefix))
			}
			return ok("configuration loads")
		}},
		{ID: checkGitVersion, Run: func(ctx context.Context) Finding {
			out, err := c.Git(ctx, "", "--version")
			if err != nil {
				return failure(err.Error(), "install git and put it on PATH")
			}
			gitRuns = true
			return gitVersion(out)
		}},
		{ID: checkGitRepository, Needs: []string{checkProjectDirectory}, Run: func(ctx context.Context) Finding {
			// An old git still answers, so only one that does not run skips this.
			if !gitRuns {
				return needs(checkGitVersion)
			}
			r, err := git.Open(ctx, dir)
			switch {
			case errors.Is(err, git.ErrNotGitRepo):
				return failure(dir+" is not in a git work tree", fmt.Sprintf("run \"git init\" in %s", dir))
			case err != nil:
				return failure(err.Error(), "resolve the problem git reports")
			}
			repo = r
			return ok("work tree " + repo.Dir)
		}},
		{ID: checkGitIdentity, Needs: []string{checkGitRepository}, Run: func(ctx context.Context) Finding {
			if _, err := c.Git(ctx, repo.Dir, "var", "GIT_COMMITTER_IDENT"); err != nil {
				return failure("git cannot tell who commits: "+fatalLine(err.Error()),
					`set user.name and user.email, for example with "git config --global user.name <name>" and "git config --global user.email <email>"`)
			}
			return ok("git has a committer identity")
		}},
	}
}
