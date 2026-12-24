package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/version"
)

const cloneURL = "https://git.example.test/acme/widget.git"

var connectBuild = version.Info{Version: "v1.2.3"}

// connectEnv is a git clone and a server with the empty project alpha.
type connectEnv struct {
	t        *testing.T
	rt       Runtime
	url, key string
	build    version.Info
	requests atomic.Int64
	server   *hosted
	// tracker is the server's issue tracker.
	tracker   *fake.Tracker
	dir       string
	configDir string
	// out and errOut hold the output of the last connect.
	out, errOut string
	// outage, when set, makes the server unreachable.
	outage atomic.Pointer[outage]
	// configure, when set, changes the builder of each command.
	configure func(*builder)
}

// newConnectEnv's server has embeddings off unless serverEnviron configures it.
func newConnectEnv(t *testing.T, serverEnviron ...string) *connectEnv {
	t.Helper()
	h := newHosted(t)
	h.project("alpha")
	st := h.open()
	if len(serverEnviron) == 0 {
		serverEnviron = []string{"RALPH_EMBEDDINGS__PROVIDER=none"}
	}
	loaded, err := config.Load(config.Sources{Environ: serverEnviron})
	if err != nil {
		t.Fatal(err)
	}
	tracker := fake.New()
	handler := api.New(api.Options{
		Identity: st, Projects: st, Administration: st, Version: connectBuild,
		MaxBodyBytes: loaded.Config.Server.MaxBodyBytes,
		Services:     appservice.NewFactory(st, loaded.Config, nil),
		Tracker:      func() (issuetracker.Tracker, error) { return tracker, nil },
	})
	e := &connectEnv{t: t, key: h.key, build: connectBuild, server: h, tracker: tracker, configDir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.requests.Add(1)
		if o := e.outage.Load(); o != nil && o.takes(w, r, handler) {
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL

	e.rt, _, _ = testRuntime(t)
	e.dir = e.rt.WorkDir
	e.rt.ConfigDir = func() (string, error) { return e.configDir, nil }
	e.rt.Environ = []string{"RALPH_API_KEY=" + h.key}
	gitIn(t, e.dir, "init", "-q", "-b", "main")
	gitIn(t, e.dir, "remote", "add", "origin", cloneURL)
	return e
}

func (e *connectEnv) run(args ...string) error {
	e.t.Helper()
	var out, errOut bytes.Buffer
	rt := e.rt
	rt.Out, rt.Err = &out, &errOut
	b := newBuilder(rt)
	b.buildVersion = e.build
	err := b.execute(context.Background(), append([]string{"connect"}, args...))
	e.out, e.errOut = out.String(), errOut.String()
	all := e.out + e.errOut
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, e.key) {
		e.t.Errorf("connect %v shows the key:\n%s", args, all)
	}
	return err
}

func (e *connectEnv) join(extra ...string) error {
	e.t.Helper()
	return e.run(append([]string{e.url, "--project", "alpha", "--yes"}, extra...)...)
}

func (e *connectEnv) mustJoin(extra ...string) {
	e.t.Helper()
	if err := e.join(extra...); err != nil {
		e.t.Fatalf("connect: %v\n%s", err, e.errOut)
	}
}

func (e *connectEnv) write(rel, content string) {
	e.t.Helper()
	path := filepath.Join(e.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *connectEnv) read(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

// files is every file of the clone, git's config among them, and of the user
// config directory.
func (e *connectEnv) files() map[string]string {
	e.t.Helper()
	got := map[string]string{".git/config": e.read(".git/config")}
	for _, root := range []string{e.dir, e.configDir} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == ".git":
				return fs.SkipDir
			case d.IsDir():
				got[p+"/"] = ""
				return nil
			}
			data, err := os.ReadFile(p)
			got[p] = string(data)
			return err
		})
		if err != nil {
			e.t.Fatal(err)
		}
	}
	return got
}

func (e *connectEnv) approved() error {
	return remote.NewApprovals(e.configDir).Check(e.url, "RALPH_API_KEY")
}

func (e *connectEnv) repositories() []domain.Repository {
	e.t.Helper()
	st := e.server.open()
	p, err := st.GetProjectBySlug(e.t.Context(), "alpha")
	if err != nil {
		e.t.Fatal(err)
	}
	repos, err := st.ListRepositories(e.t.Context(), p.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return repos
}

func (e *connectEnv) remoteSettings() map[string]string {
	e.t.Helper()
	got, err := config.FileRemote([]byte(e.read(".ralph/config.yaml")))
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *connectEnv) wantSettings(repository string, extra ...string) {
	e.t.Helper()
	want := map[string]string{"url": e.url, "project": "alpha", "key_env": "RALPH_API_KEY", "repository": repository}
	for i := 0; i+1 < len(extra); i += 2 {
		want[extra[i]] = extra[i+1]
	}
	if got := e.remoteSettings(); !maps.Equal(got, want) {
		e.t.Errorf("remote settings = %v, want %v", got, want)
	}
}

// refused runs connect and requires it to fail saying each part, leaving every
// file as it was.
func (e *connectEnv) refused(args []string, parts ...string) error {
	e.t.Helper()
	before := e.files()
	err := e.run(args...)
	if err == nil {
		e.t.Fatalf("connect %v succeeded:\n%s", args, e.out)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			e.t.Errorf("connect %v: %v, want it to say %q", args, err, part)
		}
	}
	if after := e.files(); !maps.Equal(before, after) {
		e.t.Errorf("connect %v changed the files:\nbefore %v\nafter  %v", args, before, after)
	}
	return err
}

func (e *connectEnv) joinArgs(extra ...string) []string {
	return append([]string{e.url, "--project", "alpha", "--yes"}, extra...)
}

func TestConnectFreshClone(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	gitIn(t, e.dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	e.mustJoin()

	e.wantSettings("widget")
	if err := e.approved(); err != nil {
		t.Error(err)
	}
	if got, want := e.read(".gitignore"), "/.ralph/clone_id\n/.ralph/unreported.json\n"; got != want {
		t.Errorf(".gitignore = %q, want %q", got, want)
	}
	for _, p := range integrationPaths() {
		if _, err := os.Stat(filepath.Join(e.dir, filepath.FromSlash(p))); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".ralph", "ralph.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("database: %v, want none", err)
	}
	if !strings.HasPrefix(e.read(".ralph/config.yaml"), string(config.Template())) {
		t.Error("the new config file does not start with the template")
	}
	repos := e.repositories()
	if len(repos) != 1 || repos[0].Name != "widget" || repos[0].RemoteURL != cloneURL || repos[0].BaseBranch != "trunk" || !repos[0].Primary {
		t.Errorf("repositories = %+v", repos)
	}
	for _, want := range []string{"Project:", "alpha", "Repository:", "widget", "Primary:", "yes", "Push after each task:"} {
		if !strings.Contains(e.out, want) {
			t.Errorf("output lacks %q:\n%s", want, e.out)
		}
	}
	if !strings.Contains(e.errOut, e.url) || !strings.Contains(e.errOut, "RALPH_API_KEY") {
		t.Errorf("the server and variable were not shown:\n%s", e.errOut)
	}
	if strings.Contains(e.out, "local database") {
		t.Errorf("output names a database that does not exist:\n%s", e.out)
	}

	before := e.files()
	e.mustJoin()
	if after := e.files(); !maps.Equal(before, after) {
		t.Errorf("connecting again changed the files:\nbefore %v\nafter  %v", before, after)
	}
}

func TestConnectKeepsAnExistingConfigAndDatabase(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	initProject(t, e.rt)
	const existing = "# ours\nproject:\n  name: Widgets # keep\nremote:\n  # the hosted one\n  push_after_task: false # by hand\n"
	e.write(".ralph/config.yaml", existing)
	database := e.read(".ralph/ralph.db")

	e.mustJoin("--repo-name", "gadget", "--base-branch", "dev", "--json")

	got := e.read(".ralph/config.yaml")
	for _, line := range strings.Split(strings.TrimSpace(existing), "\n") {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("config lost %q:\n%s", line, got)
		}
	}
	e.wantSettings("gadget", "push_after_task", "false")
	if e.read(".ralph/ralph.db") != database {
		t.Error("the local database changed")
	}
	var report connectReport
	if err := json.Unmarshal([]byte(e.out), &report); err != nil {
		t.Fatalf("%v in %q", err, e.out)
	}
	if report.Project != "alpha" || report.Repository != "gadget" || !report.Primary || report.PushAfterTask ||
		report.LocalDatabase != filepath.Join(".ralph", "ralph.db") {
		t.Errorf("report = %+v", report)
	}
	if repos := e.repositories(); len(repos) != 1 || repos[0].BaseBranch != "dev" {
		t.Errorf("repositories = %+v", repos)
	}
	ignore := e.read(".gitignore")
	for _, line := range []string{ignoreLine, "/.ralph/clone_id", "/.ralph/unreported.json"} {
		if strings.Count(ignore, line+"\n") != 1 {
			t.Errorf(".gitignore = %q, want %q once", ignore, line)
		}
	}
	e.mustJoin()
	if !strings.Contains(e.out, "is left untouched and will not be used") {
		t.Errorf("output does not mention the database:\n%s", e.out)
	}
	if e.read(".ralph/ralph.db") != database {
		t.Error("the local database changed")
	}
}

func TestConnectApprovesAConfiguredClone(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.mustJoin()

	// Another machine, in a subdirectory of the clone.
	e.configDir = t.TempDir()
	sub := filepath.Join(e.dir, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.rt.WorkDir = sub
	if err := e.refused(nil, "--yes"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unasked: %v, want ErrInvalid", err)
	}
	before := e.files()
	if err := e.run("--yes"); err != nil {
		t.Fatalf("connect: %v\n%s", err, e.errOut)
	}
	if err := e.approved(); err != nil {
		t.Error(err)
	}
	after := e.files()
	maps.DeleteFunc(after, func(p, _ string) bool { return strings.HasPrefix(p, e.configDir+string(filepath.Separator)) })
	maps.DeleteFunc(before, func(p, _ string) bool { return strings.HasPrefix(p, e.configDir+string(filepath.Separator)) })
	if !maps.Equal(before, after) {
		t.Errorf("approving changed the clone:\nbefore %v\nafter  %v", before, after)
	}
	if !strings.Contains(e.errOut, e.url) || !strings.Contains(e.out, "widget") {
		t.Errorf("output:\n%s\n%s", e.errOut, e.out)
	}

	config := strings.Replace(e.read(".ralph/config.yaml"), "  repository: widget\n", "", 1)
	e.write(".ralph/config.yaml", config)
	if err := e.run("--yes"); err != nil {
		t.Fatalf("connect: %v\n%s", err, e.errOut)
	}
	e.wantSettings("widget")

	e.write(".ralph/config.yaml", strings.Replace(e.read(".ralph/config.yaml"), "repository: widget", "repository: other", 1))
	if err := e.refused([]string{"--yes"}, `"widget"`, `"other"`, "--force"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("another repository name: %v, want ErrInvalid", err)
	}
}

func TestConnectDeclinedOrUnasked(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	args := []string{e.url, "--project", "alpha"}

	if err := e.refused(args, "not a terminal", "--yes"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unasked: %v, want ErrInvalid", err)
	}
	e.rt.IsTerminal = func(io.Reader) bool { return true }
	e.rt.In = strings.NewReader("n\n")
	if err := e.refused(args); !errors.Is(err, errs.ErrCancelled) {
		t.Errorf("declined: %v, want ErrCancelled", err)
	}
	if !strings.Contains(e.errOut, e.url) || !strings.Contains(e.errOut, "[y/N]") {
		t.Errorf("prompt:\n%s", e.errOut)
	}
	if n := e.requests.Load(); n != 0 {
		t.Errorf("%d requests were sent without approval", n)
	}

	e.rt.In = strings.NewReader("y\n")
	if err := e.run(args...); err != nil {
		t.Fatal(err)
	}
	e.wantSettings("widget")
}

func TestConnectRefusedByTheServer(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)

	e.rt.Environ = []string{"RALPH_API_KEY=ralph_wrongkey_wrongwrongwrongwrongwrongwrong"}
	if err := e.refused(e.joinArgs(), "refused the API key"); !errors.Is(err, remote.ErrUnauthenticated) {
		t.Errorf("bad key: %v", err)
	}
	e.rt.Environ = nil
	if err := e.refused(e.joinArgs(), "RALPH_API_KEY"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unset key: %v", err)
	}
	e.rt.Environ = []string{"RALPH_API_KEY=" + e.key}

	e.build = version.Info{Version: "v9.9.9"}
	if err := e.refused(e.joinArgs(), "ralph update --version v1.2.3"); !errors.Is(err, remote.ErrVersionMismatch) {
		t.Errorf("version mismatch: %v", err)
	}
	e.build = connectBuild

	if err := e.refused([]string{e.url, "--project", "missing", "--yes"}, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing project: %v", err)
	}
	if repos := e.repositories(); len(repos) != 0 {
		t.Errorf("repositories = %+v, want none", repos)
	}
}

func TestConnectNameConflict(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.mustJoin()
	for _, p := range []string{".ralph/config.yaml", ".gitignore"} {
		if err := os.Remove(filepath.Join(e.dir, p)); err != nil {
			t.Fatal(err)
		}
	}
	e.configDir = t.TempDir()
	gitIn(t, e.dir, "remote", "set-url", "origin", "git@git.example.test:someone/widget.git")
	if err := e.refused(e.joinArgs(), "--repo-name"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("conflict: %v", err)
	}
	e.mustJoin("--repo-name", "fork")
	e.wantSettings("fork")
}

func TestConnectUsesTheNameAlreadyBound(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.mustJoin()
	if err := os.Remove(filepath.Join(e.dir, ".ralph", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.dir, "remote", "set-url", "origin", "git@git.example.test:acme/widget.git")
	e.mustJoin("--repo-name", "again")
	e.wantSettings("widget")
	if !strings.Contains(e.errOut, `"again" was not added`) {
		t.Errorf("stderr:\n%s", e.errOut)
	}
}

func TestConnectReplacesSettingsOnlyWithForce(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.write(".ralph/config.yaml", "remote:\n  url: https://old.example.test\n  project: old # was\n  key_env: OLD_KEY\n")

	if err := e.refused(e.joinArgs("--key-env", "RALPH_API_KEY"), "remote.url", "remote.project", "remote.key_env", "--force"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("%v, want ErrInvalid", err)
	}
	if n := e.requests.Load(); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
	e.mustJoin("--key-env", "RALPH_API_KEY", "--force")
	e.wantSettings("widget")
	if got := e.read(".ralph/config.yaml"); !strings.Contains(got, "project: alpha # was\n") {
		t.Errorf("config lost the comment:\n%s", got)
	}
}

func TestConnectRefusesTheGitRemote(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	const token = "hunter2token"
	gitIn(t, e.dir, "remote", "set-url", "origin", "https://x-access-token:"+token+"@git.example.test/acme/widget.git")
	e.rt.IsTerminal = func(io.Reader) bool { return true }
	e.rt.In = strings.NewReader("y\n")
	err := e.refused([]string{e.url, "--project", "alpha"}, "credentials", "git remote set-url origin")
	if all := e.out + e.errOut + err.Error(); strings.Contains(all, token) || strings.Contains(all, "[y/N]") {
		t.Errorf("the token or a prompt is shown:\n%s", all)
	}

	gitIn(t, e.dir, "remote", "set-url", "origin", t.TempDir())
	if err := e.refused(e.joinArgs(), "not an http, https, ssh"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("%v, want ErrInvalid", err)
	}
	gitIn(t, e.dir, "remote", "remove", "origin")
	if err := e.refused(e.joinArgs(), `git remote "origin"`, "no URL"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("%v, want ErrInvalid", err)
	}
	if n := e.requests.Load(); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

func TestConnectOutsideAWorkTree(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	outside := t.TempDir()
	err := e.run(e.joinArgs("--project-dir", outside)...)
	if err == nil || !strings.Contains(err.Error(), "needs a git work tree") {
		t.Fatalf("connect = %v", err)
	}
	if got := listTree(t, outside); len(got) != 1 {
		t.Errorf("files were made: %v", got)
	}
}

func TestConnectInvalidArguments(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "not connected"},
		{[]string{"--project", "alpha"}, "--project needs the server's URL"},
		{[]string{"--force"}, "--force needs the server's URL"},
		{[]string{e.url}, "--project is required"},
		{e.joinArgs("--repo-name", " "), "--repo-name must not be blank"},
		{e.joinArgs("--base-branch", ""), "--base-branch must not be blank"},
		{e.joinArgs("--key-env", ""), "remote.key_env"},
		{e.joinArgs("--key-env", e.key), "not a key"},
		{[]string{"http://ralph.example.test", "--project", "alpha", "--yes"}, "https"},
		{[]string{"https://user:hunter2@ralph.example.test", "--project", "alpha", "--yes"}, "credentials"},
		{[]string{e.url, "--project", "No Slug", "--yes"}, "remote.project"},
	} {
		if err := e.refused(c.args, c.want); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("connect %v: %v, want ErrInvalid", c.args, err)
		}
	}
	if n := e.requests.Load(); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

func TestConnectChecksLocalFilesBeforeTheServer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ path, content, want string }{
		"flow mapping":   {".ralph/config.yaml", "remote: {push_after_task: false}\n", "by hand"},
		"ignored config": {".ralph/config.yaml", "init:\n  ignore: [.ralph/config.yaml]\n", "init.ignore"},
		"broken harness": {".mcp.json", "not json", ".mcp.json"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newConnectEnv(t)
			e.write(c.path, c.content)
			_ = e.refused(e.joinArgs(), c.want)
			if n := e.requests.Load(); n != 0 {
				t.Errorf("%d requests were sent", n)
			}
		})
	}
}

func TestConnectPutsTheConfigBackWhenTheApprovalFails(t *testing.T) {
	t.Parallel()
	for name, existing := range map[string]string{"new config": "", "existing config": "# ours\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newConnectEnv(t)
			if existing != "" {
				e.write(".ralph/config.yaml", existing)
			}
			// A directory where the approvals file goes cannot be replaced.
			blocked := filepath.Join(e.configDir, names.GlobalDir, names.ApprovalsFile, "held")
			if err := os.MkdirAll(blocked, 0o755); err != nil {
				t.Fatal(err)
			}
			err := e.join()
			if err == nil || !strings.Contains(err.Error(), "record the approval") {
				t.Fatalf("connect = %v", err)
			}
			path := filepath.Join(e.dir, ".ralph", "config.yaml")
			switch got, err := os.ReadFile(path); {
			case existing == "" && !errors.Is(err, fs.ErrNotExist):
				t.Errorf("config = %q, %v; want none", got, err)
			case existing != "" && string(got) != existing:
				t.Errorf("config = %q, %v; want %q", got, err, existing)
			}
		})
	}
}

func TestConnectWarnsOfAnOverride(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	e.rt.Environ = append(e.rt.Environ, "RALPH_REMOTE__URL=https://elsewhere.example.test",
		"RALPH_REMOTE__PROJECT=alpha")
	e.mustJoin()
	e.wantSettings("widget")
	if !strings.Contains(e.errOut, "overrides remote.url") {
		t.Errorf("stderr:\n%s", e.errOut)
	}
}
