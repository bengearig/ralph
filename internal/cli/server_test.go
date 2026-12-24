package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// serverEnv runs server commands against one temporary database. An empty db
// leaves storage.path unset.
type serverEnv struct {
	t  *testing.T
	rt Runtime
	db string
	// out and errOut hold the output of the last command.
	out, errOut string
	clock       func() time.Time
}

func newServerEnv(t *testing.T) *serverEnv {
	t.Helper()
	rt, _, _ := testRuntime(t)
	return &serverEnv{t: t, rt: rt, db: filepath.Join(t.TempDir(), "server.db")}
}

func (e *serverEnv) run(args ...string) error {
	e.t.Helper()
	rt, out, errOut := testRuntime(e.t)
	rt.In, rt.IsTerminal = e.rt.In, e.rt.IsTerminal
	rt.WorkDir, rt.ConfigDir = e.rt.WorkDir, e.rt.ConfigDir
	rt.Environ, rt.StoreOptions = e.rt.Environ, e.rt.StoreOptions
	rt.PostgresOptions, rt.DetectFileSystem = e.rt.PostgresOptions, e.rt.DetectFileSystem
	if e.db != "" {
		rt = withDatabase(rt, e.db)
	}
	b := newBuilder(rt)
	b.clock = e.clock
	err := b.execute(context.Background(), append([]string{"server"}, args...))
	e.out, e.errOut = out.String(), errOut.String()
	return err
}

func (e *serverEnv) mustRun(args ...string) string {
	e.t.Helper()
	if err := e.run(args...); err != nil {
		e.t.Fatalf("server %s: %v\n%s", strings.Join(args, " "), err, e.errOut)
	}
	return e.out
}

func (e *serverEnv) mustJSON(v any, args ...string) {
	e.t.Helper()
	out := e.mustRun(append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		e.t.Fatalf("server %s: %v in %q", strings.Join(args, " "), err, out)
	}
}

func (e *serverEnv) createKey(principal string, flags ...string) identity.NewKey {
	e.t.Helper()
	var k identity.NewKey
	e.mustJSON(&k, append([]string{"key", "create", principal, "--name", "test"}, flags...)...)
	return k
}

func (e *serverEnv) open() *sqlite.Store {
	e.t.Helper()
	return openStore(e.t, e.db)
}

type identityState struct {
	Principals []domain.Principal
	Keys       []domain.APIKey
	Grants     []domain.Grant
	Projects   []domain.Project
}

func stateOf(t *testing.T, st *sqlite.Store) identityState {
	t.Helper()
	var s identityState
	var errPrincipals, errKeys, errGrants, errProjects error
	s.Principals, errPrincipals = st.ListPrincipals(t.Context())
	s.Keys, errKeys = st.ListAPIKeys(t.Context(), 0)
	s.Grants, errGrants = st.ListGrants(t.Context(), store.GrantFilter{})
	s.Projects, errProjects = st.ListProjects(t.Context())
	if err := errors.Join(errPrincipals, errKeys, errGrants, errProjects); err != nil {
		t.Fatal(err)
	}
	return s
}

// status is the answer of a server's API to a request with the key. No route is
// found for it, which only an authenticated request learns.
func status(t *testing.T, st *sqlite.Store, key string) int {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/nope", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	api.New(api.Options{Identity: st, Projects: st}).ServeHTTP(w, req)
	return w.Code
}

func TestServerFromAnEmptyDatabase(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)

	out := e.mustRun("principal", "add", "alice", "--admin")
	if !strings.Contains(out, "alice") || !strings.Contains(out, "yes") {
		t.Errorf("principal add = %q", out)
	}
	out = e.mustRun("project", "create", "My Project")
	for _, want := range []string{"P-1", "my-project", "My Project"} {
		if !strings.Contains(out, want) {
			t.Errorf("project create = %q, want %q in it", out, want)
		}
	}
	key := strings.TrimSuffix(e.mustRun("key", "create", "alice", "--name", "laptop"), "\n")
	e.mustRun("grant", "set", "alice", "my-project", "write")

	st := e.open()
	if got := status(t, st, key); got != http.StatusNotFound {
		t.Errorf("status with the created key = %d, want it authenticated (404)", got)
	}
	if got := status(t, st, key[:len(key)-1]); got != http.StatusUnauthorized {
		t.Errorf("status with another key = %d, want 401", got)
	}
	s := stateOf(t, st)
	if len(s.Grants) != 1 || s.Grants[0].Role != domain.RoleWrite || s.Grants[0].CreatedBy != nil {
		t.Errorf("grants = %+v", s.Grants)
	}
	if len(s.Keys) != 1 || s.Keys[0].CreatedBy != nil || s.Keys[0].ExpiresAt != nil || s.Keys[0].Name != "laptop" {
		t.Errorf("keys = %+v", s.Keys)
	}
	repos, err := st.ListRepositories(t.Context(), s.Projects[0].ID)
	if err != nil || len(repos) != 0 {
		t.Errorf("repositories = %v, %v; want none", repos, err)
	}
	assertEmptyDir(t, e.rt.WorkDir)
}

func TestServerShowsAKeyOnlyWhenItIsCreated(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("principal", "add", "alice")
	e.mustRun("project", "create", "alpha")
	e.mustRun("grant", "set", "alice", "alpha", "read")

	out := e.mustRun("key", "create", "alice", "--name", "text")
	textKey := strings.TrimSuffix(out, "\n")
	if strings.Count(out, textKey) != 1 || strings.Contains(textKey, "\n") || !strings.HasPrefix(textKey, "ralph_") {
		t.Errorf("stdout = %q, want the key alone", out)
	}
	if !strings.Contains(e.errOut, "cannot be shown again") || strings.Contains(e.errOut, textKey) {
		t.Errorf("stderr = %q, want the note without the key", e.errOut)
	}

	out = e.mustRun("key", "create", "alice", "--name", "json", "--json")
	var created identity.NewKey
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if strings.Count(out, created.Secret) != 1 || created.State != identity.KeyActive || created.Principal != "alice" ||
		created.Name != "json" || !strings.HasPrefix(created.Secret, "ralph_"+created.Prefix+"_") {
		t.Errorf("created = %+v from %q", created, out)
	}
	if !strings.Contains(e.errOut, "cannot be shown again") || strings.Contains(e.errOut, created.Secret) {
		t.Errorf("stderr = %q, want the note without the key", e.errOut)
	}

	st := e.open()
	var secrets []string
	for _, key := range []string{textKey, created.Secret} {
		secrets = append(secrets, key[strings.LastIndex(key, "_")+1:])
	}
	for _, k := range stateOf(t, st).Keys {
		secrets = append(secrets, k.Hash)
	}
	textPrefix := strings.Split(textKey, "_")[1]
	for _, args := range [][]string{
		{"key", "list"},
		{"key", "list", "alice"},
		{"principal", "list"},
		{"principal", "admin", "alice"},
		{"principal", "disable", "alice"},
		{"principal", "enable", "alice"},
		{"grant", "list"},
		{"project", "list"},
		{"key", "revoke", textPrefix, "--yes"},
	} {
		for _, format := range [][]string{nil, {"--json"}} {
			e.mustRun(append(slices.Clone(args), format...)...)
			for _, secret := range secrets {
				if strings.Contains(e.out, secret) || strings.Contains(e.errOut, secret) {
					t.Errorf("server %v %v shows a key or hash:\n%s%s", args, format, e.out, e.errOut)
				}
			}
		}
	}
}

func TestServerKeyListing(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	e.clock = func() time.Time { return now }
	e.mustRun("principal", "add", "alice")
	e.mustRun("principal", "add", "bob")
	forever := e.createKey("alice")
	days := e.createKey("alice", "--expires", "90d")
	hours := e.createKey("bob", "--expires", "12h")
	revoked := e.createKey("bob")
	e.mustRun("key", "revoke", revoked.Prefix, "--yes")
	if days.ExpiresAt != "2030-04-02T03:04:05Z" || hours.ExpiresAt != "2030-01-02T15:04:05Z" || forever.ExpiresAt != "" {
		t.Errorf("expiries = %q, %q, %q", days.ExpiresAt, hours.ExpiresAt, forever.ExpiresAt)
	}

	states := func() map[string]string {
		var keys []identity.Key
		e.mustJSON(&keys, "key", "list")
		out := map[string]string{}
		for _, k := range keys {
			out[k.Prefix] = k.State
		}
		return out
	}
	want := map[string]string{forever.Prefix: "active", days.Prefix: "active", hours.Prefix: "active", revoked.Prefix: "revoked"}
	if got := states(); !reflect.DeepEqual(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
	now = now.Add(12 * time.Hour)
	e.mustRun("principal", "disable", "alice")
	want = map[string]string{forever.Prefix: "disabled", days.Prefix: "disabled", hours.Prefix: "expired", revoked.Prefix: "revoked"}
	if got := states(); !reflect.DeepEqual(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}

	var bobs []identity.Key
	e.mustJSON(&bobs, "key", "list", "bob")
	if len(bobs) != 2 || bobs[0].Prefix != hours.Prefix || bobs[1].Prefix != revoked.Prefix ||
		bobs[1].RevokedAt != "2030-01-02T03:04:05Z" || bobs[1].RevokedBy != "" {
		t.Errorf("bob's keys = %+v", bobs)
	}

	lines := strings.Split(strings.TrimSpace(e.mustRun("key", "list")), "\n")
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "PREFIX NAME PRINCIPAL CREATED EXPIRES LAST USED STATE" {
		t.Errorf("header = %q", got)
	}
	row := strings.Fields(lines[2])
	if len(lines) != 5 || len(row) != 7 || row[0] != days.Prefix || row[1] != "test" || row[2] != "alice" ||
		row[4] != days.ExpiresAt || row[5] != "-" || row[6] != "disabled" {
		t.Errorf("lines = %q", lines)
	}
}

func TestServerListsAndRepeats(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	for _, args := range [][]string{{"principal", "list"}, {"key", "list"}, {"grant", "list"}, {"project", "list"}} {
		if out := e.mustRun(append(args, "--json")...); out != "[]\n" {
			t.Errorf("%v of nothing = %q, want an empty array", args, out)
		}
	}

	e.mustRun("principal", "add", "alice")
	e.mustRun("principal", "add", "bob")
	e.mustRun("project", "create", "Alpha")
	e.mustRun("project", "create", "  The Second  ", "--slug", "beta")
	e.mustRun("grant", "set", "bob", "beta", "read")
	e.mustRun("grant", "set", "alice", "beta", "read")
	e.mustRun("grant", "set", "alice", "alpha", "write")

	var projects []service.ProjectView
	e.mustJSON(&projects, "project", "list")
	if len(projects) != 2 || projects[0].Slug != "alpha" || projects[1].Slug != "beta" || projects[1].Name != "The Second" ||
		projects[1].Repositories == nil {
		t.Errorf("projects = %+v", projects)
	}

	grants := func(flags ...string) []string {
		var views []identity.Grant
		e.mustJSON(&views, append([]string{"grant", "list"}, flags...)...)
		var out []string
		for _, g := range views {
			out = append(out, g.Principal+" "+g.Project+" "+g.Role)
		}
		return out
	}
	for _, tc := range []struct {
		flags []string
		want  []string
	}{
		{want: []string{"alice alpha write", "alice beta read", "bob beta read"}},
		{flags: []string{"--principal", "alice"}, want: []string{"alice alpha write", "alice beta read"}},
		{flags: []string{"--project", "beta"}, want: []string{"alice beta read", "bob beta read"}},
		{flags: []string{"--principal", "bob", "--project", "alpha"}},
	} {
		if got := grants(tc.flags...); !slices.Equal(got, tc.want) {
			t.Errorf("grant list %v = %q, want %q", tc.flags, got, tc.want)
		}
	}

	changes := func(args ...string) bool {
		e.mustRun(args...)
		return strings.Contains(e.errOut, `by="server CLI"`)
	}
	for _, args := range [][]string{
		{"grant", "set", "alice", "beta", "write"},
		{"principal", "admin", "alice"},
		{"principal", "disable", "alice"},
		{"principal", "enable", "alice"},
		{"principal", "admin", "alice", "--off"},
		{"grant", "remove", "bob", "beta", "--yes"},
	} {
		if !changes(args...) {
			t.Errorf("%v logged no change:\n%s", args, e.errOut)
		}
	}
	for _, args := range [][]string{
		{"grant", "set", "alice", "beta", "write"},
		{"principal", "enable", "alice"},
		{"principal", "admin", "alice", "--off"},
	} {
		if changes(args...) {
			t.Errorf("%v logged a change:\n%s", args, e.errOut)
		}
	}

	var first, repeated identity.Principal
	e.mustJSON(&first, "principal", "disable", "alice")
	e.clock = func() time.Time { return time.Now().Add(time.Hour) }
	e.mustJSON(&repeated, "principal", "disable", "alice")
	if first.DisabledAt == "" || repeated != first {
		t.Errorf("disabled twice = %+v then %+v, want the first time kept", first, repeated)
	}
}

func TestServerRefusals(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("principal", "add", "alice")
	e.mustRun("principal", "add", "bob")
	e.mustRun("project", "create", "alpha")
	e.mustRun("grant", "set", "alice", "alpha", "read")
	key := e.createKey("alice")
	st := e.open()
	before := stateOf(t, st)

	for _, tc := range []struct {
		args []string
		is   error
		says string
	}{
		{[]string{"principal", "add", "alice"}, store.ErrConflict, "already exists"},
		{[]string{"principal", "add", "Alice"}, domain.ErrInvalid, "Name"},
		{[]string{"principal", "add", ""}, domain.ErrInvalid, "Name"},
		{[]string{"principal", "add", key.Secret}, domain.ErrInvalid, "Name"},
		{[]string{"principal", "disable", "carol"}, store.ErrNotFound, "no principal"},
		{[]string{"principal", "enable", "carol"}, store.ErrNotFound, "no principal"},
		{[]string{"principal", "admin", "carol"}, store.ErrNotFound, "no principal"},
		{[]string{"key", "create", "carol", "--name", "k"}, store.ErrNotFound, "no principal"},
		{[]string{"key", "create", "alice", "--name", " "}, domain.ErrInvalid, "Name"},
		{[]string{"key", "create", "alice"}, nil, `"name" not set`},
		{[]string{"key", "create", "alice", "--name", "k", "--expires", "0d"}, domain.ErrInvalid, "expiry"},
		{[]string{"key", "create", "alice", "--name", "k", "--expires", "-1h"}, domain.ErrInvalid, "expiry"},
		{[]string{"key", "create", "alice", "--name", "k", "--expires", "soon"}, domain.ErrInvalid, "expiry"},
		{[]string{"key", "list", "carol"}, store.ErrNotFound, "no principal"},
		{[]string{"key", "list", ""}, domain.ErrInvalid, "empty"},
		{[]string{"key", "revoke", "aaaaaaaa", "--yes"}, store.ErrNotFound, "no key"},
		{[]string{"key", "revoke", key.Secret, "--yes"}, store.ErrNotFound, "no key"},
		{[]string{"key", "revoke", key.Prefix}, domain.ErrInvalid, "--yes"},
		{[]string{"grant", "set", "alice", "alpha", "admin"}, domain.ErrInvalid, "Role"},
		{[]string{"grant", "set", "alice", "alpha", "Write"}, domain.ErrInvalid, "Role"},
		{[]string{"grant", "set", "carol", "alpha", "read"}, store.ErrNotFound, "no principal"},
		{[]string{"grant", "set", "alice", "gamma", "read"}, store.ErrNotFound, "no project"},
		{[]string{"grant", "remove", "carol", "alpha", "--yes"}, store.ErrNotFound, "no principal"},
		{[]string{"grant", "remove", "alice", "gamma", "--yes"}, store.ErrNotFound, "no project"},
		{[]string{"grant", "remove", "bob", "alpha", "--yes"}, store.ErrNotFound, "no grant"},
		{[]string{"grant", "remove", "alice", "alpha"}, domain.ErrInvalid, "--yes"},
		{[]string{"grant", "list", "--principal", "carol"}, store.ErrNotFound, "no principal"},
		{[]string{"grant", "list", "--project", "gamma"}, store.ErrNotFound, "no project"},
		{[]string{"grant", "list", "--principal", ""}, domain.ErrInvalid, "--principal"},
		{[]string{"grant", "list", "--project", ""}, domain.ErrInvalid, "--project"},
		{[]string{"project", "create", "Alpha"}, store.ErrConflict, `"alpha" is taken`},
		{[]string{"project", "create", "Other", "--slug", "alpha"}, store.ErrConflict, `"alpha" is taken`},
		{[]string{"project", "create", " "}, domain.ErrInvalid, "Name"},
		{[]string{"project", "create", "!!!"}, domain.ErrInvalid, "no slug"},
		{[]string{"project", "create", "Other", "--slug", "Not A Slug"}, domain.ErrInvalid, "slug"},
		{[]string{"project", "create", "Other", "--slug", ""}, domain.ErrInvalid, "--slug"},
	} {
		err := e.run(tc.args...)
		assertExitOne(t, err)
		if err == nil || (tc.is != nil && !errors.Is(err, tc.is)) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%v: err = %v, want %v saying %q", tc.args, err, tc.is, tc.says)
			continue
		}
		if e.out != "" || strings.Contains(err.Error(), key.Secret) || strings.Contains(e.errOut, key.Secret) {
			t.Errorf("%v: output %q, %q, %v; want no result and no key", tc.args, e.out, e.errOut, err)
		}
		if after := stateOf(t, st); !reflect.DeepEqual(after, before) {
			t.Fatalf("%v changed the database:\n%+v\n%+v", tc.args, before, after)
		}
	}
}

func TestServerConfirmations(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("principal", "add", "alice")
	e.mustRun("project", "create", "alpha")
	e.mustRun("grant", "set", "alice", "alpha", "read")
	key := e.createKey("alice")
	st := e.open()
	before := stateOf(t, st)
	e.rt.IsTerminal = func(io.Reader) bool { return true }

	for _, args := range [][]string{{"key", "revoke", key.Prefix}, {"grant", "remove", "alice", "alpha"}} {
		e.rt.In = strings.NewReader("n\n")
		if err := e.run(args...); !errors.Is(err, errs.ErrCancelled) {
			t.Errorf("%v declined: err = %v", args, err)
		}
		if after := stateOf(t, st); !reflect.DeepEqual(after, before) {
			t.Fatalf("%v declined changed the database", args)
		}
	}
	for _, args := range [][]string{{"key", "revoke", key.Prefix}, {"grant", "remove", "alice", "alpha"}} {
		e.rt.In = strings.NewReader("y\n")
		e.mustRun(args...)
		if !strings.Contains(e.errOut, "alice") || !strings.Contains(e.errOut, "[y/N]") {
			t.Errorf("%v prompted %q", args, e.errOut)
		}
	}
	e.mustRun("grant", "set", "alice", "alpha", "read")
	var removed map[string]string
	e.mustJSON(&removed, "grant", "remove", "alice", "alpha", "--yes")
	if want := map[string]string{"principal": "alice", "project": "alpha", "removed": "alpha"}; !reflect.DeepEqual(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}

	after := stateOf(t, st)
	if after.Keys[0].RevokedAt == nil || after.Keys[0].RevokedBy != nil || len(after.Grants) != 0 {
		t.Errorf("state = %+v, want the key revoked and no grant", after)
	}
}

func TestServerCommandsWhileServing(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	s := startServe(t, withDatabase(e.rt, e.db), nil)
	e.mustRun("principal", "add", "alice", "--admin")
	key := e.createKey("alice")

	want := func(code int) {
		t.Helper()
		if got := get(s.address, "/nope", key.Secret); got.err != nil || got.status != code {
			t.Errorf("request = %+v, want %d", got, code)
		}
	}
	want(http.StatusNotFound)
	e.mustRun("principal", "disable", "alice")
	want(http.StatusUnauthorized)
	e.mustRun("principal", "enable", "alice")
	want(http.StatusNotFound)
	// The last admin's only key: the server CLI is not held to keeping one.
	e.mustRun("key", "revoke", key.Prefix, "--yes")
	want(http.StatusUnauthorized)
	if err := s.stop(); err != nil {
		t.Error(err)
	}
}

func TestServerLastAdminRuleDoesNotApply(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"principal", "disable", "alice"}, {"principal", "admin", "alice", "--off"}} {
		e := newServerEnv(t)
		e.mustRun("principal", "add", "alice", "--admin")
		e.createKey("alice")
		e.mustRun(args...)
		if n, err := e.open().CountUsableAdmins(t.Context(), time.Now()); err != nil || n != 0 {
			t.Errorf("%v: usable admins = %d, %v; want 0", args, n, err)
		}
	}
}

func TestServerReportsABusyDatabase(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("principal", "add", "alice")
	writer := e.open()
	e.rt.StoreOptions = append(e.rt.StoreOptions, sqlite.WithBusyTimeout(20*time.Millisecond))
	err := writer.InTx(t.Context(), func(tx store.Store) error {
		if _, err := tx.SetMetaIfAbsent(t.Context(), "holder", "writer"); err != nil {
			return err
		}
		for _, args := range [][]string{
			{"principal", "add", "bob"},
			{"principal", "disable", "alice"},
			{"key", "create", "alice", "--name", "k"},
			{"project", "create", "alpha"},
		} {
			err := e.run(args...)
			assertExitOne(t, err)
			if !errors.Is(err, store.ErrBusy) || !strings.Contains(err.Error(), "busy") || e.out != "" {
				t.Errorf("%v: %q, %v; want the database reported busy", args, e.out, err)
			}
		}
		if err := e.run("principal", "list"); err != nil {
			t.Errorf("list while another process writes: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestServerDatabasePath(t *testing.T) {
	t.Parallel()

	t.Run("none", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"principal", "add", "alice"}, {"principal", "list"}, {"key", "list"}, {"grant", "list"}, {"project", "create", "alpha"},
		} {
			rt, out, _ := testRuntime(t)
			err := Execute(t.Context(), rt, append([]string{"server"}, args...))
			assertExitOne(t, err)
			assertNamesDatabaseSetting(t, err)
			if out.Len() != 0 {
				t.Errorf("%v: output = %q, want none", args, out)
			}
			assertEmptyDir(t, rt.WorkDir)
		}
	})

	t.Run("from storage.path, ignoring the project", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		configDir := t.TempDir()
		rt.ConfigDir = func() (string, error) { return configDir, nil }
		writeFile(t, config.ProjectPath(rt.WorkDir), "no_such_setting: true\n")
		writeFile(t, config.GlobalPath(configDir), "storage:\n  path: file.db\n")
		if err := Execute(t.Context(), rt, []string{"server", "principal", "add", "alice"}); err != nil {
			t.Fatal(err)
		}
		st := openStore(t, filepath.Join(rt.WorkDir, "file.db"))
		if _, err := st.GetPrincipalByName(t.Context(), "alice"); err != nil {
			t.Error(err)
		}
	})

	t.Run("from a config file", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		path := filepath.Join(t.TempDir(), "server.yaml")
		writeFile(t, path, "storage:\n  path: extra.db\n")
		if err := Execute(t.Context(), rt, []string{"server", "--config", path, "principal", "add", "alice"}); err != nil {
			t.Fatal(err)
		}
		st := openStore(t, filepath.Join(rt.WorkDir, "extra.db"))
		if _, err := st.GetPrincipalByName(t.Context(), "alice"); err != nil {
			t.Error(err)
		}
	})

	t.Run("from the environment", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		if err := Execute(t.Context(), withDatabase(rt, "env.db"), []string{"server", "principal", "add", "alice"}); err != nil {
			t.Fatal(err)
		}
		st := openStore(t, filepath.Join(rt.WorkDir, "env.db"))
		if _, err := st.GetPrincipalByName(t.Context(), "alice"); err != nil {
			t.Error(err)
		}
	})

	t.Run("unsafe file system", func(t *testing.T) {
		t.Parallel()
		e := newServerEnv(t)
		rt := e.rt
		rt.DetectFileSystem = func(string) (fscheck.Info, error) { return fscheck.Info{Type: "nfs", Unsafe: true}, nil }
		err := Execute(t.Context(), withDatabase(rt, e.db), []string{"server", "principal", "list"})
		if !errors.Is(err, fscheck.ErrUnsafeFileSystem) {
			t.Errorf("err = %v, want ErrUnsafeFileSystem", err)
		}
	})
}

func TestServerSkipsProjectHooks(t *testing.T) {
	t.Parallel()
	for _, path := range [][]string{{"server", "principal", "add"}, {"server", "project", "list"}} {
		cmd, _, err := newBuilder(Runtime{}).root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if !skipsFreshness(cmd) {
			t.Errorf("%v must skip the freshness check", path)
		}
	}
}
