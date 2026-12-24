// Package git runs the git commands the loop needs.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

// Repo is a git work tree.
type Repo struct {
	// Dir is the work-tree root.
	Dir string
	// Exclude is a path, relative to Dir, that ralph never stages or counts
	// as a change: its own .ralph directory.
	Exclude string
}

// ErrNotGitRepo is wrapped by the error Open returns for a directory outside
// any git work tree.
var ErrNotGitRepo = errors.New("not in a git work tree")

// Open returns the work tree that contains projectDir. Exclude is the project
// directory's own state directory inside it.
func Open(ctx context.Context, projectDir string) (Repo, error) {
	args := []string{"-C", projectDir, "rev-parse", "--show-toplevel"}
	out, err := Repo{}.runInputEnv(ctx, nil, []string{"LC_ALL=C"}, args...)
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && (strings.Contains(ge.Msg, "not a git repository") || strings.Contains(ge.Msg, "must be run in a work tree")) {
			return Repo{}, fmt.Errorf("%s: %w", projectDir, errors.Join(ErrNotGitRepo, err))
		}
		return Repo{}, err
	}
	top, err := filepath.EvalSymlinks(strings.TrimSpace(out))
	if err != nil {
		return Repo{}, err
	}
	project, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return Repo{}, err
	}
	if project, err = filepath.Abs(project); err != nil {
		return Repo{}, err
	}
	rel, err := filepath.Rel(top, project)
	if err != nil {
		return Repo{}, err
	}
	return Repo{Dir: top, Exclude: filepath.ToSlash(filepath.Join(rel, names.ProjectDir))}, nil
}

// run executes git and returns trimmed stdout. Failures include git's stderr.
func (r Repo) run(ctx context.Context, args ...string) (string, error) {
	out, err := r.runRaw(ctx, args...)
	return strings.TrimSpace(out), err
}

// runRaw executes git and returns stdout unmodified.
func (r Repo) runRaw(ctx context.Context, args ...string) (string, error) {
	return r.runInput(ctx, nil, args...)
}

// runInput executes git with stdin and returns stdout unmodified.
func (r Repo) runInput(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	return r.runInputEnv(ctx, stdin, nil, args...)
}

// runInputEnv is runInput with extra KEY=value entries added to the inherited
// environment.
func (r Repo) runInputEnv(ctx context.Context, stdin io.Reader, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.Dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), &Error{Args: args, Msg: redactURLs(msg), Err: err}
	}
	return stdout.String(), nil
}

// Error is a failed git command.
type Error struct {
	Args []string
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	return redactURLs(fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), e.Msg))
}
func (e *Error) Unwrap() error { return e.Err }

var (
	urlUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s]*@`)
	urlQuery    = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s?'"]*)\?[^\s'"]*`)
)

// redactURLs hides the parts of the URLs in s that can carry a secret.
func redactURLs(s string) string {
	s = urlUserinfo.ReplaceAllString(s, "${1}[redacted]@")
	return urlQuery.ReplaceAllString(s, "${1}?[redacted]")
}

// exitCode returns the exit status of a failed git command, or -1.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (r Repo) pathspec() []string {
	ps := []string{"--", "."}
	if r.Exclude != "" {
		ps = append(ps, ":(exclude)"+r.Exclude)
	}
	return ps
}

// CurrentBranch returns the checked-out branch, or "" when HEAD is detached.
func (r Repo) CurrentBranch(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	return out, nil
}

// HeadState returns the checked-out branch, empty when HEAD is detached, and
// the full commit HEAD points to.
func (r Repo) HeadState(ctx context.Context) (branch, commit string, err error) {
	if branch, err = r.CurrentBranch(ctx); err != nil {
		return "", "", err
	}
	if commit, err = r.RevParse(ctx, "HEAD"); err != nil {
		return "", "", err
	}
	return branch, commit, nil
}

// MergeFFOnly fast-forwards the checked-out branch to ref, failing without
// changes when that would need a merge commit.
func (r Repo) MergeFFOnly(ctx context.Context, ref string) error {
	_, err := r.run(ctx, "merge", "--ff-only", "--quiet", ref)
	return err
}

// ResetHard moves the checked-out branch, the index, and the work tree to ref.
func (r Repo) ResetHard(ctx context.Context, ref string) error {
	_, err := r.run(ctx, "reset", "--hard", "--quiet", ref)
	return err
}

// DeleteBranch deletes a local branch with the safe delete, which refuses a
// branch that is not fully merged.
func (r Repo) DeleteBranch(ctx context.Context, name string) error {
	_, err := r.run(ctx, "branch", "-d", "--", name)
	return err
}

// DeleteBranchMergedInto deletes the local branch name once it is an ancestor
// of the local branch into, whatever is checked out: DeleteBranch judges against
// HEAD. A branch checked out in any work tree is still refused.
func (r Repo) DeleteBranchMergedInto(ctx context.Context, name, into string) error {
	if name == into {
		return fmt.Errorf("git: cannot delete %s as merged into itself", name)
	}
	ok, err := r.IsAncestor(ctx, "refs/heads/"+name, "refs/heads/"+into)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: branch %s is not fully merged into %s", name, into)
	}
	_, err = r.run(ctx, "branch", "-D", "--", name)
	return err
}

// RefExists reports whether ref resolves to a commit.
func (r Repo) RefExists(ctx context.Context, ref string) (bool, error) {
	_, err := r.run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// RevParse returns the full object name of the commit ref points to.
func (r Repo) RevParse(ctx context.Context, ref string) (string, error) {
	return r.run(ctx, "rev-parse", "--verify", ref+"^{commit}")
}

// MergeBase returns the full object name of a best common ancestor of a and
// b, or found=false when they share no history.
func (r Repo) MergeBase(ctx context.Context, a, b string) (hash string, found bool, err error) {
	out, err := r.run(ctx, "merge-base", a, b)
	if err != nil {
		if exitCode(err) == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return out, true, nil
}

// IsAncestor reports whether ancestor is reachable from descendant. A commit
// is an ancestor of itself.
func (r Repo) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	_, err := r.run(ctx, "merge-base", "--is-ancestor", ancestor, descendant)
	if err != nil {
		if exitCode(err) == 1 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CommitExists reports whether hash names a commit present in the object
// database. Missing objects and objects of another type yield false.
func (r Repo) CommitExists(ctx context.Context, hash string) (bool, error) {
	if strings.ContainsAny(hash, "\n\r") {
		return false, fmt.Errorf("git: invalid object name %q", hash)
	}
	// --batch-check reports a missing object on stdout, whereas cat-file -e
	// exits 128 for it, as it does for real failures.
	out, err := r.runInput(ctx, strings.NewReader(hash+"^{commit}\n"), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "commit", nil
}

// LogCommit is one commit listed by Log.
type LogCommit struct {
	Hash    string
	Subject string
	// Trailers maps each requested trailer key to its values in message
	// order. Keys without values are absent.
	Trailers map[string][]string
}

// Log lists the commits in rangeSpec, such as "base..tip", newest first, with
// the values of each trailer in trailerKeys.
func (r Repo) Log(ctx context.Context, rangeSpec string, trailerKeys ...string) ([]LogCommit, error) {
	format := "%H%x00%s"
	for _, k := range trailerKeys {
		if k == "" || strings.ContainsAny(k, ",():%\x00\n\r\t ") {
			return nil, fmt.Errorf("git: invalid trailer key %q", k)
		}
		// Unfolded values hold no newlines, so a newline separates them.
		format += "%x00%(trailers:key=" + k + ",valueonly,unfold,separator=%x0A)"
	}
	out, err := r.runRaw(ctx, "log", "-z", "--no-show-signature", "--no-color", "--format="+format, rangeSpec, "--")
	if err != nil {
		return nil, err
	}
	commits := []LogCommit{}
	fields := strings.Split(out, "\x00")
	// Each record is NUL-terminated, leaving one empty field at the end.
	fields = fields[:len(fields)-1]
	width := 2 + len(trailerKeys)
	if len(fields)%width != 0 {
		return nil, fmt.Errorf("git log %s: unexpected output: %d fields for %d per commit", rangeSpec, len(fields), width)
	}
	for i := 0; i < len(fields); i += width {
		c := LogCommit{Hash: fields[i], Subject: fields[i+1], Trailers: map[string][]string{}}
		for j, k := range trailerKeys {
			if v := fields[i+2+j]; v != "" {
				c.Trailers[k] = strings.Split(v, "\n")
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// CommitMessage is a commit's full message.
type CommitMessage struct {
	Hash string
	Text string
}

// Messages lists the messages of the commits in rangeSpec, newest first.
func (r Repo) Messages(ctx context.Context, rangeSpec string) ([]CommitMessage, error) {
	out, err := r.runRaw(ctx, "log", "-z", "--no-show-signature", "--no-color", "--format=%H%x00%B", rangeSpec, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	fields = fields[:len(fields)-1]
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("git log %s: unexpected output: %d fields for 2 per commit", rangeSpec, len(fields))
	}
	messages := make([]CommitMessage, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		messages = append(messages, CommitMessage{Hash: fields[i], Text: fields[i+1]})
	}
	return messages, nil
}

// PatchID returns the stable patch-id of the commit hash's change, or "" when
// its diff is empty, as for merges and empty commits.
func (r Repo) PatchID(ctx context.Context, hash string) (string, error) {
	diff, err := r.runRaw(ctx, "show", "--no-color", "--no-ext-diff", "--no-textconv", "--diff-merges=off", "--pretty=format:", hash, "--")
	if err != nil {
		return "", err
	}
	if diff == "" {
		return "", nil
	}
	out, err := r.runInput(ctx, strings.NewReader(diff), "patch-id", "--stable")
	if err != nil {
		return "", err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(out), " ")
	return id, nil
}

// BranchExists reports whether a local branch exists.
func (r Repo) BranchExists(ctx context.Context, name string) (bool, error) {
	return r.RefExists(ctx, "refs/heads/"+name)
}

// Dirty lists changed and untracked paths outside Exclude.
func (r Repo) Dirty(ctx context.Context) ([]string, error) {
	args := append([]string{"status", "--porcelain=v1", "-z", "--untracked-files=all"}, r.pathspec()...)
	out, err := r.runRaw(ctx, args...)
	if err != nil {
		return nil, err
	}
	var paths []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		paths = append(paths, e[3:])
		// Renames and copies are followed by their original path.
		if e[0] == 'R' || e[0] == 'C' {
			i++
		}
	}
	return paths, nil
}

// Switch checks out an existing branch.
func (r Repo) Switch(ctx context.Context, branch string) error {
	_, err := r.run(ctx, "switch", branch)
	return err
}

// SwitchDetached checks out commit with a detached HEAD.
func (r Repo) SwitchDetached(ctx context.Context, commit string) error {
	_, err := r.run(ctx, "switch", "--detach", commit)
	return err
}

// CreateBranch creates and checks out branch at start without tracking it,
// so a later push does not target start's upstream.
func (r Repo) CreateBranch(ctx context.Context, branch, start string) error {
	_, err := r.run(ctx, "switch", "--no-track", "-c", branch, start)
	return err
}

// AddBranch creates branch at start without checking it out or tracking start.
// It fails when the branch exists.
func (r Repo) AddBranch(ctx context.Context, branch, start string) error {
	_, err := r.run(ctx, "branch", "--no-track", "--", branch, start)
	return err
}

// CommitAll stages every change outside Exclude and commits it. It returns
// committed=false when there was nothing to commit, and otherwise the new
// commit's full object name. Each trailer, such as "Ralph-Task: T-1", is
// passed to git commit --trailer (git 2.32+). Commit hooks run.
func (r Repo) CommitAll(ctx context.Context, message string, trailers ...string) (hash string, committed bool, err error) {
	if _, err := r.run(ctx, append([]string{"add", "--all"}, r.pathspec()...)...); err != nil {
		return "", false, err
	}
	if _, err := r.run(ctx, "diff", "--cached", "--quiet"); err == nil {
		return "", false, nil
	} else if exitCode(err) != 1 {
		return "", false, err
	}
	args := []string{"commit", "--quiet", "-m", message}
	for _, t := range trailers {
		args = append(args, "--trailer", t)
	}
	if _, err := r.run(ctx, args...); err != nil {
		return "", false, err
	}
	hash, err = r.RevParse(ctx, "HEAD")
	return hash, err == nil, err
}

// TreeOf returns the object name of the tree of the commit ref points to.
func (r Repo) TreeOf(ctx context.Context, ref string) (string, error) {
	return r.run(ctx, "rev-parse", "--verify", ref+"^{tree}")
}

// WorkTree returns the tree CommitAll would commit now. It leaves the index and
// the work tree alone.
func (r Repo) WorkTree(ctx context.Context) (string, error) {
	index, err := r.run(ctx, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(r.Dir, index)
	}
	dir, err := os.MkdirTemp("", names.Binary+"-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	scratch := filepath.Join(dir, "index")
	if err := copyIndex(index, scratch); err != nil {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + scratch}
	if _, err := r.runInputEnv(ctx, nil, env, append([]string{"add", "--all"}, r.pathspec()...)...); err != nil {
		return "", err
	}
	out, err := r.runInputEnv(ctx, nil, env, "write-tree")
	return strings.TrimSpace(out), err
}

// copyIndex copies an index with its modification time, by which git tells the
// entries whose files it has to read again.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// Stash saves every change outside Exclude, including untracked files, as a
// stash entry with message. It returns false when there was nothing to save.
func (r Repo) Stash(ctx context.Context, message string) (bool, error) {
	dirty, err := r.Dirty(ctx)
	if err != nil || len(dirty) == 0 {
		return false, err
	}
	args := append([]string{"stash", "push", "--quiet", "--include-untracked", "-m", message}, r.pathspec()...)
	if _, err := r.run(ctx, args...); err != nil {
		return false, err
	}
	return true, nil
}
