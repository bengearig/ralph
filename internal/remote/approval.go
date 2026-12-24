package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
)

// ErrNotApproved marks a server and key variable this machine has not approved.
var ErrNotApproved = errors.New("not approved on this machine")

// errUntrusted marks an approvals file whose content is not to be believed.
var errUntrusted = errors.New("untrusted approvals file")

const maxApprovalsFile = 1 << 20

// Approvals is the machine's record of the servers, each with the variable
// holding its key, that a person has allowed a key to be sent to.
type Approvals struct{ configDir string }

// NewApprovals returns the record kept under the user config directory.
func NewApprovals(configDir string) Approvals { return Approvals{configDir: configDir} }

type approval struct {
	URL    string `json:"url"`
	KeyEnv string `json:"key_env"`
}

type approvalsFile struct {
	Approvals []approval `json:"approvals"`
}

// Check returns nil when the URL and variable are approved together. A file that
// cannot be read or trusted approves nothing, and the error, which wraps
// ErrNotApproved, says why.
func (a Approvals) Check(url, keyEnv string) error {
	want, err := newApproval(url, keyEnv)
	if err != nil {
		return err
	}
	_, list, err := a.read()
	if err == nil && slices.Contains(list, want) {
		return nil
	}
	ignored := ""
	if err != nil {
		ignored = fmt.Sprintf("; the approvals were ignored: %v", err)
	}
	return fmt.Errorf("the server %s with the key variable %s is %w%s; run `%s connect`",
		want.URL, want.KeyEnv, ErrNotApproved, ignored, names.Binary)
}

// Add approves the URL and variable together. The content of an untrusted file
// is discarded.
func (a Approvals) Add(url, keyEnv string) error {
	added, err := newApproval(url, keyEnv)
	if err != nil {
		return err
	}
	path, list, err := a.read()
	switch {
	case errors.Is(err, errUntrusted):
		list = nil
	case err != nil:
		return fmt.Errorf("record the approval: %w", err)
	case slices.Contains(list, added):
		return nil
	}
	if err := writeApprovals(path, approvalsFile{Approvals: append(list, added)}); err != nil {
		return fmt.Errorf("record the approval: %w", err)
	}
	return nil
}

func newApproval(url, keyEnv string) (approval, error) {
	base, err := baseURL(url)
	if err != nil {
		return approval{}, err
	}
	if keyEnv == "" {
		return approval{}, fmt.Errorf("%w: the key variable has no name", domain.ErrInvalid)
	}
	return approval{URL: base, KeyEnv: keyEnv}, nil
}

// read returns the file's path and approvals; a missing file holds none.
func (a Approvals) read() (string, []approval, error) {
	// A relative directory would let the working directory supply the file.
	if !filepath.IsAbs(a.configDir) {
		return "", nil, fmt.Errorf("the user config directory %q is not an absolute path", a.configDir)
	}
	path := filepath.Join(a.configDir, names.GlobalDir, names.ApprovalsFile)
	// Checked before opening, which would block on a pipe.
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return path, nil, nil
	case err != nil:
		return path, nil, err
	case !info.Mode().IsRegular():
		return path, nil, fmt.Errorf("%w: %s is not a regular file", errUntrusted, path)
	case worldWritable(info.Mode(), runtime.GOOS):
		return path, nil, fmt.Errorf("%w: %s can be written by any user", errUntrusted, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return path, nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxApprovalsFile+1))
	if err != nil {
		return path, nil, err
	}
	var file approvalsFile
	if len(data) > maxApprovalsFile || json.Unmarshal(data, &file) != nil {
		return path, nil, fmt.Errorf("%w: %s is corrupt", errUntrusted, path)
	}
	return path, file.Approvals, nil
}

// worldWritable is false on Windows, whose file modes do not say who may write.
func worldWritable(mode fs.FileMode, goos string) bool {
	return goos != "windows" && mode.Perm()&0o002 != 0
}

// writeApprovals replaces the file in one step, readable by its owner only.
func writeApprovals(path string, file approvalsFile) (err error) {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, names.ApprovalsFile+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err = tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err = tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// APIKey returns the API key of the configured server, looking the variable up
// only once this machine has approved it together with the server's URL.
func APIKey(c config.RemoteConfig, approvals Approvals, lookupEnv func(string) (string, bool)) (string, error) {
	if c.URL == "" {
		return "", fmt.Errorf("%w: remote.url is not set", domain.ErrInvalid)
	}
	if err := approvals.Check(c.URL, c.KeyEnv); err != nil {
		return "", err
	}
	return ReadKey(c.KeyEnv, lookupEnv)
}

// ReadKey returns the API key in the variable. It checks no approval, so it is
// only for a caller the person has just given one to.
func ReadKey(keyEnv string, lookupEnv func(string) (string, bool)) (string, error) {
	key, ok := lookupEnv(keyEnv)
	if !ok || key == "" {
		return "", fmt.Errorf("%w: the environment variable %s, which remote.key_env names, is unset or empty; set it to an API key of the server",
			domain.ErrInvalid, keyEnv)
	}
	return key, nil
}
