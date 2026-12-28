package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/version"
)

const (
	checkServerAPIKey     = "server.api-key"
	checkServer           = "server.server"
	checkServerRepository = "server.repository"
	checkServerUnreported = "server.unreported"
)

// connection is what the checks of a connected clone read and share. Its
// requests to the server are GETs only.
type connection struct {
	dir       string
	cfg       *config.Config
	lookupEnv func(string) (string, bool)
	configDir func() (string, error)
	build     version.Info

	key string
	// client is nil until the server has answered with the project.
	client  *remote.Client
	project service.ProjectView
	// repository is the work tree's repository on the server, once matched.
	repository *service.RepositoryView
}

func connectFix() string { return fmt.Sprintf("run %q", names.Binary+" connect") }

func (c *connection) apiKey(context.Context) Finding {
	variable := c.cfg.Remote.KeyEnv
	// The setting may hold a key put there by mistake.
	broken := func(err error, fix string) Finding {
		return failure(apikey.Redact(err.Error()), apikey.Redact(fix))
	}
	if c.configDir == nil {
		return failure("no user config directory to read the approval from", "run ralph where there is a user config directory")
	}
	dir, err := c.configDir()
	if err != nil {
		return broken(fmt.Errorf("locating user config directory: %w", err), "resolve the problem the message names")
	}
	key, err := remote.APIKey(c.cfg.Remote, remote.NewApprovals(dir), c.lookupEnv)
	switch {
	case errors.Is(err, remote.ErrNotApproved):
		return broken(err, connectFix())
	case err != nil:
		return broken(err, fmt.Sprintf("set %s to an API key of the server", variable))
	}
	c.key = key
	return ok(apikey.Redact(fmt.Sprintf("environment variable %s is set and approved for %s", variable, c.cfg.Remote.URL)))
}

func (c *connection) server(ctx context.Context) Finding {
	if c.key == "" {
		return needs(checkServerAPIKey)
	}
	client, err := remote.New(remote.Options{
		URL: c.cfg.Remote.URL, Project: c.cfg.Remote.Project, Key: c.key, Version: c.build, Timeout: c.cfg.Remote.Timeout,
	})
	if err != nil {
		return failure(err.Error(), fmt.Sprintf("set %s to an API key of the server", c.cfg.Remote.KeyEnv))
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	project, err := client.GetProject(ctx)
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return failure(fmt.Sprintf("the server at %s did not answer within %s", c.cfg.Remote.URL, networkTimeout),
			"check that the server is running and that remote.url is its address")
	case err != nil:
		return failure(err.Error(), "do what the message says")
	}
	c.client, c.project = client, project
	if project.ArchivedAt != "" {
		unarchive := " project unarchive " + project.Slug
		return failure(fmt.Sprintf("project %s on the server at %s is archived", project.Slug, c.cfg.Remote.URL),
			fmt.Sprintf("have an admin run %q, or %q on the server",
				names.Binary+" remote"+unarchive, names.Binary+" server"+unarchive))
	}
	return ok(fmt.Sprintf("%s serves project %s", c.cfg.Remote.URL, project.Slug))
}

// matchRepository requires what the loop and "connect" do of remote.repository:
// that it is a repository of the project and the one the git remote names.
func (c *connection) matchRepository(ctx context.Context, repo git.Repo) Finding {
	if c.client == nil {
		return needs(checkServer)
	}
	if repo.Dir == "" {
		return needs(checkGitRepository)
	}
	name, remoteName := c.cfg.Remote.Repository, c.cfg.Git.Remote
	if name == "" {
		return failure("remote.repository is not set", connectFix())
	}
	repos := c.project.Repositories
	i := slices.IndexFunc(repos, func(r service.RepositoryView) bool { return r.Name == name })
	if i < 0 {
		return failure(fmt.Sprintf("remote.repository %q is not a repository of project %s on the server", name, c.project.Slug),
			connectFix())
	}
	cloneURL, err := repo.RemoteURL(ctx, remoteName)
	switch {
	case errors.Is(err, git.ErrNoRemote):
		return failure(fmt.Sprintf("there is no git remote %q to match with repository %q", remoteName, name),
			fmt.Sprintf("run %q, then %q", "git remote add "+remoteName+" <url>", names.Binary+" connect"))
	case err != nil:
		return failure(err.Error(), "resolve the problem git reports")
	}
	// Neither URL is shown, as one may carry credentials.
	if !pr.SameRepository(repos[i].RemoteURL, cloneURL) {
		message := fmt.Sprintf("git remote %q does not match the remote URL of repository %q on the server", remoteName, name)
		if j := slices.IndexFunc(repos, func(r service.RepositoryView) bool {
			return pr.SameRepository(r.RemoteURL, cloneURL)
		}); j >= 0 {
			message += fmt.Sprintf("; it matches repository %q", repos[j].Name)
		}
		return failure(message, connectFix())
	}
	c.repository = &repos[i]
	return ok(fmt.Sprintf("repository %s matches git remote %s", name, remoteName))
}

func (c *connection) unreported(context.Context) Finding {
	results, err := loop.Unreported(c.cfg, c.dir)
	if err != nil {
		return failure(err.Error(), "do what the message says")
	}
	if len(results) == 0 {
		return ok("no results wait to be reported")
	}
	var waiting, elsewhere, messages, fixes []string
	var run string
	for _, r := range results {
		if r.Elsewhere {
			elsewhere = append(elsewhere, r.Task)
			continue
		}
		waiting = append(waiting, r.Task)
		if run != "" {
			continue
		}
		run = names.Binary + " loop --milestone " + r.Milestone
		if r.OneOff {
			run = names.Binary + " loop --task " + r.Task
		}
	}
	if len(waiting) > 0 {
		messages = append(messages, "results not yet reported to the server, which the next loop run sends: "+
			strings.Join(waiting, ", "))
		fixes = append(fixes, fmt.Sprintf("run %q", run))
	}
	if len(elsewhere) > 0 {
		messages = append(messages, "results of a server or project this clone is not connected to, on which the next loop run stops: "+
			strings.Join(elsewhere, ", "))
		fixes = append(fixes, fmt.Sprintf("once their commits are accounted for, remove those entries from %s",
			filepath.Join(c.dir, names.ProjectDir, names.UnreportedFile)))
	}
	return warning(strings.Join(messages, "; "), strings.Join(fixes, "; "))
}

// deliveries reports the failed webhook deliveries, the one queue of the server
// that its API shows.
func (c *connection) deliveries(ctx context.Context) Finding {
	if c.client == nil {
		return needs(checkServer)
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	failed, err := c.client.ListWebhookDeliveries(ctx, "", true, listLimit)
	if err != nil {
		return unreadable(err)
	}
	if len(failed) == 0 {
		return ok("no failed webhook deliveries")
	}
	count := strconv.Itoa(len(failed))
	if len(failed) == listLimit {
		count += " or more"
	}
	newest := failed[0]
	return warning(
		fmt.Sprintf("%s failed webhook delivery(ies); newest failure, webhook %s: %s", count, newest.Webhook, newest.LastError),
		fmt.Sprintf("retry a delivery with POST %s/v1/projects/%s/webhooks/%s/deliveries/%d/retry, using a key with write access",
			strings.TrimRight(c.cfg.Remote.URL, "/"), url.PathEscape(c.cfg.Remote.Project), url.PathEscape(newest.Webhook),
			newest.EventID))
}
