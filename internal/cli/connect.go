package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const fallbackBaseBranch = "main"

// cloneIgnoreLines keep what belongs to one clone out of git.
var cloneIgnoreLines = []string{
	"/" + names.ProjectDir + "/" + names.CloneIDFile,
	"/" + names.ProjectDir + "/" + names.UnreportedFile,
}

// connectOptions are the flags of connect.
type connectOptions struct {
	project, keyEnv, repoName, baseBranch string
	yes, force                            bool
}

// connection is what connect has established before it asks the server anything.
type connection struct {
	// join is set when a URL was given; otherwise the clone is already
	// configured and only approves what it has.
	join      bool
	dir       string
	cfg       *config.Config
	want      config.RemoteConfig
	approvals remote.Approvals

	file       []byte
	fileExists bool

	gitURL, repoName, baseBranch string
	// boundAs is the repository name the settings already give, or "".
	boundAs string
}

// connectReport is the outcome of connect.
type connectReport struct {
	URL           string    `json:"url"`
	KeyEnv        string    `json:"key_env"`
	Project       string    `json:"project"`
	Repository    string    `json:"repository"`
	Primary       bool      `json:"primary"`
	PushAfterTask bool      `json:"push_after_task"`
	LocalDatabase string    `json:"local_database,omitempty"`
	Files         []initRow `json:"files"`
}

func (b *builder) connectCommand() *cobra.Command {
	var opts connectOptions
	cmd := &cobra.Command{
		Use:   "connect [url]",
		Short: "Connect this clone to a project on a hosted " + names.Binary,
		Long: "Connects a git work tree to a project on a server run with `" + names.Binary + " serve`. The API key is\n" +
			"read from the environment variable --key-env names, RALPH_API_KEY unless set otherwise, and the key\n" +
			"itself is never written to a file. Before the key is sent anywhere you are asked to approve the URL\n" +
			"and variable for this machine.\n\n" +
			"With a URL, the clone's git remote (git.remote) is bound to the project as a repository, then the\n" +
			"remote.* settings are written to " + names.ProjectDir + "/config.yaml, the configured agent harness is wired in as\n" +
			"init does, and the files that belong to one clone are added to .gitignore. A repository the server\n" +
			"does not have yet is added, which needs a key with write access. Its name is that of the last part of\n" +
			"the remote's URL, and its base branch the one the remote's HEAD points at, or main. Settings that\n" +
			"differ from those already in config.yaml are refused without --force. The git remote's URL must not\n" +
			"carry credentials.\n\n" +
			"Without a URL, in a clone that is already configured, it approves the configured server on this\n" +
			"machine and checks it, writing only remote.repository when that is missing.\n\n" +
			"A local database is neither opened nor changed. To disconnect, remove the remote settings.",
		Example: "  " + names.Binary + " connect https://ralph.example.com --project recipes\n" +
			"  " + names.Binary + " connect",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.connect(cmd, args, opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.project, "project", "", "slug of the project on the server")
	f.StringVar(&opts.keyEnv, "key-env", "", "environment variable holding the API key (default: remote.key_env)")
	f.StringVar(&opts.repoName, "repo-name", "", "name of this clone's repository in the project")
	f.StringVar(&opts.baseBranch, "base-branch", "", "base branch of the repository, if it is added")
	f.BoolVar(&opts.yes, "yes", false, "approve the server and key variable without asking")
	f.BoolVar(&opts.force, "force", false, "replace different remote settings in config.yaml")
	return cmd
}

func (b *builder) connect(cmd *cobra.Command, args []string, o connectOptions) error {
	ctx := cmd.Context()
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	c, err := b.prepareConnect(cmd, args, o)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(b.rt.Err, "Server:       %s\nKey variable: %s\n", c.want.URL, c.want.KeyEnv); err != nil {
		return err
	}
	if err := confirm(b.rt, "Send the API key in "+c.want.KeyEnv+" to this server?", o.yes); err != nil {
		return err
	}
	project, repository, err := b.bindClone(ctx, c, o)
	if err != nil {
		return err
	}
	rows, err := saveConnection(c, repository.Name)
	if err != nil {
		return err
	}
	b.warnOverridden(cmd, c, repository.Name)

	report := connectReport{
		URL: c.want.URL, KeyEnv: c.want.KeyEnv, Project: project.Slug, Repository: repository.Name,
		Primary: repository.Primary, PushAfterTask: c.want.PushAfterTask, LocalDatabase: localDatabase(c.dir, c.cfg),
		Files: rows,
	}
	if asJSON {
		return writeJSON(b.rt.Out, report)
	}
	return writeConnectReport(b, report)
}

// prepareConnect does every check that needs no server, writing nothing.
func (b *builder) prepareConnect(cmd *cobra.Command, args []string, o connectOptions) (*connection, error) {
	flags := cmd.Flags()
	c := &connection{join: len(args) == 1}
	if err := checkConnectFlags(cmd, c.join, o); err != nil {
		return nil, err
	}
	flagDir, err := flags.GetString("project-dir")
	if err != nil {
		return nil, err
	}
	dir, repo, err := connectDir(cmd.Context(), b.rt, flagDir)
	if err != nil {
		return nil, err
	}
	c.dir = dir
	loaded, err := loadConfig(b.rt, dir, flags)
	if err != nil {
		return nil, err
	}
	c.cfg = loaded.Config

	path := config.ProjectPath(dir)
	c.file, err = os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.file = config.Template()
	case err != nil:
		return nil, err
	default:
		c.fileExists = true
	}
	current, err := config.FileRemote(c.file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	c.want = c.cfg.Remote
	switch {
	case c.join:
		c.want.URL, c.want.Project = args[0], o.project
		if flags.Changed("key-env") {
			c.want.KeyEnv = o.keyEnv
		} else if v := current["key_env"]; v != "" {
			c.want.KeyEnv = v
		}
		c.want.Repository = current["repository"]
		c.boundAs = current["repository"]
	case c.want.URL == "":
		return nil, fmt.Errorf("%w: this clone is not connected; pass the server's URL and --project", domain.ErrInvalid)
	default:
		c.boundAs = c.want.Repository
	}
	if err := c.want.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalid, err)
	}
	if c.join && !o.force {
		if err := refuseReplacing(current, c.want, o.repoName); err != nil {
			return nil, err
		}
	}

	if err := c.readGit(cmd.Context(), repo, o); err != nil {
		return nil, err
	}

	if b.rt.ConfigDir == nil {
		return nil, errors.New("no user config directory to keep the approval in")
	}
	configDir, err := b.rt.ConfigDir()
	if err != nil {
		return nil, fmt.Errorf("locating user config directory: %w", err)
	}
	c.approvals = remote.NewApprovals(configDir)

	// The files are tried now, so that one that cannot be written stops
	// connect before the server has changed.
	settings := c.settings(c.repoName)
	edited, err := config.SetRemote(c.file, settings)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.checkIgnored(c.writes(settings, edited)); err != nil {
		return nil, err
	}
	if c.join {
		if _, err := installClone(c.dir, c.cfg, true); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func checkConnectFlags(cmd *cobra.Command, join bool, o connectOptions) error {
	flags := cmd.Flags()
	if !join {
		for _, name := range []string{"project", "key-env", "repo-name", "base-branch", "force"} {
			if flags.Changed(name) {
				return fmt.Errorf("%w: --%s needs the server's URL", domain.ErrInvalid, name)
			}
		}
		return nil
	}
	if o.project == "" {
		return fmt.Errorf("%w: --project is required with a server URL", domain.ErrInvalid)
	}
	for name, value := range map[string]string{"repo-name": o.repoName, "base-branch": o.baseBranch} {
		if flags.Changed(name) && strings.TrimSpace(value) == "" {
			return fmt.Errorf("%w: --%s must not be blank", domain.ErrInvalid, name)
		}
	}
	// It would be printed and written to a file that is committed.
	if apikey.Redact(o.keyEnv) != o.keyEnv {
		return fmt.Errorf("%w: --key-env takes the name of an environment variable, not a key", domain.ErrInvalid)
	}
	return nil
}

// connectDir returns the directory connect works in and its work tree: the
// nearest project directory inside the tree, else the given directory, else
// the tree's root.
func connectDir(ctx context.Context, rt Runtime, flagDir string) (string, git.Repo, error) {
	start := flagDir
	if start == "" {
		start = rt.WorkDir
	}
	start, err := filepath.Abs(start)
	if err != nil {
		return "", git.Repo{}, err
	}
	if info, err := os.Stat(start); err != nil {
		return "", git.Repo{}, fmt.Errorf("project directory: %w", err)
	} else if !info.IsDir() {
		return "", git.Repo{}, fmt.Errorf("project directory %s is not a directory", start)
	}
	repo, err := git.Open(ctx, start)
	if errors.Is(err, git.ErrNotGitRepo) {
		return "", git.Repo{}, fmt.Errorf("connect needs a git work tree: %w", err)
	}
	if err != nil {
		return "", git.Repo{}, err
	}
	found, err := findProjectDir(rt, flagDir)
	switch {
	case err == nil:
		resolved, err := filepath.EvalSymlinks(found)
		if err != nil {
			return "", git.Repo{}, err
		}
		if rel, err := filepath.Rel(repo.Dir, resolved); err == nil && filepath.IsLocal(rel) {
			return found, repo, nil
		}
	case !errors.Is(err, store.ErrNotFound):
		return "", git.Repo{}, err
	}
	if flagDir != "" {
		return start, repo, nil
	}
	return repo.Dir, repo, nil
}

// refuseReplacing refuses to change a remote setting the config file holds.
func refuseReplacing(current map[string]string, want config.RemoteConfig, repoName string) error {
	var differ []string
	for _, s := range []config.Setting{
		{Key: "url", Value: want.URL},
		{Key: "project", Value: want.Project},
		{Key: "key_env", Value: want.KeyEnv},
		{Key: "repository", Value: strings.TrimSpace(repoName)},
	} {
		have := current[s.Key]
		if have == "" || s.Value == "" || have == s.Value {
			continue
		}
		if s.Key == "url" && strings.TrimRight(have, "/") == strings.TrimRight(s.Value, "/") {
			continue
		}
		differ = append(differ, "remote."+s.Key)
	}
	if len(differ) == 0 {
		return nil
	}
	return fmt.Errorf("%w: the config file already sets a different %s; pass --force to replace it",
		domain.ErrInvalid, strings.Join(differ, ", "))
}

// readGit takes the repository's URL, name and base branch from the clone. No
// error repeats the URL.
func (c *connection) readGit(ctx context.Context, repo git.Repo, o connectOptions) error {
	name := c.cfg.Git.Remote
	url, err := repo.RemoteURL(ctx, name)
	if errors.Is(err, git.ErrNoRemote) {
		return fmt.Errorf("%w: git remote %q (git.remote) has no URL; add it with `git remote add %s <url>`",
			domain.ErrInvalid, name, name)
	}
	if err != nil {
		return err
	}
	if pr.CarriesCredentials(url) {
		return fmt.Errorf("%w: the URL of git remote %q carries credentials, a query or a fragment, which are never sent to a server; "+
			"take them out with `git remote set-url %s <url>`, or out of the url.<base>.insteadOf setting that adds them, "+
			"and use ssh or a credential helper", domain.ErrInvalid, name, name)
	}
	_, segments, err := pr.ParseRemoteURL(url)
	if err != nil {
		return fmt.Errorf("%w: the URL of git remote %q is not an http, https, ssh or user@host:path URL, which a server needs to tell repositories apart",
			domain.ErrInvalid, name)
	}
	c.gitURL = url
	c.repoName = strings.TrimSpace(o.repoName)
	if c.repoName == "" {
		c.repoName = c.boundAs
	}
	if c.repoName == "" {
		c.repoName = segments[len(segments)-1]
	}
	if c.baseBranch = strings.TrimSpace(o.baseBranch); c.baseBranch == "" {
		if c.baseBranch, err = repo.RemoteHead(ctx, name); err != nil {
			return err
		}
	}
	if c.baseBranch == "" {
		c.baseBranch = fallbackBaseBranch
	}
	return nil
}

// settings are what connect writes to the config file, given the repository's
// name.
func (c *connection) settings(repository string) []config.Setting {
	if c.join {
		return []config.Setting{
			{Key: "url", Value: c.want.URL},
			{Key: "project", Value: c.want.Project},
			{Key: "key_env", Value: c.want.KeyEnv},
			{Key: "repository", Value: repository},
		}
	}
	if c.want.Repository != "" {
		return nil
	}
	return []config.Setting{{Key: "repository", Value: repository}}
}

// writes reports whether the settings change the config file.
func (c *connection) writes(settings []config.Setting, edited []byte) bool {
	return len(settings) > 0 && (!c.fileExists || !bytes.Equal(edited, c.file))
}

// checkIgnored refuses to write a config file that init.ignore protects.
func (c *connection) checkIgnored(write bool) error {
	path := filepath.ToSlash(relPath(c.dir, config.ProjectPath(c.dir)))
	if write && slices.Contains(c.cfg.Init.Ignore, path) {
		return fmt.Errorf("%w: init.ignore lists %s, which connect has to write", domain.ErrInvalid, path)
	}
	return nil
}

// bindClone checks the server, the key and the project, then finds or adds the
// clone's repository there.
func (b *builder) bindClone(ctx context.Context, c *connection, o connectOptions) (service.ProjectView, service.RepositoryView, error) {
	var (
		noProject service.ProjectView
		none      service.RepositoryView
	)
	key, err := remote.ReadKey(c.want.KeyEnv, func(name string) (string, bool) { return lookupEnviron(b.rt.Environ, name) })
	if err != nil {
		return noProject, none, err
	}
	client, err := remote.New(remote.Options{
		URL: c.want.URL, Project: c.want.Project, Key: key, Version: b.buildVersion, Timeout: c.want.Timeout,
	})
	if err != nil {
		return noProject, none, err
	}
	project, err := client.GetProject(ctx)
	if err != nil {
		return noProject, none, err
	}
	repository, _, err := client.BindRepository(ctx, service.BindInput{
		Name: c.repoName, RemoteURL: c.gitURL, BaseBranch: c.baseBranch,
	})
	rename := fmt.Sprintf("run `%s connect <url> --project <slug> --repo-name <name> --force`", names.Binary)
	switch {
	case errors.Is(err, store.ErrConflict) && c.boundAs == "":
		return noProject, none, fmt.Errorf("%w; pass --repo-name with another name", err)
	case errors.Is(err, store.ErrConflict):
		return noProject, none, fmt.Errorf("%w; %s", err, rename)
	case err != nil:
		return noProject, none, err
	}
	if c.boundAs != "" && repository.Name != c.boundAs && !o.force {
		return noProject, none, fmt.Errorf("%w: the server knows this clone's git remote as repository %q, but remote.repository is %q; "+
			"run `%s connect <url> --project <slug> --repo-name %s --force`",
			domain.ErrInvalid, repository.Name, c.boundAs, names.Binary, repository.Name)
	}
	if asked := strings.TrimSpace(o.repoName); asked != "" && repository.Name != asked {
		_, _ = fmt.Fprintf(b.rt.Err, "%s: the server already knows this git remote as repository %q, so %q was not added\n",
			names.Binary, repository.Name, asked)
	}
	return project, repository, nil
}

// installClone creates the project directory, ignores the clone's own files
// and wires in the harness.
func installClone(dir string, cfg *config.Config, dryRun bool) ([]initRow, error) {
	action, err := initDir(filepath.Join(dir, names.ProjectDir), dryRun)
	if err != nil {
		return nil, err
	}
	rows := []initRow{{Path: names.ProjectDir + "/", Action: action}}

	giRow := initRow{Path: ".gitignore", Action: actionUnchanged}
	if slices.Contains(cfg.Init.Ignore, giRow.Path) {
		giRow.Note = ignoredNote
	} else if giRow.Action, err = initGitignore(filepath.Join(dir, giRow.Path), dryRun, cloneIgnoreLines...); err != nil {
		return nil, err
	}
	rows = append(rows, giRow)

	inst, err := harness.NewInstaller(cfg.Harness.Default, cfg)
	if err != nil {
		return nil, err
	}
	changes, err := inst.Install(dir, harness.InstallOptions{DryRun: dryRun, KeepMCPCommand: true, Ignore: cfg.Init.Ignore})
	if err != nil {
		return nil, err
	}
	for _, ch := range changes {
		rows = append(rows, initRow{Path: ch.Path, Action: ch.Action, Note: ch.Note})
	}
	return rows, nil
}

// saveConnection writes the settings and records the approval. When the
// approval cannot be recorded the config file is put back.
func saveConnection(c *connection, repository string) ([]initRow, error) {
	path := config.ProjectPath(c.dir)
	stateDir := filepath.Dir(path)
	_, err := os.Stat(stateDir)
	newStateDir := errors.Is(err, fs.ErrNotExist)

	settings := c.settings(repository)
	edited, err := config.SetRemote(c.file, settings)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	write := c.writes(settings, edited)
	if err := c.checkIgnored(write); err != nil {
		return nil, err
	}
	rows := []initRow{}
	if c.join {
		if rows, err = installClone(c.dir, c.cfg, false); err != nil {
			return nil, err
		}
	}
	row := initRow{Path: relPath(c.dir, path), Action: actionUnchanged}
	if write {
		row.Action = actionUpdated
		if !c.fileExists {
			row.Action = actionCreated
		}
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, edited, 0o644); err != nil {
			return nil, err
		}
	}
	if err := c.approvals.Add(c.want.URL, c.want.KeyEnv); err != nil {
		if !write {
			return nil, err
		}
		var restore error
		if c.fileExists {
			restore = os.WriteFile(path, c.file, 0o644)
		} else {
			restore = os.Remove(path)
			if newStateDir {
				// Fails, leaving it, when something else is in it.
				_ = os.Remove(stateDir)
			}
		}
		return nil, errors.Join(err, restore)
	}
	if c.join || write {
		at := min(1, len(rows))
		rows = slices.Insert(rows, at, row)
	}
	return rows, nil
}

// warnOverridden says which written settings another layer replaces.
func (b *builder) warnOverridden(cmd *cobra.Command, c *connection, repository string) {
	loaded, err := loadConfig(b.rt, c.dir, cmd.Flags())
	if err != nil {
		_, _ = fmt.Fprintf(b.rt.Err, "%s: warning: the settings no longer load: %v\n", names.Binary, err)
		return
	}
	got := loaded.Config.Remote
	var overridden []string
	for _, s := range []struct{ key, got, want string }{
		{"remote.url", got.URL, c.want.URL},
		{"remote.project", got.Project, c.want.Project},
		{"remote.key_env", got.KeyEnv, c.want.KeyEnv},
		{"remote.repository", got.Repository, repository},
	} {
		if s.got != s.want {
			overridden = append(overridden, s.key)
		}
	}
	if len(overridden) > 0 {
		_, _ = fmt.Fprintf(b.rt.Err, "%s: warning: the environment or another config file overrides %s, which later commands will use\n",
			names.Binary, strings.Join(overridden, ", "))
	}
}

// localDatabase names the plan this checkout has of its own, or is empty when
// it has none.
func localDatabase(dir string, cfg *config.Config) string {
	if cfg.Storage.Driver == config.StorageDriverPostgres {
		if cfg.Storage.Postgres.Project == "" {
			return ""
		}
		return "the Postgres project " + cfg.Storage.Postgres.Project
	}
	path := config.StoragePath(dir, cfg)
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return relPath(dir, path)
}

func writeConnectReport(b *builder, r connectReport) error {
	if len(r.Files) > 0 {
		if err := writeInitRows(b.rt.Out, r.Files); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(b.rt.Out); err != nil {
			return err
		}
	}
	primary, push := "no", "no"
	if r.Primary {
		primary = "yes"
	}
	if r.PushAfterTask {
		push = "yes"
	}
	if err := writeKeyValues(b.rt.Out, []keyValue{
		{"Project", r.Project}, {"Repository", r.Repository}, {"Primary", primary}, {"Push after each task", push},
	}); err != nil {
		return err
	}
	if r.LocalDatabase == "" {
		return nil
	}
	_, err := fmt.Fprintf(b.rt.Out, "\nThe local database (%s) is left untouched and will not be used.\n", r.LocalDatabase)
	return err
}
