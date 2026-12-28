package doctor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// The loop commits with "git commit --trailer".
const minGitMajor, minGitMinor = 2, 32

var gitVersionLine = regexp.MustCompile(`^git version ((\d+)\.(\d+)\S*)`)

// Git runs git in dir, or in the working directory when dir is empty, and
// returns its standard output. The error carries git's standard error.
type Git func(ctx context.Context, dir string, args ...string) (string, error)

// ExecGit runs the git on PATH with environ, or with the process's environment
// when environ is nil.
func ExecGit(environ []string) Git {
	return func(ctx context.Context, dir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		env := environ
		if env == nil {
			env = os.Environ()
		}
		cmd.Env = append(append([]string{}, env...), "LC_ALL=C")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				err = errors.New(msg)
			}
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return stdout.String(), nil
	}
}

// gitVersion judges the output of "git --version".
func gitVersion(out string) Finding {
	out = strings.TrimSpace(out)
	upgrade := fmt.Sprintf("install git %d.%d or later and put it first on PATH", minGitMajor, minGitMinor)
	if m := gitVersionLine.FindStringSubmatch(out); m != nil {
		major, majorErr := strconv.Atoi(m[2])
		minor, minorErr := strconv.Atoi(m[3])
		if majorErr == nil && minorErr == nil {
			if major < minGitMajor || major == minGitMajor && minor < minGitMinor {
				return failure(fmt.Sprintf("git %s is older than %d.%d, which the loop needs", m[1], minGitMajor, minGitMinor), upgrade)
			}
			return ok("git " + m[1])
		}
	}
	return warning(fmt.Sprintf("cannot read the version of git from %q", out),
		fmt.Sprintf("make sure git is version %d.%d or later", minGitMajor, minGitMinor))
}

// fatalLine is the line of git's message that says what failed: the advice
// around it can be long.
func fatalLine(msg string) string {
	lines := strings.Split(msg, "\n")
	for _, l := range lines {
		if _, after, found := strings.Cut(l, "fatal: "); found {
			return after
		}
	}
	return strings.TrimSpace(msg)
}
