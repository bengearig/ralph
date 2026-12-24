package remote

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
)

const (
	approvedURL = "https://ralph.example/api"
	approvedEnv = "RALPH_API_KEY"
)

func approvalsPath(dir string) string {
	return filepath.Join(dir, names.GlobalDir, names.ApprovalsFile)
}

func writeApprovalsText(t *testing.T, dir, content string, mode fs.FileMode) {
	t.Helper()
	path := approvalsPath(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

const approvedText = `{"approvals":[{"url":"` + approvedURL + `","key_env":"` + approvedEnv + `"}]}`

func wantNotApproved(t *testing.T, err error, parts ...string) {
	t.Helper()
	if !errors.Is(err, ErrNotApproved) {
		t.Fatalf("error = %v, want ErrNotApproved", err)
	}
	for _, part := range append(parts, "ralph connect") {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q lacks %q", err, part)
		}
	}
}

func TestApprovalsAddAndMatch(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "not", "there", "yet")
	a := NewApprovals(dir)
	wantNotApproved(t, a.Check(approvedURL, approvedEnv), approvedURL, approvedEnv)

	for range 2 {
		if err := a.Add(approvedURL+"/", approvedEnv); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{approvedURL, approvedURL + "/", "HTTPS://ralph.example/api"} {
		if err := a.Check(url, approvedEnv); err != nil {
			t.Errorf("Check(%q) = %v", url, err)
		}
	}
	for _, other := range []struct{ url, env string }{
		{"https://evil.example/api", approvedEnv},
		{"https://ralph.example", approvedEnv},
		{"https://ralph.example:8443/api", approvedEnv},
		{approvedURL, "AWS_SECRET_ACCESS_KEY"},
		{approvedURL, "ralph_api_key"},
	} {
		wantNotApproved(t, a.Check(other.url, other.env), other.url, other.env)
	}

	if err := a.Add("http://127.0.0.1:8080", "OTHER_KEY"); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct{ url, env string }{{approvedURL, approvedEnv}, {"http://127.0.0.1:8080", "OTHER_KEY"}} {
		if err := a.Check(pair.url, pair.env); err != nil {
			t.Errorf("Check(%q, %q) = %v", pair.url, pair.env, err)
		}
	}
	wantNotApproved(t, a.Check("http://127.0.0.1:8080", approvedEnv))

	data, err := os.ReadFile(approvalsPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), approvedURL); n != 1 {
		t.Errorf("the URL is recorded %d times:\n%s", n, data)
	}
	info, err := os.Stat(approvalsPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(approvalsPath(dir)))
	if err != nil || len(entries) != 1 {
		t.Errorf("entries = %v, %v; want the approvals file alone", entries, err)
	}
}

func TestApprovalsRefuseUnusableInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := NewApprovals(dir)
	for name, pair := range map[string]struct{ url, env string }{
		"plain http":  {"http://ralph.example", approvedEnv},
		"credentials": {"https://user:hunter2@ralph.example", approvedEnv},
		"no URL":      {"", approvedEnv},
		"no variable": {approvedURL, ""},
	} {
		for _, err := range []error{a.Add(pair.url, pair.env), a.Check(pair.url, pair.env)} {
			if !errors.Is(err, domain.ErrInvalid) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%s: error = %v", name, err)
			}
		}
	}
	if _, err := os.Stat(approvalsPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused approval wrote the file: %v", err)
	}
}

func TestApprovalsIgnoreUntrustedFiles(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		content string
		mode    fs.FileMode
		reason  string
		posix   bool
	}{
		"empty":          {"", 0o600, "corrupt", false},
		"not JSON":       {"approved: yes", 0o600, "corrupt", false},
		"truncated":      {approvedText[:len(approvedText)-3], 0o600, "corrupt", false},
		"trailing text":  {approvedText + "x", 0o600, "corrupt", false},
		"wrong shape":    {`{"approvals":"all"}`, 0o600, "corrupt", false},
		"too large":      {approvedText + strings.Repeat(" ", maxApprovalsFile), 0o600, "corrupt", false},
		"world-writable": {approvedText, 0o602, "can be written by any user", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.posix && runtime.GOOS == "windows" {
				t.Skip("file modes do not say who may write")
			}
			dir := t.TempDir()
			writeApprovalsText(t, dir, tc.content, tc.mode)
			a := NewApprovals(dir)
			wantNotApproved(t, a.Check(approvedURL, approvedEnv), "ignored", approvalsPath(dir), tc.reason)

			if err := a.Add("https://other.example", approvedEnv); err != nil {
				t.Fatal(err)
			}
			if err := a.Check("https://other.example", approvedEnv); err != nil {
				t.Errorf("after Add: %v", err)
			}
			wantNotApproved(t, a.Check(approvedURL, approvedEnv))
		})
	}
}

func TestApprovalsTrustReadableFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeApprovalsText(t, dir, approvedText, 0o644)
	if err := NewApprovals(dir).Check(approvedURL, approvedEnv); err != nil {
		t.Errorf("Check = %v", err)
	}
}

func TestApprovalsUnreadableFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(approvalsPath(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	a := NewApprovals(dir)
	wantNotApproved(t, a.Check(approvedURL, approvedEnv), "not a regular file")
	if err := a.Add(approvedURL, approvedEnv); err == nil {
		t.Error("Add wrote over a directory")
	}
	entries, err := os.ReadDir(filepath.Dir(approvalsPath(dir)))
	if err != nil || len(entries) != 1 {
		t.Errorf("entries = %v, %v; want no temporary file left", entries, err)
	}

	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a = NewApprovals(blocked)
	wantNotApproved(t, a.Check(approvedURL, approvedEnv))
	if err := a.Add(approvedURL, approvedEnv); err == nil {
		t.Error("Add succeeded under a file")
	}
}

func TestApprovalsNeedAnAbsoluteDirectory(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", ".", "relative"} {
		a := NewApprovals(dir)
		wantNotApproved(t, a.Check(approvedURL, approvedEnv), "not an absolute path")
		if err := a.Add(approvedURL, approvedEnv); err == nil {
			t.Errorf("Add under %q succeeded", dir)
		}
	}
}

func TestWorldWritable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode fs.FileMode
		goos string
		want bool
	}{
		{0o600, "linux", false},
		{0o664, "linux", false},
		{0o602, "linux", true},
		{0o666, "darwin", true},
		{0o666, "windows", false},
	} {
		if got := worldWritable(tc.mode, tc.goos); got != tc.want {
			t.Errorf("worldWritable(%o, %s) = %v, want %v", tc.mode, tc.goos, got, tc.want)
		}
	}
}

// lookups records which variables were read.
type lookups struct {
	environ map[string]string
	read    []string
}

func (l *lookups) lookup(name string) (string, bool) {
	l.read = append(l.read, name)
	v, ok := l.environ[name]
	return v, ok
}

func TestAPIKey(t *testing.T) {
	t.Parallel()
	remote := config.RemoteConfig{URL: approvedURL, KeyEnv: approvedEnv}
	environ := map[string]string{approvedEnv: testKey, "OTHER_KEY": "other", "EMPTY_KEY": ""}
	dir := t.TempDir()
	a := NewApprovals(dir)

	refused := func(c config.RemoteConfig) {
		t.Helper()
		l := &lookups{environ: environ}
		key, err := APIKey(c, a, l.lookup)
		wantNotApproved(t, err, c.URL, c.KeyEnv)
		noKey(t, err)
		if key != "" || len(l.read) != 0 {
			t.Errorf("key = %q, variables read = %v; want neither without approval", key, l.read)
		}
	}
	refused(remote)
	writeApprovalsText(t, dir, "{", 0o600)
	refused(remote)

	if err := a.Add(approvedURL, approvedEnv); err != nil {
		t.Fatal(err)
	}
	l := &lookups{environ: environ}
	if key, err := APIKey(remote, a, l.lookup); err != nil || key != testKey {
		t.Fatalf("APIKey = %q, %v", key, err)
	}
	refused(config.RemoteConfig{URL: "https://evil.example", KeyEnv: approvedEnv})
	refused(config.RemoteConfig{URL: approvedURL, KeyEnv: "OTHER_KEY"})

	for _, name := range []string{"UNSET_KEY", "EMPTY_KEY"} {
		if err := a.Add(approvedURL, name); err != nil {
			t.Fatal(err)
		}
		key, err := APIKey(config.RemoteConfig{URL: approvedURL, KeyEnv: name}, a, l.lookup)
		if key != "" || !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: APIKey = %q, %v", name, key, err)
		}
	}

	l = &lookups{environ: environ}
	if _, err := APIKey(config.RemoteConfig{KeyEnv: approvedEnv}, a, l.lookup); !errors.Is(err, domain.ErrInvalid) ||
		!strings.Contains(err.Error(), "remote.url") || len(l.read) != 0 {
		t.Errorf("unconnected: error = %v, variables read = %v", err, l.read)
	}
}

func TestAPIKeyOfAnOverriddenURL(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte("remote:\n  url: "+approvedURL+"\n  project: alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := NewApprovals(t.TempDir())
	if err := a.Add(approvedURL, approvedEnv); err != nil {
		t.Fatal(err)
	}
	load := func(environ ...string) config.RemoteConfig {
		t.Helper()
		loaded, err := config.Load(config.Sources{ProjectFile: file, Environ: environ})
		if err != nil {
			t.Fatal(err)
		}
		return loaded.Config.Remote
	}
	l := &lookups{environ: map[string]string{approvedEnv: testKey}}
	if key, err := APIKey(load(), a, l.lookup); err != nil || key != testKey {
		t.Fatalf("APIKey = %q, %v", key, err)
	}

	const other = "https://other.example"
	overridden := load(config.EnvVar("remote.url") + "=" + other)
	l.read = nil
	_, err := APIKey(overridden, a, l.lookup)
	wantNotApproved(t, err, other)
	if len(l.read) != 0 {
		t.Errorf("variables read = %v without approval", l.read)
	}
	if err := a.Add(other, approvedEnv); err != nil {
		t.Fatal(err)
	}
	if key, err := APIKey(overridden, a, l.lookup); err != nil || key != testKey {
		t.Errorf("after its own approval: APIKey = %q, %v", key, err)
	}
}
