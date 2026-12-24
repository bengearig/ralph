package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// PushResult is the outcome of Push.
type PushResult struct {
	// Pushed is false when the remote branch was already up to date.
	Pushed         bool
	Remote, Branch string
}

// Push pushes the local branch to the same-named branch on remote and sets it
// as the upstream, whichever branch is checked out. It never forces: a remote
// that has diverged fails with git's rejection as a *Error.
func (r Repo) Push(ctx context.Context, remote, branch string) (PushResult, error) {
	return r.push(ctx, nil, remote, branch)
}

// PushUnattended is Push for a run nobody watches: it never prompts for
// credentials.
func (r Repo) PushUnattended(ctx context.Context, remote, branch string) (PushResult, error) {
	return r.push(ctx, []string{"GIT_TERMINAL_PROMPT=0"}, remote, branch)
}

func (r Repo) push(ctx context.Context, env []string, remote, branch string) (PushResult, error) {
	if remote == "" {
		return PushResult{}, errors.New("git: push needs a remote")
	}
	if branch == "" {
		return PushResult{}, errors.New("git: push needs a branch")
	}
	ref := "refs/heads/" + branch
	args := []string{"push", "--porcelain", "--set-upstream", remote, ref + ":" + ref}
	out, err := r.runInputEnv(ctx, nil, env, args...)
	if err != nil {
		// --porcelain puts why a ref was refused on stdout, not stderr.
		var ge *Error
		if errors.As(err, &ge) {
			for _, line := range strings.Split(out, "\n") {
				if status, ok := strings.CutPrefix(line, "!\t"); ok {
					ge.Msg += "\n" + redactURLs(strings.ReplaceAll(status, "\t", " "))
				}
			}
		}
		return PushResult{}, err
	}
	res := PushResult{Remote: remote, Branch: branch}
	found := false
	for _, line := range strings.Split(out, "\n") {
		// Ref lines are "<flag>\t<from>:<to>\t<summary>"; the flag may be a space.
		parts := strings.Split(line, "\t")
		if len(parts) < 3 || len(parts[0]) != 1 || !strings.Contains(parts[1], ":") {
			continue
		}
		switch parts[0][0] {
		case '=':
			found = true
		case ' ', '*':
			found, res.Pushed = true, true
		default:
			return PushResult{}, &Error{Args: args, Msg: "unexpected push status: " + redactURLs(strings.TrimSpace(line)), Err: errors.New("unexpected push status")}
		}
	}
	if !found {
		return PushResult{}, &Error{Args: args, Msg: "unrecognized push output: " + redactURLs(strings.TrimSpace(out)), Err: errors.New("unrecognized push output")}
	}
	return res, nil
}

// PushedTo reports whether the local branch was pushed to, or set to track, the
// same-named branch on remote.
func (r Repo) PushedTo(ctx context.Context, remote, branch string) (bool, error) {
	for key, want := range map[string]string{"remote": remote, "merge": "refs/heads/" + branch} {
		got, err := r.run(ctx, "config", "--get", "branch."+branch+"."+key)
		if err != nil {
			if exitCode(err) == 1 {
				return false, nil
			}
			return false, err
		}
		if got != want {
			return false, nil
		}
	}
	return true, nil
}

// RemoteHasBranch asks the remote whether it has the branch. Like FetchBranch
// it never prompts for credentials.
func (r Repo) RemoteHasBranch(ctx context.Context, remote, branch string) (bool, error) {
	ref := "refs/heads/" + branch
	out, err := r.runInputEnv(ctx, nil, []string{"GIT_TERMINAL_PROMPT=0"}, "ls-remote", "--heads", "--", remote, ref)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if _, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return true, nil
		}
	}
	return false, nil
}

// FetchBranch updates refs/remotes/<remote>/<branch> from the remote and
// nothing else: no other remote-tracking branch, tag, local branch, HEAD,
// index, or work tree. It never prompts for credentials and has no deadline
// beyond ctx. A remote that is unknown, unreachable, or lacks the branch fails
// with git's *Error.
func (r Repo) FetchBranch(ctx context.Context, remote, branch string) error {
	if remote == "" {
		return errors.New("git: fetch needs a remote")
	}
	if branch == "" {
		return errors.New("git: fetch needs a branch")
	}
	refspec := "+refs/heads/" + branch + ":refs/remotes/" + remote + "/" + branch
	_, err := r.runInputEnv(ctx, nil, []string{"GIT_TERMINAL_PROMPT=0"}, "fetch", "--quiet", "--no-tags", "--", remote, refspec)
	return err
}

// ErrNoRemote is returned by RemoteURL for a remote that is unknown or has no URL.
var ErrNoRemote = errors.New("no such remote")

// RemoteURL returns the URL git fetches the remote from, with url.*.insteadOf
// settings applied.
func (r Repo) RemoteURL(ctx context.Context, remote string) (string, error) {
	out, err := r.runInputEnv(ctx, nil, []string{"LC_ALL=C"}, "remote", "get-url", "--", remote)
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && (exitCode(err) == 2 || strings.Contains(ge.Msg, "No such remote")) {
			return "", fmt.Errorf("%w: %s", ErrNoRemote, remote)
		}
		return "", err
	}
	// A remote without a URL is answered with its own name.
	if url := strings.TrimSpace(out); url != remote {
		return url, nil
	}
	return "", fmt.Errorf("%w: %s", ErrNoRemote, remote)
}

// RemoteHead returns the branch the remote's HEAD pointed at when git last
// recorded it, or "" when it has not. It asks the remote nothing.
func (r Repo) RemoteHead(ctx context.Context, remote string) (string, error) {
	prefix := "refs/remotes/" + remote + "/"
	out, err := r.run(ctx, "symbolic-ref", "--quiet", prefix+"HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	branch, ok := strings.CutPrefix(out, prefix)
	if !ok {
		return "", nil
	}
	return branch, nil
}

// BaseState is how a local branch relates to its remote-tracking branch.
type BaseState string

const (
	BaseCurrent  BaseState = "current"
	BaseBehind   BaseState = "behind"
	BaseAhead    BaseState = "ahead"
	BaseDiverged BaseState = "diverged"
)

// BaseStatus is the result of CompareBase.
type BaseStatus struct {
	State BaseState
	// Local and Remote are full commit hashes.
	Local, Remote string
	// Behind is the number of commits the remote has that the local branch
	// lacks; Ahead is the number the local branch has beyond the remote.
	Behind, Ahead int
}

// ErrNoLocalBase is returned by CompareBase when the local branch is missing.
var ErrNoLocalBase = errors.New("local branch does not exist")

// CompareBase compares refs/heads/<branch> with refs/remotes/<remote>/<branch>
// without fetching.
func (r Repo) CompareBase(ctx context.Context, remote, branch string) (BaseStatus, error) {
	localRef := "refs/heads/" + branch
	remoteRef := "refs/remotes/" + remote + "/" + branch
	ok, err := r.RefExists(ctx, localRef)
	if err != nil {
		return BaseStatus{}, err
	}
	if !ok {
		return BaseStatus{}, fmt.Errorf("%w: %s", ErrNoLocalBase, localRef)
	}
	ok, err = r.RefExists(ctx, remoteRef)
	if err != nil {
		return BaseStatus{}, err
	}
	if !ok {
		return BaseStatus{}, fmt.Errorf("git: %s does not exist; the remote branch was never fetched", remoteRef)
	}
	local, err := r.RevParse(ctx, localRef)
	if err != nil {
		return BaseStatus{}, err
	}
	remoteHash, err := r.RevParse(ctx, remoteRef)
	if err != nil {
		return BaseStatus{}, err
	}
	out, err := r.run(ctx, "rev-list", "--left-right", "--count", local+"..."+remoteHash)
	if err != nil {
		return BaseStatus{}, err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return BaseStatus{}, fmt.Errorf("git: unexpected rev-list output %q", out)
	}
	st := BaseStatus{Local: local, Remote: remoteHash}
	if st.Ahead, err = strconv.Atoi(fields[0]); err != nil {
		return BaseStatus{}, fmt.Errorf("git: unexpected rev-list output %q", out)
	}
	if st.Behind, err = strconv.Atoi(fields[1]); err != nil {
		return BaseStatus{}, fmt.Errorf("git: unexpected rev-list output %q", out)
	}
	switch {
	case st.Ahead == 0 && st.Behind == 0:
		st.State = BaseCurrent
	case st.Ahead == 0:
		st.State = BaseBehind
	case st.Behind == 0:
		st.State = BaseAhead
	default:
		st.State = BaseDiverged
	}
	return st, nil
}

// FastForwardBranch fast-forwards the local branch to the already fetched
// refs/remotes/<remote>/<branch>. It never creates a merge commit, rewrites
// history, or switches branches; a branch that is current or ahead is left as
// it is, and a diverged one fails. The checked-out branch needs a clean work
// tree outside Exclude.
func (r Repo) FastForwardBranch(ctx context.Context, remote, branch string) error {
	remoteRef := "refs/remotes/" + remote + "/" + branch
	ok, err := r.BranchExists(ctx, branch)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: local branch %s does not exist", branch)
	}
	if ok, err = r.RefExists(ctx, remoteRef); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: %s does not exist; the remote branch was never fetched", remoteRef)
	}
	st, err := r.CompareBase(ctx, remote, branch)
	if err != nil {
		return err
	}
	switch st.State {
	case BaseCurrent, BaseAhead:
		return nil
	case BaseDiverged:
		return fmt.Errorf("git: %s and %s/%s have diverged (%d ahead, %d behind)", branch, remote, branch, st.Ahead, st.Behind)
	}
	return r.FastForwardFrom(ctx, branch, remoteRef)
}

// FastForwardFrom fast-forwards the local branch to the local ref source, on
// the terms of FastForwardBranch.
func (r Repo) FastForwardFrom(ctx context.Context, branch, source string) error {
	behind, checkedOut, err := r.fastForwardState(ctx, branch, source)
	if err != nil || !behind {
		return err
	}
	if checkedOut {
		return r.MergeFFOnly(ctx, source)
	}
	_, err = r.run(ctx, fetchLocalArgs(branch, source)...)
	return err
}

// CheckFastForwardFrom returns the error FastForwardFrom would refuse with,
// changing nothing.
func (r Repo) CheckFastForwardFrom(ctx context.Context, branch, source string) error {
	_, _, err := r.fastForwardState(ctx, branch, source)
	return err
}

func fetchLocalArgs(branch, source string) []string {
	return []string{"fetch", "--quiet", ".", source + ":refs/heads/" + branch}
}

// fastForwardState reports whether source has commits to bring to branch and
// whether branch is checked out here, failing when it cannot be
// fast-forwarded.
func (r Repo) fastForwardState(ctx context.Context, branch, source string) (behind, checkedOut bool, err error) {
	ref := "refs/heads/" + branch
	current, err := r.IsAncestor(ctx, source, ref)
	if err != nil || current {
		return false, false, err
	}
	ok, err := r.IsAncestor(ctx, ref, source)
	if err != nil {
		return false, false, err
	}
	if !ok {
		return false, false, fmt.Errorf("git: %s and %s have diverged", branch, source)
	}
	head, err := r.CurrentBranch(ctx)
	if err != nil {
		return false, false, err
	}
	if head == branch {
		dirty, err := r.Dirty(ctx)
		if err != nil {
			return false, false, err
		}
		if len(dirty) > 0 {
			return false, false, fmt.Errorf("git: %s is checked out with uncommitted changes: %s", branch, strings.Join(dirty, ", "))
		}
		return true, true, nil
	}
	// Older git versions let fetch move a branch checked out in another work tree.
	trees, err := r.runRaw(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return false, false, err
	}
	for _, line := range strings.Split(trees, "\n") {
		if strings.TrimSpace(line) == "branch "+ref {
			return false, false, &Error{Args: fetchLocalArgs(branch, source), Msg: "refusing to fetch into branch " + branch + " checked out in another work tree", Err: errors.New("branch checked out in another work tree")}
		}
	}
	return true, false, nil
}
