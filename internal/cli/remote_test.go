package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// remoteEnv is a server with the administrator root, and a directory outside
// any project to administer it from.
type remoteEnv struct {
	t        *testing.T
	rt       Runtime
	url, key string
	requests atomic.Int64
	st       *sqlite.Store
	server   *httptest.Server
	// out and errOut hold the output of the last command.
	out, errOut string
}

func newRemoteEnv(t *testing.T) *remoteEnv {
	t.Helper()
	h := newHosted(t)
	st := h.open()
	loaded, err := config.Load(config.Sources{Environ: []string{"RALPH_EMBEDDINGS__PROVIDER=none"}})
	if err != nil {
		t.Fatal(err)
	}
	handler := api.New(api.Options{
		Identity: st, Projects: st, Administration: st, Version: connectBuild,
		MaxBodyBytes: loaded.Config.Server.MaxBodyBytes,
		Services:     appservice.NewFactory(st, loaded.Config, nil),
	})
	e := &remoteEnv{t: t, key: h.key, st: st}
	e.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.requests.Add(1)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(e.server.Close)
	e.url = e.server.URL
	e.rt, _, _ = testRuntime(t)
	e.rt.Environ = []string{"RALPH_ADMIN_KEY=" + h.key}
	return e
}

// run runs "ralph remote" with the arguments as they are.
func (e *remoteEnv) run(args ...string) error {
	e.t.Helper()
	var out, errOut bytes.Buffer
	rt := e.rt
	rt.Out, rt.Err = &out, &errOut
	b := newBuilder(rt)
	b.buildVersion = connectBuild
	err := b.execute(context.Background(), append([]string{"remote"}, args...))
	e.out, e.errOut = out.String(), errOut.String()
	all := e.out + e.errOut
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, e.key) {
		e.t.Errorf("remote %v shows the administrator's key:\n%s", args, all)
	}
	return err
}

// admin runs a command against the server named with --url.
func (e *remoteEnv) admin(args ...string) error {
	e.t.Helper()
	return e.run(append(args, "--url", e.url)...)
}

func (e *remoteEnv) ok(args ...string) string {
	e.t.Helper()
	if err := e.admin(args...); err != nil {
		e.t.Fatalf("remote %v: %v\n%s", args, err, e.errOut)
	}
	return e.out
}

func (e *remoteEnv) json(v any, args ...string) {
	e.t.Helper()
	out := e.ok(append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		e.t.Fatalf("remote %v: %v in %q", args, err, out)
	}
}

func (e *remoteEnv) fails(want error, says string, args ...string) {
	e.t.Helper()
	err := e.admin(args...)
	if !errors.Is(err, want) || !strings.Contains(err.Error(), says) {
		e.t.Errorf("remote %v = %v; want %v saying %q", args, err, want, says)
	}
}

func (e *remoteEnv) createKey(principal string) identity.NewKey {
	e.t.Helper()
	var k identity.NewKey
	e.json(&k, "key", "create", principal, "--name", "test")
	return k
}

func (e *remoteEnv) terminal(answer string) {
	e.rt.In = strings.NewReader(answer)
	e.rt.IsTerminal = func(io.Reader) bool { return true }
}

func TestRemoteProjects(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)

	wantOutput(t, e.ok("project", "create", "Recipes"), "ID:", "recipes", "Recipes")
	var created service.ProjectView
	e.json(&created, "project", "create", "The meals", "--slug", "meals")
	if created.Slug != "meals" || created.Name != "The meals" {
		t.Errorf("created = %+v", created)
	}
	e.fails(store.ErrConflict, "meals", "project", "create", "Other", "--slug", "meals")
	e.fails(domain.ErrInvalid, "--slug", "project", "create", "Other", "--slug", "")

	wantOutput(t, e.ok("project", "list"), "SLUG", "recipes", "meals")
	var listed []service.ProjectView
	e.json(&listed, "project", "list")
	if len(listed) != 2 {
		t.Errorf("listed = %+v", listed)
	}

	wantOutput(t, e.ok("project", "rename", "meals", "Dinners"), "Dinners", "meals", "Archived:")
	e.fails(domain.ErrInvalid, "Name", "project", "rename", "meals", " ")
	wantOutput(t, e.ok("project", "archive", "meals"), "Archived:")
	var archived service.ProjectView
	e.json(&archived, "project", "archive", "meals")
	if archived.ArchivedAt == "" {
		t.Errorf("archived = %+v", archived)
	}
	e.fails(service.ErrArchived, "", "project", "rename", "meals", "Lunches")
	var active service.ProjectView
	e.json(&active, "project", "unarchive", "meals")
	if active.ArchivedAt != "" || active.Name != "Dinners" {
		t.Errorf("unarchived = %+v", active)
	}

	e.fails(store.ErrConflict, "archive it first", "project", "delete", "meals", "--confirm", "meals")
	e.ok("project", "archive", "meals")
	e.fails(domain.ErrInvalid, "slug", "project", "delete", "meals")
	e.fails(domain.ErrInvalid, "slug", "project", "delete", "meals", "--confirm", "recipes")
	wantOutput(t, e.ok("project", "delete", "meals", "--confirm", "meals", "--dry-run"), "Would delete P-")
	wantOutput(t, e.ok("project", "list"), "meals")
	var deleted service.DeleteView
	e.json(&deleted, "project", "delete", "meals", "--confirm", "meals")
	if deleted.Kind != string(domain.KindProject) {
		t.Errorf("deleted = %+v", deleted)
	}
	if out := e.ok("project", "list"); strings.Contains(out, "meals") {
		t.Errorf("the deleted project is listed:\n%s", out)
	}

	before := e.requests.Load()
	for _, args := range [][]string{
		{"project", "rename", "..", "x"},
		{"project", "archive", ""},
		{"project", "delete", ".", "--confirm", "."},
	} {
		e.fails(store.ErrNotFound, "no project has that slug", args...)
	}
	if n := e.requests.Load() - before; n != 0 {
		t.Errorf("%d requests were sent", n)
	}
	e.fails(store.ErrNotFound, "no project has that slug", "project", "archive", "nope")
}

func TestRemotePrincipals(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)

	wantOutput(t, e.ok("principal", "add", "ci"), "Name:", "ci")
	var ops identity.Principal
	e.json(&ops, "principal", "create", "ops", "--admin")
	if ops.Name != "ops" || !ops.Admin {
		t.Errorf("created = %+v", ops)
	}
	e.fails(store.ErrConflict, "already exists", "principal", "add", "ci")
	e.fails(domain.ErrInvalid, "", "principal", "add", "Not A Name")

	wantOutput(t, e.ok("principal", "list"), "NAME", "root", "ci", "ops")
	var listed []identity.Principal
	e.json(&listed, "principal", "list")
	if len(listed) != 3 {
		t.Errorf("listed = %+v", listed)
	}

	var p identity.Principal
	e.json(&p, "principal", "disable", "ci")
	if p.DisabledAt == "" {
		t.Errorf("disabled = %+v", p)
	}
	p = identity.Principal{}
	e.json(&p, "principal", "enable", "ci")
	if p.DisabledAt != "" {
		t.Errorf("enabled = %+v", p)
	}
	for _, c := range []struct {
		args  []string
		admin bool
	}{
		{[]string{"principal", "admin", "ci"}, true},
		{[]string{"principal", "admin", "ci", "--off"}, false},
		{[]string{"principal", "set-admin", "ci"}, true},
		{[]string{"principal", "set-admin", "ci", "--off"}, false},
	} {
		p = identity.Principal{}
		e.json(&p, c.args...)
		if p.Admin != c.admin {
			t.Errorf("%v: %+v", c.args, p)
		}
	}
	for _, verb := range []string{"disable", "enable", "admin"} {
		e.fails(store.ErrNotFound, "no principal has that name", "principal", verb, "nobody")
		e.fails(store.ErrNotFound, "no principal has that name", "principal", verb, "")
	}
}

func TestRemoteKeys(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)
	e.ok("principal", "add", "ci")

	out := e.ok("key", "create", "ci", "--name", "pipeline")
	secret := strings.TrimSuffix(out, "\n")
	if strings.ContainsAny(secret, " \n") || status(t, e.st, secret) != http.StatusNotFound {
		t.Fatalf("stdout = %q; want the key alone, and one that authenticates", out)
	}
	wantOutput(t, e.errOut, "Store this key now", "prefix")
	if strings.Contains(e.errOut, secret) {
		t.Error("the warning repeats the key")
	}

	var second identity.NewKey
	e.json(&second, "key", "create", "ci", "--name", "short", "--expires", "90d")
	if second.Secret == "" || second.ExpiresAt == "" || second.Principal != "ci" {
		t.Errorf("created = %+v", second.Key)
	}
	wantOutput(t, e.errOut, "Store this key now", second.Prefix)

	e.fails(domain.ErrInvalid, "", "key", "create", "ci", "--name", "x", "--expires", "soon")
	if err := e.admin("key", "create", "ci"); err == nil || !strings.Contains(err.Error(), "name") {
		t.Errorf("create without --name = %v", err)
	}
	e.fails(store.ErrNotFound, "no principal has that name", "key", "create", "nobody", "--name", "x")

	notShown := func(args ...string) string {
		t.Helper()
		out := e.ok(args...)
		for _, s := range []string{secret, second.Secret} {
			if strings.Contains(out+e.errOut, s) {
				t.Errorf("%v shows a new key again", args)
			}
		}
		return out
	}
	wantOutput(t, notShown("key", "list"), "PREFIX", "root", "pipeline", "short")
	if out := notShown("key", "list", "ci"); strings.Contains(out, "root") {
		t.Errorf("another principal's key is listed:\n%s", out)
	}
	var listed []identity.Key
	e.json(&listed, "key", "list", "ci")
	if len(listed) != 2 {
		t.Fatalf("listed = %+v", listed)
	}
	e.fails(domain.ErrInvalid, "principal", "key", "list", "")
	e.fails(store.ErrNotFound, "no principal has that name", "key", "list", "nobody")

	prefix := second.Prefix
	e.fails(domain.ErrInvalid, "--yes", "key", "revoke", prefix)
	e.terminal("n\n")
	e.fails(errs.ErrCancelled, "", "key", "revoke", prefix)
	wantOutput(t, e.errOut, "Revoke key "+prefix+" of ci?")
	if status(t, e.st, second.Secret) != http.StatusNotFound {
		t.Error("the key was revoked without a yes")
	}
	e.terminal("y\n")
	wantOutput(t, notShown("key", "revoke", prefix), prefix, identity.KeyRevoked)
	if status(t, e.st, second.Secret) != http.StatusUnauthorized {
		t.Error("the revoked key still authenticates")
	}
	var revoked identity.Key
	e.json(&revoked, "key", "revoke", prefix, "--yes")
	if revoked.State != identity.KeyRevoked {
		t.Errorf("revoked = %+v", revoked)
	}
	e.fails(store.ErrNotFound, "no key has that prefix", "key", "revoke", "aaaaaaaa", "--yes")
	e.fails(store.ErrNotFound, "no key has that prefix", "key", "revoke", "..", "--yes")

	err := filepath.WalkDir(e.rt.WorkDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(second.Secret)) {
			t.Errorf("%s holds a new key", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRemoteGrants(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)
	e.ok("principal", "add", "ci")
	e.ok("project", "create", "recipes")
	e.ok("project", "create", "meals")

	wantOutput(t, e.ok("grant", "set", "ci", "recipes", "read"), "PRINCIPAL", "ci", "recipes", "read")
	var g identity.Grant
	e.json(&g, "grant", "set", "ci", "recipes", "write")
	if g.Role != "write" || g.CreatedBy != "root" {
		t.Errorf("set = %+v", g)
	}
	e.ok("grant", "set", "root", "meals", "read")
	e.fails(domain.ErrInvalid, "", "grant", "set", "ci", "recipes", "own")
	e.fails(store.ErrNotFound, "no principal has that name", "grant", "set", "nobody", "recipes", "read")
	e.fails(store.ErrNotFound, "no project has that slug", "grant", "set", "ci", "nope", "read")

	wantOutput(t, e.ok("grant", "list"), "ci", "root", "recipes", "meals")
	for _, c := range [][]string{{"--principal", "ci"}, {"--project", "recipes"}} {
		var listed []identity.Grant
		e.json(&listed, append([]string{"grant", "list"}, c...)...)
		if len(listed) != 1 || listed[0].Principal != "ci" || listed[0].Project != "recipes" {
			t.Errorf("list %v = %+v", c, listed)
		}
	}
	e.fails(domain.ErrInvalid, "--principal", "grant", "list", "--principal", "")
	e.fails(domain.ErrInvalid, "--project", "grant", "list", "--project", "")
	e.fails(store.ErrNotFound, "no principal has that name", "grant", "list", "--principal", "nobody")

	e.fails(domain.ErrInvalid, "--yes", "grant", "remove", "ci", "recipes")
	e.fails(store.ErrNotFound, "no principal has that name", "grant", "remove", "", "recipes", "--yes")
	e.fails(store.ErrNotFound, "no project has that slug", "grant", "remove", "ci", "", "--yes")
	e.terminal("y\n")
	wantOutput(t, e.ok("grant", "remove", "ci", "recipes"), "Removed the grant of ci on recipes")
	wantOutput(t, e.errOut, "Remove the grant of ci on recipes?")
	e.fails(store.ErrNotFound, "no grant", "grant", "remove", "ci", "recipes", "--yes")
	var removed map[string]string
	e.json(&removed, "grant", "remove", "root", "meals", "--yes")
	if removed["principal"] != "root" || removed["removed"] != "meals" {
		t.Errorf("removed = %v", removed)
	}
}

func TestRemoteNeedsAnAdministrator(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)
	e.ok("principal", "add", "plain")
	e.ok("project", "create", "recipes")
	e.ok("grant", "set", "plain", "recipes", "write")
	plain := e.createKey("plain")
	before := stateOf(t, e.st)
	e.rt.Environ = []string{"RALPH_ADMIN_KEY=" + plain.Secret}

	commands := [][]string{
		{"project", "create", "other"},
		{"project", "list"},
		{"project", "rename", "recipes", "Other"},
		{"project", "archive", "recipes"},
		{"project", "unarchive", "recipes"},
		{"project", "delete", "recipes", "--confirm", "recipes"},
		{"principal", "add", "other"},
		{"principal", "list"},
		{"principal", "disable", "root"},
		{"principal", "enable", "root"},
		{"principal", "admin", "plain"},
		{"key", "create", "root", "--name", "stolen"},
		{"key", "list"},
		{"key", "revoke", plain.Prefix, "--yes"},
		{"grant", "set", "plain", "recipes", "read"},
		{"grant", "remove", "plain", "recipes", "--yes"},
		{"grant", "list"},
	}
	for _, args := range commands {
		e.fails(remote.ErrForbidden, "set RALPH_ADMIN_KEY", args...)
	}
	after := stateOf(t, e.st)
	// The use of a key is recorded.
	for i := range after.Keys {
		after.Keys[i].LastUsedAt = nil
	}
	for i := range before.Keys {
		before.Keys[i].LastUsedAt = nil
	}
	wantSameState(t, before, after)

	var leaves, tried []string
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if !c.HasSubCommands() {
			leaves = append(leaves, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	root := newBuilder(e.rt).root
	group, _, err := root.Find([]string{"remote"})
	if err != nil {
		t.Fatal(err)
	}
	walk(group)
	for _, args := range commands {
		cmd, _, err := root.Find(append([]string{"remote"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		tried = append(tried, cmd.CommandPath())
	}
	slices.Sort(leaves)
	slices.Sort(tried)
	if !slices.Equal(leaves, tried) {
		t.Errorf("commands = %v, tried %v", leaves, tried)
	}
}

func wantSameState(t *testing.T, want, got identityState) {
	t.Helper()
	a, errA := json.Marshal(want)
	b, errB := json.Marshal(got)
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("the server changed:\nbefore %s\nafter  %s", a, b)
	}
}

func TestRemoteKeepsTheLastAdministrator(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)
	var keys []identity.Key
	e.json(&keys, "key", "list", "root")
	if len(keys) != 1 {
		t.Fatalf("keys = %+v", keys)
	}
	for _, args := range [][]string{
		{"principal", "disable", "root"},
		{"principal", "admin", "root", "--off"},
		{"key", "revoke", keys[0].Prefix, "--yes"},
	} {
		e.fails(identity.ErrLastAdmin, "no usable admin", args...)
	}
	wantOutput(t, e.ok("principal", "list"), "root")
}

func TestRemoteInAConnectedClone(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)
	dir, configDir := e.rt.WorkDir, t.TempDir()
	e.rt.ConfigDir = func() (string, error) { return configDir, nil }
	settings := filepath.Join(dir, ".ralph", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	commit := func(content string) {
		t.Helper()
		if err := os.WriteFile(settings, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit("remote:\n  url: " + e.url + "\n  project: alpha\n")

	refused := func(says string) {
		t.Helper()
		before := e.requests.Load()
		err := e.run("project", "list")
		if !errors.Is(err, remote.ErrNotApproved) || !strings.Contains(err.Error(), says) {
			t.Errorf("list = %v; want not approved saying %q", err, says)
		}
		if n := e.requests.Load() - before; n != 0 {
			t.Errorf("%d requests were sent", n)
		}
	}
	refused("ralph connect")
	environ := e.rt.Environ
	e.rt.Environ = nil
	refused("ralph connect")
	e.rt.Environ = environ

	// Naming the server is the person's own choice.
	if err := e.admin("project", "list"); err != nil {
		t.Errorf("list with --url = %v", err)
	}

	if err := remote.NewApprovals(configDir).Add(e.url, "RALPH_API_KEY"); err != nil {
		t.Fatal(err)
	}
	if err := e.run("project", "create", "recipes"); err != nil {
		t.Fatalf("create in the approved clone: %v", err)
	}
	if e.errOut != "" {
		t.Errorf("stderr = %q", e.errOut)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.rt.WorkDir = sub
	if err := e.run("project", "list"); err != nil {
		t.Errorf("list from a subdirectory: %v", err)
	}
	e.rt.WorkDir = t.TempDir()
	if err := e.run("project", "list", "--project-dir", dir); err != nil {
		t.Errorf("list with --project-dir: %v", err)
	}
	wantOutput(t, e.out, "recipes")
	e.rt.WorkDir = dir

	e.rt.Environ = append(slices.Clone(environ), "RALPH_REMOTE__URL=https://elsewhere.example.test")
	refused("elsewhere.example.test")
	e.rt.Environ = environ
	commit("remote:\n  url: " + e.url + "\n  project: alpha\n  key_env: OTHER_KEY\n")
	refused("OTHER_KEY")

	commit("not: [valid")
	if err := e.run("project", "list"); err == nil {
		t.Error("a broken project config was ignored")
	}
	if err := e.admin("project", "list"); err != nil {
		t.Errorf("list with --url beside a broken project config: %v", err)
	}
}

func TestRemoteOutsideAProject(t *testing.T) {
	t.Parallel()
	e := newRemoteEnv(t)

	needsURL := func() {
		t.Helper()
		err := e.run("project", "list")
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--url") {
			t.Errorf("list = %v; want --url asked for", err)
		}
	}
	needsURL()
	// A project that works on its own database names no server.
	if err := os.Mkdir(filepath.Join(e.rt.WorkDir, ".ralph"), 0o755); err != nil {
		t.Fatal(err)
	}
	needsURL()

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--url", ""}, "--url"},
		{[]string{"--url", "http://ralph.example.test"}, "https"},
		{[]string{"--url", "https://user:pass@ralph.example.test"}, "credentials"},
		{[]string{"--url", e.url, "--key-env", ""}, "--key-env"},
		{[]string{"--url", e.url, "--key-env", "UNSET_KEY"}, "UNSET_KEY"},
		{[]string{"--url", e.url, "--key-env", e.key}, "not a key"},
	} {
		before := e.requests.Load()
		err := e.run(append([]string{"project", "list"}, c.args...)...)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%v = %v; want invalid saying %q", c.says, err, c.says)
		}
		if n := e.requests.Load() - before; n != 0 {
			t.Errorf("%s: %d requests were sent", c.says, n)
		}
	}

	e.rt.Environ = []string{"OTHER_KEY=" + e.key}
	e.ok("project", "list", "--key-env", "OTHER_KEY")
	e.rt.Environ = []string{"RALPH_ADMIN_KEY=ralph_abcdefgh_" + strings.Repeat("a", 52)}
	e.fails(remote.ErrUnauthenticated, "RALPH_ADMIN_KEY", "project", "list")

	e.server.Close()
	e.fails(remote.ErrUnreachable, "check --url", "project", "list")
}
